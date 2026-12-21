package workrequests

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/access/principals"
	"github.com/kayushkin/llm-bridge-server/internal/access/requestcaller"
	"github.com/kayushkin/llm-bridge-server/internal/httpjson"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/modeloperations"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/projects"
	"github.com/kayushkin/llm-bridge/msg"
)

type Service struct {
	AgentWork
	DB          *sql.DB
	Principal   func(context.Context, string, bool) (*principals.Principal, error)
	IssueAccess func(requestcaller.Caller, string) (view, edit bool, err error)
	Project     func(string) (projects.Project, error)
	Session     func(string) (*msg.ManagedSession, error)
}

type Handler func(*Service, *http.Request, requestcaller.Caller) (any, error)

var (
	errInvalid  = errors.New("invalid work request")
	errAssignee = errors.New("the assignee must be an active person with access to the linked issue")
)

func (s *Service) Serve(w http.ResponseWriter, r *http.Request, handler Handler, success int) {
	if s == nil {
		httpjson.WriteJSONError(w, http.StatusServiceUnavailable, "work_requests_off", "work requests are not open")
		return
	}
	caller, ok := requestcaller.FromRequest(r)
	if !ok || caller.PrincipalID == "" || caller.Peer != nil {
		httpjson.WriteJSONError(w, http.StatusForbidden, "person_required", "work requests require a person")
		return
	}
	person, err := s.Principal(r.Context(), caller.PrincipalID, false)
	if err != nil {
		writeError(w, err)
		return
	}
	if person.Kind != principals.KindHuman || person.DisabledAt != 0 {
		httpjson.WriteJSONError(w, http.StatusForbidden, "person_required", "work requests require an active person")
		return
	}
	caller.IsAdministrator = person.IsAdministrator
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	result, err := handler(s, r, caller)
	if err != nil {
		writeError(w, err)
		return
	}
	httpjson.WriteJSONWithStatus(w, success, result)
}

func writeError(w http.ResponseWriter, err error) {
	var refusal *modeloperations.Refusal
	switch {
	case errors.As(err, &refusal):
		httpjson.WriteJSONError(w, refusal.Status, refusal.Code, refusal.Message)
	case errors.Is(err, sql.ErrNoRows), errors.Is(err, projects.ErrNotFound):
		httpjson.WriteJSONError(w, http.StatusNotFound, "not_found", "work request or linked record not found")
	case errors.Is(err, errInvalid), errors.Is(err, errAssignee):
		httpjson.WriteJSONError(w, http.StatusBadRequest, "invalid_request", err.Error())
	case errors.Is(err, errForbidden):
		httpjson.WriteJSONError(w, http.StatusForbidden, "forbidden", err.Error())
	case errors.Is(err, errConflict):
		httpjson.WriteJSONError(w, http.StatusConflict, "revision_conflict", err.Error())
	case errors.Is(err, errTransition):
		httpjson.WriteJSONError(w, http.StatusConflict, "invalid_transition", err.Error())
	default:
		httpjson.WriteJSONError(w, http.StatusInternalServerError, "work_request_failed", err.Error())
	}
}

func decode(r *http.Request, input any) error {
	return decodeObject(r.Body, input)
}

func decodeObject(body io.Reader, input any) error {
	decoder := json.NewDecoder(body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(input); err != nil {
		return errors.Join(errInvalid, err)
	}
	if err := decoder.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
		return errors.Join(errInvalid, errors.New("expected one JSON object"), err)
	}
	return nil
}

func (s *Service) checkIssue(caller requestcaller.Caller, id string, requireEdit bool) error {
	if id == "" {
		return nil
	}
	view, edit, err := s.IssueAccess(caller, id)
	if err != nil {
		return err
	}
	if !view {
		return sql.ErrNoRows
	}
	if requireEdit && !edit {
		return errForbidden
	}
	return nil
}

func (s *Service) checkAssignee(ctx context.Context, id, issueID string) error {
	person, err := s.Principal(ctx, id, false)
	if errors.Is(err, principals.ErrNotFound) {
		return errAssignee
	}
	if err != nil {
		return err
	}
	if person.Kind != principals.KindHuman || person.DisabledAt != 0 {
		return errAssignee
	}
	err = s.checkIssue(requestcaller.Caller{PrincipalID: person.ID, IsAdministrator: person.IsAdministrator}, issueID, false)
	if errors.Is(err, sql.ErrNoRows) {
		return errAssignee
	}
	return err
}

func (s *Service) checkSession(caller requestcaller.Caller, id string) error {
	session, err := s.Session(id)
	if err != nil {
		return err
	}
	if !caller.IsAdministrator && session.PrincipalID != caller.PrincipalID {
		return sql.ErrNoRows
	}
	return nil
}

func (s *Service) Get(r *http.Request, caller requestcaller.Caller) (any, error) {
	return s.current(r.Context(), caller, r.PathValue("id"))
}

func (s *Service) History(r *http.Request, caller requestcaller.Caller) (any, error) {
	current, err := s.current(r.Context(), caller, r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	return s.history(r.Context(), current)
}

func (s *Service) List(r *http.Request, caller requestcaller.Caller) (any, error) {
	query := r.URL.Query()
	for key, values := range query {
		switch key {
		case "assignee_id", "status", "issue_id", "project_id", "parent_request_id", "session_id":
			if len(values) != 1 || values[0] == "" {
				return nil, errInvalid
			}
		default:
			return nil, errInvalid
		}
	}
	return s.list(r.Context(), caller, query)
}

func (s *Service) Create(r *http.Request, caller requestcaller.Caller) (any, error) {
	var input Create
	if err := decode(r, &input); err != nil {
		return nil, err
	}
	if strings.TrimSpace(input.Title) == "" || strings.TrimSpace(input.Instructions) == "" || strings.TrimSpace(input.AssigneeID) == "" {
		return nil, errors.Join(errInvalid, errors.New("title, instructions and assignee_id are required"))
	}
	first := Revision{Details: input.Details, Revision: 1, RequesterID: caller.PrincipalID,
		ActorID: caller.PrincipalID, Action: "created", Status: Requested, SessionIDs: []string{}}
	if sessionID := caller.SessionAgentTokenOfSessionID; sessionID != "" {
		// A proposal cannot read a parent request or link someone else's session.
		if input.AssigneeID != caller.PrincipalID || input.ParentRequestID != "" || (input.SessionID != "" && input.SessionID != sessionID) {
			return nil, errForbidden
		}
		session, err := s.Session(sessionID)
		if err != nil {
			return nil, err
		}
		if session.PrincipalID != caller.PrincipalID {
			return nil, errForbidden
		}
		first.ProposedBy = &ProposingAgent{SessionID: sessionID, Harness: session.Harness, AgentID: session.AgentID}
		first.Action = "agent_proposed"
		first.SessionIDs = append(first.SessionIDs, sessionID)
	} else if input.SessionID != "" {
		if err := s.checkSession(caller, input.SessionID); err != nil {
			return nil, err
		}
		first.SessionIDs = append(first.SessionIDs, input.SessionID)
	}
	if err := s.checkIssue(caller, input.IssueID, true); err != nil {
		return nil, err
	}
	if err := s.checkAssignee(r.Context(), input.AssigneeID, input.IssueID); err != nil {
		return nil, err
	}
	if input.ProjectID != "" {
		if !caller.IsAdministrator {
			return nil, errForbidden
		}
		if _, err := s.Project(input.ProjectID); err != nil {
			return nil, err
		}
	}
	if input.ParentRequestID != "" {
		if _, err := s.current(r.Context(), caller, input.ParentRequestID); err != nil {
			return nil, err
		}
	}
	return s.appendRevision(r.Context(), first)
}

func (s *Service) Update(r *http.Request, caller requestcaller.Caller) (any, error) {
	current, err := s.current(r.Context(), caller, r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	var change Change
	if err := decode(r, &change); err != nil {
		return nil, err
	}
	if err := change.validate(); err != nil {
		return nil, errors.Join(errInvalid, err)
	}
	if current.Action == "agent_applying" || current.Action == "agent_opening" || current.Action == "agent_starting" {
		if time.Since(current.RecordedAt) < time.Minute || change.Status != Failed {
			return nil, errTransition
		}
	}
	if current.Action == "agent_started" && change.Status != Cancelled && change.Status != Failed {
		return nil, errTransition
	}
	next, err := current.next(caller, change)
	if err != nil {
		return nil, err
	}
	if change.AssigneeID != "" {
		if err := s.checkIssue(caller, current.IssueID, true); err != nil {
			return nil, err
		}
		if err := s.checkAssignee(r.Context(), change.AssigneeID, current.IssueID); err != nil {
			return nil, err
		}
	}
	if change.SessionID != "" {
		if err := s.checkSession(caller, change.SessionID); err != nil {
			return nil, err
		}
	}
	return s.appendRevision(r.Context(), next)
}

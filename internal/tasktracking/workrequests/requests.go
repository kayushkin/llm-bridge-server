// Package workrequests records requests from people and proposals from their agents. A request
// can name a ticket or a session, but never starts or controls a session.
package workrequests

import (
	"embed"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/access/requestcaller"
	"github.com/kayushkin/llm-bridge-server/postgresstorage"
	"github.com/kayushkin/llm-bridge/msg"
)

//go:embed migrations/*.sql
var migrations embed.FS

func Module() (postgresstorage.Module, error) {
	steps, err := postgresstorage.MigrationsFromFiles(migrations, "migrations")
	if err != nil {
		return postgresstorage.Module{}, err
	}
	return postgresstorage.Module{Schema: "work_requests", Role: "work_requests_module", Migrations: steps}, nil
}

type Details struct {
	Title           string `json:"title"`
	Instructions    string `json:"instructions"`
	RequestType     string `json:"request_type"`
	AssigneeID      string `json:"assignee_id"`
	IssueID         string `json:"issue_id,omitempty"`
	ProjectID       string `json:"project_id,omitempty"`
	ParentRequestID string `json:"parent_request_id,omitempty"`
}

type Create struct {
	Details
	SessionID string `json:"session_id,omitempty"`
}

type ProposingAgent struct {
	SessionID string      `json:"session_id"`
	Harness   msg.Harness `json:"harness"`
	AgentID   string      `json:"agent_id,omitempty"`
}

type Revision struct {
	Details
	ID          string          `json:"id"`
	Revision    int64           `json:"revision"`
	RequesterID string          `json:"requester_id"`
	ProposedBy  *ProposingAgent `json:"proposed_by,omitempty"`
	SessionIDs  []string        `json:"session_ids"`
	Status      Status          `json:"status"`
	Response    string          `json:"response,omitempty"`
	Action      string          `json:"action"`
	ActorID     string          `json:"actor_id"`
	Note        string          `json:"note,omitempty"`
	RecordedAt  time.Time       `json:"recorded_at"`
}

type Status string

const (
	Requested           Status = "requested"
	Accepted            Status = "accepted"
	InProgress          Status = "in_progress"
	Blocked             Status = "blocked"
	AwaitingInformation Status = "awaiting_information"
	Failed              Status = "failed"
	Submitted           Status = "submitted"
	ChangesRequested    Status = "changes_requested"
	Completed           Status = "completed"
	Declined            Status = "declined"
	Cancelled           Status = "cancelled"
)

var assigneeTransitions = map[Status][]Status{
	Requested:           {Accepted, Declined},
	Accepted:            {InProgress, Submitted, Blocked, AwaitingInformation, Failed},
	InProgress:          {Blocked, AwaitingInformation, Submitted, Failed},
	Blocked:             {InProgress, AwaitingInformation, Failed},
	AwaitingInformation: {InProgress, Blocked, Failed},
	ChangesRequested:    {InProgress, Submitted, Failed},
	Failed:              {InProgress},
}

type Change struct {
	ExpectedRevision int64  `json:"expected_revision"`
	Status           Status `json:"status,omitempty"`
	Response         string `json:"response,omitempty"`
	AssigneeID       string `json:"assignee_id,omitempty"`
	Instructions     string `json:"instructions,omitempty"`
	SessionID        string `json:"session_id,omitempty"`
	Note             string `json:"note,omitempty"`
}

var (
	errForbidden  = errors.New("only the responsible person may make this change")
	errConflict   = errors.New("the work request changed; read the current revision before deciding")
	errTransition = errors.New("the work request does not allow that change in its current state")
)

func (change Change) validate() error {
	fields := 0
	for _, value := range []string{string(change.Status), change.AssigneeID, change.Instructions, change.SessionID} {
		if value != "" {
			fields++
		}
	}
	if change.ExpectedRevision < 1 || fields > 1 || fields == 0 && strings.TrimSpace(change.Note) == "" {
		return errors.New("send expected_revision and one change or a note")
	}
	if change.Status == Submitted && strings.TrimSpace(change.Response) == "" || change.Status != Submitted && change.Response != "" {
		return errors.New("a response is required only when submitting work")
	}
	if change.Instructions != "" && strings.TrimSpace(change.Instructions) == "" {
		return errors.New("instructions cannot be blank")
	}
	return nil
}

func (current Revision) next(caller requestcaller.Caller, change Change) (Revision, error) {
	if current.Revision != change.ExpectedRevision {
		return Revision{}, errConflict
	}
	reviewer := caller.PrincipalID == current.RequesterID || caller.IsAdministrator
	next := current
	next.ActorID, next.Note = caller.PrincipalID, change.Note
	next.Revision++
	switch {
	case change.SessionID != "":
		if slices.Contains(current.SessionIDs, change.SessionID) {
			return Revision{}, errTransition
		}
		next.Action = "session_linked"
		next.SessionIDs = append(current.SessionIDs, change.SessionID)
	case change.Status == "" && change.AssigneeID == "" && change.Instructions == "":
		next.Action = "note_added"
	case current.Status == Completed || current.Status == Cancelled:
		return Revision{}, errTransition
	case change.AssigneeID != "":
		if change.AssigneeID == current.AssigneeID {
			return Revision{}, errTransition
		}
		next.Action, next.AssigneeID = "reassigned", change.AssigneeID
		next.Status, next.Response = Requested, ""
	case change.Instructions != "":
		if !reviewer {
			return Revision{}, errForbidden
		}
		// A person's acceptance covers only the instructions they saw.
		next.Action, next.Instructions = "instructions_changed", change.Instructions
		next.Status, next.Response = Requested, ""
	default:
		if err := current.checkTransition(caller.PrincipalID, reviewer, change.Status); err != nil {
			return Revision{}, err
		}
		next.Action, next.Status = "status_changed", change.Status
		if change.Status == Submitted {
			next.Response = change.Response
		}
	}
	return next, nil
}

func (current Revision) checkTransition(actor string, reviewer bool, to Status) error {
	if to == Completed || to == ChangesRequested || to == Cancelled {
		if !reviewer {
			return errForbidden
		}
		if to != Cancelled && current.Status != Submitted {
			return errTransition
		}
		return nil
	}
	if actor != current.AssigneeID {
		return errForbidden
	}
	if !slices.Contains(assigneeTransitions[current.Status], to) {
		return errTransition
	}
	return nil
}

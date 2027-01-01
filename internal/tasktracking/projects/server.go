package projects

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
)

// Handlers serves the routes CONTRACT.md lists.
type Handlers struct {
	Store  *Store
	Owners *Owners
	// SessionFiler runs the filing passes of POST /session-filings/run.
	SessionFiler *SessionFiler
	// DecisionCapture runs the passes of POST /decisions/capture/run.
	DecisionCapture *DecisionCapture
	// Rollups keeps every live project's rollup for GET /rollups.
	Rollups *RollupCache
	// PersonResponses records a person's responses and builds each chat's
	// project context from them.
	PersonResponses *PersonResponses
	// SessionTeams works out which chats work for which.
	SessionTeams *SessionTeamService
}

// Health is GET /health.
func (handlers *Handlers) Health(writer http.ResponseWriter, _ *http.Request) {
	writeJSON(writer, http.StatusOK, map[string]string{"status": "ok"})
}

// Vocabulary is GET /vocabulary: the kinds, stages, statuses and entity types
// a caller must not hardcode.
func (handlers *Handlers) Vocabulary(writer http.ResponseWriter, _ *http.Request) {
	writeJSON(writer, http.StatusOK, map[string]any{"kinds": Kinds, "stages": Stages, "activity_kinds": ActivityKinds, "suggestion_statuses": SuggestionStatuses,
		"session_filing_statuses": SessionFilingStatuses, "session_filing_evidence_kinds": SessionFilingEvidenceKinds, "chat_kinds": ChatKinds, "default_stage": DefaultStage, "entity_types": EntityTypes,
		"goal_states": GoalStates, "default_goal_state": DefaultGoalState, "goal_link_entity_types": GoalLinkEntityTypes,
		"decider_kinds": DeciderKinds, "decision_states": DecisionStates, "decision_source_types": DecisionSourceTypes,
		"session_team_link_bases": SessionTeamLinkBases, "session_team_roles": SessionTeamRoles, "session_team_answers": SessionTeamAnswers})
}

// RegisterHandlers mounts every route on mux at the paths the standalone
// project-store served them, with no prefix and no caller check. The tests use
// it; the server registers the same methods under its own patterns.
func RegisterHandlers(mux *http.ServeMux, handlers *Handlers) {
	mux.HandleFunc("GET /health", handlers.Health)
	mux.HandleFunc("GET /vocabulary", handlers.Vocabulary)
	mux.HandleFunc("GET /projects", handlers.ListProjects)
	mux.HandleFunc("GET /digest", handlers.Digest)
	mux.HandleFunc("GET /projects/{id}/rollup", handlers.ProjectRollup)
	mux.HandleFunc("GET /rollups", handlers.ProjectRollups)
	mux.HandleFunc("POST /projects", handlers.CreateProject)
	mux.HandleFunc("GET /projects/{id}", handlers.GetProject)
	mux.HandleFunc("PATCH /projects/{id}", handlers.PatchProject)
	mux.HandleFunc("GET /projects/{id}/changes", handlers.ProjectChanges)
	mux.HandleFunc("GET /projects/{id}/links", handlers.ProjectLinks)
	mux.HandleFunc("POST /projects/{id}/links", handlers.AddLink)
	mux.HandleFunc("DELETE /projects/{id}/links/{link_id}", handlers.DeleteLink)
	mux.HandleFunc("GET /links", handlers.FindLinks)
	mux.HandleFunc("GET /projects/{id}/activity", handlers.ProjectActivity)
	mux.HandleFunc("POST /projects/{id}/next-steps", handlers.AddNextStep)
	mux.HandleFunc("GET /projects/{id}/suggestions", handlers.ListSuggestions)
	mux.HandleFunc("POST /projects/{id}/suggestions", handlers.RequestSuggestions)
	mux.HandleFunc("POST /suggestions/{suggestion_id}/accept", handlers.AcceptSuggestion)
	mux.HandleFunc("POST /suggestions/{suggestion_id}/dismiss", handlers.DismissSuggestion)
	mux.HandleFunc("GET /projects/{id}/goals", handlers.ListProjectGoals)
	mux.HandleFunc("POST /projects/{id}/goals", handlers.CreateGoal)
	mux.HandleFunc("GET /goals", handlers.ListGoals)
	mux.HandleFunc("GET /goals/{goal_id}", handlers.GetGoal)
	mux.HandleFunc("PATCH /goals/{goal_id}", handlers.PatchGoal)
	mux.HandleFunc("GET /goals/{goal_id}/changes", handlers.GoalChanges)
	mux.HandleFunc("GET /goals/{goal_id}/links", handlers.GoalLinks)
	mux.HandleFunc("POST /goals/{goal_id}/links", handlers.AddGoalLink)
	mux.HandleFunc("DELETE /goals/{goal_id}/links/{link_id}", handlers.DeleteGoalLink)
	mux.HandleFunc("GET /goal-links", handlers.FindGoalLinks)
	mux.HandleFunc("GET /decisions", handlers.ListDecisions)
	mux.HandleFunc("POST /decisions", handlers.RecordDecision)
	mux.HandleFunc("POST /decisions/capture/run", handlers.RunDecisionCapture)
	mux.HandleFunc("GET /decisions/{decision_id}", handlers.GetDecision)
	mux.HandleFunc("POST /decisions/{decision_id}/reverse", handlers.ReverseDecision)
	mux.HandleFunc("GET /session-filings", handlers.ListSessionFilings)
	mux.HandleFunc("GET /session-filings/sessions-with-nothing-to-file", handlers.ListSessionsWithNothingToFile)
	mux.HandleFunc("POST /session-filings/run", handlers.RunSessionFiler)
	mux.HandleFunc("POST /session-filings/{session_filing_id}/accept", handlers.AcceptSessionFiling)
	mux.HandleFunc("POST /session-filings/{session_filing_id}/dismiss", handlers.DismissSessionFiling)
	mux.HandleFunc("GET /session-teams", handlers.ListSessionTeams)
	mux.HandleFunc("POST /session-teams/decisions", handlers.DecideSessionTeam)
	mux.HandleFunc("POST /session-teams/run", handlers.RunSessionTeamPass)
	mux.HandleFunc("GET /person-responses", handlers.ListPersonResponses)
	mux.HandleFunc("POST /person-responses/run", handlers.RunPersonResponses)
	mux.HandleFunc("POST /person-responses/session-written", handlers.MarkSessionWrittenResponses)
	mux.HandleFunc("GET /sessions/{session_id}/context", handlers.SessionProjectContext)
}

func writeJSON(writer http.ResponseWriter, status int, value any) {
	writer.Header().Set("Content-Type", "application/json")
	writer.WriteHeader(status)
	if err := json.NewEncoder(writer).Encode(value); err != nil {
		log.Printf("write response: %v", err)
	}
}

func writeError(writer http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	switch {
	case errors.Is(err, ErrInvalid):
		status = http.StatusBadRequest
	case errors.Is(err, ErrNotFound):
		status = http.StatusNotFound
	case errors.Is(err, ErrConflict):
		status = http.StatusConflict
	case errors.Is(err, ErrOwnerUnavailable):
		status = http.StatusBadGateway
	}
	if status == http.StatusInternalServerError {
		log.Printf("internal error: %v", err)
	}
	writeJSON(writer, status, map[string]string{"error": err.Error()})
}

// decodeFields reads a JSON object and refuses a field the route does not take.
func decodeFields(request *http.Request, allowed ...string) (map[string]json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if err := json.NewDecoder(request.Body).Decode(&fields); err != nil {
		return nil, fmt.Errorf("%w: body is not a JSON object: %v", ErrInvalid, err)
	}
	for name := range fields {
		if !contains(allowed, name) {
			return nil, fmt.Errorf("%w: unknown field %q; this route takes %s", ErrInvalid, name, strings.Join(allowed, ", "))
		}
	}
	return fields, nil
}

func stringField(fields map[string]json.RawMessage, name string) (*string, error) {
	raw, present := fields[name]
	if !present {
		return nil, nil
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return nil, fmt.Errorf("%w: %s must be a string", ErrInvalid, name)
	}
	return &value, nil
}

var projectFieldNames = []string{"name", "kind", "parent_id", "goal", "done_when", "stage", "spend_target_share", "takes_chats", "chat_scope"}

func projectFieldsOf(fields map[string]json.RawMessage) (ProjectFields, error) {
	var result ProjectFields
	var err error
	for name, target := range map[string]**string{"name": &result.Name, "kind": &result.Kind, "parent_id": &result.ParentID,
		"goal": &result.Goal, "done_when": &result.DoneWhen, "stage": &result.Stage, "chat_scope": &result.ChatScope} {
		if *target, err = stringField(fields, name); err != nil {
			return result, err
		}
	}
	if raw, present := fields["spend_target_share"]; present {
		var share *float64
		if err := json.Unmarshal(raw, &share); err != nil {
			return result, fmt.Errorf("%w: spend_target_share must be a number from 0 to 1, or null", ErrInvalid)
		}
		result.SpendTargetShare = &share
	}
	if raw, present := fields["takes_chats"]; present {
		if err := json.Unmarshal(raw, &result.TakesChats); err != nil || result.TakesChats == nil {
			return result, fmt.Errorf("%w: takes_chats must be true or false", ErrInvalid)
		}
	}
	return result, nil
}

func (handlers *Handlers) ListProjects(writer http.ResponseWriter, request *http.Request) {
	query := request.URL.Query()
	for name := range query {
		if !contains([]string{"q", "kind", "parent_id", "include_archived"}, name) {
			writeError(writer, fmt.Errorf("%w: unknown parameter %q", ErrInvalid, name))
			return
		}
	}
	list, err := handlers.Store.ProjectList(ProjectFilter{Query: query.Get("q"), Kind: query.Get("kind"), ParentID: query.Get("parent_id"), IncludeArchived: query.Get("include_archived") == "true"})
	if err != nil {
		writeError(writer, err)
		return
	}
	writeJSON(writer, http.StatusOK, list)
}

// ProjectList is GET /projects's answer.
type ProjectList struct {
	Projects []Project `json:"projects"`
}

// ProjectList is the projects filter names, as GET /projects answers them.
func (store *Store) ProjectList(filter ProjectFilter) (ProjectList, error) {
	projects, err := store.Projects(filter)
	if err != nil {
		return ProjectList{}, err
	}
	return ProjectList{Projects: projects}, nil
}

func (handlers *Handlers) CreateProject(writer http.ResponseWriter, request *http.Request) {
	fields, err := decodeFields(request, append(projectFieldNames, "created_by")...)
	if err != nil {
		writeError(writer, err)
		return
	}
	projectFields, err := projectFieldsOf(fields)
	if err != nil {
		writeError(writer, err)
		return
	}
	createdBy, err := stringField(fields, "created_by")
	if err != nil {
		writeError(writer, err)
		return
	}
	if createdBy == nil {
		empty := ""
		createdBy = &empty
	}
	project, err := handlers.Store.CreateProject(projectFields, *createdBy)
	if err != nil {
		writeError(writer, err)
		return
	}
	writeJSON(writer, http.StatusCreated, project)
}

func (handlers *Handlers) GetProject(writer http.ResponseWriter, request *http.Request) {
	project, err := handlers.Store.Project(request.PathValue("id"))
	if err != nil {
		writeError(writer, err)
		return
	}
	writeJSON(writer, http.StatusOK, project)
}

func (handlers *Handlers) PatchProject(writer http.ResponseWriter, request *http.Request) {
	fields, err := decodeFields(request, append(projectFieldNames, "archived", "changed_by")...)
	if err != nil {
		writeError(writer, err)
		return
	}
	projectFields, err := projectFieldsOf(fields)
	if err != nil {
		writeError(writer, err)
		return
	}
	var archived *bool
	if raw, present := fields["archived"]; present {
		if err := json.Unmarshal(raw, &archived); err != nil || archived == nil {
			writeError(writer, fmt.Errorf("%w: archived must be true or false", ErrInvalid))
			return
		}
	}
	changedBy, err := stringField(fields, "changed_by")
	if err != nil {
		writeError(writer, err)
		return
	}
	if changedBy == nil {
		empty := ""
		changedBy = &empty
	}
	project, err := handlers.Store.UpdateProject(request.PathValue("id"), projectFields, archived, *changedBy)
	if err != nil {
		writeError(writer, err)
		return
	}
	writeJSON(writer, http.StatusOK, project)
}

func (handlers *Handlers) ProjectChanges(writer http.ResponseWriter, request *http.Request) {
	changes, err := handlers.Store.Changes(request.PathValue("id"))
	if err != nil {
		writeError(writer, err)
		return
	}
	writeJSON(writer, http.StatusOK, map[string]any{"changes": changes})
}

func (handlers *Handlers) ProjectLinks(writer http.ResponseWriter, request *http.Request) {
	id := request.PathValue("id")
	if _, err := handlers.Store.Project(id); err != nil {
		writeError(writer, err)
		return
	}
	links, err := handlers.Store.Links(LinkFilter{ProjectID: id, EntityType: request.URL.Query().Get("entity_type")})
	if err != nil {
		writeError(writer, err)
		return
	}
	writeJSON(writer, http.StatusOK, map[string]any{"links": links})
}

func (handlers *Handlers) AddLink(writer http.ResponseWriter, request *http.Request) {
	fields, err := decodeFields(request, "entity_type", "entity_ref", "note", "created_by")
	if err != nil {
		writeError(writer, err)
		return
	}
	link := Link{ProjectID: request.PathValue("id")}
	for name, target := range map[string]*string{"entity_type": &link.EntityType, "entity_ref": &link.EntityRef, "note": &link.Note, "created_by": &link.CreatedBy} {
		value, err := stringField(fields, name)
		if err != nil {
			writeError(writer, err)
			return
		}
		if value != nil {
			*target = strings.TrimSpace(*value)
		}
	}
	if link.EntityType == "" || link.EntityRef == "" {
		writeError(writer, fmt.Errorf("%w: entity_type and entity_ref are required", ErrInvalid))
		return
	}
	if !entityTypeKnown(link.EntityType) {
		writeError(writer, fmt.Errorf("%w: entity_type %q is not one a project can own (GET /vocabulary)", ErrInvalid, link.EntityType))
		return
	}
	if _, err := handlers.Store.Project(link.ProjectID); err != nil {
		writeError(writer, err)
		return
	}
	if link.Label, err = handlers.Owners.Label(request.Context(), link.EntityType, link.EntityRef); err != nil {
		writeError(writer, err)
		return
	}
	created, err := handlers.Store.AddLink(link)
	if err != nil {
		writeError(writer, err)
		return
	}
	if created.EntityType == EntitySession {
		// Someone filed the session directly, so what the filer proposed
		// for it no longer waits on anyone.
		if err := handlers.Store.SupersedeProposedSessionFilings(created.EntityRef, created.CreatedBy); err != nil {
			writeError(writer, fmt.Errorf("link %d was made, but closing the session's filing proposals failed: %w", created.ID, err))
			return
		}
	}
	writeJSON(writer, http.StatusCreated, created)
}

func (handlers *Handlers) DeleteLink(writer http.ResponseWriter, request *http.Request) {
	linkID, err := strconv.ParseInt(request.PathValue("link_id"), 10, 64)
	if err != nil {
		writeError(writer, fmt.Errorf("%w: link id must be a number", ErrInvalid))
		return
	}
	if err := handlers.Store.DeleteLink(request.PathValue("id"), linkID); err != nil {
		writeError(writer, err)
		return
	}
	writer.WriteHeader(http.StatusNoContent)
}

// findLinks is the reverse lookup: which projects own this entity, or, without
// entity_ref, every link of one type (every filed session, to group a list of
// sessions by project in one call).
func (handlers *Handlers) FindLinks(writer http.ResponseWriter, request *http.Request) {
	query := request.URL.Query()
	filter := LinkFilter{EntityType: query.Get("entity_type"), EntityRef: query.Get("entity_ref")}
	if filter.EntityType == "" {
		writeError(writer, fmt.Errorf("%w: entity_type is required", ErrInvalid))
		return
	}
	links, err := handlers.Store.Links(filter)
	if err != nil {
		writeError(writer, err)
		return
	}
	writeJSON(writer, http.StatusOK, map[string]any{"links": links})
}

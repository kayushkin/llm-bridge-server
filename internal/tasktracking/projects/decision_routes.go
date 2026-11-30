package projects

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

// DefaultDecisionsListed and MaximumDecisionsListed bound ?limit= on the
// decisions list.
const (
	DefaultDecisionsListed = 200
	MaximumDecisionsListed = 1000
)

var decisionFieldNames = []string{"question", "answer", "why", "decider_kind", "decided_by", "session_id", "project_id", "goal_id",
	"source_type", "source_ref", "decided_at", "recorded_by"}

// booleanParameter reads a true-or-false query parameter; absent is false.
func booleanParameter(request *http.Request, name string) (bool, error) {
	raw := request.URL.Query().Get(name)
	if raw == "" {
		return false, nil
	}
	value, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("%w: %s must be true or false", ErrInvalid, name)
	}
	return value, nil
}

// RecordDecision serves POST /decisions. The session the question arose in
// and the decider are checked with their own stores before anything is
// written: an orchestrator's decider is a session, a person's a principal.
func (handlers *Handlers) RecordDecision(writer http.ResponseWriter, request *http.Request) {
	fields, err := decodeFields(request, decisionFieldNames...)
	if err != nil {
		writeError(writer, err)
		return
	}
	var decision Decision
	for name, target := range map[string]*string{"question": &decision.Question, "answer": &decision.Answer, "why": &decision.Why,
		"decider_kind": &decision.DeciderKind, "decided_by": &decision.DecidedBy, "session_id": &decision.SessionID, "project_id": &decision.ProjectID,
		"goal_id": &decision.GoalID, "source_type": &decision.SourceType, "source_ref": &decision.SourceRef, "recorded_by": &decision.RecordedBy} {
		value, err := stringField(fields, name)
		if err != nil {
			writeError(writer, err)
			return
		}
		if value != nil {
			*target = strings.TrimSpace(*value)
		}
	}
	decidedAt, err := wholeNumberField(fields, "decided_at")
	if err != nil {
		writeError(writer, err)
		return
	}
	if decidedAt != nil {
		decision.DecidedAt = *decidedAt
	}
	if !contains(DeciderKinds, decision.DeciderKind) {
		writeError(writer, fmt.Errorf("%w: decider_kind %q is not one of %s", ErrInvalid, decision.DeciderKind, strings.Join(DeciderKinds, ", ")))
		return
	}
	if decision.SessionID != "" {
		if _, err := handlers.Owners.Label(request.Context(), EntitySession, decision.SessionID); err != nil {
			writeError(writer, fmt.Errorf("session_id: %w", err))
			return
		}
	}
	if decision.DecidedBy != "" {
		deciderType := EntitySession
		if decision.DeciderKind == DeciderPerson {
			deciderType = EntityPrincipal
		}
		if _, err := handlers.Owners.Label(request.Context(), deciderType, decision.DecidedBy); err != nil {
			writeError(writer, fmt.Errorf("decided_by (a %s for a %s): %w", deciderType, decision.DeciderKind, err))
			return
		}
	}
	recorded, err := handlers.Store.RecordDecision(decision)
	if err != nil {
		writeError(writer, err)
		return
	}
	writeJSON(writer, http.StatusCreated, recorded)
}

// GetDecision serves GET /decisions/{id}.
func (handlers *Handlers) GetDecision(writer http.ResponseWriter, request *http.Request) {
	decision, err := handlers.Store.Decision(request.PathValue("decision_id"))
	if err != nil {
		writeError(writer, err)
		return
	}
	writeJSON(writer, http.StatusOK, decision)
}

// ListDecisions serves GET /decisions: the decision log, newest first, for
// one session, one project, one goal or everything.
func (handlers *Handlers) ListDecisions(writer http.ResponseWriter, request *http.Request) {
	if err := refuseUnknownParameters(request, "session_id", "project_id", "include_sub_projects", "goal_id", "decider_kind",
		"decided_by_an_orchestrator", "state", "since", "limit"); err != nil {
		writeError(writer, err)
		return
	}
	query := request.URL.Query()
	filter := DecisionFilter{SessionID: query.Get("session_id"), GoalID: query.Get("goal_id"), State: query.Get("state"), Limit: DefaultDecisionsListed}
	includeSubProjects, err := booleanParameter(request, "include_sub_projects")
	if err != nil {
		writeError(writer, err)
		return
	}
	if projectID := query.Get("project_id"); projectID != "" {
		if _, err := handlers.Store.Project(projectID); err != nil {
			writeError(writer, err)
			return
		}
		filter.ProjectIDs = []string{projectID}
		if includeSubProjects {
			if filter.ProjectIDs, err = handlers.Store.ProjectAndDescendantIDs(projectID); err != nil {
				writeError(writer, err)
				return
			}
		}
	} else if includeSubProjects {
		writeError(writer, fmt.Errorf("%w: include_sub_projects goes with project_id", ErrInvalid))
		return
	}
	if filter.GoalID != "" {
		if _, err := handlers.Store.Goal(filter.GoalID); err != nil {
			writeError(writer, err)
			return
		}
	}
	byAnOrchestrator, err := booleanParameter(request, "decided_by_an_orchestrator")
	if err != nil {
		writeError(writer, err)
		return
	}
	if kind := query.Get("decider_kind"); kind != "" {
		if byAnOrchestrator {
			writeError(writer, fmt.Errorf("%w: give decider_kind or decided_by_an_orchestrator, not both", ErrInvalid))
			return
		}
		if !contains(DeciderKinds, kind) {
			writeError(writer, fmt.Errorf("%w: decider_kind %q is not one of %s", ErrInvalid, kind, strings.Join(DeciderKinds, ", ")))
			return
		}
		filter.DeciderKinds = []string{kind}
	} else if byAnOrchestrator {
		filter.DeciderKinds = deciderKindsThatAreOrchestrators
	}
	if filter.State != "" && !contains(DecisionStates, filter.State) {
		writeError(writer, fmt.Errorf("%w: state %q is not one of %s", ErrInvalid, filter.State, strings.Join(DecisionStates, ", ")))
		return
	}
	if since := query.Get("since"); since != "" {
		if filter.Since, err = strconv.ParseInt(since, 10, 64); err != nil || filter.Since < 0 {
			writeError(writer, fmt.Errorf("%w: since must be unix seconds", ErrInvalid))
			return
		}
	}
	if limit := query.Get("limit"); limit != "" {
		if filter.Limit, err = strconv.Atoi(limit); err != nil || filter.Limit < 1 || filter.Limit > MaximumDecisionsListed {
			writeError(writer, fmt.Errorf("%w: limit must be 1 to %d", ErrInvalid, MaximumDecisionsListed))
			return
		}
	}
	decisions, err := handlers.Store.Decisions(filter)
	if err != nil {
		writeError(writer, err)
		return
	}
	writeJSON(writer, http.StatusOK, map[string]any{"decisions": decisions})
}

// ReverseDecision serves POST /decisions/{id}/reverse.
func (handlers *Handlers) ReverseDecision(writer http.ResponseWriter, request *http.Request) {
	fields, err := decodeFields(request, "reversed_by", "because")
	if err != nil {
		writeError(writer, err)
		return
	}
	var reversedBy, because string
	for name, target := range map[string]*string{"reversed_by": &reversedBy, "because": &because} {
		value, err := stringField(fields, name)
		if err != nil {
			writeError(writer, err)
			return
		}
		if value != nil {
			*target = *value
		}
	}
	decision, err := handlers.Store.ReverseDecision(request.PathValue("decision_id"), reversedBy, because)
	if err != nil {
		writeError(writer, err)
		return
	}
	writeJSON(writer, http.StatusOK, decision)
}

// RunDecisionCapture serves POST /decisions/capture/run: one pass that reads
// the questions people answered in chats and writes each to the log.
func (handlers *Handlers) RunDecisionCapture(writer http.ResponseWriter, request *http.Request) {
	fields, err := decodeFields(request, "since_days")
	if err != nil {
		writeError(writer, err)
		return
	}
	var run DecisionCaptureRunRequest
	if raw, present := fields["since_days"]; present {
		if err := json.Unmarshal(raw, &run.SinceDays); err != nil || run.SinceDays < 1 {
			writeError(writer, fmt.Errorf("%w: since_days must be a positive whole number", ErrInvalid))
			return
		}
	}
	if handlers.DecisionCapture == nil {
		writeError(writer, fmt.Errorf("%w: this service runs no decision capture", ErrInvalid))
		return
	}
	report, err := handlers.DecisionCapture.Run(request.Context(), run)
	if err != nil {
		writeError(writer, err)
		return
	}
	writeJSON(writer, http.StatusOK, report)
}

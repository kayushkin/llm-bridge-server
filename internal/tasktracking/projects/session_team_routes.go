package projects

import (
	"encoding/json"
	"fmt"
	"net/http"
)

// ListSessionTeams is GET /session-teams.
func (handlers *Handlers) ListSessionTeams(writer http.ResponseWriter, request *http.Request) {
	teams, err := handlers.SessionTeams.Teams(request.Context(), request.URL.Query().Get("lead_session_id"))
	if err != nil {
		writeError(writer, err)
		return
	}
	writeJSON(writer, http.StatusOK, teams)
}

// DecideSessionTeam is POST /session-teams/decisions. Both sessions must
// exist.
func (handlers *Handlers) DecideSessionTeam(writer http.ResponseWriter, request *http.Request) {
	fields, err := decodeFields(request, "session_id", "lead_session_id", "answer", "decided_by")
	if err != nil {
		writeError(writer, err)
		return
	}
	var decision SessionTeamDecision
	for name, target := range map[string]*string{"session_id": &decision.SessionID, "lead_session_id": &decision.LeadSessionID, "answer": &decision.Answer, "decided_by": &decision.DecidedBy} {
		raw, present := fields[name]
		if !present {
			continue
		}
		if err := json.Unmarshal(raw, target); err != nil {
			writeError(writer, fmt.Errorf("%w: %s must be a string", ErrInvalid, name))
			return
		}
	}
	bridge, err := handlers.Owners.bridge("the sessions of a decision")
	if err != nil {
		writeError(writer, err)
		return
	}
	for _, sessionID := range []string{decision.SessionID, decision.LeadSessionID} {
		if sessionID == "" {
			continue
		}
		_, err := bridge.Session(request.Context(), sessionID)
		if err := askOwner("llm-bridge-server, session "+sessionID, err); err != nil {
			writeError(writer, err)
			return
		}
	}
	recorded, err := handlers.Store.RecordSessionTeamDecision(decision)
	if err != nil {
		writeError(writer, err)
		return
	}
	writeJSON(writer, http.StatusCreated, recorded)
}

// RunSessionTeamPass is POST /session-teams/run: a look at the open chats now.
// It answers 204 when no chat is open.
func (handlers *Handlers) RunSessionTeamPass(writer http.ResponseWriter, request *http.Request) {
	pass, looked, err := handlers.SessionTeams.Run(request.Context())
	switch {
	case err != nil:
		writeError(writer, err)
	case !looked:
		writer.WriteHeader(http.StatusNoContent)
	default:
		writeJSON(writer, http.StatusOK, pass)
	}
}

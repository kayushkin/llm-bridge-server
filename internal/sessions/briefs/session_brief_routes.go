package briefs

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/access/requestcaller"
	"github.com/kayushkin/llm-bridge-server/internal/sessions/messagesender"

	"github.com/kayushkin/llm-bridge-server/internal/httpjson"

	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

// The session brief routes: read one session's brief, read many, and answer
// or dismiss a loose end. The brief pass (session_brief_pass.go) is the only
// writer of the brief itself.

// HandleGetSessionBrief serves GET /sessions/{id}/brief: the brief, its
// revisions and every loose end, open and closed. A chat no turn has briefed
// yet answers with "brief": null.
func (s *Service) HandleGetSessionBrief(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("id")
	if _, err := s.Store.GetSession(sessionID); err != nil {
		httpjson.WriteSessionReadError(w, sessionID, err)
		return
	}
	view, err := s.Store.GetSessionBriefView(sessionID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	httpjson.WriteJSON(w, view)
}

// HandleListSessionBriefs serves GET /session-briefs: the briefs of the
// caller's sessions, most recently updated first.
//
//	session_id      repeatable; only these sessions
//	loose_end_state only loose ends in this state beside each brief
//	updated_since   RFC 3339; only briefs updated since
//	limit           at most this many briefs
func (s *Service) HandleListSessionBriefs(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	filter := store.SessionBriefFilter{SessionIDs: query["session_id"]}
	looseEndState, ok := looseEndStateFromQuery(w, r, "loose_end_state")
	if !ok {
		return
	}
	filter.LooseEndState = looseEndState
	if since := query.Get("updated_since"); since != "" {
		parsed, err := time.Parse(time.RFC3339, since)
		if err != nil {
			httpjson.WriteJSONError(w, http.StatusBadRequest, "invalid_updated_since", "updated_since must be an RFC 3339 time: "+err.Error())
			return
		}
		filter.UpdatedSince = parsed
	}
	if limit := query.Get("limit"); limit != "" {
		parsed, err := strconv.Atoi(limit)
		if err != nil || parsed < 1 {
			httpjson.WriteJSONError(w, http.StatusBadRequest, "invalid_limit", "limit must be a positive whole number")
			return
		}
		filter.Limit = parsed
	}
	filter.OwnedByPrincipalID, filter.OwnedThroughPeerPrincipalID = requestcaller.SessionScopeFilterOfRequest(r)
	views, err := s.Store.ListSessionBriefs(filter)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	httpjson.WriteJSON(w, views)
}

// looseEndStateFromQuery reads a loose end state from the named query
// parameter: empty when it is not given. Writes the error and returns false
// when the value is not a state.
func looseEndStateFromQuery(w http.ResponseWriter, r *http.Request, parameter string) (msg.LooseEndState, bool) {
	state := msg.LooseEndState(r.URL.Query().Get(parameter))
	if state != "" && !slices.Contains(msg.LooseEndStates, state) {
		httpjson.WriteJSONError(w, http.StatusBadRequest, "invalid_loose_end_state",
			fmt.Sprintf("%s %q is not one of %v", parameter, state, msg.LooseEndStates))
		return "", false
	}
	return state, true
}

// HandleListLooseEnds serves GET /loose-ends: the loose ends of the caller's
// sessions, oldest first, without the briefs they hang on. A surface that
// only counts or lists what waits on the person reads this: the briefs carry
// every turn's revision, 2 MB for 400 chats on 2026-12-26 against 23 KB here.
//
//	state only loose ends in this state
func (s *Service) HandleListLooseEnds(w http.ResponseWriter, r *http.Request) {
	state, ok := looseEndStateFromQuery(w, r, "state")
	if !ok {
		return
	}
	filter := store.LooseEndFilter{State: state}
	filter.OwnedByPrincipalID, filter.OwnedThroughPeerPrincipalID = requestcaller.SessionScopeFilterOfRequest(r)
	looseEnds, err := s.Store.ListLooseEnds(filter)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	httpjson.WriteJSON(w, looseEnds)
}

// looseEndOfSession reads the loose end a path names and checks it belongs to
// the session the path names; the route's rule has already checked the
// caller may act on that session. Writes the error and returns nil otherwise.
func (s *Service) looseEndOfSession(w http.ResponseWriter, r *http.Request) *msg.LooseEnd {
	looseEnd, err := s.Store.GetLooseEnd(r.PathValue("loose_end_id"))
	if errors.Is(err, sql.ErrNoRows) || (err == nil && looseEnd.SessionID != r.PathValue("id")) {
		http.Error(w, "loose end not found", http.StatusNotFound)
		return nil
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return nil
	}
	if looseEnd.State != msg.LooseEndOpen {
		httpjson.WriteJSONError(w, http.StatusConflict, "loose_end_not_open", fmt.Sprintf("loose end %s is already %s", looseEnd.ID, looseEnd.State))
		return nil
	}
	return looseEnd
}

// looseEndAnswerRequest is the body of POST /sessions/{id}/loose-ends/{loose_end_id}/answer.
type looseEndAnswerRequest struct {
	Text string `json:"text"`
}

// looseEndAnswerMessage is what the session receives: the remark quoted, so
// the assistant knows which of its earlier words the answer is about, and the
// person's answer.
func looseEndAnswerMessage(looseEnd *msg.LooseEnd, answer string) string {
	return fmt.Sprintf("About something you said earlier: \"%s\"\n\n%s", looseEnd.Text, answer)
}

// HandleAnswerLooseEnd serves POST /sessions/{id}/loose-ends/{loose_end_id}/answer:
// sends the answer to the session as a message, exactly as if the person typed
// it, and closes the loose end with it.
func (s *Service) HandleAnswerLooseEnd(w http.ResponseWriter, r *http.Request) {
	var request looseEndAnswerRequest
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		httpjson.WriteJSONError(w, http.StatusBadRequest, "invalid_body", err.Error())
		return
	}
	answer := strings.TrimSpace(request.Text)
	if answer == "" {
		httpjson.WriteJSONError(w, http.StatusBadRequest, "answer_required", "text is the answer and may not be empty")
		return
	}
	looseEnd := s.looseEndOfSession(w, r)
	if looseEnd == nil {
		return
	}
	sent := s.Sessions.SendMessageFromThisServer(r.Context(), looseEnd.SessionID, msg.SendMessageRequest{Message: looseEndAnswerMessage(looseEnd, answer)}, messagesender.SenderIDs{})
	if !sent.Sent() {
		httpjson.WriteJSONError(w, http.StatusBadGateway, "send_failed",
			fmt.Sprintf("sending the answer to the session answered %d: %s", sent.Status, strings.TrimSpace(string(sent.Body))))
		return
	}
	if err := s.Store.CloseLooseEnd(looseEnd.ID, msg.LooseEndAnswered, answer); err != nil {
		// The message went; only the record of it failed. Say so rather than
		// report a clean answer.
		http.Error(w, "the answer was sent, but closing the loose end failed: "+err.Error(), http.StatusInternalServerError)
		return
	}
	httpjson.WriteJSON(w, map[string]any{"status": "answered"})
}

// HandleDismissLooseEnd serves POST /sessions/{id}/loose-ends/{loose_end_id}/dismiss.
func (s *Service) HandleDismissLooseEnd(w http.ResponseWriter, r *http.Request) {
	looseEnd := s.looseEndOfSession(w, r)
	if looseEnd == nil {
		return
	}
	if err := s.Store.CloseLooseEnd(looseEnd.ID, msg.LooseEndDismissed, ""); err != nil {
		if errors.Is(err, store.ErrLooseEndNotOpen) {
			httpjson.WriteJSONError(w, http.StatusConflict, "loose_end_not_open", err.Error())
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	httpjson.WriteJSON(w, map[string]any{"status": "dismissed"})
}

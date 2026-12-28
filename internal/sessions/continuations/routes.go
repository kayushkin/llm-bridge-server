package continuations

import (
	"net/http"

	"github.com/kayushkin/llm-bridge-server/internal/access/requestcaller"
	"github.com/kayushkin/llm-bridge-server/internal/httpjson"
	"github.com/kayushkin/llm-bridge-server/internal/httproutes"
	"github.com/kayushkin/llm-bridge-server/internal/store"
)

// Continuation is one chat at the other end of a continuation.
type Continuation struct {
	SessionID string `json:"session_id"`
	// Basis is forked, started_by_button, named_by_id or named_by_title.
	Basis string `json:"basis"`
	// EventID is the message that named the earlier chat, absent for a fork
	// or a button.
	EventID int64 `json:"event_id,omitempty"`
}

// ContinuationsOfSession is GET /sessions/{id}/continuations: the earlier
// chats a chat continues and the later ones that continue it, each once,
// newest first. One the caller may not see is left out.
type ContinuationsOfSession struct {
	Continues   []Continuation `json:"continues"`
	ContinuedBy []Continuation `json:"continued_by"`
}

// Mount registers the route on the server's mux.
func (s *Service) Mount(mux httproutes.Mux) {
	mux.HandleFunc("GET /sessions/{id}/continuations", s.handleContinuations)
}

func (s *Service) handleContinuations(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("id")
	recorded, err := s.Store.SessionContinuations(r.Context(), sessionID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	visible, err := s.visibleSessions(r, recorded)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	answer := ContinuationsOfSession{Continues: []Continuation{}, ContinuedBy: []Continuation{}}
	for _, continuation := range recorded {
		other, list := continuation.EarlierSessionID, &answer.Continues
		if continuation.SessionID != sessionID {
			other, list = continuation.SessionID, &answer.ContinuedBy
		}
		if !visible[other] {
			continue
		}
		visible[other] = false // the first way recorded is the one shown
		*list = append(*list, Continuation{SessionID: other, Basis: continuation.Basis, EventID: continuation.EventID})
	}
	httpjson.WriteJSON(w, answer)
}

// visibleSessions is the sessions named in the continuations that exist and
// that the caller may see.
func (s *Service) visibleSessions(r *http.Request, continuations []store.SessionContinuation) (map[string]bool, error) {
	visible := map[string]bool{}
	if len(continuations) == 0 {
		return visible, nil
	}
	filter := store.SessionSummaryFilter{}
	for _, continuation := range continuations {
		filter.SessionIDs = append(filter.SessionIDs, continuation.SessionID, continuation.EarlierSessionID)
	}
	filter.OwnedByPrincipalID, filter.OwnedThroughPeerPrincipalID = requestcaller.SessionScopeFilterOfRequest(r)
	rows, err := s.Store.ListSessionSummaries(len(filter.SessionIDs), "", filter)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		visible[row.SessionID] = true
	}
	return visible, nil
}

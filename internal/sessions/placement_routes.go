package sessions

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"

	"github.com/kayushkin/llm-bridge-server/internal/httpjson"
	"github.com/kayushkin/llm-bridge/msg"
)

// placementNeedsAnswer is GET /placement-needs.
type placementNeedsAnswer struct {
	Needs []msg.PlacementNeedDescription `json:"needs"`
}

// HandlePlacementNeeds: GET /placement-needs, the needs a create request may
// name.
func (s *Service) HandlePlacementNeeds(w http.ResponseWriter, _ *http.Request) {
	httpjson.WriteJSON(w, placementNeedsAnswer{Needs: msg.PlacementNeeds()})
}

// HandleSessionPlacement: GET /sessions/{id}/placement, where the session was
// started and why.
func (s *Service) HandleSessionPlacement(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("id")
	placement, found, err := s.Store.SessionPlacementOf(sessionID)
	if err != nil {
		httpjson.WriteJSONError(w, http.StatusInternalServerError, "read_session_placement", err.Error())
		return
	}
	if !found {
		if _, err := s.Store.GetSession(sessionID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				httpjson.WriteJSONError(w, http.StatusNotFound, "session_not_found", fmt.Sprintf("session %s does not exist", sessionID))
				return
			}
			httpjson.WriteJSONError(w, http.StatusInternalServerError, "read_session", err.Error())
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	httpjson.WriteJSON(w, placement)
}

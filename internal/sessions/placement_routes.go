package sessions

import (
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
		httpjson.WriteJSONError(w, http.StatusNotFound, "placement_not_recorded", fmt.Sprintf(
			"session %s has no recorded placement: it does not exist, it was created before placements were recorded (2026-12-07), or it was forked, discovered or started by its harness, and so runs where its parent or its files are", sessionID))
		return
	}
	httpjson.WriteJSON(w, placement)
}

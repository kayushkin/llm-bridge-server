package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/kayushkin/llm-bridge/msg"
)

// RecordSessionPlacement keeps where a session was started and why. It is
// written just before the session row, and create refuses a session id that
// already has a session, so a row already here for this id is left by a create
// that failed after placing it, and the new placement replaces it.
func (s *Store) RecordSessionPlacement(placement msg.SessionPlacement) error {
	if placement.SessionID == "" || placement.InstanceID == "" {
		return fmt.Errorf("record session placement: session and instance are both required")
	}
	encoded, err := json.Marshal(placement)
	if err != nil {
		return fmt.Errorf("encode the placement of session %s: %w", placement.SessionID, err)
	}
	if _, err := s.db.Exec(`INSERT INTO session_placements (session_id, placement_json, decided_at) VALUES ($1, $2, $3)
		ON CONFLICT (session_id) DO UPDATE SET placement_json = EXCLUDED.placement_json, decided_at = EXCLUDED.decided_at`,
		placement.SessionID, string(encoded), placement.DecidedAt.UTC()); err != nil {
		return fmt.Errorf("record the placement of session %s: %w", placement.SessionID, err)
	}
	return nil
}

// SessionPlacementOf returns where the session was placed, and false for a
// session created before placements were recorded.
func (s *Store) SessionPlacementOf(sessionID string) (msg.SessionPlacement, bool, error) {
	var encoded string
	err := s.dbRO.QueryRow(`SELECT placement_json FROM session_placements WHERE session_id = $1`, sessionID).Scan(&encoded)
	if errors.Is(err, sql.ErrNoRows) {
		return msg.SessionPlacement{}, false, nil
	}
	if err != nil {
		return msg.SessionPlacement{}, false, fmt.Errorf("read the placement of session %s: %w", sessionID, err)
	}
	var placement msg.SessionPlacement
	if err := json.Unmarshal([]byte(encoded), &placement); err != nil {
		return msg.SessionPlacement{}, false, fmt.Errorf("decode the placement of session %s: %w", sessionID, err)
	}
	return placement, true, nil
}

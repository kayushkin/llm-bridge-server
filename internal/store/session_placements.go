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

// PlaceSessionByFirstMessage moves a session that waits for its first
// message to the instance that message decided, and records why, in one
// transaction. It answers false, and changes nothing, when the session no
// longer waits: another send placed it first.
func (s *Store) PlaceSessionByFirstMessage(placement msg.SessionPlacement) (bool, error) {
	if placement.SessionID == "" || placement.InstanceID == "" {
		return false, fmt.Errorf("place a session by its first message: session and instance are both required")
	}
	if placement.AwaitingFirstMessage {
		return false, fmt.Errorf("place session %s by its first message: the new placement still says it waits", placement.SessionID)
	}
	encoded, err := json.Marshal(placement)
	if err != nil {
		return false, fmt.Errorf("encode the placement of session %s: %w", placement.SessionID, err)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var current string
	if err := tx.QueryRow(`SELECT placement_json FROM session_placements WHERE session_id = $1 FOR UPDATE`, placement.SessionID).Scan(&current); err != nil {
		return false, fmt.Errorf("read the placement of session %s: %w", placement.SessionID, err)
	}
	var held msg.SessionPlacement
	if err := json.Unmarshal([]byte(current), &held); err != nil {
		return false, fmt.Errorf("decode the placement of session %s: %w", placement.SessionID, err)
	}
	if !held.AwaitingFirstMessage {
		return false, nil
	}
	moved, err := tx.Exec(`UPDATE sessions SET instance_id = $2 WHERE bridge_id = $1`, placement.SessionID, placement.InstanceID)
	if err != nil {
		return false, fmt.Errorf("move session %s to instance %s: %w", placement.SessionID, placement.InstanceID, err)
	}
	if rows, err := moved.RowsAffected(); err != nil {
		return false, err
	} else if rows != 1 {
		return false, fmt.Errorf("move session %s to instance %s: %d session rows changed", placement.SessionID, placement.InstanceID, rows)
	}
	if _, err := tx.Exec(`UPDATE session_placements SET placement_json = $2, decided_at = $3 WHERE session_id = $1`,
		placement.SessionID, string(encoded), placement.DecidedAt.UTC()); err != nil {
		return false, fmt.Errorf("record the placement of session %s: %w", placement.SessionID, err)
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("place session %s by its first message: %w", placement.SessionID, err)
	}
	s.notifyChanged(placement.SessionID)
	return true, nil
}

// SwitchCreditBlockedSession keeps the chat and its placement together. A
// second refusal from the old process cannot move it again, even after a
// restart. Never give a new harness the previous one's resume id or info.
func (s *Store) SwitchCreditBlockedSession(previous, next *Session, placement msg.SessionPlacement) error {
	if previous.SessionID != next.SessionID || placement.SessionID != next.SessionID || placement.InstanceID != next.InstanceID || next.Harness == previous.Harness {
		return fmt.Errorf("inconsistent credit retry for %s", previous.SessionID)
	}
	encoded, err := json.Marshal(placement)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var id string
	err = tx.QueryRow(`UPDATE sessions SET instance_id=$2, harness=$3, harness_session_id='', info='',
        harness_config=$4, working_dir=$5, updated_at=$6
        WHERE bridge_id=$1 AND state=$7 AND harness=$8 AND instance_id=$9 AND harness_session_id=$10
        AND harness_config=$11 AND spend_usd=0 AND max_budget_usd=$12 RETURNING bridge_id`,
		next.SessionID, next.InstanceID, next.Harness, string(next.HarnessConfig), next.WorkingDir, placement.DecidedAt,
		msg.SessionError, previous.Harness, previous.InstanceID, previous.HarnessSessionID, string(previous.HarnessConfig), previous.MaxBudgetUSD).Scan(&id)
	if err != nil {
		return fmt.Errorf("switch credit-blocked session %s: %w", next.SessionID, err)
	}
	err = tx.QueryRow(`UPDATE session_placements SET placement_json=$2, decided_at=$3 WHERE session_id=$1 RETURNING session_id`,
		id, string(encoded), placement.DecidedAt).Scan(&id)
	if err != nil {
		return fmt.Errorf("record credit retry placement: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.notifyChanged(id)
	return nil
}

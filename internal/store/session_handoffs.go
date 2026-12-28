package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge/msg"
)

// SessionHandoffIDPrefix starts every handoff's id: session_handoff_000001.
const SessionHandoffIDPrefix = "session_handoff_"

// ErrSessionChangedBeforeHandoff is returned when the session no longer runs
// on what the handoff was decided from: another move came first.
var ErrSessionChangedBeforeHandoff = errors.New("the session changed while its handoff was prepared")

// SessionHandoffRecord is one stored handoff with the text the harness that
// took over was given. The text is not part of msg.SessionHandoff, since it
// repeats the conversation the chat already shows.
type SessionHandoffRecord struct {
	msg.SessionHandoff
	CarriedContext string
	// ToldAt is when the conversation the handoff went back to read
	// CarriedContext, by session: the one handed off, and any fork made
	// before that one had. Empty for a handoff that started a conversation,
	// whose prompt carries the text.
	ToldAt map[string]time.Time
}

func sessionHandoffID(number int64) string {
	return fmt.Sprintf("%s%06d", SessionHandoffIDPrefix, number)
}

const sessionHandoffColumns = `number, session_id, from_runs_on, to_runs_on, cause, from_harness_session_id, from_working_dir,
	to_working_dir, resumed_harness_session_id, through_event_id, carried_context, requested_by_principal_id,
	requested_by_agent_of_session_id, reason, created_at`

func scanSessionHandoff(row interface{ Scan(...any) error }) (SessionHandoffRecord, error) {
	var (
		record   SessionHandoffRecord
		number   int64
		from, to []byte
		cause    string
	)
	if err := row.Scan(&number, &record.SessionID, &from, &to, &cause, &record.FromHarnessSessionID, &record.FromWorkingDir,
		&record.ToWorkingDir, &record.ResumedHarnessSessionID, &record.ThroughEventID, &record.CarriedContext,
		&record.RequestedByPrincipalID, &record.RequestedByAgentOfSessionID, &record.Reason, &record.CreatedAt); err != nil {
		return SessionHandoffRecord{}, err
	}
	record.ID = sessionHandoffID(number)
	record.Cause = msg.SessionHandoffCause(cause)
	record.CreatedAt = record.CreatedAt.UTC()
	if err := json.Unmarshal(from, &record.From); err != nil {
		return SessionHandoffRecord{}, fmt.Errorf("decode what %s ran on before %s: %w", record.SessionID, record.ID, err)
	}
	if err := json.Unmarshal(to, &record.To); err != nil {
		return SessionHandoffRecord{}, fmt.Errorf("decode what %s runs on after %s: %w", record.SessionID, record.ID, err)
	}
	return record, nil
}

// HandOffSession moves a session to another instance: its row, its placement
// and the handoff's record, in one transaction. previous is the session as
// the handoff was decided from, and a row that no longer matches it is left
// alone with ErrSessionChangedBeforeHandoff, so two handoffs cannot both move
// one session.
//
// next carries the new instance, harness, harness config, working folder and
// harness session: the earlier conversation the handoff goes back to, or
// empty for a new one. The info the old harness reported and parent_id, which
// names the conversation the old harness was to fork from, are cleared: the
// new harness can use neither.
func (s *Store) HandOffSession(previous, next *Session, placement msg.SessionPlacement, handoff SessionHandoffRecord) (SessionHandoffRecord, error) {
	if previous.SessionID == "" || previous.SessionID != next.SessionID || previous.SessionID != handoff.SessionID || previous.SessionID != placement.SessionID {
		return SessionHandoffRecord{}, fmt.Errorf("hand off session %q: the session, its placement and the handoff name different sessions", previous.SessionID)
	}
	if next.InstanceID == previous.InstanceID || next.InstanceID != handoff.To.InstanceID || next.InstanceID != placement.InstanceID || previous.InstanceID != handoff.From.InstanceID {
		return SessionHandoffRecord{}, fmt.Errorf("hand off session %s from %s to %s: the placement or the handoff names another instance", previous.SessionID, previous.InstanceID, next.InstanceID)
	}
	from, err := json.Marshal(handoff.From)
	if err != nil {
		return SessionHandoffRecord{}, err
	}
	to, err := json.Marshal(handoff.To)
	if err != nil {
		return SessionHandoffRecord{}, err
	}
	encodedPlacement, err := json.Marshal(placement)
	if err != nil {
		return SessionHandoffRecord{}, fmt.Errorf("encode the placement of session %s: %w", placement.SessionID, err)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return SessionHandoffRecord{}, err
	}
	defer tx.Rollback()
	now := time.Now().UTC()
	var movedID string
	err = tx.QueryRow(`UPDATE sessions SET instance_id=$2, harness=$3, harness_session_id=$4, harness_config=$5, working_dir=$6,
		info='', parent_id='', updated_at=$7
		WHERE bridge_id=$1 AND instance_id=$8 AND harness=$9 AND COALESCE(harness_session_id, '')=$10 AND COALESCE(harness_config, '')=$11
		RETURNING bridge_id`,
		next.SessionID, next.InstanceID, next.Harness, next.HarnessSessionID, string(next.HarnessConfig), next.WorkingDir, now,
		previous.InstanceID, previous.Harness, previous.HarnessSessionID, string(previous.HarnessConfig)).Scan(&movedID)
	if errors.Is(err, sql.ErrNoRows) {
		return SessionHandoffRecord{}, fmt.Errorf("session %s: %w", previous.SessionID, ErrSessionChangedBeforeHandoff)
	}
	if err != nil {
		return SessionHandoffRecord{}, fmt.Errorf("move session %s to instance %s: %w", next.SessionID, next.InstanceID, err)
	}
	if _, err := tx.Exec(`INSERT INTO session_placements (session_id, placement_json, decided_at) VALUES ($1, $2, $3)
		ON CONFLICT (session_id) DO UPDATE SET placement_json = EXCLUDED.placement_json, decided_at = EXCLUDED.decided_at`,
		placement.SessionID, string(encodedPlacement), placement.DecidedAt.UTC()); err != nil {
		return SessionHandoffRecord{}, fmt.Errorf("record the placement of session %s: %w", placement.SessionID, err)
	}
	stored, err := scanSessionHandoff(tx.QueryRow(`INSERT INTO session_handoffs (session_id, from_runs_on, to_runs_on, cause,
		from_harness_session_id, from_working_dir, to_working_dir, resumed_harness_session_id, through_event_id, carried_context,
		requested_by_principal_id, requested_by_agent_of_session_id, reason, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14) RETURNING `+sessionHandoffColumns,
		handoff.SessionID, string(from), string(to), string(handoff.Cause), previous.HarnessSessionID, handoff.FromWorkingDir,
		handoff.ToWorkingDir, next.HarnessSessionID, handoff.ThroughEventID, handoff.CarriedContext, handoff.RequestedByPrincipalID,
		handoff.RequestedByAgentOfSessionID, handoff.Reason, now))
	if err != nil {
		return SessionHandoffRecord{}, fmt.Errorf("record the handoff of session %s: %w", handoff.SessionID, err)
	}
	if err := tx.Commit(); err != nil {
		return SessionHandoffRecord{}, fmt.Errorf("hand off session %s: %w", handoff.SessionID, err)
	}
	s.notifyChanged(handoff.SessionID)
	return stored, nil
}

// SessionHandoffs lists a session's handoffs, oldest first. It reads the
// writer's pool, since a start right after a handoff depends on it.
func (s *Store) SessionHandoffs(sessionID string) ([]SessionHandoffRecord, error) {
	rows, err := s.db.Query(`SELECT `+sessionHandoffColumns+` FROM session_handoffs WHERE session_id = $1 ORDER BY number`, sessionID)
	if err != nil {
		return nil, fmt.Errorf("read the handoffs of session %s: %w", sessionID, err)
	}
	defer rows.Close()
	var handoffs []SessionHandoffRecord
	for rows.Next() {
		record, err := scanSessionHandoff(rows)
		if err != nil {
			return nil, fmt.Errorf("read the handoffs of session %s: %w", sessionID, err)
		}
		handoffs = append(handoffs, record)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read the handoffs of session %s: %w", sessionID, err)
	}
	if len(handoffs) == 0 {
		return nil, nil
	}
	if err := s.readHandoffTellings(sessionID, handoffs); err != nil {
		return nil, fmt.Errorf("read who was told of the handoffs of session %s: %w", sessionID, err)
	}
	return handoffs, nil
}

func (s *Store) readHandoffTellings(sessionID string, handoffs []SessionHandoffRecord) error {
	byID := map[string]*SessionHandoffRecord{}
	for index := range handoffs {
		byID[handoffs[index].ID] = &handoffs[index]
	}
	rows, err := s.db.Query(`SELECT told.handoff_number, told.session_id, told.told_at FROM session_handoff_tellings told
		JOIN session_handoffs handoff ON handoff.number = told.handoff_number WHERE handoff.session_id = $1`, sessionID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			number        int64
			toldSessionID string
			toldAt        time.Time
		)
		if err := rows.Scan(&number, &toldSessionID, &toldAt); err != nil {
			return err
		}
		handoff, listed := byID[sessionHandoffID(number)]
		if !listed {
			continue // Handed off after the list was read.
		}
		if handoff.ToldAt == nil {
			handoff.ToldAt = map[string]time.Time{}
		}
		handoff.ToldAt[toldSessionID] = toldAt.UTC()
	}
	return rows.Err()
}

// RecordHandoffTold records that the session's harness conversation has read
// the text of a handoff. Read twice, the first time stands.
func (s *Store) RecordHandoffTold(handoffID, sessionID string, toldAt time.Time) error {
	number, err := strconv.ParseInt(strings.TrimPrefix(handoffID, SessionHandoffIDPrefix), 10, 64)
	if err != nil {
		return fmt.Errorf("record that session %s was told of a handoff: %q is no handoff id: %w", sessionID, handoffID, err)
	}
	if _, err := s.db.Exec(`INSERT INTO session_handoff_tellings (handoff_number, session_id, told_at) VALUES ($1, $2, $3)
		ON CONFLICT (handoff_number, session_id) DO NOTHING`, number, sessionID, toldAt.UTC()); err != nil {
		return fmt.Errorf("record that session %s was told of %s: %w", sessionID, handoffID, err)
	}
	return nil
}

// SessionThatLeftHarnessSession is the session a handoff moved off this
// harness conversation, and false when none did. A session that went back to
// the conversation holds it on its own row instead, which a caller looks up
// first.
func (s *Store) SessionThatLeftHarnessSession(harnessSessionID string) (string, bool, error) {
	if harnessSessionID == "" {
		return "", false, fmt.Errorf("find the session that left a harness session: the harness session id is empty")
	}
	var sessionID string
	err := s.db.QueryRow(`SELECT session_id FROM session_handoffs WHERE from_harness_session_id = $1 ORDER BY number DESC LIMIT 1`, harnessSessionID).Scan(&sessionID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("find the session that left harness session %s: %w", harnessSessionID, err)
	}
	return sessionID, true, nil
}

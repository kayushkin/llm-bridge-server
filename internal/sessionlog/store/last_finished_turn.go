package store

import (
	"database/sql"
	"errors"
	"time"
)

// LastFinishedTurnRow is a session's newest result event and, when the turn
// it ended began with a message the given principal wrote after an earlier
// turn's reply, that message and the reply.
type LastFinishedTurnRow struct {
	ResultEventID int64
	TurnID        string
	EndedAt       time.Time
	// FollowUp is nil when the turn began with anything else: an automated
	// report, a harness's own notification, someone else's message, or the
	// chat's first message, which answers no earlier reply.
	FollowUp *FollowUpRow
}

// FollowUpRow is the principal's message that started the turn and the final
// reply of the turn before it.
type FollowUpRow struct {
	UserMessageEventID int64
	Text               string
	PreviousReply      string
}

// LastFinishedTurn reads the session's newest result event and, for a turn
// principalID began by answering an earlier reply, that answer and the reply.
// found is false when the session has no result event yet.
//
// A user message is stored twice, by the server when it takes the message and
// by the harness when it echoes it; only the server's copy names the sender,
// so the follow-up is the first message of the turn that carries principalID.
// A message a session's agent sent as that principal is not one: the agent
// wrote it, not the person.
func (s *Store) LastFinishedTurn(sessionID, principalID string) (LastFinishedTurnRow, bool, error) {
	var row LastFinishedTurnRow
	var turnID sql.NullString
	err := s.reader.QueryRow(
		`SELECT id, data->>'turn_id', created_at FROM events WHERE session_id = $1 AND type = 'result' ORDER BY id DESC LIMIT 1`, sessionID,
	).Scan(&row.ResultEventID, &turnID, &row.EndedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return LastFinishedTurnRow{}, false, nil
	}
	if err != nil {
		return LastFinishedTurnRow{}, false, err
	}
	row.TurnID = turnID.String
	if row.TurnID == "" || principalID == "" {
		return row, true, nil
	}

	var followUp FollowUpRow
	var text sql.NullString
	err = s.reader.QueryRow(`
		SELECT id, data->'result'->>'text' FROM events
		WHERE session_id = $1 AND type = 'user_message' AND id < $2
		  AND data->>'turn_id' = $3 AND data->>'sender_principal_id' = $4
		  AND COALESCE(data->>'sender_session_id', '') = ''
		ORDER BY id LIMIT 1`, sessionID, row.ResultEventID, row.TurnID, principalID,
	).Scan(&followUp.UserMessageEventID, &text)
	if errors.Is(err, sql.ErrNoRows) {
		return row, true, nil
	}
	if err != nil {
		return LastFinishedTurnRow{}, false, err
	}
	followUp.Text = text.String

	var previousReply sql.NullString
	err = s.reader.QueryRow(
		`SELECT data->'result'->>'text' FROM events WHERE session_id = $1 AND type = 'result' AND id < $2 ORDER BY id DESC LIMIT 1`,
		sessionID, followUp.UserMessageEventID,
	).Scan(&previousReply)
	if errors.Is(err, sql.ErrNoRows) {
		return row, true, nil
	}
	if err != nil {
		return LastFinishedTurnRow{}, false, err
	}
	followUp.PreviousReply = previousReply.String
	row.FollowUp = &followUp
	return row, true, nil
}

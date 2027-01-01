package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/kayushkin/llm-bridge/msg"
)

// The reads project-store's recorder of a person's responses makes: every
// user message in a range of event ids, across sessions, so one pass in id
// order reads each message once; the newest event recorded before a time,
// so the pass reads only ids no slower write can still land below; and the
// session's previous user message, where the reply a message answered
// began.

// UserMessageEvent is one user_message event as the recorder reads it.
type UserMessageEvent struct {
	EventID    int64
	SessionID  string
	RecordedAt time.Time
	// SenderPrincipalID is the principal the server stamped as the message's
	// sender; "" when it stamped none.
	SenderPrincipalID string
	// SenderSessionID is the session whose agent wrote it; "" when none did,
	// and on every message from before the server recorded it (2027-01-01).
	SenderSessionID string
	// EchoSource is the harness's name for its own copy of a message the
	// bridge already recorded (otel for Claude Code, rollout for Codex); ""
	// for the bridge's own copy.
	EchoSource string
	Text       string
}

// recordedUserMessageBody is the part of a user_message event's body the recorder
// reads.
type recordedUserMessageBody struct {
	SenderPrincipalID string `json:"sender_principal_id"`
	SenderSessionID   string `json:"sender_session_id"`
	Extensions        struct {
		Source string `json:"source"`
	} `json:"extensions"`
	Result struct {
		Text string `json:"text"`
	} `json:"result"`
}

// UserMessagesInEventRange is every user_message event whose id is above
// afterEventID and at most throughEventID, in id order, from every session.
//
// The body is decoded here, not by Postgres, which refuses to turn a string
// holding \u0000 into text.
func (s *Store) UserMessagesInEventRange(afterEventID, throughEventID int64) ([]UserMessageEvent, error) {
	rows, err := s.reader.Query(`
		SELECT id, session_id, created_at, data::text
		FROM events
		WHERE id > $1 AND id <= $2 AND type = 'user_message'
		ORDER BY id`, afterEventID, throughEventID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var messages []UserMessageEvent
	for rows.Next() {
		var message UserMessageEvent
		var body string
		if err := rows.Scan(&message.EventID, &message.SessionID, &message.RecordedAt, &body); err != nil {
			return nil, err
		}
		var decoded recordedUserMessageBody
		if err := json.Unmarshal([]byte(body), &decoded); err != nil {
			return nil, fmt.Errorf("user_message event %d of session %s: %w", message.EventID, message.SessionID, err)
		}
		message.SenderPrincipalID = decoded.SenderPrincipalID
		message.SenderSessionID = decoded.SenderSessionID
		message.EchoSource = decoded.Extensions.Source
		message.Text = decoded.Result.Text
		messages = append(messages, message)
	}
	return messages, rows.Err()
}

// NewestEventIDRecordedBefore is the id of the newest event recorded before
// the time given, 0 when there is none.
func (s *Store) NewestEventIDRecordedBefore(before time.Time) (int64, error) {
	var id int64
	err := s.reader.QueryRow(`SELECT id FROM events WHERE created_at < $1 ORDER BY id DESC LIMIT 1`, before).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return id, err
}

// PreviousUserMessageEventID is the id of the session's last user message
// before the event beforeEventID that is the bridge's own copy, not a
// harness's echo, 0 when there is none. An echo can be recorded after some of
// the reply to the message it copies, so the reply a message answered starts
// at the bridge's copy of the one before it. Each body is decoded here, not
// by Postgres, whose JSON operators refuse a body holding \u0000.
func (s *Store) PreviousUserMessageEventID(sessionID string, beforeEventID int64) (int64, error) {
	rows, err := s.reader.Query(`
		SELECT id, data::text FROM events
		WHERE session_id = $1 AND type = 'user_message' AND id < $2
		ORDER BY id DESC`, sessionID, beforeEventID)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var body string
		if err := rows.Scan(&id, &body); err != nil {
			return 0, err
		}
		var decoded recordedUserMessageBody
		if err := json.Unmarshal([]byte(body), &decoded); err != nil {
			return 0, fmt.Errorf("user_message event %d of session %s: %w", id, sessionID, err)
		}
		if decoded.Extensions.Source == "" {
			return id, nil
		}
	}
	return 0, rows.Err()
}

// SessionUserMessage is one message a session was sent.
type SessionUserMessage struct {
	EventID    int64
	RecordedAt time.Time
	// SenderPrincipalID is the principal the server stamped as the sender; ""
	// when it stamped none.
	SenderPrincipalID string
	// SenderSessionID is the session whose agent wrote it, "" when none did.
	SenderSessionID string
	ClientRequestID string
	// Text and Blocks are the message as it was sent: one of the two.
	Text   string
	Blocks []msg.ContentBlock
}

type sentUserMessageBody struct {
	SenderPrincipalID string `json:"sender_principal_id"`
	SenderSessionID   string `json:"sender_session_id"`
	ClientRequestID   string `json:"client_request_id"`
	Extensions        struct {
		Source string `json:"source"`
	} `json:"extensions"`
	Result struct {
		Text   string             `json:"text"`
		Blocks []msg.ContentBlock `json:"blocks"`
	} `json:"result"`
}

// NewestUserMessagesOfSession is the session's last user messages before the
// event beforeEventID (0 for no end), at most limit of them, oldest first. A
// harness's own copy of a message the bridge recorded is left out; one with no
// such message beside it, as in a conversation run in a terminal, is kept.
//
// Each body is decoded here, not by Postgres, whose JSON operators refuse a
// body holding \u0000.
func (s *Store) NewestUserMessagesOfSession(sessionID string, beforeEventID int64, limit int) ([]SessionUserMessage, error) {
	query := `SELECT id, created_at, data::text FROM events WHERE session_id = $1 AND type = 'user_message'`
	arguments := []any{sessionID}
	if beforeEventID > 0 {
		query += ` AND id < $2`
		arguments = append(arguments, beforeEventID)
	}
	rows, err := s.reader.Query(query+` ORDER BY id DESC`, arguments...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type candidate struct {
		message   SessionUserMessage
		isCopy    bool
		leftOut   bool
		wasPaired bool
	}
	var newestFirst []*candidate
	kept := 0
	// One message can have a copy, so twice the limit holds limit messages.
	for rows.Next() && len(newestFirst) < 2*limit {
		found := &candidate{}
		var body string
		if err := rows.Scan(&found.message.EventID, &found.message.RecordedAt, &body); err != nil {
			return nil, err
		}
		var decoded sentUserMessageBody
		if err := json.Unmarshal([]byte(body), &decoded); err != nil {
			return nil, fmt.Errorf("user_message event %d of session %s: %w", found.message.EventID, sessionID, err)
		}
		found.message.SenderPrincipalID = decoded.SenderPrincipalID
		found.message.SenderSessionID = decoded.SenderSessionID
		found.message.ClientRequestID = decoded.ClientRequestID
		found.message.Text = decoded.Result.Text
		found.message.Blocks = decoded.Result.Blocks
		found.isCopy = decoded.Extensions.Source != ""
		newestFirst = append(newestFirst, found)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, copied := range newestFirst {
		if !copied.isCopy {
			continue
		}
		for _, original := range newestFirst {
			if !original.isCopy && !original.wasPaired && original.message.Text == copied.message.Text {
				original.wasPaired, copied.leftOut = true, true
				break
			}
		}
	}
	var messages []SessionUserMessage
	for _, found := range newestFirst {
		if found.leftOut || kept == limit {
			continue
		}
		messages = append(messages, found.message)
		kept++
	}
	slices.Reverse(messages)
	return messages, nil
}

// LatestAssistantText is the visible text of the last assistant message among
// the session's newest text events, at most withinNewestEvents of them, "" when
// they hold none. A message that began before them comes without its start.
func (s *Store) LatestAssistantText(sessionID string, withinNewestEvents int) (string, error) {
	var oldest sql.NullInt64
	err := s.reader.QueryRow(`SELECT min(id) FROM (SELECT id FROM events WHERE session_id = $1 AND type IN ('block', 'stream') ORDER BY id DESC LIMIT $2) newest`,
		sessionID, withinNewestEvents).Scan(&oldest)
	if err != nil || !oldest.Valid {
		return "", err
	}
	texts, err := s.AssistantTextBetween(sessionID, oldest.Int64-1, 0)
	if err != nil || len(texts) == 0 {
		return "", err
	}
	return texts[len(texts)-1], nil
}

// CountToolCallsAfter is how many tool calls the session recorded after the
// event afterEventID.
func (s *Store) CountToolCallsAfter(sessionID string, afterEventID int64) (int, error) {
	var count int
	err := s.reader.QueryRow(`SELECT COUNT(*) FROM events WHERE session_id = $1 AND type = 'tool_call' AND id > $2`, sessionID, afterEventID).Scan(&count)
	return count, err
}

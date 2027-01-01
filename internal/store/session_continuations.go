package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/kayushkin/llm-bridge/msg"
)

// How a chat continues an earlier one. The first two are read from the
// records that hold them, sessions and session_actions; the other two are the
// rows of session_continuations.
const (
	ContinuesAsFork           = "forked"
	ContinuesFromButton       = "started_by_button"
	ContinuesAsNamedByID      = "named_by_id"
	ContinuesAsNamedByTitle   = "named_by_title"
	newSessionActionStoreType = string(msg.SessionActionNewSessionAndSend)
)

// SessionContinuation is one chat continuing an earlier one.
type SessionContinuation struct {
	SessionID        string
	EarlierSessionID string
	Basis            string
	// EventID is the session log's id of the message that named the earlier
	// chat, 0 for a fork or a button.
	EventID int64
}

// SessionContinuations is every earlier chat the session continues and every
// later one that continues it. A pair recorded two ways comes twice, a fork
// or a button first.
func (s *Store) SessionContinuations(ctx context.Context, sessionID string) ([]SessionContinuation, error) {
	rows, err := s.dbRO.QueryContext(ctx, `
		SELECT later, earlier, basis, event_id FROM (
			SELECT 1 AS place, bridge_id AS later, forked_from_session_id AS earlier, '`+ContinuesAsFork+`' AS basis, 0 AS event_id, created_at AS at
			FROM sessions WHERE bridge_id = $1 AND forked_from_session_id <> ''
			UNION ALL
			SELECT 1, bridge_id, forked_from_session_id, '`+ContinuesAsFork+`', 0, created_at
			FROM sessions WHERE forked_from_session_id <> '' AND forked_from_session_id = $1
			UNION ALL
			SELECT 2, result_session_id, session_id, '`+ContinuesFromButton+`', 0, offered_at
			FROM session_actions WHERE type = '`+newSessionActionStoreType+`' AND result_session_id <> '' AND $1 IN (session_id, result_session_id)
			UNION ALL
			SELECT 3, session_id, earlier_session_id, basis, event_id, recorded_at
			FROM session_continuations WHERE session_id = $1 OR earlier_session_id = $1
		) continuation
		ORDER BY place, at DESC, event_id DESC`, sessionID)
	if err != nil {
		return nil, fmt.Errorf("reading what %s continues: %w", sessionID, err)
	}
	defer rows.Close()
	var continuations []SessionContinuation
	for rows.Next() {
		var continuation SessionContinuation
		if err := rows.Scan(&continuation.SessionID, &continuation.EarlierSessionID, &continuation.Basis, &continuation.EventID); err != nil {
			return nil, err
		}
		continuations = append(continuations, continuation)
	}
	return continuations, rows.Err()
}

// NamedSession is a session a message may name.
type NamedSession struct {
	SessionID string
	// LowercaseTitle is the first 200 characters of its title, lowercase; ""
	// for a session looked up by its id that has none.
	LowercaseTitle string
	CreatedAt      time.Time
}

// SessionsNamed is the sessions with one of the ids, and the chats whose
// title, lowercase, is one of the titles.
func (s *Store) SessionsNamed(ctx context.Context, sessionIDs, lowercaseTitles []string) ([]NamedSession, error) {
	rows, err := s.dbRO.QueryContext(ctx, `
		SELECT session.bridge_id, COALESCE(title.lowercase_title, ''), session.created_at
		FROM sessions session LEFT JOIN session_title_words title ON title.session_id = session.bridge_id
		WHERE session.bridge_id = ANY($1)
		UNION
		SELECT session.bridge_id, title.lowercase_title, session.created_at
		FROM session_title_words title JOIN sessions session ON session.bridge_id = title.session_id
		WHERE title.lowercase_title = ANY($2) AND session.type = 'interactive'`, sessionIDs, lowercaseTitles)
	if err != nil {
		return nil, fmt.Errorf("looking up named sessions: %w", err)
	}
	defer rows.Close()
	var named []NamedSession
	for rows.Next() {
		var session NamedSession
		if err := rows.Scan(&session.SessionID, &session.LowercaseTitle, &session.CreatedAt); err != nil {
			return nil, err
		}
		named = append(named, session)
	}
	return named, rows.Err()
}

// SessionContinuationReaderPosition is the id of the last person response the
// recorder of named chats has read, "" before its first pass.
func (s *Store) SessionContinuationReaderPosition(ctx context.Context) (string, error) {
	var responseID string
	err := s.db.QueryRowContext(ctx, `SELECT read_through_person_response_id FROM session_continuation_reader`).Scan(&responseID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return responseID, err
}

// RecordSessionContinuations keeps the chats messages named and the last
// message read, in one transaction, so a pass that stops part way reads on
// from its last write. A pair already recorded keeps its first message.
func (s *Store) RecordSessionContinuations(ctx context.Context, continuations []SessionContinuation, readThroughPersonResponseID string) error {
	transaction, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer transaction.Rollback()
	if err := insertSessionContinuations(ctx, transaction, continuations); err != nil {
		return err
	}
	if _, err := transaction.ExecContext(ctx, `INSERT INTO session_continuation_reader (read_through_person_response_id) VALUES ($1)
		ON CONFLICT (only_row) DO UPDATE SET read_through_person_response_id = excluded.read_through_person_response_id`,
		readThroughPersonResponseID); err != nil {
		return err
	}
	return transaction.Commit()
}

func insertSessionContinuations(ctx context.Context, transaction *sql.Tx, continuations []SessionContinuation) error {
	for _, continuation := range continuations {
		if _, err := transaction.ExecContext(ctx, `INSERT INTO session_continuations (session_id, earlier_session_id, basis, event_id, recorded_at)
			VALUES ($1, $2, $3, $4, now()) ON CONFLICT (session_id, earlier_session_id) DO NOTHING`,
			continuation.SessionID, continuation.EarlierSessionID, continuation.Basis, continuation.EventID); err != nil {
			return fmt.Errorf("recording that %s continues %s: %w", continuation.SessionID, continuation.EarlierSessionID, err)
		}
	}
	return nil
}

// SessionsLinkedByMessages is the chats with a link one of the messages is the
// record of.
func (s *Store) SessionsLinkedByMessages(ctx context.Context, eventIDs []int64) ([]string, error) {
	rows, err := s.dbRO.QueryContext(ctx, `SELECT DISTINCT session_id FROM session_continuations WHERE event_id = ANY($1) ORDER BY session_id`, eventIDs)
	if err != nil {
		return nil, fmt.Errorf("reading the chats messages linked: %w", err)
	}
	defer rows.Close()
	var sessionIDs []string
	for rows.Next() {
		var sessionID string
		if err := rows.Scan(&sessionID); err != nil {
			return nil, err
		}
		sessionIDs = append(sessionIDs, sessionID)
	}
	return sessionIDs, rows.Err()
}

// ReplaceSessionContinuationsOfMessages removes the chat's links the messages
// are the record of, and records named in their place, in one transaction.
func (s *Store) ReplaceSessionContinuationsOfMessages(ctx context.Context, sessionID string, eventIDs []int64, named []SessionContinuation) error {
	transaction, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer transaction.Rollback()
	if _, err := transaction.ExecContext(ctx, `DELETE FROM session_continuations WHERE session_id = $1 AND event_id = ANY($2)`, sessionID, eventIDs); err != nil {
		return fmt.Errorf("taking back the links of %s: %w", sessionID, err)
	}
	if err := insertSessionContinuations(ctx, transaction, named); err != nil {
		return err
	}
	return transaction.Commit()
}

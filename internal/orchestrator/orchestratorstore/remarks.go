package orchestratorstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/postgresstorage"
)

// Remark is something the orchestrator noted about one session for the
// person: that it duplicates another, that it was superseded, that a loose end
// in it was dealt with in another chat, that it is waiting on something the
// person forgot. It sits beside the session's brief (the server keeps the
// brief; the orchestrator keeps its remarks) and stays open until the person
// or the orchestrator closes it.
type Remark struct {
	ID        string    `json:"id"`
	SessionID string    `json:"session_id"`
	Text      string    `json:"text"`
	CreatedAt time.Time `json:"created_at"`
	// ClosedAt is zero while the remark is open.
	ClosedAt time.Time `json:"closed_at,omitzero"`
	// ClosedBecause says why it was closed, when it was.
	ClosedBecause string `json:"closed_because,omitempty"`
}

// Open says whether the remark still stands.
func (r Remark) Open() bool { return r.ClosedAt.IsZero() }

// ErrUnknownRemark is a remark id that is not on record.
var ErrUnknownRemark = errors.New("no such remark")

// ErrRemarkClosed is a remark closed a second time.
var ErrRemarkClosed = errors.New("remark is already closed")

// ErrRemarkIncomplete is a remark with no session id or no text.
var ErrRemarkIncomplete = errors.New("a remark needs a session_id and text")

const remarkColumns = `seq, session_id, text, created_at, closed_at, closed_because`

func scanRemark(row interface{ Scan(...any) error }) (Remark, error) {
	var remark Remark
	var sequence int64
	var closedAt sql.NullTime
	if err := row.Scan(&sequence, &remark.SessionID, &remark.Text, &remark.CreatedAt, &closedAt, &remark.ClosedBecause); err != nil {
		return Remark{}, err
	}
	remark.ID = postgresstorage.FormatRecordID("remark", sequence)
	remark.ClosedAt = timeOf(closedAt)
	return remark, nil
}

// AddRemark records a remark on a session and answers it.
func (s *Store) AddRemark(ctx context.Context, sessionID, text string, now time.Time) (Remark, error) {
	sessionID, text = strings.TrimSpace(sessionID), strings.TrimSpace(text)
	if sessionID == "" || text == "" {
		return Remark{}, ErrRemarkIncomplete
	}
	remark, err := scanRemark(s.db.QueryRowContext(ctx, `INSERT INTO remarks (session_id, text, created_at) VALUES ($1, $2, $3) RETURNING `+remarkColumns, sessionID, text, now))
	if err != nil {
		return Remark{}, fmt.Errorf("orchestrator: recording a remark on %s: %w", sessionID, err)
	}
	return remark, nil
}

// CloseRemark closes one open remark.
func (s *Store) CloseRemark(ctx context.Context, id, because string, now time.Time) (Remark, error) {
	sequence, err := postgresstorage.ParseRecordID("remark", id)
	if err != nil {
		return Remark{}, fmt.Errorf("%s: %w", id, ErrUnknownRemark)
	}
	var closed Remark
	err = s.inLockedTransaction(ctx, func(tx *sql.Tx) error {
		remark, err := scanRemark(tx.QueryRowContext(ctx, `SELECT `+remarkColumns+` FROM remarks WHERE seq = $1`, sequence))
		if isNoRows(err) {
			return fmt.Errorf("%s: %w", id, ErrUnknownRemark)
		}
		if err != nil {
			return fmt.Errorf("orchestrator: reading %s: %w", id, err)
		}
		if !remark.Open() {
			closed = remark
			return ErrRemarkClosed
		}
		closed, err = scanRemark(tx.QueryRowContext(ctx, `UPDATE remarks SET closed_at = $1, closed_because = $2 WHERE seq = $3 RETURNING `+remarkColumns, now, strings.TrimSpace(because), sequence))
		if err != nil {
			return fmt.Errorf("orchestrator: closing %s: %w", id, err)
		}
		return nil
	})
	return closed, err
}

// Remarks lists remarks, oldest first: only open ones unless includeClosed,
// and only those on the given sessions when any are named.
func (s *Store) Remarks(ctx context.Context, sessionIDs []string, includeClosed bool) ([]Remark, error) {
	query := `SELECT ` + remarkColumns + ` FROM remarks WHERE ($1 OR closed_at IS NULL) AND (cardinality($2::text[]) = 0 OR session_id = ANY($2::text[])) ORDER BY seq`
	if sessionIDs == nil {
		sessionIDs = []string{}
	}
	rows, err := s.db.QueryContext(ctx, query, includeClosed, sessionIDs)
	if err != nil {
		return nil, fmt.Errorf("orchestrator: reading the remarks: %w", err)
	}
	defer rows.Close()
	remarks := []Remark{}
	for rows.Next() {
		remark, err := scanRemark(rows)
		if err != nil {
			return nil, fmt.Errorf("orchestrator: reading the remarks: %w", err)
		}
		remarks = append(remarks, remark)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("orchestrator: reading the remarks: %w", err)
	}
	return remarks, nil
}

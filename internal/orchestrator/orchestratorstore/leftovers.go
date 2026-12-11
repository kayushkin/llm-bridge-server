package orchestratorstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/postgresstorage"
)

// Leftover is one thing finished sessions left unlanded: a branch not merged,
// a dirty worktree or main clone, commits not live, a default branch off its
// origin, or a repo that could not be read. The sweep finds them in code,
// keeps one record per problem (Key), and checks it again on every sweep
// until it clears. Until 2026-12-07 a sweep session offered a new button for
// the same problem every sweep, in a chat nobody opened: 83 buttons, none
// pressed.
type Leftover struct {
	ID          string `json:"id"`
	Key         string `json:"key"`
	Kind        string `json:"kind"`
	RepoPath    string `json:"repo_path"`
	RepoStoreID int64  `json:"repo_store_id"`
	Branch      string `json:"branch,omitempty"`
	Worktree    string `json:"worktree,omitempty"`
	// Text says the problem in words, as the latest sweep found it.
	Text string `json:"text"`
	// LeftBySessionIDs are the finished sessions whose git moves show the
	// problem, first finder first. The sweep checks each of them again to
	// see whether the problem is still there.
	LeftBySessionIDs []string  `json:"left_by_session_ids"`
	FirstSeenAt      time.Time `json:"first_seen_at"`
	LastSeenAt       time.Time `json:"last_seen_at"`
	State            string    `json:"state"`
	// RaisedAt is when the home session was sent it; zero until then.
	RaisedAt         time.Time `json:"raised_at,omitzero"`
	DismissedAt      time.Time `json:"dismissed_at,omitzero"`
	DismissedBecause string    `json:"dismissed_because,omitempty"`
	ClearedAt        time.Time `json:"cleared_at,omitzero"`
}

// The states of a leftover.
const (
	// LeftoverOpen is a problem still there that nobody has dismissed.
	LeftoverOpen = "open"
	// LeftoverDismissed is a problem still there that is meant to stay, with
	// the reason; it is not raised again.
	LeftoverDismissed = "dismissed"
	// LeftoverCleared is a problem a later sweep no longer found.
	LeftoverCleared = "cleared"
)

// LeftoverStates are the states a leftover can be in.
var LeftoverStates = []string{LeftoverOpen, LeftoverDismissed, LeftoverCleared}

// LeftoverFinding is one problem a sweep found, from the session whose git
// moves showed it.
type LeftoverFinding struct {
	Key         string
	Kind        string
	RepoPath    string
	RepoStoreID int64
	Branch      string
	Worktree    string
	Text        string
	SessionID   string
}

// ErrUnknownLeftover is a leftover id that is not on record.
var ErrUnknownLeftover = errors.New("no such leftover")

// ErrLeftoverNotOpen is a dismissal of a leftover that is not open.
var ErrLeftoverNotOpen = errors.New("leftover is not open")

// ErrUnknownLeftoverState is a state no leftover can be in.
var ErrUnknownLeftoverState = errors.New("not a leftover state")

// ErrDismissalNeedsAReason is a dismissal with no reason.
var ErrDismissalNeedsAReason = errors.New("a dismissal needs a reason (because)")

// LeftoverChanges is what one sweep did to the leftovers.
type LeftoverChanges struct {
	Opened  []Leftover
	Cleared []Leftover
}

const leftoverColumns = `seq, key, kind, repo_path, repo_store_id, branch, worktree, text, first_seen_at, last_seen_at, state, raised_at, dismissed_at, dismissed_because, cleared_at`

// queryer is a pool or a transaction.
type queryer interface {
	QueryContext(ctx context.Context, query string, arguments ...any) (*sql.Rows, error)
}

// readLeftovers reads the leftovers a query over leftoverColumns selects, in
// its order, each with the sessions that left it.
func readLeftovers(ctx context.Context, database queryer, query string, arguments ...any) ([]Leftover, error) {
	rows, err := database.QueryContext(ctx, query, arguments...)
	if err != nil {
		return nil, fmt.Errorf("orchestrator: reading the leftovers: %w", err)
	}
	leftovers := []Leftover{}
	var sequences []int64
	for rows.Next() {
		var leftover Leftover
		var sequence int64
		var raisedAt, dismissedAt, clearedAt sql.NullTime
		if err := rows.Scan(&sequence, &leftover.Key, &leftover.Kind, &leftover.RepoPath, &leftover.RepoStoreID, &leftover.Branch, &leftover.Worktree, &leftover.Text,
			&leftover.FirstSeenAt, &leftover.LastSeenAt, &leftover.State, &raisedAt, &dismissedAt, &leftover.DismissedBecause, &clearedAt); err != nil {
			rows.Close()
			return nil, fmt.Errorf("orchestrator: reading the leftovers: %w", err)
		}
		leftover.ID = postgresstorage.FormatRecordID("leftover", sequence)
		leftover.RaisedAt, leftover.DismissedAt, leftover.ClearedAt = timeOf(raisedAt), timeOf(dismissedAt), timeOf(clearedAt)
		leftover.LeftBySessionIDs = []string{}
		leftovers = append(leftovers, leftover)
		sequences = append(sequences, sequence)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, fmt.Errorf("orchestrator: reading the leftovers: %w", err)
	}
	rows.Close()
	if len(sequences) == 0 {
		return leftovers, nil
	}
	index := map[int64]int{}
	for i, sequence := range sequences {
		index[sequence] = i
	}
	sessionRows, err := database.QueryContext(ctx, `SELECT leftover_seq, session_id FROM leftover_sessions WHERE leftover_seq = ANY($1::bigint[]) ORDER BY leftover_seq, position`, sequences)
	if err != nil {
		return nil, fmt.Errorf("orchestrator: reading the sessions behind the leftovers: %w", err)
	}
	defer sessionRows.Close()
	for sessionRows.Next() {
		var sequence int64
		var sessionID string
		if err := sessionRows.Scan(&sequence, &sessionID); err != nil {
			return nil, fmt.Errorf("orchestrator: reading the sessions behind the leftovers: %w", err)
		}
		leftovers[index[sequence]].LeftBySessionIDs = append(leftovers[index[sequence]].LeftBySessionIDs, sessionID)
	}
	if err := sessionRows.Err(); err != nil {
		return nil, fmt.Errorf("orchestrator: reading the sessions behind the leftovers: %w", err)
	}
	return leftovers, nil
}

// ApplyLeftoverFindings records what one sweep found. checkedSessions are the
// sessions whose git moves the sweep read in full; findings are what those
// reads found. A finding with a new key opens a leftover; one with a key
// already open or dismissed updates it. An open or dismissed leftover that
// one of its sessions was checked for and that no finding named is cleared.
// One whose sessions could not be read is left as it was: not knowing is not
// clearing.
func (s *Store) ApplyLeftoverFindings(ctx context.Context, findings []LeftoverFinding, checkedSessions map[string]bool, now time.Time) (LeftoverChanges, error) {
	var changes LeftoverChanges
	err := s.inLockedTransaction(ctx, func(tx *sql.Tx) error {
		live, err := readLeftovers(ctx, tx, `SELECT `+leftoverColumns+` FROM leftovers WHERE state <> 'cleared' ORDER BY seq`)
		if err != nil {
			return err
		}
		liveIndexByKey := map[string]int{}
		for i := range live {
			liveIndexByKey[live[i].Key] = i
		}
		found := map[string]bool{}
		for _, finding := range findings {
			found[finding.Key] = true
			index, ok := liveIndexByKey[finding.Key]
			if !ok {
				opened, err := openLeftover(ctx, tx, finding, now)
				if err != nil {
					return err
				}
				live = append(live, opened)
				liveIndexByKey[finding.Key] = len(live) - 1
				changes.Opened = append(changes.Opened, opened)
				continue
			}
			if err := seeLeftoverAgain(ctx, tx, &live[index], finding, now); err != nil {
				return err
			}
		}
		for i := range live {
			leftover := &live[i]
			if found[leftover.Key] || !slices.ContainsFunc(leftover.LeftBySessionIDs, func(sessionID string) bool { return checkedSessions[sessionID] }) {
				continue
			}
			if err := clearLeftover(ctx, tx, leftover, now); err != nil {
				return err
			}
			changes.Cleared = append(changes.Cleared, *leftover)
		}
		return nil
	})
	if err != nil {
		return LeftoverChanges{}, err
	}
	return changes, nil
}

// seeLeftoverAgain records that a sweep found an open or dismissed leftover
// again: its newest text, when, and the finding's session if it is new.
func seeLeftoverAgain(ctx context.Context, tx *sql.Tx, leftover *Leftover, finding LeftoverFinding, now time.Time) error {
	sequence, err := postgresstorage.ParseRecordID("leftover", leftover.ID)
	if err != nil {
		return err
	}
	leftover.Text, leftover.LastSeenAt = finding.Text, now
	if _, err := tx.ExecContext(ctx, `UPDATE leftovers SET text = $1, last_seen_at = $2 WHERE seq = $3`, finding.Text, now, sequence); err != nil {
		return fmt.Errorf("orchestrator: updating %s: %w", leftover.ID, err)
	}
	if slices.Contains(leftover.LeftBySessionIDs, finding.SessionID) {
		return nil
	}
	if err := addLeftoverSession(ctx, tx, sequence, len(leftover.LeftBySessionIDs), finding.SessionID); err != nil {
		return err
	}
	leftover.LeftBySessionIDs = append(leftover.LeftBySessionIDs, finding.SessionID)
	return nil
}

// clearLeftover marks a leftover cleared at now.
func clearLeftover(ctx context.Context, tx *sql.Tx, leftover *Leftover, now time.Time) error {
	sequence, err := postgresstorage.ParseRecordID("leftover", leftover.ID)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE leftovers SET state = 'cleared', cleared_at = $1 WHERE seq = $2`, now, sequence); err != nil {
		return fmt.Errorf("orchestrator: clearing %s: %w", leftover.ID, err)
	}
	leftover.State, leftover.ClearedAt = LeftoverCleared, now
	return nil
}

func openLeftover(ctx context.Context, tx *sql.Tx, finding LeftoverFinding, now time.Time) (Leftover, error) {
	var sequence int64
	if err := tx.QueryRowContext(ctx, `INSERT INTO leftovers (key, kind, repo_path, repo_store_id, branch, worktree, text, first_seen_at, last_seen_at, state)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $8, 'open') RETURNING seq`,
		finding.Key, finding.Kind, finding.RepoPath, finding.RepoStoreID, finding.Branch, finding.Worktree, finding.Text, now).Scan(&sequence); err != nil {
		return Leftover{}, fmt.Errorf("orchestrator: opening a leftover for %s: %w", finding.Key, err)
	}
	if err := addLeftoverSession(ctx, tx, sequence, 0, finding.SessionID); err != nil {
		return Leftover{}, err
	}
	return Leftover{
		ID: postgresstorage.FormatRecordID("leftover", sequence), Key: finding.Key, Kind: finding.Kind,
		RepoPath: finding.RepoPath, RepoStoreID: finding.RepoStoreID, Branch: finding.Branch, Worktree: finding.Worktree,
		Text: finding.Text, LeftBySessionIDs: []string{finding.SessionID}, FirstSeenAt: now, LastSeenAt: now, State: LeftoverOpen,
	}, nil
}

func addLeftoverSession(ctx context.Context, tx *sql.Tx, sequence int64, position int, sessionID string) error {
	if _, err := tx.ExecContext(ctx, `INSERT INTO leftover_sessions (leftover_seq, position, session_id) VALUES ($1, $2, $3)`, sequence, position, sessionID); err != nil {
		return fmt.Errorf("orchestrator: recording that %s left %s: %w", sessionID, postgresstorage.FormatRecordID("leftover", sequence), err)
	}
	return nil
}

// LeftoverSessionsToCheck are the sessions behind every open or dismissed
// leftover, which each sweep reads again to see whether the problem cleared.
func (s *Store) LeftoverSessionsToCheck(ctx context.Context) ([]string, error) {
	live, err := readLeftovers(ctx, s.db, `SELECT `+leftoverColumns+` FROM leftovers WHERE state <> 'cleared' ORDER BY seq`)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var sessionIDs []string
	for _, leftover := range live {
		for _, sessionID := range leftover.LeftBySessionIDs {
			if !seen[sessionID] {
				seen[sessionID] = true
				sessionIDs = append(sessionIDs, sessionID)
			}
		}
	}
	return sessionIDs, nil
}

// Leftovers lists the leftovers in the given states, oldest first; every one
// when no state is named.
func (s *Store) Leftovers(ctx context.Context, states ...string) ([]Leftover, error) {
	for _, state := range states {
		if !slices.Contains(LeftoverStates, state) {
			return nil, fmt.Errorf("%q (%s): %w", state, strings.Join(LeftoverStates, ", "), ErrUnknownLeftoverState)
		}
	}
	if len(states) == 0 {
		states = LeftoverStates
	}
	return readLeftovers(ctx, s.db, `SELECT `+leftoverColumns+` FROM leftovers WHERE state = ANY($1::text[]) ORDER BY first_seen_at, seq`, states)
}

// DismissLeftover marks an open leftover as meant to stay, with the reason.
// It is cleared, and can come back as a new leftover, once a sweep no longer
// finds the problem.
func (s *Store) DismissLeftover(ctx context.Context, id, because string, now time.Time) (Leftover, error) {
	because = strings.TrimSpace(because)
	if because == "" {
		return Leftover{}, ErrDismissalNeedsAReason
	}
	sequence, err := postgresstorage.ParseRecordID("leftover", id)
	if err != nil {
		return Leftover{}, fmt.Errorf("%s: %w", id, ErrUnknownLeftover)
	}
	var dismissed Leftover
	err = s.inLockedTransaction(ctx, func(tx *sql.Tx) error {
		found, err := readLeftovers(ctx, tx, `SELECT `+leftoverColumns+` FROM leftovers WHERE seq = $1`, sequence)
		if err != nil {
			return err
		}
		if len(found) == 0 {
			return fmt.Errorf("%s: %w", id, ErrUnknownLeftover)
		}
		dismissed = found[0]
		if dismissed.State != LeftoverOpen {
			return fmt.Errorf("%s is %s: %w", id, dismissed.State, ErrLeftoverNotOpen)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE leftovers SET state = 'dismissed', dismissed_at = $1, dismissed_because = $2 WHERE seq = $3`, now, because, sequence); err != nil {
			return fmt.Errorf("orchestrator: dismissing %s: %w", id, err)
		}
		dismissed.State, dismissed.DismissedAt, dismissed.DismissedBecause = LeftoverDismissed, now, because
		return nil
	})
	if err != nil {
		return Leftover{}, err
	}
	return dismissed, nil
}

// MarkLeftoversRaised records that the home session was sent these leftovers.
func (s *Store) MarkLeftoversRaised(ctx context.Context, ids []string, now time.Time) error {
	sequences := make([]int64, 0, len(ids))
	for _, id := range ids {
		sequence, err := postgresstorage.ParseRecordID("leftover", id)
		if err != nil {
			return err
		}
		sequences = append(sequences, sequence)
	}
	return s.inLockedTransaction(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE leftovers SET raised_at = $1 WHERE seq = ANY($2::bigint[])`, now, sequences); err != nil {
			return fmt.Errorf("orchestrator: marking leftovers raised: %w", err)
		}
		return nil
	})
}

// SweepReceipt is what one sweep did, written in code with no model, so a
// quiet sweep can be told from one that did not look.
type SweepReceipt struct {
	At time.Time `json:"at"`
	// FinishedSessionIDs are the chats that finished since the sweep before.
	FinishedSessionIDs []string `json:"finished_session_ids"`
	// RecheckedSessions is how many sessions behind open or dismissed
	// leftovers were read again.
	RecheckedSessions int `json:"rechecked_sessions"`
	// UnreadableSessions are sessions whose git moves could not be read,
	// with why; their leftovers are left as they were.
	UnreadableSessions map[string]string `json:"unreadable_sessions,omitempty"`
	// SkippedUnregisteredRepos counts repos the sessions touched that
	// repo-store does not know, such as a throwaway repo in /tmp.
	SkippedUnregisteredRepos int      `json:"skipped_unregistered_repos"`
	OpenedLeftoverIDs        []string `json:"opened_leftover_ids,omitempty"`
	ClearedLeftoverIDs       []string `json:"cleared_leftover_ids,omitempty"`
	// RaisedLeftoverIDs were sent to the home session, in the message
	// RaisedMessageID.
	RaisedLeftoverIDs []string `json:"raised_leftover_ids,omitempty"`
	RaisedMessageID   string   `json:"raised_message_id,omitempty"`
	// NotRaisedBecause says why open leftovers not yet raised were not sent:
	// autonomous mode off, the week's limit reached, or the send failing.
	NotRaisedBecause string `json:"not_raised_because,omitempty"`
}

// Summary says the sweep's result in one line.
func (r SweepReceipt) Summary() string {
	var parts []string
	parts = append(parts, fmt.Sprintf("checked %d finished chat(s) and %d session(s) behind open leftovers", len(r.FinishedSessionIDs), r.RecheckedSessions))
	if len(r.UnreadableSessions) > 0 {
		parts = append(parts, fmt.Sprintf("%d could not be read", len(r.UnreadableSessions)))
	}
	if len(r.OpenedLeftoverIDs) == 0 && len(r.ClearedLeftoverIDs) == 0 {
		parts = append(parts, "nothing new left behind")
	} else {
		parts = append(parts, fmt.Sprintf("%d new leftover(s), %d cleared", len(r.OpenedLeftoverIDs), len(r.ClearedLeftoverIDs)))
	}
	if len(r.RaisedLeftoverIDs) > 0 {
		parts = append(parts, fmt.Sprintf("sent %d to the home session", len(r.RaisedLeftoverIDs)))
	}
	if r.NotRaisedBecause != "" {
		parts = append(parts, "not sent to the home session: "+r.NotRaisedBecause)
	}
	return strings.Join(parts, "; ")
}

// RecentSweepReceiptsShown is how many receipts SweepReceipts answers; every
// receipt stays on record.
const RecentSweepReceiptsShown = 100

// RecordSweepReceipt keeps a sweep's receipt.
func (s *Store) RecordSweepReceipt(ctx context.Context, receipt SweepReceipt) error {
	encoded, err := json.Marshal(receipt)
	if err != nil {
		return fmt.Errorf("orchestrator: encoding the sweep receipt: %w", err)
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO sweep_receipts (at, receipt) VALUES ($1, $2)`, receipt.At, encoded); err != nil {
		return fmt.Errorf("orchestrator: keeping the sweep receipt: %w", err)
	}
	return nil
}

// SweepReceipts lists the newest RecentSweepReceiptsShown receipts, oldest
// first.
func (s *Store) SweepReceipts(ctx context.Context) ([]SweepReceipt, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT receipt FROM (SELECT seq, receipt FROM sweep_receipts ORDER BY seq DESC LIMIT $1) newest ORDER BY seq`, RecentSweepReceiptsShown)
	if err != nil {
		return nil, fmt.Errorf("orchestrator: reading the sweep receipts: %w", err)
	}
	defer rows.Close()
	receipts := []SweepReceipt{}
	for rows.Next() {
		var encoded []byte
		if err := rows.Scan(&encoded); err != nil {
			return nil, fmt.Errorf("orchestrator: reading the sweep receipts: %w", err)
		}
		var receipt SweepReceipt
		if err := json.Unmarshal(encoded, &receipt); err != nil {
			return nil, fmt.Errorf("orchestrator: reading a sweep receipt: %w", err)
		}
		receipts = append(receipts, receipt)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("orchestrator: reading the sweep receipts: %w", err)
	}
	return receipts, nil
}

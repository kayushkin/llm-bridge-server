package store

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge/msg"
)

// The deep search reads the text of every event, tool output included. No
// index helps it, and the log held 8.7 million events and 12 GB in December
// 2026, so it reads newest first, a slice of event ids at a time, and stops at
// its time limit with what it has. Finding a chat by its title, goal or the
// person's own words is chat search's job (internal/sessions/chatsearch),
// which answers from word indexes.

// DeepSearch is one search of the events.
type DeepSearch struct {
	// Text is looked for in each event's raw JSON, case ignored; % and _
	// match as LIKE's wildcards.
	Text string
	// Since and Until narrow to events recorded inside [Since, Until); a zero
	// time leaves that side open.
	Since, Until time.Time
	// Limit is how many sessions to find before stopping.
	Limit int
	// TimeLimit is how long to read.
	TimeLimit time.Duration
}

// DeepSearchResult is what a deep search found before it stopped.
type DeepSearchResult struct {
	// Hits are the sessions, the one with the newest matching event first.
	Hits []SearchHit `json:"hits"`
	// Complete is false when the search stopped, at its time limit or its
	// limit of sessions, with older events unread. A hit's MatchCount then
	// counts only the events read.
	Complete bool `json:"complete"`
	// ReadBackTo is when the oldest event read was recorded; absent when none
	// was.
	ReadBackTo *time.Time `json:"read_back_to,omitempty"`
}

// SearchHit is a single session match from a deep search.
type SearchHit struct {
	SessionID  string `json:"session_id"`
	MatchCount int    `json:"match_count"`
	// HarnessSessionID is the harness-native id (a Claude Code UUID, a Codex
	// thread_id) taken from the session's own events. Empty when the events
	// name none. It is the key that resolves a hit against llm-bridge-server
	// when session_id does not.
	HarnessSessionID string `json:"harness_session_id"`
}

const (
	// deepSearchFirstSlice is how many event ids the first read spans. Later
	// ones grow or shrink to take between a half and two of
	// deepSearchSliceTime.
	deepSearchFirstSlice = 50_000
	deepSearchSliceTime  = time.Second
)

// DeepSearch reads the events newest first until it has read them all, found
// search.Limit sessions or used search.TimeLimit. It stops at once with ctx's
// error when ctx ends.
func (s *Store) DeepSearch(ctx context.Context, search DeepSearch) (DeepSearchResult, error) {
	result := DeepSearchResult{Hits: []SearchHit{}}
	oldest, end, err := s.eventIDsInWindow(ctx, search.Since, search.Until)
	if err != nil {
		return result, err
	}
	reading, stop := context.WithTimeout(ctx, search.TimeLimit)
	defer stop()
	found := map[string]int{}
	readFrom, slice := end, int64(deepSearchFirstSlice)
	for readFrom > oldest && len(result.Hits) < search.Limit {
		from := max(oldest, readFrom-slice)
		started := time.Now()
		hits, err := s.searchEventIDs(reading, search.Text, from, readFrom)
		if errors.Is(reading.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
			break
		}
		if err != nil {
			return result, err
		}
		for _, hit := range hits {
			if at, seen := found[hit.SessionID]; seen {
				result.Hits[at].MatchCount += hit.MatchCount
				continue
			}
			found[hit.SessionID] = len(result.Hits)
			result.Hits = append(result.Hits, hit)
		}
		readFrom = from
		switch took := time.Since(started); {
		case took < deepSearchSliceTime/2:
			slice *= 2
		case took > 2*deepSearchSliceTime:
			slice = max(1, slice/2)
		}
	}
	result.Complete = readFrom <= oldest
	result.Hits = result.Hits[:min(len(result.Hits), search.Limit)]
	if readFrom < end {
		readBackTo, err := s.recordedAtOrAfterEventID(ctx, readFrom)
		if err != nil {
			return result, err
		}
		result.ReadBackTo = &readBackTo
	}
	return result, s.addHarnessSessionIDs(ctx, result.Hits)
}

// eventIDsInWindow is the first event id inside [since, until) and the id
// after the last; equal when the window holds none. The window is found from
// the ids, which grow with created_at, since no index holds created_at.
func (s *Store) eventIDsInWindow(ctx context.Context, since, until time.Time) (first, end int64, err error) {
	if err := s.reader.QueryRowContext(ctx, `SELECT COALESCE(MIN(id), 0), COALESCE(MAX(id), 0) + 1 FROM events`).Scan(&first, &end); err != nil {
		return 0, 0, err
	}
	if !since.IsZero() {
		at, any, err := s.firstEventIDAtOrAfter(ctx, since)
		if err != nil {
			return 0, 0, err
		}
		if !any {
			return end, end, nil // every event is older than the window
		}
		first = at
	}
	if !until.IsZero() {
		at, any, err := s.firstEventIDAtOrAfter(ctx, until)
		if err != nil {
			return 0, 0, err
		}
		if any {
			end = at
		}
	}
	return first, end, nil
}

// searchEventIDs is the sessions with a matching event whose id is in
// [from, end), the one with the newest first.
func (s *Store) searchEventIDs(ctx context.Context, text string, from, end int64) ([]SearchHit, error) {
	arguments := []any{text, from, end}
	nextArgument := func(value any) string {
		arguments = append(arguments, value)
		return "$" + strconv.Itoa(len(arguments))
	}
	// ILIKE with no escape character is SQLite's LIKE: a backslash is an
	// ordinary character.
	rows, err := s.reader.QueryContext(ctx, `
		SELECT session_id, COUNT(*)
		FROM events
		WHERE id >= $2 AND id < $3 AND data::text ILIKE '%' || $1 || '%' ESCAPE ''`+injectedUserMessageExclusion(nextArgument)+`
		GROUP BY session_id
		ORDER BY MAX(id) DESC`, arguments...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var hits []SearchHit
	for rows.Next() {
		var hit SearchHit
		if err := rows.Scan(&hit.SessionID, &hit.MatchCount); err != nil {
			return nil, err
		}
		hits = append(hits, hit)
	}
	return hits, rows.Err()
}

func (s *Store) recordedAtOrAfterEventID(ctx context.Context, eventID int64) (time.Time, error) {
	var recordedAt time.Time
	err := s.reader.QueryRowContext(ctx, `SELECT created_at FROM events WHERE id >= $1 ORDER BY id LIMIT 1`, eventID).Scan(&recordedAt)
	return recordedAt.UTC(), err
}

// addHarnessSessionIDs fills in each hit's harness-native id. A session with
// events but no projection row keeps an empty one.
func (s *Store) addHarnessSessionIDs(ctx context.Context, hits []SearchHit) error {
	sessionIDs := make([]string, len(hits))
	for i, hit := range hits {
		sessionIDs[i] = hit.SessionID
	}
	rows, err := s.reader.QueryContext(ctx, `SELECT session_id, COALESCE(harness_session_id, '') FROM sessions WHERE session_id = ANY($1)`, sessionIDs)
	if err != nil {
		return err
	}
	defer rows.Close()
	harnessSessionIDs := map[string]string{}
	for rows.Next() {
		var sessionID, harnessSessionID string
		if err := rows.Scan(&sessionID, &harnessSessionID); err != nil {
			return err
		}
		harnessSessionIDs[sessionID] = harnessSessionID
	}
	for i := range hits {
		hits[i].HarnessSessionID = harnessSessionIDs[hits[i].SessionID]
	}
	return rows.Err()
}

// injectedUserMessageExclusion leaves out of a search the user messages that
// are not what a person wrote: Codex writes the environment, the AGENTS.md
// instructions it loaded and similar markers into a conversation as user
// messages, and an imported Codex session stores each as a user_message
// event. A raw match on those would find nearly every Codex session for any
// word the instructions happen to contain. The list of how such a message
// begins is llm-bridge's (msg.CodexInjectedTextPrefixes), the same one the
// harness wrapper and the server use, so the three agree on what counts.
//
// The condition is appended after the match, so Postgres reads the event's
// JSON only for rows whose raw text already matched. nextArgument adds a value
// to the query and answers its placeholder.
func injectedUserMessageExclusion(nextArgument func(any) string) string {
	prefixes := msg.CodexInjectedTextPrefixes()
	if len(prefixes) == 0 {
		return ""
	}
	tests := make([]string, len(prefixes))
	for i, prefix := range prefixes {
		tests[i] = "starts_with(ltrim(COALESCE(data->'result'->>'text', ''), E' \\t\\n\\r'), " + nextArgument(prefix) + ")"
	}
	return " AND NOT (type = 'user_message' AND (" + strings.Join(tests, " OR ") + "))"
}

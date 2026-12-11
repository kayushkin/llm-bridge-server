package bridgeclient

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"sync"
	"time"

	"github.com/kayushkin/llm-bridge/msg"
)

// sessionSummaryPageSize is how many rows each GET /sessions/summary page asks
// for while walking back to the window's start.
const sessionSummaryPageSize = 500

// fullSessionReadsAtOnce bounds the GET /sessions/{id} calls in flight.
const fullSessionReadsAtOnce = 16

// SessionsChangedSince returns every session updated at or after since, and
// every session whose state Terminal does not count as finished, however long
// ago it last changed: the sessions a pass over the box can act on.
//
// It replaces reading the whole GET /sessions list, which carried 78,535
// sessions in 94 MB and took 3.4 s on 2026-11-07, of which about 170 were in
// that set. It walks the bridge's light list (GET /sessions/summary, newest
// update first) back to since, asks GET /sessions?state= for each unfinished
// state, and reads the rest of the light list's sessions in full. A session
// the bridge deletes between the two reads is left out; any other failure is
// an error.
func (c *Client) SessionsChangedSince(ctx context.Context, since time.Time) ([]Session, error) {
	changedIDs, err := c.sessionIDsUpdatedSince(ctx, since)
	if err != nil {
		return nil, err
	}
	unfinished, err := c.unfinishedSessions(ctx)
	if err != nil {
		return nil, err
	}

	byID := make(map[string]Session, len(changedIDs)+len(unfinished))
	for _, session := range unfinished {
		byID[session.SessionID] = session
	}
	var toRead []string
	for _, sessionID := range changedIDs {
		if _, ok := byID[sessionID]; !ok {
			toRead = append(toRead, sessionID)
		}
	}
	read, err := c.readSessions(ctx, toRead)
	if err != nil {
		return nil, err
	}
	for _, session := range read {
		byID[session.SessionID] = session
	}

	out := make([]Session, 0, len(byID))
	for _, session := range byID {
		out = append(out, session)
	}
	return out, nil
}

type sessionSummaryPage struct {
	Sessions []struct {
		SessionID string `json:"sessionId"`
		UpdatedAt string `json:"updatedAt"`
	} `json:"sessions"`
	Next string `json:"next"`
}

// sessionIDsUpdatedSince walks the light list, newest update first, until a
// row is older than since or the list ends.
func (c *Client) sessionIDsUpdatedSince(ctx context.Context, since time.Time) ([]string, error) {
	var ids []string
	before := ""
	for {
		query := url.Values{"limit": {strconv.Itoa(sessionSummaryPageSize)}}
		if before != "" {
			query.Set("before", before)
		}
		var page sessionSummaryPage
		if _, err := c.do(ctx, "GET", "/sessions/summary?"+query.Encode(), nil, &page); err != nil {
			return nil, err
		}
		for _, row := range page.Sessions {
			updatedAt, err := time.Parse(time.RFC3339Nano, row.UpdatedAt)
			if err != nil {
				return nil, fmt.Errorf("bridge /sessions/summary: session %s updatedAt %q: %w", row.SessionID, row.UpdatedAt, err)
			}
			if updatedAt.Before(since) {
				return ids, nil
			}
			ids = append(ids, row.SessionID)
		}
		if page.Next == "" || len(page.Sessions) == 0 {
			return ids, nil
		}
		before = page.Next
	}
}

// unfinishedStates is every state the bridge records that Terminal does not
// count as finished.
func unfinishedStates() []string {
	var states []string
	for _, state := range msg.AllSessionStates() {
		if !(Session{State: string(state)}).Terminal() {
			states = append(states, string(state))
		}
	}
	return states
}

func (c *Client) unfinishedSessions(ctx context.Context) ([]Session, error) {
	states := unfinishedStates()
	results := make([][]Session, len(states))
	errs := make([]error, len(states))
	var wait sync.WaitGroup
	for i, state := range states {
		wait.Add(1)
		go func() {
			defer wait.Done()
			_, errs[i] = c.do(ctx, "GET", "/sessions?state="+url.QueryEscape(state), nil, &results[i])
		}()
	}
	wait.Wait()
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	var out []Session
	for _, sessions := range results {
		out = append(out, sessions...)
	}
	return out, nil
}

// readSessions reads each session in full, a bounded number at once.
func (c *Client) readSessions(ctx context.Context, sessionIDs []string) ([]Session, error) {
	results := make([]Session, len(sessionIDs))
	found := make([]bool, len(sessionIDs))
	errs := make([]error, len(sessionIDs))
	slots := make(chan struct{}, fullSessionReadsAtOnce)
	var wait sync.WaitGroup
	for i, sessionID := range sessionIDs {
		wait.Add(1)
		slots <- struct{}{}
		go func() {
			defer func() { <-slots; wait.Done() }()
			session, err := c.Session(ctx, sessionID)
			switch {
			case errors.Is(err, ErrSessionNotFound):
			case err != nil:
				errs[i] = err
			default:
				results[i], found[i] = session, true
			}
		}()
	}
	wait.Wait()
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	out := make([]Session, 0, len(sessionIDs))
	for i := range results {
		if found[i] {
			out = append(out, results[i])
		}
	}
	return out, nil
}

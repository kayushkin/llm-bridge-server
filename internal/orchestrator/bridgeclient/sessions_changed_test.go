package bridgeclient

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// stubBridge answers the three routes SessionsChangedSince reads. summaryPages
// are served in order, each pointing at the next by its cursor; byState is
// what GET /sessions?state= answers; full is what GET /sessions/{id} answers,
// and an id missing from it is a 404.
type stubBridge struct {
	mu           sync.Mutex
	summaryPages [][]map[string]string
	byState      map[string][]Session
	full         map[string]Session
	failSession  string
	stateAsked   []string
	fullRead     []string
	pagesServed  int
}

func (b *stubBridge) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b.mu.Lock()
	defer b.mu.Unlock()
	switch {
	case r.URL.Path == "/sessions/summary":
		page := 0
		if before := r.URL.Query().Get("before"); before != "" {
			page = int(before[len("page-")] - '0')
		}
		b.pagesServed++
		next := ""
		if page+1 < len(b.summaryPages) {
			next = "page-" + string(rune('0'+page+1))
		}
		json.NewEncoder(w).Encode(map[string]any{"sessions": b.summaryPages[page], "next": next})
	case r.URL.Path == "/sessions":
		state := r.URL.Query().Get("state")
		b.stateAsked = append(b.stateAsked, state)
		sessions := b.byState[state]
		if sessions == nil {
			sessions = []Session{}
		}
		json.NewEncoder(w).Encode(sessions)
	case strings.HasPrefix(r.URL.Path, "/sessions/"):
		id := strings.TrimPrefix(r.URL.Path, "/sessions/")
		b.fullRead = append(b.fullRead, id)
		if id == b.failSession {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		session, ok := b.full[id]
		if !ok {
			http.Error(w, "session not found", http.StatusNotFound)
			return
		}
		json.NewEncoder(w).Encode(session)
	default:
		http.NotFound(w, r)
	}
}

func row(id, updatedAt string) map[string]string {
	return map[string]string{"sessionId": id, "updatedAt": updatedAt}
}

func sessionIDs(sessions []Session) []string {
	var ids []string
	for _, session := range sessions {
		ids = append(ids, session.SessionID)
	}
	sort.Strings(ids)
	return ids
}

func TestSessionsChangedSinceReadsTheWindowAndEveryUnfinishedSessionAndNothingElse(t *testing.T) {
	since := time.Date(2026, 11, 7, 12, 0, 0, 0, time.UTC)
	stub := &stubBridge{
		summaryPages: [][]map[string]string{
			// Both offsets the bridge writes, as it did on 2026-11-07.
			{row("br_new_idle", "2026-11-07T19:57:27Z"), row("br_running", "2026-11-07T11:30:00-08:00")},
			{row("br_deleted", "2026-11-07T12:00:00Z"), row("br_old_idle", "2026-11-07T11:59:59Z")},
			{row("br_never_asked_for", "2026-11-06T00:00:00Z")},
		},
		byState: map[string][]Session{
			"running":       {{SessionID: "br_running", State: "running"}},
			"awaiting_user": {{SessionID: "br_waiting_since_may", State: "awaiting_user"}},
		},
		full: map[string]Session{
			"br_new_idle": {SessionID: "br_new_idle", State: "idle"},
			"br_old_idle": {SessionID: "br_old_idle", State: "idle"},
		},
	}
	server := httptest.NewServer(stub)
	defer server.Close()

	sessions, err := New(server.URL, server.Client()).SessionsChangedSince(context.Background(), since)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(sessionIDs(sessions), " ")
	if want := "br_new_idle br_running br_waiting_since_may"; got != want {
		t.Errorf("sessions = %s, want %s", got, want)
	}
	if stub.pagesServed != 2 {
		t.Errorf("served %d light-list pages, want 2: the walk stops at the first row older than the window", stub.pagesServed)
	}
	sort.Strings(stub.fullRead)
	if got := strings.Join(stub.fullRead, " "); got != "br_deleted br_new_idle" {
		t.Errorf("read in full %s, want br_deleted br_new_idle: a session the state reads returned is not read again", got)
	}
	asked := map[string]bool{}
	for _, state := range stub.stateAsked {
		asked[state] = true
	}
	for _, state := range []string{"running", "tool_running", "awaiting_user", "background_tasks_running", "model_generating", "starting"} {
		if !asked[state] {
			t.Errorf("never asked for sessions in unfinished state %q", state)
		}
	}
	for _, state := range []string{"idle", "completed", "error", "aborted"} {
		if asked[state] {
			t.Errorf("asked for sessions in finished state %q", state)
		}
	}
}

func TestSessionsChangedSinceFailsWhenAFullReadFails(t *testing.T) {
	stub := &stubBridge{
		summaryPages: [][]map[string]string{{row("br_broken", "2026-11-07T19:57:27Z")}},
		failSession:  "br_broken",
	}
	server := httptest.NewServer(stub)
	defer server.Close()
	if _, err := New(server.URL, server.Client()).SessionsChangedSince(context.Background(), time.Date(2026, 11, 7, 0, 0, 0, 0, time.UTC)); err == nil {
		t.Fatal("a 500 on one session read returned no error")
	}
}

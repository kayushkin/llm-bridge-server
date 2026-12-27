package server

import (
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

// The starting mark decides which transcript entries the watcher treats as a
// terminal run. Too early and the dash shows the bridge's own turns twice; too
// late and the terminal turn never appears.

func TestExternalActivityStartingMark(t *testing.T) {
	srv, st := testServer(t)
	watcherStarted := time.Date(2026, 10, 20, 16, 0, 0, 0, time.UTC)

	if err := st.CreateSession(&store.Session{SessionID: "br_none", Harness: "claude_code", State: "idle"}); err != nil {
		t.Fatal(err)
	}
	if got, err := srv.sessions.ExternalActivityStartingMark("br_none", watcherStarted); err != nil || !got.Equal(watcherStarted) {
		t.Fatalf("no mark and no events: got %s (%v), want when the watcher started", got, err)
	}

	if err := st.CreateSession(&store.Session{SessionID: "br_events", Harness: "claude_code", State: "idle"}); err != nil {
		t.Fatal(err)
	}
	storeTestEvent(t, st, "br_events", []byte(`{"type":"result"}`))
	last, err := testSessionEventsOf(t, st).LastActivityAt("br_events")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := srv.sessions.ExternalActivityStartingMark("br_events", watcherStarted); err != nil || !got.Equal(last.Add(time.Second)) {
		t.Fatalf("events but no mark: got %s (%v), want the last event's second rounded up, %s", got, err, last.Add(time.Second))
	}

	mark := time.Date(2026, 10, 20, 15, 30, 0, 123, time.UTC)
	if err := st.AdvanceExternalActivityMark("br_events", mark); err != nil {
		t.Fatal(err)
	}
	if got, err := srv.sessions.ExternalActivityStartingMark("br_events", watcherStarted); err != nil || !got.Equal(mark) {
		t.Fatalf("with a mark: got %s (%v), want the mark %s", got, err, mark)
	}
}

// A run outside the bridge has no other reporter than its transcript, so each
// line written after the mark is stored and moves the session's state, and the
// mark follows so that the next pass stores nothing twice.
func TestTranscriptOfARunOutsideTheBridgeIsNewsOfIt(t *testing.T) {
	srv, st := testServer(t)
	mark := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	transcript := []msg.Event{
		{Type: msg.EventUserMessage, Harness: msg.HarnessClaudeCode, Timestamp: mark.Add(-time.Minute), Result: &msg.ResultEvent{Text: "written before the mark"}},
		{Type: msg.EventUserMessage, Harness: msg.HarnessClaudeCode, Timestamp: mark.Add(time.Second), Result: &msg.ResultEvent{Text: "count the files"}},
		{Type: msg.EventResult, Harness: msg.HarnessClaudeCode, Timestamp: mark.Add(2 * time.Second), Result: &msg.ResultEvent{Text: "there are four"}},
	}
	if err := st.CreateSession(&store.Session{SessionID: "br_outside", Harness: "claude_code", State: string(msg.SessionRunning)}); err != nil {
		t.Fatal(err)
	}
	stored, err := srv.sessions.StoreTranscriptEventsAfterMark("br_outside", transcript, mark)
	if err != nil || stored != 2 {
		t.Fatalf("stored %d events (%v), want the 2 written after the mark", stored, err)
	}
	row, err := st.GetSession("br_outside")
	if err != nil || row.State != string(msg.SessionIdle) {
		t.Fatalf("state = %+v (%v), want idle after its turn ended", row, err)
	}
	if got, err := srv.sessions.ExternalActivityStartingMark("br_outside", time.Time{}); err != nil || !got.Equal(mark.Add(2*time.Second)) {
		t.Fatalf("mark = %s (%v), want the newest stored event's time", got, err)
	}
}

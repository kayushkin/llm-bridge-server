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

// A subagent's transcript is read off disk while its parent's process runs,
// because the harness's own stream leaves much of a background subagent's
// work out. The parent reports what state the subagent is in, so those lines
// are stored as a record. Read as news, every assistant message in the
// transcript ended a turn, and a working subagent read idle between them.

func TestTranscriptOfASubagentItsParentReportsOnMovesNoState(t *testing.T) {
	srv, st := testServer(t)
	mark := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	transcript := func() []msg.Event {
		return []msg.Event{
			{Type: msg.EventUserMessage, Harness: msg.HarnessClaudeCode, Timestamp: mark.Add(-time.Minute), Result: &msg.ResultEvent{Text: "written before the mark"}},
			{Type: msg.EventUserMessage, Harness: msg.HarnessClaudeCode, Timestamp: mark.Add(time.Second), Result: &msg.ResultEvent{Text: "count the files"}},
			{Type: msg.EventResult, Harness: msg.HarnessClaudeCode, Timestamp: mark.Add(2 * time.Second), Result: &msg.ResultEvent{Text: "there are four"}},
		}
	}
	createSubagent := func(id string) {
		t.Helper()
		if err := st.CreateSession(&store.Session{
			SessionID: id, Harness: "claude_code", State: string(msg.SessionRunning),
			ManagerSessionID: "br_parent", ControlledBy: msg.ControlledByHarness, Purpose: "subagent",
		}); err != nil {
			t.Fatal(err)
		}
	}
	stateOf := func(id string) string {
		t.Helper()
		row, err := st.GetSession(id)
		if err != nil {
			t.Fatal(err)
		}
		return row.State
	}
	if err := st.CreateSession(&store.Session{SessionID: "br_parent", Harness: "claude_code", State: string(msg.SessionRunning)}); err != nil {
		t.Fatal(err)
	}

	createSubagent("br_reported_by_parent")
	stored, err := srv.sessions.StoreTranscriptEventsAfterMark("br_reported_by_parent", transcript(), mark, true)
	if err != nil || stored != 2 {
		t.Fatalf("stored %d events (%v), want the 2 written after the mark", stored, err)
	}
	if got := stateOf("br_reported_by_parent"); got != string(msg.SessionRunning) {
		t.Fatalf("state = %q after its transcript was read, want running: its parent's process reports its state", got)
	}
	if got, err := srv.sessions.ExternalActivityStartingMark("br_reported_by_parent", time.Time{}); err != nil || !got.Equal(mark.Add(2*time.Second)) {
		t.Fatalf("mark = %s (%v), want the newest stored event's time, so the next pass stores nothing twice", got, err)
	}
	events, err := testSessionEventsOf(t, st).ListEventsSinceID("br_reported_by_parent", 0)
	if err != nil || len(events) != 2 {
		t.Fatalf("the session holds %d events (%v), want the 2 transcript lines and no state events", len(events), err)
	}

	createSubagent("br_run_outside_the_bridge")
	if _, err := srv.sessions.StoreTranscriptEventsAfterMark("br_run_outside_the_bridge", transcript(), mark, false); err != nil {
		t.Fatal(err)
	}
	if got := stateOf("br_run_outside_the_bridge"); got != string(msg.SessionIdle) {
		t.Fatalf("state = %q after the transcript of a run outside the bridge, want idle: its transcript is the only news of it", got)
	}
}

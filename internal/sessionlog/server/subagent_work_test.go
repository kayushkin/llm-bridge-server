package server

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge/msg"
)

func TestAPageNamesTheSubagentWhoseWorkAnEntryIs(t *testing.T) {
	srv, s := newTestServer(t)
	started := func(sessionID, call, subagentSessionID string) {
		ingestJSON(t, s, sessionID, "system", map[string]any{"turn_id": "turn-0", "system": map[string]any{
			"subtype": "task_started", "task_id": "task-a", "tool_use_id": call, "subagent_session_id": subagentSessionID}})
	}
	said := func(sessionID, message, call string) int64 {
		return ingestJSON(t, s, sessionID, "block", map[string]any{"turn_id": "turn-0", "message_id": message, "harness_parent_id": call,
			"block": map[string]any{"block": map[string]any{"type": "text", "text_block": map[string]any{"text": "from " + message}}}})
	}
	seedPrompts(t, s, "parent", 0)
	started("parent", "call-first", "helper")
	started("parent", "call-again", "helper") // sent another message: the same subagent, under a second call
	own := said("parent", "own", "")
	misplaced := said("parent", "misplaced", "call-first")
	unknown := said("parent", "unknown", "call-nobody-announced")
	seedPrompts(t, s, "helper", 0)
	inItsOwnSession := said("helper", "itself", "call-first")

	page := boundedPage(t, srv, "parent", pageBounds{turns: 30})
	for event, want := range map[int64]string{own: "", misplaced: "helper", unknown: ""} {
		if got := entryByEventID(t, page, event).WorkOfSessionID; got != want {
			t.Errorf("event %d is the work of %q, want %q", event, got, want)
		}
	}
	page = boundedPage(t, srv, "helper", pageBounds{turns: 30})
	if got := entryByEventID(t, page, inItsOwnSession).WorkOfSessionID; got != "" {
		t.Errorf("a subagent's own entry is the work of %q, want no session named", got)
	}
}

func TestAMessageTheHarnessWroteSaysSo(t *testing.T) {
	base := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	message := func(id int64, ev msg.Event) storeRow {
		ev.Type, ev.TurnID, ev.Timestamp, ev.Result = msg.EventUserMessage, "t", base.Add(time.Duration(id)*time.Second), &msg.ResultEvent{Text: "message " + itoa(id)}
		return storeRow{id: id, ev: ev}
	}
	m := buildTurnModel("sess", mkRows(t, []storeRow{
		message(1, msg.Event{WrittenByHarness: true}),
		// Recorded before the field: only Claude Code's own line says it.
		message(2, msg.Event{HarnessParentID: "call", Raw: json.RawMessage(`{"type":"user","isSynthetic":true}`)}),
		message(3, msg.Event{HarnessParentID: "call", Raw: json.RawMessage(`{"type":"user"}`)}),
		message(4, msg.Event{}),
	}), false)
	for id, want := range map[int64]bool{1: true, 2: true, 3: false, 4: false} {
		if got := entryByEventID(t, m, id).WrittenByHarness; got != want {
			t.Errorf("message %d: writtenByHarness = %v, want %v", id, got, want)
		}
	}
}

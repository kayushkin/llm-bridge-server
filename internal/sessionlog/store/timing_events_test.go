package store

import (
	"strings"
	"testing"
	"time"
)

func TestTimingEventsReadOnlyTheFieldsThatTimeAStep(t *testing.T) {
	s := newTestStore(t)
	const session = "br_timing"

	addEvent(t, s, session, "session_status", map[string]any{"status": map[string]any{"state": "model_generating", "reason": "turn_started"}})
	addEvent(t, s, session, "tool_call", map[string]any{"tool_call": map[string]any{"tool_id": "toolu_1", "name": "Bash",
		"input": map[string]any{"command": "go test ./...", "description": "Run the tests", "run_in_background": true, "timeout": 600000}}})
	addEvent(t, s, session, "session_status", map[string]any{"status": map[string]any{"state": "tool_running", "reason": "tool_called",
		"tools": []map[string]any{{"tool_id": "toolu_1", "name": "Bash"}, {"tool_id": "toolu_2", "name": "Read"}},
		"subagents": []map[string]any{{"task_id": "task_a", "task_type": "local_bash"}}}})
	addEvent(t, s, session, "tool_result", map[string]any{"tool_result": map[string]any{"tool_id": "toolu_1", "output": strings.Repeat("output ", 1000)}})
	addEvent(t, s, session, "tool_call", map[string]any{"tool_call": map[string]any{"tool_id": "call_text", "name": "custom", "input": "a bare string"}})
	addEvent(t, s, session, "tool_call", map[string]any{"tool_call": map[string]any{"tool_id": "toolu_long", "name": "Bash",
		"input": map[string]any{"command": strings.Repeat("x", 5000)}}})
	addEvent(t, s, session, "user_message", map[string]any{"result": map[string]any{"text": "<task-notification>\n<task-id>task_a</task-id>\n" +
		"<tool-use-id>toolu_1</tool-use-id>\n<status>completed</status>\n<summary>a long\nsummary</summary>\n</task-notification>"}})
	addEvent(t, s, session, "user_message", map[string]any{"result": map[string]any{"text": "An ordinary message."}})
	addEvent(t, s, "br_other", "session_status", map[string]any{"status": map[string]any{"state": "idle"}})

	events, err := s.TimingEvents(session)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 8 {
		t.Fatalf("%d events, want the session's 8", len(events))
	}
	for index := 1; index < len(events); index++ {
		if events[index].ID <= events[index-1].ID || events[index].CreatedAt.IsZero() {
			t.Fatalf("events out of order or untimed: %+v", events)
		}
	}
	if first := events[0]; first.State != "model_generating" || first.Reason != "turn_started" || len(first.ToolIDsInFlight) != 0 {
		t.Fatalf("first status %+v", first)
	}
	call := events[1]
	if call.ToolID != "toolu_1" || call.ToolName != "Bash" || call.Command != "go test ./..." || call.Description != "Run the tests" ||
		!call.RunInBackground || call.TimeoutMilliseconds != 600000 {
		t.Fatalf("tool call %+v", call)
	}
	status := events[2]
	if strings.Join(status.ToolIDsInFlight, ",") != "toolu_1,toolu_2" || strings.Join(status.TaskIDsInFlight, ",") != "task_a" {
		t.Fatalf("in flight %+v", status)
	}
	if result := events[3]; result.Type != "tool_result" || result.Command != "" || result.ToolID != "" {
		t.Fatalf("a tool result gives only its id, type and time: %+v", result)
	}
	if bare := events[4]; bare.ToolID != "call_text" || bare.Command != "" {
		t.Fatalf("a call whose input is not an object: %+v", bare)
	}
	if long := events[5]; len(long.Command) != timingCommandCharacters {
		t.Fatalf("a long command is cut to %d characters, got %d", timingCommandCharacters, len(long.Command))
	}
	notification := events[6].TaskNotifications
	if !strings.Contains(notification, "<tool-use-id>toolu_1</tool-use-id>") || !strings.Contains(notification, "<status>completed</status>") || strings.Contains(notification, "summary") {
		t.Fatalf("notification %q: its ids and status, without the summary", notification)
	}
	if events[7].TaskNotifications != "" {
		t.Fatalf("an ordinary message carries no notification: %q", events[7].TaskNotifications)
	}

	active, err := s.SessionsActiveSince(time.Now().Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(active) != 0 {
		t.Fatalf("addEvent writes no sessions row, so none is active: %+v", active)
	}
}

func TestSessionsActiveSinceAnswersNewestFirst(t *testing.T) {
	s := newTestStore(t)
	now := time.Now().UTC().Truncate(time.Second)
	for _, row := range []struct {
		sessionID  string
		lastActive time.Time
	}{{"br_old", now.Add(-48 * time.Hour)}, {"br_recent", now.Add(-time.Hour)}, {"br_newest", now.Add(-time.Minute)}} {
		if _, err := s.writer.Exec(`INSERT INTO sessions (session_id, last_active) VALUES ($1, $2)`, row.sessionID, row.lastActive); err != nil {
			t.Fatal(err)
		}
	}
	active, err := s.SessionsActiveSince(now.Add(-24 * time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(active) != 2 || active[0].SessionID != "br_newest" || active[1].SessionID != "br_recent" || !active[1].LastActive.Equal(now.Add(-time.Hour)) {
		t.Fatalf("active %+v", active)
	}
}

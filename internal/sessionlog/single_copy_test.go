package sessionlog

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	sessionlogstore "github.com/kayushkin/llm-bridge-server/internal/sessionlog/store"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge-server/internal/store/storetest"
	"github.com/kayushkin/llm-bridge/msg"
)

// newStores is a bridge core store and the session log as the only copy,
// in one test database, as a server opens them.
func newStores(t *testing.T) (*store.Store, *SingleCopy, *storetest.Database) {
	t.Helper()
	database := storetest.NewDatabase(t)
	bridge := database.OpenStore()
	singleCopy, err := OpenSingleCopy(context.Background(), bridge, database.OpenSessionLog(false))
	if err != nil {
		t.Fatal(err)
	}
	return bridge, singleCopy, database
}

func createSession(t *testing.T, st *store.Store, sessionID string) {
	t.Helper()
	if err := st.CreateSession(&store.Session{SessionID: sessionID, Harness: msg.HarnessClaudeCode, State: string(msg.SessionIdle)}); err != nil {
		t.Fatal(err)
	}
}

func recordOf(sessionID string, ev *msg.Event) store.SessionEventRecord {
	ev.BridgeSessionID = sessionID
	data, err := json.Marshal(ev)
	if err != nil {
		panic(err)
	}
	record := store.SessionEventRecord{SessionID: sessionID, Type: string(ev.Type), MessageID: ev.MessageID, HarnessMessageID: ev.HarnessMessageID, Data: data, Event: ev}
	switch {
	case ev.ToolCall != nil:
		record.ToolUseID = ev.ToolCall.ToolID
		record.ToolName = ev.ToolCall.Name
	case ev.ToolResult != nil:
		record.ToolUseID = ev.ToolResult.ToolID
	}
	return record
}

// parityStep is one write both stores are given.
type parityStep struct {
	event  *msg.Event
	status bool
}

// parityConversation is a made-up session that touches every reader: two
// turns, a user message stored twice under one turn id, message ids, tools,
// a ScheduleWakeup call and its result, background tasks, statuses, and a
// turn left open.
func parityConversation() []parityStep {
	at := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	status := func(state msg.SessionState) parityStep {
		return parityStep{status: true, event: &msg.Event{Type: msg.EventSessionStatus, Harness: msg.HarnessClaudeCode, Timestamp: at,
			Status: &msg.SessionStatus{State: state, Reason: msg.ReasonStartupReconcile, ChangedAt: at}}}
	}
	event := func(ev msg.Event) parityStep {
		ev.Harness = msg.HarnessClaudeCode
		ev.Timestamp = at
		return parityStep{event: &ev}
	}
	wakeupResult, _ := json.Marshal(map[string]any{"tool_use_result": map[string]any{"scheduledFor": at.Add(time.Hour).UnixMilli()}})
	return []parityStep{
		event(msg.Event{Type: msg.EventUserMessage, TurnID: "turn-1", Result: &msg.ResultEvent{Text: "first request"}}),
		status(msg.SessionModelGenerating),
		event(msg.Event{Type: msg.EventBlock, TurnID: "turn-1", MessageID: "message-1", HarnessMessageID: "harness-1",
			Block: &msg.BlockEvent{Block: &msg.ContentBlock{Type: msg.BlockText, Text: &msg.TextBlock{Text: "first answer"}}}}),
		event(msg.Event{Type: msg.EventToolCall, TurnID: "turn-1", MessageID: "message-1", HarnessMessageID: "harness-1",
			ToolCall: &msg.ToolCallEvent{ToolID: "tool-1", Name: store.ClaudeCodeScheduleWakeupToolName, Input: json.RawMessage(`{"prompt":"wake up"}`)}}),
		event(msg.Event{Type: msg.EventToolResult, TurnID: "turn-1", MessageID: "message-1", HarnessMessageID: "harness-1",
			ToolResult: &msg.ToolResultEvent{ToolID: "tool-1", Name: store.ClaudeCodeScheduleWakeupToolName, Output: "scheduled"}, Raw: wakeupResult}),
		event(msg.Event{Type: msg.EventSystem, TurnID: "turn-1",
			System: &msg.SystemEvent{Subtype: msg.SystemSubtypeBackgroundTasksChanged, BackgroundTasks: []msg.BackgroundTask{{TaskID: "task-1", Description: "made up"}}}}),
		event(msg.Event{Type: msg.EventResult, TurnID: "turn-1", MessageID: "message-1", Result: &msg.ResultEvent{Text: "done"}}),
		status(msg.SessionIdle),
		event(msg.Event{Type: msg.EventUserMessage, TurnID: "turn-2", Result: &msg.ResultEvent{Text: "second request"}}),
		event(msg.Event{Type: msg.EventUserMessage, TurnID: "turn-2", Result: &msg.ResultEvent{Text: "second request"}}),
		event(msg.Event{Type: msg.EventBlock, TurnID: "turn-2", MessageID: "message-2", HarnessMessageID: "harness-2",
			Block: &msg.BlockEvent{Block: &msg.ContentBlock{Type: msg.BlockText, Text: &msg.TextBlock{Text: "   "}}}}),
		event(msg.Event{Type: msg.EventToolCall, TurnID: "turn-2", MessageID: "message-2", HarnessMessageID: "harness-2",
			ToolCall: &msg.ToolCallEvent{ToolID: "tool-2", Name: "Bash", Input: json.RawMessage(`{"command":"true"}`)}}),
		event(msg.Event{Type: msg.EventBlock, TurnID: "turn-2", MessageID: "message-2", HarnessMessageID: "harness-2",
			Block: &msg.BlockEvent{Block: &msg.ContentBlock{Type: msg.BlockText, Text: &msg.TextBlock{Text: "second answer so far"}}}}),
		status(msg.SessionToolRunning),
	}
}

// writeConversation writes the steps through one store and answers the id
// of each.
func writeConversation(t *testing.T, events Store, sessionID string, steps []parityStep) []int64 {
	t.Helper()
	ids := make([]int64, len(steps))
	for i, step := range steps {
		ev := *step.event
		if step.status {
			status := *ev.Status
			ev.Status = &status
			ev.BridgeSessionID = sessionID
			id, err := events.WriteSessionStatus(sessionID, &ev)
			if err != nil {
				t.Fatalf("step %d: %v", i, err)
			}
			ids[i] = id
			continue
		}
		id, err := events.StoreSessionEvent(recordOf(sessionID, &ev))
		if err != nil {
			t.Fatalf("step %d: %v", i, err)
		}
		ids[i] = id
	}
	return ids
}

// positionsOf turns event ids into step positions, so two stores' answers
// compare whatever ids each handed out. A status's as_of is an id too.
func positionsOf(t *testing.T, ids []int64, events []store.EventWithID) []string {
	t.Helper()
	position := map[int64]int{}
	for i, id := range ids {
		position[id] = i
	}
	out := make([]string, len(events))
	for i, event := range events {
		var ev msg.Event
		if err := json.Unmarshal(event.Data, &ev); err != nil {
			t.Fatal(err)
		}
		if ev.Status != nil {
			ev.Status.AsOf = int64(position[ev.Status.AsOf])
		}
		normalized, _ := json.Marshal(ev)
		out[i] = string(rune('0'+position[int64(event.RowID)])) + " " + string(normalized)
	}
	return out
}

// positionsOf turns event ids into step positions, so an answer compares
// whatever ids the store handed out. A status's as_of is an id too.
func positionsOfEvents(t *testing.T, ids []int64, events []store.EventWithID) []int {
	t.Helper()
	position := map[int64]int{}
	for i, id := range ids {
		position[id] = i
	}
	out := make([]int, len(events))
	for i, event := range events {
		found, ok := position[int64(event.RowID)]
		if !ok {
			t.Fatalf("event %d is none of the conversation's", event.RowID)
		}
		out[i] = found
	}
	return out
}

// TestSingleCopyReadersAnswerWhatTheConversationHolds writes one
// conversation and holds every reader to what it holds.
func TestSingleCopyReadersAnswerWhatTheConversationHolds(t *testing.T) {
	const sessionID = "br_parity"
	bridge, single, _ := newStores(t)
	createSession(t, bridge, sessionID)
	steps := parityConversation()
	ids := writeConversation(t, single, sessionID, steps)
	last := len(steps) - 1

	heads, err := single.MaxEventRowIDs([]string{sessionID, "br_no_events"})
	if err != nil || len(heads) != 2 || heads[sessionID] != ids[last] || heads["br_no_events"] != 0 {
		t.Errorf("stream heads %v, %v; want %s at %d and br_no_events at 0", heads, err, sessionID, ids[last])
	}
	if head, err := single.MaxEventRowID(sessionID); err != nil || head != ids[last] {
		t.Errorf("stream head %d, %v; want the last id written, %d", head, err, ids[last])
	}

	same := func(what string, got, want any) {
		t.Helper()
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s:\ngot  %#v\nwant %#v", what, got, want)
		}
	}
	for _, after := range []int{0, 3, 8, last} {
		events, err := single.ListEventsSinceID(sessionID, int(ids[after]))
		if err != nil {
			t.Fatal(err)
		}
		want := []int{}
		for position := after + 1; position <= last; position++ {
			want = append(want, position)
		}
		same("events after step", positionsOfEvents(t, ids, events), want)
	}
	// After the last user message (step 9): everything but user messages.
	turn, err := single.ListCurrentTurnEventsWithIDs(sessionID)
	if err != nil {
		t.Fatal(err)
	}
	same("current turn", positionsOfEvents(t, ids, turn), []int{10, 11, 12, 13})

	harnessIDs, err := single.HarnessToBridgeMap(sessionID)
	if err != nil {
		t.Fatal(err)
	}
	same("harness to bridge message ids", harnessIDs, map[string]string{"harness-1": "message-1", "harness-2": "message-2"})
	toolUses, err := single.ToolUseToMessageMap(sessionID)
	if err != nil {
		t.Fatal(err)
	}
	same("tool use message ids", toolUses, map[string]store.ToolUseBinding{
		"tool-1": {BridgeMessageID: "message-1", HarnessMessageID: "harness-1"},
		"tool-2": {BridgeMessageID: "message-2", HarnessMessageID: "harness-2"},
	})
	turns, err := single.CountUserTurns(sessionID)
	same("user turns", []any{turns, err}, []any{2, error(nil)})
	first, err := single.FirstUserMessage(sessionID)
	same("first user message", []any{first, err}, []any{"first request", error(nil)})
	tasks, err := single.LastReportedBackgroundTasks(sessionID)
	same("background tasks", []any{tasks, err}, []any{[]msg.BackgroundTask{{TaskID: "task-1", Description: "made up"}}, error(nil)})
	userMessage, texts, err := single.CurrentTurnText(sessionID)
	same("current turn text", []any{userMessage, texts, err}, []any{"second request", []string{"second answer so far"}, error(nil)})
	wakeup, err := single.LatestScheduledWakeup(sessionID, time.Now().Add(-time.Hour))
	if err != nil || wakeup == nil || wakeup.Prompt != "wake up" || wakeup.ToolID != "tool-1" ||
		!wakeup.DueAt.Equal(time.Date(2026, 11, 25, 13, 0, 0, 0, time.UTC)) {
		t.Errorf("wakeup %+v, %v; want tool-1's, due at 13:00", wakeup, err)
	}
	if wakeup, err := single.LatestScheduledWakeup(sessionID, time.Now().Add(time.Hour)); err != nil || wakeup != nil {
		t.Errorf("a wakeup called before the window: %+v, %v; want none", wakeup, err)
	}
	if since, err := single.UserMessageLoggedSince(sessionID, time.Now().Add(-time.Hour)); err != nil || !since {
		t.Errorf("a user message in the last hour: %v, %v; want one", since, err)
	}
	if since, err := single.UserMessageLoggedSince(sessionID, time.Now().Add(time.Hour)); err != nil || since {
		t.Errorf("a user message from an hour on: %v, %v; want none", since, err)
	}
	if activity, err := single.LastActivityAt("br_no_events"); err != nil || !activity.IsZero() {
		t.Errorf("a session with no events was last active at %v, %v; want the zero time", activity, err)
	}
	if activity, err := single.LastActivityAt(sessionID); err != nil || time.Since(activity) > time.Minute || time.Since(activity) < -time.Minute {
		t.Errorf("last activity %v, %v; want about now", activity, err)
	}

	row, err := bridge.GetSession(sessionID)
	if err != nil {
		t.Fatal(err)
	}
	if row.State != string(msg.SessionToolRunning) || row.Status.AsOf != ids[last] {
		t.Errorf("session row %q as of %d; want tool_running as of %d", row.State, row.Status.AsOf, ids[last])
	}

	reconciled, err := single.ReconcileSessions(msg.ActiveSessionStates()...)
	if err != nil {
		t.Fatal(err)
	}
	if len(reconciled) != 1 || reconciled[0].Status.Status.State != msg.SessionIdle {
		t.Fatalf("reconcile: %+v; want the one session made idle", reconciled)
	}
	row, err = bridge.GetSession(sessionID)
	if err != nil {
		t.Fatal(err)
	}
	head, _ := single.MaxEventRowID(sessionID)
	if row.State != string(msg.SessionIdle) || row.Status.AsOf != head || reconciled[0].Status.Status.AsOf != head {
		t.Errorf("after reconcile the row is %q as of %d, the status as of %d; want idle as of the session's newest event %d",
			row.State, row.Status.AsOf, reconciled[0].Status.Status.AsOf, head)
	}
	if !row.UpdatedAt.Equal(reconciled[0].Session.UpdatedAt) {
		t.Errorf("reconcile moved updated_at from %v to %v; it is left as the row's last real change", reconciled[0].Session.UpdatedAt, row.UpdatedAt)
	}
}

// A harness that sends no text block streams each message as text deltas
// (Codex). The current turn's text is then each message's deltas joined in
// order, one text a message, placed where the message began; a message that
// was also sent as a block is read from the block alone; and a delta with no
// message id is left out, since it cannot be told from its neighbors. Until
// 2026-12-14 only blocks were read, so such a turn had no assistant text and
// its chat never got a brief.
func TestCurrentTurnTextJoinsAMessageThatWasOnlyStreamed(t *testing.T) {
	const sessionID = "br_streamed_turn"
	bridge, single, _ := newStores(t)
	createSession(t, bridge, sessionID)
	at := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	event := func(ev msg.Event) parityStep {
		ev.Harness = msg.HarnessCodex
		ev.Timestamp = at
		return parityStep{event: &ev}
	}
	textDelta := func(messageID, text string) parityStep {
		return event(msg.Event{Type: msg.EventStream, TurnID: "turn-2", MessageID: messageID,
			Stream: &msg.HarnessStream{MessageID: messageID, Delta: &msg.BlockDelta{Type: msg.DeltaText, Text: text}}})
	}
	textBlock := func(messageID, text string) parityStep {
		return event(msg.Event{Type: msg.EventBlock, TurnID: "turn-2", MessageID: messageID,
			Block: &msg.BlockEvent{Block: &msg.ContentBlock{Type: msg.BlockText, Text: &msg.TextBlock{Text: text}}}})
	}
	writeConversation(t, single, sessionID, []parityStep{
		event(msg.Event{Type: msg.EventUserMessage, TurnID: "turn-1", Result: &msg.ResultEvent{Text: "an earlier request"}}),
		{event: &msg.Event{Type: msg.EventStream, Harness: msg.HarnessCodex, Timestamp: at, TurnID: "turn-1", MessageID: "message-earlier",
			Stream: &msg.HarnessStream{MessageID: "message-earlier", Delta: &msg.BlockDelta{Type: msg.DeltaText, Text: "an earlier answer"}}}},
		event(msg.Event{Type: msg.EventUserMessage, TurnID: "turn-2", Result: &msg.ResultEvent{Text: "the request"}}),
		textDelta("message-1", "Looking at "),
		event(msg.Event{Type: msg.EventStream, TurnID: "turn-2", MessageID: "message-1",
			Stream: &msg.HarnessStream{MessageID: "message-1", Delta: &msg.BlockDelta{Type: msg.DeltaThinking, Thinking: "a thought, not prose"}}}),
		textDelta("message-1", "the file."),
		event(msg.Event{Type: msg.EventToolCall, TurnID: "turn-2", MessageID: "message-tool",
			ToolCall: &msg.ToolCallEvent{ToolID: "tool-1", Name: "shell", Input: json.RawMessage(`{"command":"true"}`)}}),
		textDelta("message-2", "The answer "),
		textDelta("message-sent-both-ways", "streamed copy"),
		textDelta("message-2", "is 4."),
		textDelta("", "a delta of no message"),
		textBlock("message-sent-both-ways", "block copy"),
		textDelta("message-blank", "  \n"),
		textDelta("message-with-a-blank-block", "streamed beside a blank block"),
		textBlock("message-with-a-blank-block", "   "),
		event(msg.Event{Type: msg.EventResult, TurnID: "turn-2", MessageID: "message-2", Result: &msg.ResultEvent{Text: "The answer is 4."}}),
	})

	userMessage, texts, err := single.CurrentTurnText(sessionID)
	if err != nil {
		t.Fatal(err)
	}
	wantTexts := []string{"Looking at the file.", "The answer is 4.", "block copy", "streamed beside a blank block"}
	if userMessage != "the request" || !reflect.DeepEqual(texts, wantTexts) {
		t.Errorf("current turn text %q, %q; want %q, %q", userMessage, texts, "the request", wantTexts)
	}
}

func TestSingleCopyNumbersAboveTheArchivedEvents(t *testing.T) {
	database := storetest.NewDatabase(t)
	database.RecordArchivedEventNumbering(5_000_001)
	bridge := database.OpenStore()
	createSession(t, bridge, "br_numbering")
	sessionLog := database.OpenSessionLog(false)
	single, err := OpenSingleCopy(context.Background(), bridge, sessionLog)
	if err != nil {
		t.Fatal(err)
	}
	if single.Numbering().FirstEventID != 5_000_002 || single.Numbering().BridgeDatabaseHighestEventID != 5_000_001 {
		t.Fatalf("numbering %+v", single.Numbering())
	}
	ev := msg.Event{Type: msg.EventSystem}
	id, err := single.StoreSessionEvent(recordOf("br_numbering", &ev))
	if err != nil || id != 5_000_002 {
		t.Fatalf("first id %d, %v; want 5000002", id, err)
	}
	if !single.StreamCursorFromEarlierNumbering(5_000_001) || single.StreamCursorFromEarlierNumbering(id) || single.StreamCursorFromEarlierNumbering(0) {
		t.Error("a cursor below the first id is from the archived numbering, and only such a cursor")
	}

	// Opening again keeps the record and numbers on.
	again, err := OpenSingleCopy(context.Background(), bridge, sessionLog)
	if err != nil {
		t.Fatal(err)
	}
	if again.Numbering().FirstEventID != 5_000_002 {
		t.Errorf("reopened numbering %+v; want the first record kept", again.Numbering())
	}
	next, err := again.StoreSessionEvent(recordOf("br_numbering", &ev))
	if err != nil || next <= id {
		t.Errorf("next id %d, %v; want above %d", next, err, id)
	}
}

// A runner entry's event and its spawn's number commit together, and an
// entry written again under its key (a retry after a commit that was cut
// off) is found stored, not stored twice.
func TestARunnerEntryAndItsSpawnsNumberAreStoredTogether(t *testing.T) {
	bridge, single, _ := newStores(t)
	createSession(t, bridge, "br_runner")
	if err := bridge.RecordRunnerSpawn("br_runner", "spawn_made_up", "machine_made_up"); err != nil {
		t.Fatal(err)
	}
	ev := msg.Event{Type: msg.EventToolCall, ToolCall: &msg.ToolCallEvent{ToolID: "tool-1", Name: "Bash"}}
	record := recordOf("br_runner", &ev)

	id, err := single.StoreSessionEventAdvancingRunnerSpawn(record, "br_runner", "spawn_made_up", 1)
	if err != nil {
		t.Fatal(err)
	}
	spawn, _ := bridge.RunnerSpawnOfSession("br_runner")
	if spawn.LastSequence != 1 {
		t.Fatalf("spawn stored through %d; want 1", spawn.LastSequence)
	}

	again, err := single.StoreSessionEventAdvancingRunnerSpawn(record, "br_runner", "spawn_made_up", 1)
	if err != nil || again != id {
		t.Errorf("entry 1 written again: %d, %v; want the first write's %d", again, err, id)
	}
	events, err := single.ListEventsSinceID("br_runner", 0)
	if err != nil || len(events) != 1 {
		t.Fatalf("%d events, %v; want the entry stored once", len(events), err)
	}

	next, err := single.StoreSessionEventAdvancingRunnerSpawn(record, "br_runner", "spawn_made_up", 2)
	if err != nil || next <= id {
		t.Errorf("entry 2 stored as %d, %v", next, err)
	}
	spawn, _ = bridge.RunnerSpawnOfSession("br_runner")
	if spawn.LastSequence != 2 {
		t.Errorf("spawn stored through %d; want 2", spawn.LastSequence)
	}
}

func TestAStatusForASessionWithNoRowStoresNothing(t *testing.T) {
	_, single, _ := newStores(t)
	_, err := single.WriteSessionStatus("br_hook_only", &msg.Event{Type: msg.EventSessionStatus, Status: &msg.SessionStatus{State: msg.SessionIdle}})
	if !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("err %v; want sql.ErrNoRows", err)
	}
	events, err := single.ListEventsSinceID("br_hook_only", 0)
	if err != nil || len(events) != 0 {
		t.Errorf("%d events stored, %v; want none", len(events), err)
	}
	// The writer's connection is usable after the rolled-back transaction.
	ev := msg.Event{Type: msg.EventSystem}
	if _, err := single.StoreSessionEvent(recordOf("br_hook_only", &ev)); err != nil {
		t.Errorf("the next write failed: %v", err)
	}
}

// A status whose row cannot be written stores no event: the two are one
// transaction.
func TestAStatusWhoseRowWriteFailsStoresNoEvent(t *testing.T) {
	bridge, single, database := newStores(t)
	createSession(t, bridge, "br_refused")
	// Take away the session log's right to write the row.
	core := database.Database.Open(database.CoreModule())
	if _, err := core.Exec(`REVOKE UPDATE (state, status, updated_at) ON sessions FROM session_log_module`); err != nil {
		t.Fatal(err)
	}
	_, err := single.WriteSessionStatus("br_refused", &msg.Event{Type: msg.EventSessionStatus, Status: &msg.SessionStatus{State: msg.SessionModelGenerating}})
	if err == nil {
		t.Fatal("the status was written with the row write refused")
	}
	events, err := single.ListEventsSinceID("br_refused", 0)
	if err != nil || len(events) != 0 {
		t.Errorf("%d events stored, %v; want none", len(events), err)
	}
	row, _ := bridge.GetSession("br_refused")
	if row.State != string(msg.SessionIdle) {
		t.Errorf("row %q; want it left idle", row.State)
	}
}

// A harness subagent and a bridge-agent delegate are filed by the status write
// itself: into the Archive folder when the state is one a session ends in,
// back out when it is seen working again. No other session's folder moves
// with its state: not a chat or a herald, whatever started it, not a run with
// no manager, and not a run another service started under a manager.
func TestAStatusFilesAHarnessSubagentOrABridgeAgentDelegateByItsState(t *testing.T) {
	bridge, single, _ := newStores(t)
	create := func(session store.Session) {
		t.Helper()
		session.Harness = msg.HarnessClaudeCode
		session.State = string(msg.SessionModelGenerating)
		if err := bridge.CreateSession(&session); err != nil {
			t.Fatal(err)
		}
	}
	const bridgeAgentOrigin = "bridge-agent"
	create(store.Session{SessionID: "br_subagent", ControlledBy: msg.ControlledByHarness, FolderName: "Subagents"})
	create(store.Session{SessionID: "br_chat", Type: msg.SessionTypeInteractive, FolderName: "Work"})
	create(store.Session{SessionID: "br_archived_chat", Type: msg.SessionTypeInteractive, FolderName: store.ArchiveFolder})
	create(store.Session{SessionID: "br_delegate", ManagerSessionID: "br_chat", Type: msg.SessionTypeAutonomous, Origin: bridgeAgentOrigin, FolderName: "Runs"})
	create(store.Session{SessionID: "br_run_with_no_manager", Type: msg.SessionTypeAutonomous, Origin: bridgeAgentOrigin, FolderName: "Runs"})
	create(store.Session{SessionID: "br_worker_of_another_service", ManagerSessionID: "br_chat", Type: msg.SessionTypeAutonomous, Origin: "orchestrator", FolderName: "Runs"})
	create(store.Session{SessionID: "br_chat_under_a_manager", ManagerSessionID: "br_chat", Type: msg.SessionTypeInteractive, Origin: bridgeAgentOrigin, FolderName: "Runs"})
	create(store.Session{SessionID: "br_herald_under_a_manager", ManagerSessionID: "br_chat", Type: msg.SessionTypeHerald, Origin: bridgeAgentOrigin, FolderName: "Runs"})
	create(store.Session{SessionID: "br_archived_worker_of_another_service", ManagerSessionID: "br_chat", Type: msg.SessionTypeAutonomous, Origin: "orchestrator", FolderName: store.ArchiveFolder})

	folderAfter := func(sessionID string, state msg.SessionState) string {
		t.Helper()
		if _, err := single.WriteSessionStatus(sessionID, &msg.Event{Type: msg.EventSessionStatus,
			Status: &msg.SessionStatus{State: state, ChangedAt: time.Now()}}); err != nil {
			t.Fatalf("%s to %s: %v", sessionID, state, err)
		}
		row, err := bridge.GetSession(sessionID)
		if err != nil {
			t.Fatal(err)
		}
		if row.State != string(state) {
			t.Fatalf("%s reads %q after a %s status", sessionID, row.State, state)
		}
		return row.FolderName
	}

	steps := []struct {
		sessionID string
		state     msg.SessionState
		folder    string
		why       string
	}{
		{"br_subagent", msg.SessionToolRunning, "Subagents", "a working subagent keeps its folder"},
		{"br_subagent", msg.SessionIdle, "Subagents", "idle does not end a session"},
		{"br_subagent", msg.SessionCompleted, store.ArchiveFolder, "a subagent that completed is archived"},
		{"br_subagent", msg.SessionModelGenerating, "", "one seen working again leaves the archive"},
		{"br_subagent", msg.SessionIdle, "", "idle moves nothing"},
		{"br_subagent", msg.SessionError, store.ArchiveFolder, "a subagent that failed is archived"},
		{"br_subagent", msg.SessionAborted, store.ArchiveFolder, "one already archived stays"},
		{"br_chat", msg.SessionCompleted, "Work", "a chat's end files nothing"},
		{"br_chat", msg.SessionAborted, "Work", "a stopped chat keeps its folder"},
		{"br_archived_chat", msg.SessionModelGenerating, store.ArchiveFolder, "a chat is taken out of the archive by its reply, not by its state"},
		{"br_delegate", msg.SessionToolRunning, "Runs", "a working delegate keeps its folder"},
		{"br_delegate", msg.SessionIdle, "Runs", "a delegate whose turn ended may be sent to again"},
		{"br_delegate", msg.SessionAborted, store.ArchiveFolder, "a delegate that was stopped is archived"},
		{"br_delegate", msg.SessionModelGenerating, "", "one its manager sends to again leaves the archive"},
		{"br_delegate", msg.SessionAwaitingUser, "", "waiting on a person moves nothing"},
		{"br_delegate", msg.SessionCompleted, store.ArchiveFolder, "a delegate that completed is archived"},
		{"br_delegate", msg.SessionError, store.ArchiveFolder, "one already archived stays"},
		{"br_run_with_no_manager", msg.SessionCompleted, "Runs", "a run nobody manages is a row of its own"},
		{"br_worker_of_another_service", msg.SessionCompleted, "Runs", "another service's worker keeps its folder"},
		{"br_chat_under_a_manager", msg.SessionAborted, "Runs", "a chat keeps its folder, whatever started it"},
		{"br_herald_under_a_manager", msg.SessionCompleted, "Runs", "a herald keeps its folder, whatever started it"},
		{"br_archived_worker_of_another_service", msg.SessionModelGenerating, store.ArchiveFolder, "another service's worker is not taken out of the archive by its state"},
	}
	for _, step := range steps {
		if folder := folderAfter(step.sessionID, step.state); folder != step.folder {
			t.Errorf("%s at %s is in folder %q; want %q: %s", step.sessionID, step.state, folder, step.folder, step.why)
		}
	}
}

// The reads project-store's recorder of a person's responses makes: the user
// messages of every session in a range of ids, with each one's sender and
// whether it is a harness's echo; the previous user message that is not an
// echo; and the assistant text between two events.
func TestUserMessagesAndTheReplyBetweenThem(t *testing.T) {
	const sessionID, otherSessionID = "br_person_responses", "br_person_responses_other"
	bridge, single, _ := newStores(t)
	createSession(t, bridge, sessionID)
	createSession(t, bridge, otherSessionID)
	at := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	event := func(ev msg.Event) parityStep {
		ev.Harness = msg.HarnessClaudeCode
		ev.Timestamp = at
		return parityStep{event: &ev}
	}
	textBlock := func(text string) parityStep {
		return event(msg.Event{Type: msg.EventBlock, MessageID: "message-" + text,
			Block: &msg.BlockEvent{Block: &msg.ContentBlock{Type: msg.BlockText, Text: &msg.TextBlock{Text: text}}}})
	}
	echo := map[string]json.RawMessage{"source": json.RawMessage(`"otel"`)}
	ids := writeConversation(t, single, sessionID, []parityStep{
		event(msg.Event{Type: msg.EventUserMessage, SenderPrincipalID: "principal_000001", Result: &msg.ResultEvent{Text: "first, with \u0000 in it"}}),
		textBlock("the first reply"),
		event(msg.Event{Type: msg.EventUserMessage, Extensions: echo, Result: &msg.ResultEvent{Text: "first, with \u0000 in it"}}),
		textBlock("more of the first reply"),
		event(msg.Event{Type: msg.EventUserMessage, Result: &msg.ResultEvent{Text: "second, no sender"}}),
	})
	otherIDs := writeConversation(t, single, otherSessionID, []parityStep{
		event(msg.Event{Type: msg.EventUserMessage, SenderPrincipalID: "principal_000002", SenderSessionID: "br_lead", Result: &msg.ResultEvent{Text: "elsewhere"}}),
	})

	messages, err := single.UserMessagesInEventRange(0, ids[4])
	if err != nil {
		t.Fatal(err)
	}
	want := []sessionlogstore.UserMessageEvent{
		{EventID: ids[0], SessionID: sessionID, SenderPrincipalID: "principal_000001", Text: "first, with \u0000 in it"},
		{EventID: ids[2], SessionID: sessionID, EchoSource: "otel", Text: "first, with \u0000 in it"},
		{EventID: ids[4], SessionID: sessionID, Text: "second, no sender"},
	}
	for i := range messages {
		messages[i].RecordedAt = time.Time{}
	}
	if !reflect.DeepEqual(messages, want) {
		t.Errorf("user messages through the second:\ngot  %+v\nwant %+v", messages, want)
	}
	if after, err := single.UserMessagesInEventRange(ids[4], otherIDs[0]); err != nil || len(after) != 1 || after[0].SessionID != otherSessionID || after[0].SenderSessionID != "br_lead" {
		t.Errorf("user messages after the second: %+v, %v; want the other session's one, which br_lead wrote", after, err)
	}
	if previous, err := single.PreviousUserMessageEventID(sessionID, ids[4]); err != nil || previous != ids[0] {
		t.Errorf("previous user message before the second: %d, %v; want the bridge's copy of the first, %d, not its echo", previous, err, ids[0])
	}
	if previous, err := single.PreviousUserMessageEventID(sessionID, ids[0]); err != nil || previous != 0 {
		t.Errorf("previous user message before the first: %d, %v; want none", previous, err)
	}
	reply, err := single.AssistantTextBetween(sessionID, ids[0], ids[4])
	if err != nil || !reflect.DeepEqual(reply, []string{"the first reply", "more of the first reply"}) {
		t.Errorf("the reply the second message answered: %q, %v", reply, err)
	}
	if newest, err := single.NewestEventIDRecordedBefore(time.Now().Add(time.Minute)); err != nil || newest != otherIDs[0] {
		t.Errorf("newest event recorded before a minute from now: %d, %v; want %d", newest, err, otherIDs[0])
	}
	if newest, err := single.NewestEventIDRecordedBefore(time.Now().Add(-time.Hour)); err != nil || newest != 0 {
		t.Errorf("newest event recorded an hour ago: %d, %v; want none", newest, err)
	}
}

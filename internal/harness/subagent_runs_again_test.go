package harness

import (
	"encoding/json"
	"testing"

	"github.com/kayushkin/llm-bridge/msg"
)

// subagentStatuses returns the statuses stored against a session, each as
// "state:reason", in order. A status is what writes the session row, so this
// is every state the row held.
func subagentStatuses(t *testing.T, m *Manager, sessionID string) []string {
	t.Helper()
	events, err := m.SessionEvents().ListEventsSinceID(sessionID, 0)
	if err != nil {
		t.Fatalf("list events for %s: %v", sessionID, err)
	}
	var out []string
	for _, e := range events {
		var ev msg.Event
		if json.Unmarshal([]byte(e.Data), &ev) != nil {
			continue
		}
		if ev.Type == msg.EventSessionStatus && ev.Status != nil {
			out = append(out, string(ev.Status.State)+":"+string(ev.Status.Reason))
		}
	}
	return out
}

// subagentFrame is one of a subagent's own frames, as the harness writes it
// onto its parent's stream.
func subagentFrame(parentID, toolUseID string, eventType msg.EventType) msg.Event {
	ev := msg.Event{Type: eventType, BridgeSessionID: parentID, Harness: msg.HarnessClaudeCode, HarnessParentID: toolUseID}
	switch eventType {
	case msg.EventUserMessage:
		ev.Result = &msg.ResultEvent{Text: "[Request interrupted by user]"}
	case msg.EventToolCall:
		ev.ToolCall = &msg.ToolCallEvent{ToolID: "toolu_child_call", Name: "Bash", Input: json.RawMessage(`{"command":"true"}`)}
	}
	return ev
}

// The harness writes an interrupt line into a canceled subagent's stream a few
// milliseconds after it reports the task canceled. That line is a user_message,
// which reopens every other forced end, and nothing follows it to close the
// turn it seems to open: the subagent read model_generating until a restart
// recorded it as error.
func TestManager_FrameAfterASubagentsTaskEndedLeavesItsEndAlone(t *testing.T) {
	m := newTestManager(t)
	const parentID = "br-parent-late-interrupt-line"
	const toolUseID = "toolu_late_interrupt_line"
	const taskID = "task_late_interrupt_line"
	seedParent(t, m, parentID)

	proc := &fakeProcess{sid: parentID, ch: make(chan msg.Event, 16)}
	waitForPumpExit := startEventPump(t, m, proc)
	proc.ch <- taskStarted(parentID, toolUseID, taskID, "probe")
	proc.ch <- subagentFrame(parentID, toolUseID, msg.EventToolCall)
	proc.ch <- taskUpdated(parentID, taskID, msg.TaskStatusCancelled)
	proc.ch <- subagentFrame(parentID, toolUseID, msg.EventUserMessage)
	close(proc.ch)
	waitForPumpExit()

	sub := findSubagent(t, m, parentID)
	if sub.State != string(msg.SessionAborted) {
		t.Fatalf("subagent state = %q, want aborted: a frame after the task was canceled must not reopen it (%v)",
			sub.State, subagentStatuses(t, m, sub.SessionID))
	}
	if sub.Status == nil || sub.Status.Reason != msg.ReasonTaskCancelled {
		t.Fatalf("subagent status = %+v, want reason task_cancelled", sub.Status)
	}
}

// Claude Code runs a finished subagent again when its parent sends it a
// message, and announces that with the task_started it sent the first time,
// ids and all. Each run ends with its own terminal status.
func TestManager_SubagentTheParentStartsAgainEndsAgain(t *testing.T) {
	m := newTestManager(t)
	const parentID = "br-parent-runs-again"
	const toolUseID = "toolu_runs_again"
	const taskID = "task_runs_again"
	seedParent(t, m, parentID)

	proc := &fakeProcess{sid: parentID, ch: make(chan msg.Event, 16)}
	waitForPumpExit := startEventPump(t, m, proc)
	proc.ch <- taskStarted(parentID, toolUseID, taskID, "probe")
	proc.ch <- taskUpdated(parentID, taskID, msg.TaskStatusCompleted)
	proc.ch <- taskStarted(parentID, toolUseID, taskID, "probe")
	proc.ch <- subagentFrame(parentID, toolUseID, msg.EventToolCall)
	proc.ch <- taskUpdated(parentID, taskID, msg.TaskStatusFailed)
	close(proc.ch)
	waitForPumpExit()

	sub := findSubagent(t, m, parentID)
	statuses := subagentStatuses(t, m, sub.SessionID)
	if sub.State != string(msg.SessionError) || sub.Status == nil || sub.Status.Reason != msg.ReasonTaskFailed {
		t.Fatalf("subagent ended %q (%+v), want error with reason task_failed: the second run's end was dropped (%v)",
			sub.State, sub.Status, statuses)
	}
	firstEnd, startedAgain := -1, -1
	for i, status := range statuses {
		switch status {
		case "completed:task_completed":
			firstEnd = i
		case "model_generating:turn_started":
			startedAgain = i
		}
	}
	if firstEnd < 0 || startedAgain < firstEnd {
		t.Fatalf("statuses %v: want completed:task_completed and then model_generating:turn_started, or the subagent read completed while it ran again", statuses)
	}
}

// A second run the parent's process does not outlive was cut off, whatever the
// first run ended as.
func TestManager_SubagentStartedAgainAndAbandonedIsRecordedAsCutOff(t *testing.T) {
	m := newTestManager(t)
	const parentID = "br-parent-second-run-cut-off"
	const toolUseID = "toolu_second_run_cut_off"
	const taskID = "task_second_run_cut_off"
	seedParent(t, m, parentID)

	proc := &fakeProcess{sid: parentID, ch: make(chan msg.Event, 16)}
	waitForPumpExit := startEventPump(t, m, proc)
	proc.ch <- taskStarted(parentID, toolUseID, taskID, "probe")
	proc.ch <- taskUpdated(parentID, taskID, msg.TaskStatusCompleted)
	proc.ch <- taskStarted(parentID, toolUseID, taskID, "probe")
	close(proc.ch)
	waitForPumpExit()

	sub := findSubagent(t, m, parentID)
	if sub.State != string(msg.SessionError) || sub.Status == nil || sub.Status.Reason != msg.ReasonParentProcessExited {
		t.Fatalf("subagent ended %q (%+v), want error with reason parent_process_exited", sub.State, sub.Status)
	}
}

// A later process of the same parent can run a subagent an earlier process
// finished. Its router starts with no memory of the task, and finds the row at
// the first run's end.
func TestManager_SubagentALaterProcessStartsAgainLeavesItsOldEnd(t *testing.T) {
	m := newTestManager(t)
	const parentID = "br-parent-later-process"
	const toolUseID = "toolu_later_process"
	const taskID = "task_later_process"
	seedParent(t, m, parentID)

	first := &fakeProcess{sid: parentID, ch: make(chan msg.Event, 16)}
	waitForFirst := startEventPump(t, m, first)
	first.ch <- taskStarted(parentID, toolUseID, taskID, "probe")
	first.ch <- taskUpdated(parentID, taskID, msg.TaskStatusCompleted)
	close(first.ch)
	waitForFirst()
	if sub := findSubagent(t, m, parentID); sub.State != string(msg.SessionCompleted) {
		t.Fatalf("after the first process the subagent is %q, want completed", sub.State)
	}

	second := &fakeProcess{sid: parentID, ch: make(chan msg.Event, 16)}
	waitForSecond := startEventPump(t, m, second)
	second.ch <- taskStarted(parentID, toolUseID, taskID, "probe")
	second.ch <- subagentFrame(parentID, toolUseID, msg.EventToolCall)
	close(second.ch)
	waitForSecond()

	sub := findSubagent(t, m, parentID)
	statuses := subagentStatuses(t, m, sub.SessionID)
	if sub.State != string(msg.SessionError) || sub.Status == nil || sub.Status.Reason != msg.ReasonParentProcessExited {
		t.Fatalf("subagent ended %q (%+v), want error with reason parent_process_exited: its second run, in a later process, was cut off (%v)",
			sub.State, sub.Status, statuses)
	}
	startedAgain := false
	for _, status := range statuses {
		if status == "model_generating:turn_started" {
			startedAgain = true
		}
	}
	if !startedAgain {
		t.Fatalf("statuses %v: want model_generating:turn_started when the later process announced the task", statuses)
	}
}

// codexSubagentStarted is the frame the Codex wrapper sends when a subagent
// thread starts, and again each time its parent sends it input: the thread's
// path as the task id, the thread's own id, and that call's id.
func codexSubagentStarted(parentID, callID, threadPath, threadID string) msg.Event {
	ev := taskStarted(parentID, callID, threadPath, threadPath)
	ev.Harness = msg.HarnessCodex
	ev.System.SubagentHarnessSessionID = threadID
	return ev
}

// Codex names a subagent thread under a new call id each time the parent
// sends it input, and reports its end by task id alone. All of those calls
// are one task: its end settles every one of them, and the parent's process
// exiting later must not write the finished thread off as error.
func TestManager_OneSubagentAnnouncedUnderSeveralCallsEndsOnce(t *testing.T) {
	m := newTestManager(t)
	const parentID = "br-parent-several-calls"
	const threadPath = "/root/fitter"
	const threadID = "0199aaaa-bbbb-7ccc-8ddd-eeeeeeeeeeee"
	seedParent(t, m, parentID)

	proc := &fakeProcess{sid: parentID, ch: make(chan msg.Event, 16)}
	waitForPumpExit := startEventPump(t, m, proc)
	proc.ch <- codexSubagentStarted(parentID, "call_first", threadPath, threadID)
	proc.ch <- codexSubagentStarted(parentID, "call_second", threadPath, threadID)
	proc.ch <- codexSubagentStarted(parentID, "call_third", threadPath, threadID)
	proc.ch <- taskUpdated(parentID, threadPath, msg.TaskStatusCompleted)
	close(proc.ch)
	waitForPumpExit()

	sub := findSubagent(t, m, parentID)
	if sub.State != string(msg.SessionCompleted) || sub.Status == nil || sub.Status.Reason != msg.ReasonTaskCompleted {
		t.Fatalf("subagent ended %q (%+v), want completed with reason task_completed (%v)",
			sub.State, sub.Status, subagentStatuses(t, m, sub.SessionID))
	}
	if closes := countStoredTaskCloses(t, m, parentID, threadPath); closes != 1 {
		t.Fatalf("the parent's stream holds %d closes of the task, want the one the harness reported", closes)
	}
	for _, sys := range storedSystemEvents(t, m, parentID) {
		if sys.Subtype == "task_started" && sys.SubagentSessionID != sub.SessionID {
			t.Fatalf("a task_started for call %s names session %q, want %q", sys.ToolUseID, sys.SubagentSessionID, sub.SessionID)
		}
	}
}

// The hold reads the stored reason, so it survives the derivation being built
// again from the row: the disk watcher imports a subagent's transcript after
// the process that ran it has gone.
func TestDerivation_SubagentEndReportedByItsParentHoldsAgainstItsOwnFrames(t *testing.T) {
	ended := func() *derivationState {
		d := newDerivationStateSeeded(msg.SessionCompleted)
		d.seedStateReason(msg.SessionStatus{State: msg.SessionCompleted, Reason: msg.ReasonTaskCompleted})
		return d
	}

	d := ended()
	d.derive(&msg.Event{Type: msg.EventUserMessage, Result: &msg.ResultEvent{Text: "a line read back from the transcript"}})
	d.derive(&msg.Event{Type: msg.EventToolCall, ToolCall: &msg.ToolCallEvent{ToolID: "toolu_read_back", Name: "Bash"}})
	d.derive(&msg.Event{Type: msg.EventResult, Result: &msg.ResultEvent{Text: "done"}})
	if got := d.currentState(); got != msg.SessionCompleted {
		t.Fatalf("state = %q after the subagent's own frames, want completed", got)
	}

	d = ended()
	d.derive(&msg.Event{Type: msg.EventSessionState, State: &msg.StateEvent{State: msg.SessionIdle}})
	if got := d.currentState(); got != msg.SessionIdle {
		t.Fatalf("state = %q after a lifecycle state the server sent, want idle", got)
	}

	killed := newDerivationStateSeeded(msg.SessionRunning)
	killed.forceState(msg.SessionAborted, msg.ReasonKilled, "")
	killed.derive(&msg.Event{Type: msg.EventUserMessage, Result: &msg.ResultEvent{Text: "carry on"}})
	if got := killed.currentState(); got != msg.SessionModelGenerating {
		t.Fatalf("state = %q after a message to a session someone had stopped, want model_generating: only a subagent's end holds against a message", got)
	}
}

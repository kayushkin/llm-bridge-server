package harness

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge/msg"
)

// subagentBlock is a text frame of the sub-agent a parent's call started.
func subagentBlock(parentID, toolUseID, text string) msg.Event {
	return msg.Event{Type: msg.EventBlock, BridgeSessionID: parentID, Harness: msg.HarnessClaudeCode, HarnessParentID: toolUseID,
		Block: &msg.BlockEvent{Block: &msg.ContentBlock{Type: msg.BlockText, Text: &msg.TextBlock{Text: text}}}}
}

// shellProgress is the tool_progress frame Claude Code sends while a
// backgrounded shell runs: it names the shell's call as its parent.
func shellProgress(parentID, toolUseID string) msg.Event {
	return msg.Event{Type: msg.EventSystem, BridgeSessionID: parentID, Harness: msg.HarnessClaudeCode, HarnessParentID: toolUseID,
		System: &msg.SystemEvent{Subtype: "tool_progress"}}
}

// recordSpawn writes the status the manager writes as it registers a new
// process for the session, which marks where that process's entries begin.
func recordSpawn(t *testing.T, m *Manager, sessionID string) {
	t.Helper()
	if _, err := m.ForceSessionState(sessionID, msg.SessionStarting, msg.ReasonProcessSpawned); err != nil {
		t.Fatalf("record a spawn of %s: %v", sessionID, err)
	}
}

// A runner held the parent's process through a restart of the server, and the
// new server took it back. The process was running two sub-agents and a
// backgrounded shell, and its frames keep coming after the take-back. Until
// 2026-12-17 the new router knew none of those tasks: the sub-agents' frames
// were stored on the parent, the end the parent reported for one found no
// task to settle, and the rows were later written off as error.
func TestManager_TakenBackProcessKeepsRoutingTheTasksItRuns(t *testing.T) {
	m := newTestManager(t)
	const parentID = "br_parent_taken_back"
	const runningSubagentID = "br_subagent_running_through_take_back"
	const codexSubagentID = "br_subagent_announced_under_two_calls"
	seedParent(t, m, parentID)
	seedSubagentRow(t, m, runningSubagentID, parentID)
	seedSubagentRow(t, m, codexSubagentID, parentID)

	// An earlier process of the same session left a task open. It is not the
	// process taken back, so its task is not taken back either.
	recordSpawn(t, m, parentID)
	storeOnStream(t, m, parentID, taskStarted(parentID, "toolu_earlier_process", "task_earlier_process", "an earlier process's task"))

	// The process the runner held.
	recordSpawn(t, m, parentID)
	runningAgent := taskStarted(parentID, "toolu_running", "task_running", "survey the code")
	runningAgent.System.SubagentSessionID = runningSubagentID
	firstCall := taskStarted(parentID, "call_first", "task_two_calls", "a thread sent input twice")
	firstCall.System.SubagentSessionID = codexSubagentID
	secondCall := taskStarted(parentID, "call_second", "task_two_calls", "a thread sent input twice")
	secondCall.System.SubagentSessionID = codexSubagentID
	storeOnStream(t, m, parentID,
		runningAgent,
		firstCall,
		taskStartedOfType(parentID, "toolu_shell", "task_shell", "go build ./...", msg.TaskTypeLocalBash),
		taskStarted(parentID, "toolu_finished", "task_finished", "ended before the restart"),
		taskNotification(parentID, "toolu_finished", "task_finished", msg.TaskStatusCompleted),
		secondCall,
	)

	proc := &fakeProcess{sid: parentID, ch: make(chan msg.Event, 16)}
	done := make(chan struct{})
	go func() {
		defer close(done)
		m.readEventsOfProcessTakenBack(proc)
	}()
	// What the runner resends after the take-back.
	proc.ch <- subagentBlock(parentID, "toolu_running", "still surveying after the take-back")
	proc.ch <- subagentBlock(parentID, "call_first", "the thread answers its first call")
	proc.ch <- shellProgress(parentID, "toolu_shell")
	proc.ch <- taskNotification(parentID, "toolu_running", "task_running", msg.TaskStatusCompleted)
	close(proc.ch) // the process exits with the thread and the shell still open
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("readEventsOfProcessTakenBack did not return")
	}

	assertHasBlockText(t, m, runningSubagentID, "still surveying after the take-back")
	assertHasBlockText(t, m, codexSubagentID, "the thread answers its first call")
	assertLacksBlockText(t, m, parentID, "still surveying after the take-back")
	assertLacksBlockText(t, m, parentID, "the thread answers its first call")

	// The end the parent reported settles the sub-agent's row.
	running, err := m.store.GetSession(runningSubagentID)
	if err != nil {
		t.Fatal(err)
	}
	if running.State != string(msg.SessionCompleted) || running.Status == nil || running.Status.Reason != msg.ReasonTaskCompleted {
		t.Errorf("sub-agent whose parent reported it completed reads %q (%+v); want completed, task_completed", running.State, running.Status)
	}
	if closed := lastStoredTaskClose(t, m, parentID, "task_running"); closed.SubagentSessionID != runningSubagentID {
		t.Errorf("the parent's report of the end names session %q; want %s", closed.SubagentSessionID, runningSubagentID)
	}

	// The tasks still open when the process exited are closed as they would
	// have been had no restart come between.
	thread, err := m.store.GetSession(codexSubagentID)
	if err != nil {
		t.Fatal(err)
	}
	if thread.State != string(msg.SessionError) || thread.Status == nil || thread.Status.Reason != msg.ReasonParentProcessExited {
		t.Errorf("sub-agent left open at exit reads %q (%+v); want error, parent_process_exited", thread.State, thread.Status)
	}
	if got := countStoredTaskCloses(t, m, parentID, "task_two_calls"); got != 1 {
		t.Errorf("the task announced under two calls has %d closes; want 1", got)
	}
	shellClose := lastStoredTaskClose(t, m, parentID, "task_shell")
	if shellClose.TaskStatus != msg.TaskStatusCancelled || shellClose.ToolUseID != "toolu_shell" {
		t.Errorf("close of the backgrounded shell = %+v; want cancelled, naming toolu_shell", shellClose)
	}

	if got := countStoredTaskCloses(t, m, parentID, "task_finished"); got != 1 {
		t.Errorf("the task that ended before the restart has %d closes; want only its own", got)
	}
	if got := countStoredTaskCloses(t, m, parentID, "task_earlier_process"); got != 0 {
		t.Errorf("an earlier process's task was closed %d times by this process's exit; want 0", got)
	}
}

// A backgrounded shell's progress frames name its call as their parent. They
// belong on the parent, so the router must not log them as frames that came
// before their task_started: from 2026-12-10 to 2026-12-17 they were 416 of
// the 425 such lines.
func TestSubagentRouter_ShellProgressIsNotLoggedAsAnEarlyFrame(t *testing.T) {
	m := newTestManager(t)
	const parentID = "br_parent_with_background_shell"
	seedParent(t, m, parentID)
	router := newSubagentRouter(m, parentID)

	started := taskStartedOfType(parentID, "toolu_shell", "task_shell", "sleep 60", msg.TaskTypeLocalBash)
	router.observe(&started)
	progress := shellProgress(parentID, "toolu_shell")
	if got := router.route(&progress); got != parentID {
		t.Errorf("shell progress routed to %q; want the parent %s", got, parentID)
	}
	if router.warned["toolu_shell"] {
		t.Error("shell progress was logged as a frame that arrived before its task_started")
	}

	unknown := subagentBlock(parentID, "toolu_never_announced", "orphan")
	if got := router.route(&unknown); got != parentID {
		t.Errorf("frame of an unknown call routed to %q; want the parent %s", got, parentID)
	}
	if !router.warned["toolu_never_announced"] {
		t.Error("a frame naming a call no task_started announced was not logged")
	}
}

// storedUserMessages is the text, sender and sender's name of each message on
// a session's stream.
func storedUserMessages(t *testing.T, m *Manager, sessionID string) []string {
	t.Helper()
	events, err := m.sessionEventLog().ListEvents(sessionID, 0, []string{string(msg.EventUserMessage)})
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, raw := range events {
		var ev msg.Event
		if err := json.Unmarshal(raw, &ev); err != nil {
			t.Fatal(err)
		}
		out = append(out, ev.Result.Text+" | "+ev.SenderSessionID+" | "+ev.SenderSessionDisplayName)
	}
	return out
}

func subagentMessage(parentID, toolUseID, text string, writtenByHarness bool) msg.Event {
	return msg.Event{Type: msg.EventUserMessage, BridgeSessionID: parentID, Harness: msg.HarnessClaudeCode, HarnessParentID: toolUseID,
		WrittenByHarness: writtenByHarness, Result: &msg.ResultEvent{Text: text}}
}

// A sub-agent ended, was sent another message and ran again under that call's
// id, and Claude Code went on naming the first call on its frames. Neither a
// router that began after a restart of the server nor one for a new process
// of the same conversation saw the first call announced, and until 2027-01-01
// both stored the sub-agent's work on its parent.
func TestManager_SubagentSentAnotherMessageKeepsItsFramesUnderItsFirstCall(t *testing.T) {
	for name, readEvents := range map[string]func(*Manager, string, HarnessProcess, msg.Event){
		"process taken back after a restart of the server": func(m *Manager, parentID string, proc HarnessProcess, startedAgain msg.Event) {
			storeOnStream(t, m, parentID, startedAgain)
			m.readEventsOfProcessTakenBack(proc)
		},
		"new process of the same conversation": func(m *Manager, parentID string, proc HarnessProcess, startedAgain msg.Event) {
			proc.(*fakeProcess).ch <- startedAgain
			recordSpawn(t, m, parentID)
			m.readEvents(proc)
		},
	} {
		t.Run(name, func(t *testing.T) {
			m := newTestManager(t)
			const parentID = "br_parent_writes_again"
			seedParent(t, m, parentID)
			parent, err := m.store.GetSession(parentID)
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err := m.store.EnsureSubagentSession(parent, "agent-task_artist", "paint the sign", ""); err != nil {
				t.Fatal(err)
			}
			row, err := m.store.GetSessionByHarnessSessionID("agent-task_artist")
			if err != nil {
				t.Fatal(err)
			}
			recordSpawn(t, m, parentID)
			first := taskStarted(parentID, "toolu_first", "task_artist", "paint the sign")
			first.System.SubagentSessionID = row.SessionID
			storeOnStream(t, m, parentID, first, taskNotification(parentID, "toolu_first", "task_artist", msg.TaskStatusCompleted))
			startedAgain := taskStarted(parentID, "toolu_again", "task_artist", "paint the sign")
			startedAgain.System.SubagentSessionID = row.SessionID

			proc := &fakeProcess{sid: parentID, ch: make(chan msg.Event, 16)}
			frames := []msg.Event{
				subagentMessage(parentID, "toolu_again", "use a brighter red", false),
				subagentMessage(parentID, "toolu_first", "[Image: original 20x10]", true),
				subagentBlock(parentID, "toolu_first", "the red is brighter now"),
				{Type: msg.EventAPICall, BridgeSessionID: parentID, Harness: msg.HarnessClaudeCode, HarnessParentID: "toolu_first",
					APICall: &msg.APICallEvent{Model: "claude-opus-5-6", CostUSD: 0.25}},
				taskNotification(parentID, "toolu_again", "task_artist", msg.TaskStatusCompleted),
			}
			done := make(chan struct{})
			go func() {
				defer close(done)
				readEvents(m, parentID, proc, startedAgain)
			}()
			time.Sleep(50 * time.Millisecond) // the announcement goes first
			for _, frame := range frames {
				proc.ch <- frame
			}
			close(proc.ch)
			select {
			case <-done:
			case <-time.After(30 * time.Second):
				t.Fatal("the process's events were not read to their end")
			}

			assertHasBlockText(t, m, row.SessionID, "the red is brighter now")
			assertLacksBlockText(t, m, parentID, "the red is brighter now")
			if got := storedUserMessages(t, m, parentID); len(got) != 0 {
				t.Errorf("the parent's stream holds the sub-agent's messages %q; want none", got)
			}
			want := []string{"use a brighter red | " + parentID + " | " + parent.DisplayName, "[Image: original 20x10] |  | "}
			if got := storedUserMessages(t, m, row.SessionID); !slices.Equal(got, want) {
				t.Errorf("the sub-agent's messages and their senders = %q; want %q", got, want)
			}
			spend, err := m.recordedAPISpend(row.SessionID)
			if err != nil {
				t.Fatal(err)
			}
			if spend.apiSpendUSD != 0.25 {
				t.Errorf("the sub-agent is charged $%v for its model call; want $0.25", spend.apiSpendUSD)
			}
			ended, err := m.store.GetSession(row.SessionID)
			if err != nil {
				t.Fatal(err)
			}
			if ended.State != string(msg.SessionCompleted) {
				t.Errorf("the sub-agent reads %q after its parent reported it completed", ended.State)
			}
		})
	}
}

// Messages to a sub-agent another sub-agent started are that one's words.
func TestSubagentRouter_NamesTheOuterSubagentAsTheSender(t *testing.T) {
	m := newTestManager(t)
	const parentID = "br_parent_of_outer"
	seedParent(t, m, parentID)
	router := newSubagentRouter(m, parentID)
	outer := taskStarted(parentID, "toolu_outer", "task_outer", "plan the fair")
	router.observe(&outer)
	inner := taskStarted(parentID, "toolu_inner", "task_inner", "count the chairs")
	inner.System.ParentTaskID = "task_outer"
	router.observe(&inner)

	prompt := subagentMessage(parentID, "toolu_inner", "count them twice", false)
	if got := router.route(&prompt); got != inner.System.SubagentSessionID {
		t.Fatalf("prompt routed to %q; want the inner sub-agent %q", got, inner.System.SubagentSessionID)
	}
	if prompt.SenderSessionID != outer.System.SubagentSessionID || prompt.SenderSessionDisplayName != "plan the fair" {
		t.Errorf("sender = %q (%q); want the outer sub-agent %q", prompt.SenderSessionID, prompt.SenderSessionDisplayName, outer.System.SubagentSessionID)
	}
}

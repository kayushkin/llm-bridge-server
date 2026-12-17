package harness

import (
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

// storeOnStream stores events on a session's stream as an earlier server
// process would have, without moving any session's state.
func storeOnStream(t *testing.T, m *Manager, sessionID string, events ...msg.Event) {
	t.Helper()
	for i := range events {
		if err := m.broadcastDerived(sessionID, &events[i]); err != nil {
			t.Fatalf("store event %d on %s: %v", i, sessionID, err)
		}
	}
}

// seedSubagentRow creates a harness sub-agent row under parentID, left
// running as a server that died mid-task would leave it.
func seedSubagentRow(t *testing.T, m *Manager, subagentID, parentID string) {
	t.Helper()
	if err := m.store.CreateSession(&store.Session{
		SessionID:        subagentID,
		Harness:          msg.HarnessClaudeCode,
		State:            string(msg.SessionToolRunning),
		Purpose:          subagentPurpose,
		Type:             msg.SessionTypeAutonomous,
		ManagerSessionID: parentID,
		ControlledBy:     msg.ControlledByHarness,
	}); err != nil {
		t.Fatalf("seed sub-agent %s: %v", subagentID, err)
	}
}

// lastStoredTaskClose is the newest stored frame on sessionID that gives
// taskID a terminal status.
func lastStoredTaskClose(t *testing.T, m *Manager, sessionID, taskID string) msg.SystemEvent {
	t.Helper()
	var last *msg.SystemEvent
	for _, sys := range storedSystemEvents(t, m, sessionID) {
		if sys.TaskID == taskID && msg.TaskStatusIsTerminal(sys.TaskStatus) {
			last = &sys
		}
	}
	if last == nil {
		t.Fatalf("session %s holds no close for task %s", sessionID, taskID)
	}
	return *last
}

// A server restart kills every harness process it does not leave to a runner,
// and the subagentRouter that would have closed their open tasks dies with it.
// The startup reconcile ends the sub-agent rows; this is the other half: the
// close on the parent's stream, which is what the timeline closes a spawn row
// on.
func TestCloseTasksLeftOpenByReconciledSessions(t *testing.T) {
	m, st, _ := newSingleCopyTestManager(t)

	// A parent that was mid-turn when the server died, with one task of each
	// kind of history.
	const parentID = "br_parent_cut_off_by_restart"
	const subagentID = "br_subagent_cut_off_by_restart"
	seedParent(t, m, parentID)
	seedSubagentRow(t, m, subagentID, parentID)

	runningAgent := taskStarted(parentID, "toolu_agent", "task_agent", "survey the code")
	runningAgent.System.SubagentSessionID = subagentID
	finishedAgent := taskStarted(parentID, "toolu_finished", "task_finished", "finished before the restart")
	startedAgain := taskStarted(parentID, "toolu_again_first", "task_again", "ran twice")
	startedAgainSecond := taskStarted(parentID, "toolu_again_second", "task_again", "ran twice")
	// A frame of a sub-agent that the router's fail-safe left on the parent.
	// The timeline does not draw it, so it is not the parent's to close.
	subagentsOwnTask := taskStarted(parentID, "toolu_nested", "task_nested", "a sub-agent's own task")
	subagentsOwnTask.HarnessParentID = "toolu_agent"
	storeOnStream(t, m, parentID,
		runningAgent,
		taskStartedOfType(parentID, "toolu_shell", "task_shell", "sleep 600", msg.TaskTypeLocalBash),
		finishedAgent,
		taskNotification(parentID, "toolu_finished", "task_finished", msg.TaskStatusCompleted),
		startedAgain,
		taskUpdated(parentID, "task_again", msg.TaskStatusCompleted),
		startedAgainSecond,
		subagentsOwnTask,
	)

	// A parent whose own turn had ended, idle, while the sub-agent it hosted
	// still ran: the reconcile resets only the sub-agent.
	const idleParentID = "br_idle_parent_of_running_subagent"
	const idleParentsSubagentID = "br_subagent_of_idle_parent"
	seedParent(t, m, idleParentID)
	if _, err := m.ForceSessionState(idleParentID, msg.SessionIdle, msg.ReasonTurnComplete); err != nil {
		t.Fatal(err)
	}
	seedSubagentRow(t, m, idleParentsSubagentID, idleParentID)
	backgroundAgent := taskStarted(idleParentID, "toolu_background", "task_background", "runs in the background")
	backgroundAgent.System.SubagentSessionID = idleParentsSubagentID
	storeOnStream(t, m, idleParentID, backgroundAgent)

	// A session a runner still holds: its process lives on and reports its own
	// ends, so its tasks stay open.
	const heldID = "br_held_by_runner"
	seedParent(t, m, heldID)
	if err := st.RecordRunnerSpawn(heldID, "spawn_held", testRunnerMachine.ID); err != nil {
		t.Fatal(err)
	}
	storeOnStream(t, m, heldID, taskStarted(heldID, "toolu_held", "task_held", "still running on the runner"))

	// A session that was idle and is not anyone's parent: not reconciled.
	const untouchedID = "br_idle_not_reconciled"
	seedParent(t, m, untouchedID)
	if _, err := m.ForceSessionState(untouchedID, msg.SessionIdle, msg.ReasonTurnComplete); err != nil {
		t.Fatal(err)
	}
	storeOnStream(t, m, untouchedID, taskStarted(untouchedID, "toolu_untouched", "task_untouched", "left alone"))

	reconciled, err := m.ReconcileStaleSessions()
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if err := m.CloseTasksLeftOpenByReconciledSessions(reconciled); err != nil {
		t.Fatalf("close tasks: %v", err)
	}

	agentClose := lastStoredTaskClose(t, m, parentID, "task_agent")
	if agentClose.TaskStatus != msg.TaskStatusCancelled || agentClose.SubagentSessionID != subagentID ||
		agentClose.ToolUseID != "toolu_agent" || agentClose.Message == "" {
		t.Errorf("close of the running agent = %+v; want cancelled, naming %s and toolu_agent, with a reason", agentClose, subagentID)
	}
	shellClose := lastStoredTaskClose(t, m, parentID, "task_shell")
	if shellClose.TaskStatus != msg.TaskStatusCancelled || shellClose.SubagentSessionID != "" || shellClose.ToolUseID != "toolu_shell" {
		t.Errorf("close of the backgrounded shell = %+v; want cancelled, naming toolu_shell and no session", shellClose)
	}
	if got := countStoredTaskCloses(t, m, parentID, "task_finished"); got != 1 {
		t.Errorf("the task that finished before the restart has %d closes; want only its own", got)
	}
	if got := countStoredTaskCloses(t, m, parentID, "task_again"); got != 2 {
		t.Errorf("the task started again has %d closes; want its first end and the restart's", got)
	}
	if againClose := lastStoredTaskClose(t, m, parentID, "task_again"); againClose.TaskStatus != msg.TaskStatusCancelled || againClose.ToolUseID != "toolu_again_second" {
		t.Errorf("last close of the task started again = %+v; want cancelled under the latest call, toolu_again_second", againClose)
	}
	if got := countStoredTaskCloses(t, m, parentID, "task_nested"); got != 0 {
		t.Errorf("a sub-agent's own task, kept on the parent, was closed %d times; want 0", got)
	}

	backgroundClose := lastStoredTaskClose(t, m, idleParentID, "task_background")
	if backgroundClose.TaskStatus != msg.TaskStatusCancelled || backgroundClose.SubagentSessionID != idleParentsSubagentID {
		t.Errorf("close on the idle parent = %+v; want cancelled, naming %s", backgroundClose, idleParentsSubagentID)
	}
	if got := countStoredTaskCloses(t, m, heldID, "task_held"); got != 0 {
		t.Errorf("a task of a session a runner holds was closed %d times; want 0", got)
	}
	if got := countStoredTaskCloses(t, m, untouchedID, "task_untouched"); got != 0 {
		t.Errorf("a task of a session not reconciled was closed %d times; want 0", got)
	}

	// The reconcile, not this step, ends the sub-agent rows, and this step
	// leaves them as the reconcile wrote them.
	for _, id := range []string{subagentID, idleParentsSubagentID} {
		row, err := st.GetSession(id)
		if err != nil {
			t.Fatal(err)
		}
		if row.State != string(msg.SessionError) || row.Status == nil || row.Status.Reason != msg.ReasonParentProcessExited {
			t.Errorf("sub-agent %s reads %q (%+v); want error, parent_process_exited", id, row.State, row.Status)
		}
	}

	// A second restart finds every task closed and writes nothing more.
	if err := m.CloseTasksLeftOpenByReconciledSessions(reconciled); err != nil {
		t.Fatalf("close tasks again: %v", err)
	}
	for taskID, want := range map[string]int{"task_agent": 1, "task_shell": 1, "task_again": 2} {
		if got := countStoredTaskCloses(t, m, parentID, taskID); got != want {
			t.Errorf("after a second pass task %s has %d closes; want %d", taskID, got, want)
		}
	}
}

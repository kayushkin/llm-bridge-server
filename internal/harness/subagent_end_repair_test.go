package harness

import (
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

// seedEndedSubagentRow creates a harness sub-agent row under parentID keyed by
// harnessSessionID, then leaves it in state with reason, as an older server
// would have.
func seedEndedSubagentRow(t *testing.T, m *Manager, subagentID, harnessSessionID, parentID string, state msg.SessionState, reason msg.SessionStateReason) {
	t.Helper()
	if err := m.store.CreateSession(&store.Session{
		SessionID:        subagentID,
		HarnessSessionID: harnessSessionID,
		Harness:          msg.HarnessClaudeCode,
		State:            string(msg.SessionModelGenerating),
		Purpose:          subagentPurpose,
		Type:             msg.SessionTypeAutonomous,
		ManagerSessionID: parentID,
		ControlledBy:     msg.ControlledByHarness,
	}); err != nil {
		t.Fatalf("seed sub-agent %s: %v", subagentID, err)
	}
	if _, err := m.ForceSessionState(subagentID, state, reason); err != nil {
		t.Fatalf("leave %s at %s: %v", subagentID, state, err)
	}
}

func at(event msg.Event, when time.Time) msg.Event {
	event.Timestamp = when
	return event
}

// A sub-agent row left in error or idle takes the end its parent's harness
// last reported, and only that: a close the server wrote when the process
// went, a task started again, and a row a person set are left alone.
func TestRepairSubagentEndsFromParentLogs(t *testing.T) {
	m, st, _ := newSingleCopyTestManager(t)
	const parentID = "br_parent_of_wrong_rows"
	seedParent(t, m, parentID)
	reportedAt := time.Date(2026, 11, 3, 22, 36, 38, 0, time.UTC)

	// Idle under a parent that said completed, named by the harness session id
	// the row is keyed by: the old mapping of completed.
	seedEndedSubagentRow(t, m, "br_completed_left_idle", "agent-task_completed", parentID, msg.SessionIdle, "")
	// Cancelled, reopened by the interrupt line, then marked error by a restart,
	// whose router wrote its own close afterwards.
	seedEndedSubagentRow(t, m, "br_cancelled_left_error", "agent-task_cancelled", parentID, msg.SessionError, msg.ReasonParentProcessExited)
	cancelledStart := taskStarted(parentID, "toolu_cancelled", "task_cancelled", "cancelled")
	cancelledStart.System.SubagentSessionID = "br_cancelled_left_error"
	// Codex names the thread, and the row is keyed by it.
	seedEndedSubagentRow(t, m, "br_codex_thread_left_error", "thread_codex", parentID, msg.SessionError, msg.ReasonParentProcessExited)
	codexStart := taskStarted(parentID, "call_codex", "task_codex", "codex thread")
	codexStart.System.SubagentHarnessSessionID = "thread_codex"
	// Ended only by the server's close: its process went, as the row says.
	seedEndedSubagentRow(t, m, "br_only_server_close", "agent-task_process_went", parentID, msg.SessionError, msg.ReasonParentProcessExited)
	// Completed, then started again with no end after.
	seedEndedSubagentRow(t, m, "br_started_again", "agent-task_again", parentID, msg.SessionIdle, "")
	// Already what its parent reported.
	seedEndedSubagentRow(t, m, "br_already_failed", "agent-task_failed", parentID, msg.SessionError, msg.ReasonTaskFailed)
	// No task in the parent's log names it.
	seedEndedSubagentRow(t, m, "br_no_task", "agent-task_nowhere", parentID, msg.SessionIdle, "")
	// A person marked it, though its parent said completed.
	seedEndedSubagentRow(t, m, "br_marked_by_person", "agent-task_marked", parentID, msg.SessionIdle, msg.ReasonMarkDoneUser)

	storeOnStream(t, m, parentID,
		taskStarted(parentID, "toolu_completed", "task_completed", "completed"),
		at(taskNotification(parentID, "toolu_completed", "task_completed", msg.TaskStatusCompleted), reportedAt),
		cancelledStart,
		at(taskUpdated(parentID, "task_cancelled", msg.TaskStatusCancelled), reportedAt),
		*taskClosedBecauseItsProcessExited("task_cancelled", "toolu_cancelled", "br_cancelled_left_error"),
		codexStart,
		at(taskUpdated(parentID, "task_codex", msg.TaskStatusCompleted), reportedAt),
		taskStarted(parentID, "toolu_process_went", "task_process_went", "process went"),
		*taskClosedBecauseItsProcessExited("task_process_went", "toolu_process_went", ""),
		taskStarted(parentID, "toolu_again", "task_again", "ran twice"),
		at(taskUpdated(parentID, "task_again", msg.TaskStatusCompleted), reportedAt),
		taskStarted(parentID, "toolu_again", "task_again", "ran twice"),
		taskStarted(parentID, "toolu_failed", "task_failed", "failed"),
		at(taskUpdated(parentID, "task_failed", msg.TaskStatusFailed), reportedAt),
		taskStarted(parentID, "toolu_marked", "task_marked", "marked"),
		at(taskUpdated(parentID, "task_marked", msg.TaskStatusCompleted), reportedAt),
	)

	updatedAtBefore := map[string]time.Time{}
	for _, id := range []string{"br_completed_left_idle", "br_cancelled_left_error", "br_codex_thread_left_error"} {
		row, err := st.GetSession(id)
		if err != nil {
			t.Fatal(err)
		}
		updatedAtBefore[id] = row.UpdatedAt
	}

	want := map[string]SubagentEndRepairDecision{
		"br_completed_left_idle":     SubagentEndRepairWritesReportedEnd,
		"br_cancelled_left_error":    SubagentEndRepairWritesReportedEnd,
		"br_codex_thread_left_error": SubagentEndRepairWritesReportedEnd,
		"br_only_server_close":       SubagentEndRepairLeftTaskNotEndedInParentLog,
		"br_started_again":           SubagentEndRepairLeftTaskNotEndedInParentLog,
		"br_already_failed":          SubagentEndRepairLeftAtReportedEnd,
		"br_no_task":                 SubagentEndRepairLeftNoTaskInParentLog,
		"br_marked_by_person":        SubagentEndRepairLeftMarkedByPerson,
	}
	checkDecisions := func(report SubagentEndRepairReport, want map[string]SubagentEndRepairDecision) {
		t.Helper()
		if len(report.Rows) != len(want) {
			t.Fatalf("the repair read %d rows; want %d: %+v", len(report.Rows), len(want), report.Rows)
		}
		for _, row := range report.Rows {
			if row.Decision != want[row.SessionID] {
				t.Errorf("%s: decision %q; want %q (report %+v)", row.SessionID, row.Decision, want[row.SessionID], row.ParentReport)
			}
		}
	}

	dryRun, err := m.RepairSubagentEndsFromParentLogs(false)
	if err != nil {
		t.Fatalf("dry run: %v", err)
	}
	checkDecisions(dryRun, want)
	if dryRun.Written || dryRun.Counts[SubagentEndRepairWritesReportedEnd] != 3 {
		t.Errorf("dry run written=%v counts=%v; want not written, 3 to write", dryRun.Written, dryRun.Counts)
	}
	if row, _ := st.GetSession("br_completed_left_idle"); row.State != string(msg.SessionIdle) {
		t.Fatalf("the dry run moved a row to %q", row.State)
	}

	if _, err := m.RepairSubagentEndsFromParentLogs(true); err != nil {
		t.Fatalf("repair: %v", err)
	}
	for id, wantState := range map[string]msg.SessionState{
		"br_completed_left_idle":     msg.SessionCompleted,
		"br_cancelled_left_error":    msg.SessionAborted,
		"br_codex_thread_left_error": msg.SessionCompleted,
	} {
		row, err := st.GetSession(id)
		if err != nil {
			t.Fatal(err)
		}
		if row.State != string(wantState) || row.Status == nil || row.Status.Reason != msg.ReasonTaskEndRepairedFromParentLog || row.Status.ReasonDetail == "" {
			t.Errorf("%s reads %q (%+v); want %s, %s, with a detail", id, row.State, row.Status, wantState, msg.ReasonTaskEndRepairedFromParentLog)
			continue
		}
		if !row.Status.ChangedAt.Equal(reportedAt) {
			t.Errorf("%s changed_at %s; want the report's time %s", id, row.Status.ChangedAt, reportedAt)
		}
		if !row.UpdatedAt.Equal(updatedAtBefore[id]) {
			t.Errorf("%s updated_at moved from %s to %s; the repair is not activity", id, updatedAtBefore[id], row.UpdatedAt)
		}
		if row.FolderName != store.ArchiveFolder {
			t.Errorf("%s is in folder %q; an ended sub-agent is filed in %q", id, row.FolderName, store.ArchiveFolder)
		}
	}
	for _, id := range []string{"br_only_server_close", "br_started_again", "br_no_task", "br_marked_by_person"} {
		row, err := st.GetSession(id)
		if err != nil {
			t.Fatal(err)
		}
		if row.Status != nil && row.Status.Reason == msg.ReasonTaskEndRepairedFromParentLog {
			t.Errorf("%s was written, though the repair should leave it", id)
		}
	}

	// A second run no longer reads the rows it moved to completed and aborted,
	// and writes nothing.
	for _, id := range []string{"br_completed_left_idle", "br_cancelled_left_error", "br_codex_thread_left_error"} {
		delete(want, id)
	}
	again, err := m.RepairSubagentEndsFromParentLogs(true)
	if err != nil {
		t.Fatalf("second run: %v", err)
	}
	checkDecisions(again, want)
	if again.Counts[SubagentEndRepairWritesReportedEnd] != 0 {
		t.Errorf("a second run would write %d rows; want 0", again.Counts[SubagentEndRepairWritesReportedEnd])
	}
}

// A row whose parent's process runs here belongs to that process's router,
// whatever the log says.
func TestRepairSubagentEndsLeavesARunningParentsRows(t *testing.T) {
	m, _, _ := newSingleCopyTestManager(t)
	row := m.decideSubagentEndRepair(&store.Session{SessionID: "br_sub", ManagerSessionID: "br_parent", State: string(msg.SessionIdle)}, true, nil)
	if row.Decision != SubagentEndRepairLeftParentProcessRunning {
		t.Errorf("decision %q; want %q", row.Decision, SubagentEndRepairLeftParentProcessRunning)
	}
}

// An end the repair wrote is the parent's report, late, so it holds against a
// sub-agent's own later frames as the live task_* ends do.
func TestARepairedEndHoldsLikeTheParentsReport(t *testing.T) {
	for _, state := range []msg.SessionState{msg.SessionCompleted, msg.SessionAborted, msg.SessionError} {
		d := &derivationState{sessionState: state}
		d.seedStateReason(msg.SessionStatus{State: state, Reason: msg.ReasonTaskEndRepairedFromParentLog})
		if !d.endedByParentTask() {
			t.Errorf("a %s row with reason %s does not hold as an end its parent reported", state, msg.ReasonTaskEndRepairedFromParentLog)
		}
	}
}

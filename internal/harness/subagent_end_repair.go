package harness

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

// Until the 2026-12-14 fix, a subagent's row could end in the wrong state
// although its parent had reported how its task ended: the interrupt line
// Claude Code writes into a cancelled subagent reopened it and the next
// restart marked it error, and every claude-code subagent before 2026-10-05
// sat idle under a parent that said completed. The fix stops new rows going
// wrong and repairs none already stored. RepairSubagentEndsFromParentLogs
// reads each such row's end back from its parent's log, once.

// SubagentEndRepairDecision is what the repair does with one subagent row.
type SubagentEndRepairDecision string

const (
	// SubagentEndRepairWritesReportedEnd: the parent's harness last reported
	// the task ended, and the row does not say so. The row takes the state that
	// report gives (subagentEndState), with reason
	// msg.ReasonTaskEndRepairedFromParentLog.
	SubagentEndRepairWritesReportedEnd SubagentEndRepairDecision = "write_reported_end"
	// SubagentEndRepairLeftAtReportedEnd: the row already says what the report says.
	SubagentEndRepairLeftAtReportedEnd SubagentEndRepairDecision = "left_already_at_reported_end"
	// SubagentEndRepairLeftParentProcessRunning: the parent's process runs here
	// or a runner may still hold it, so its router owns the row.
	SubagentEndRepairLeftParentProcessRunning SubagentEndRepairDecision = "left_parent_process_running"
	// SubagentEndRepairLeftMarkedByPerson: a person set the row's state.
	SubagentEndRepairLeftMarkedByPerson SubagentEndRepairDecision = "left_marked_by_a_person"
	// SubagentEndRepairLeftNoTaskInParentLog: no task_started in the parent's
	// log names the row.
	SubagentEndRepairLeftNoTaskInParentLog SubagentEndRepairDecision = "left_no_task_in_parent_log"
	// SubagentEndRepairLeftTaskNotEndedInParentLog: the parent's harness last
	// reported the task started, or a status that is not an end.
	SubagentEndRepairLeftTaskNotEndedInParentLog SubagentEndRepairDecision = "left_task_not_ended_in_parent_log"
)

// ParentTaskReport is the newest frame the parent's harness wrote about a
// subagent's task: a task_started, or a frame carrying a task status.
type ParentTaskReport struct {
	EventID    int64     `json:"event_id"`
	TaskID     string    `json:"task_id"`
	Subtype    string    `json:"subtype"`
	TaskStatus string    `json:"task_status,omitempty"`
	ReportedAt time.Time `json:"reported_at"`
}

// SubagentEndRepairRow is one subagent row the repair read, and what it does
// with it. ParentReport is empty when the parent's log names no task of the
// row, and EndState is set only when the decision writes it.
type SubagentEndRepairRow struct {
	SessionID       string                    `json:"session_id"`
	ParentSessionID string                    `json:"parent_session_id"`
	State           msg.SessionState          `json:"state"`
	Reason          msg.SessionStateReason    `json:"reason,omitempty"`
	ParentReport    *ParentTaskReport         `json:"parent_report,omitempty"`
	Decision        SubagentEndRepairDecision `json:"decision"`
	EndState        msg.SessionState          `json:"end_state,omitempty"`
}

// SubagentEndRepairReport is what one run of the repair read and did.
// Written is false for a dry run, which writes nothing.
type SubagentEndRepairReport struct {
	Written bool                              `json:"written"`
	Counts  map[SubagentEndRepairDecision]int `json:"counts"`
	Rows    []SubagentEndRepairRow            `json:"rows"`
}

// subagentStatesTheRepairReads are the states a subagent row was wrongly left
// in: error by a restart or the watchdog, idle by the old end mapping.
var subagentStatesTheRepairReads = []msg.SessionState{msg.SessionError, msg.SessionIdle}

// RepairSubagentEndsFromParentLogs reads every harness subagent row in error
// or idle, finds in its parent's log the newest frame the parent's harness
// wrote about the row's task, and decides what to do with the row. With write
// it writes each end it decided on, through the status write that keeps the
// row's updated_at, since the end is old news and not activity.
//
// Only a frame the harness wrote counts as a report: one with its raw frame.
// The close the server writes when a process exits first
// (taskClosedBecauseItsProcessExited) carries none, and says only that the
// process went, which the row's parent_process_exited already says.
//
// A run stops at the first read or write that fails. Each row is written on
// its own, and a row it wrote is no longer one it would change, so running it
// again carries on where it stopped.
func (m *Manager) RepairSubagentEndsFromParentLogs(write bool) (SubagentEndRepairReport, error) {
	report := SubagentEndRepairReport{Written: write, Counts: map[SubagentEndRepairDecision]int{}, Rows: []SubagentEndRepairRow{}}
	subagents, err := m.store.ListHarnessSubagentsInStates(subagentStatesTheRepairReads...)
	if err != nil {
		return report, err
	}
	for start := 0; start < len(subagents); {
		parentID := subagents[start].ManagerSessionID
		end := start
		for end < len(subagents) && subagents[end].ManagerSessionID == parentID {
			end++
		}
		rows, err := m.repairSubagentEndsOfParent(parentID, subagents[start:end], write)
		if err != nil {
			return report, err
		}
		for _, row := range rows {
			report.Counts[row.Decision]++
			report.Rows = append(report.Rows, row)
		}
		start = end
	}
	return report, nil
}

// repairSubagentEndsOfParent decides, and with write writes, the rows of one
// parent's subagents, reading the parent's log once.
func (m *Manager) repairSubagentEndsOfParent(parentID string, subagents []store.Session, write bool) ([]SubagentEndRepairRow, error) {
	parentRunning := m.HasProcess(parentID) || m.AwaitingRunner(parentID)
	var frames []parentTaskFrame
	if !parentRunning {
		events, err := m.sessionEventLog().ListEvents(parentID, 0, []string{string(msg.EventSystem)})
		if err != nil {
			return nil, fmt.Errorf("read the system events of %s: %w", parentID, err)
		}
		if frames, err = parentTaskFrames(events); err != nil {
			return nil, fmt.Errorf("read the task frames of %s: %w", parentID, err)
		}
	}
	rows := make([]SubagentEndRepairRow, 0, len(subagents))
	for i := range subagents {
		row := m.decideSubagentEndRepair(&subagents[i], parentRunning, frames)
		if write && row.Decision == SubagentEndRepairWritesReportedEnd {
			if err := m.writeRepairedSubagentEnd(&subagents[i], row); err != nil {
				return nil, fmt.Errorf("write the end of %s: %w", row.SessionID, err)
			}
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func (m *Manager) decideSubagentEndRepair(subagent *store.Session, parentRunning bool, frames []parentTaskFrame) SubagentEndRepairRow {
	row := SubagentEndRepairRow{SessionID: subagent.SessionID, ParentSessionID: subagent.ManagerSessionID, State: msg.SessionState(subagent.State)}
	if subagent.Status != nil {
		row.Reason = subagent.Status.Reason
	}
	m.mu.RLock()
	_, subagentHasDerivation := m.derivation[subagent.SessionID]
	m.mu.RUnlock()
	switch {
	case parentRunning || subagentHasDerivation:
		row.Decision = SubagentEndRepairLeftParentProcessRunning
		return row
	case row.Reason == msg.ReasonMarkDoneUser:
		row.Decision = SubagentEndRepairLeftMarkedByPerson
		return row
	}
	row.ParentReport = newestHarnessReportOnSubagent(subagent, frames)
	switch {
	case row.ParentReport == nil:
		row.Decision = SubagentEndRepairLeftNoTaskInParentLog
	case !msg.TaskStatusIsTerminal(row.ParentReport.TaskStatus):
		// A task_started, a status still in progress, or one this build does
		// not know: settle() would not end the row on any of them either.
		row.Decision = SubagentEndRepairLeftTaskNotEndedInParentLog
	default:
		endState, liveReason := subagentEndState(row.ParentReport.TaskStatus)
		if row.State == endState && (row.Reason == liveReason || row.Reason == msg.ReasonTaskEndRepairedFromParentLog) {
			row.Decision = SubagentEndRepairLeftAtReportedEnd
			return row
		}
		row.Decision = SubagentEndRepairWritesReportedEnd
		row.EndState = endState
	}
	return row
}

// writeRepairedSubagentEnd writes the end the parent reported onto the row.
// The status changed when the parent reported it, so that is its changed_at;
// reason_detail names the report. It skips the status observer, which tells
// waiting sessions that a session stopped working: these stopped long ago.
func (m *Manager) writeRepairedSubagentEnd(subagent *store.Session, row SubagentEndRepairRow) error {
	report := row.ParentReport
	ev := &msg.Event{
		Type:            msg.EventSessionStatus,
		Harness:         subagent.Harness,
		BridgeSessionID: subagent.SessionID,
		Timestamp:       time.Now(),
		Status: &msg.SessionStatus{
			State:  row.EndState,
			Reason: msg.ReasonTaskEndRepairedFromParentLog,
			ReasonDetail: fmt.Sprintf("%s reported task %s %s in event %d (%s)",
				row.ParentSessionID, report.TaskID, report.TaskStatus, report.EventID, report.Subtype),
			ChangedAt: report.ReportedAt,
		},
	}
	rowID, err := m.SessionEvents().WriteSessionStatusKeepingUpdatedAt(subagent.SessionID, ev)
	if err != nil {
		return err
	}
	m.sendToSubscribers(subagent.SessionID, StoredEvent{Event: *ev, RowID: rowID})
	return nil
}

// parentTaskFrame is one task frame on a parent's stream, oldest first.
type parentTaskFrame struct {
	eventID int64
	event   msg.Event
}

// parentTaskFrames keeps the frames of a parent's system events that name a
// task, leaving out those a subagent wrote (a harness_parent_id, kept on the
// parent by the router's fail-safe).
func parentTaskFrames(events []json.RawMessage) ([]parentTaskFrame, error) {
	var frames []parentTaskFrame
	for _, raw := range events {
		var ev msg.Event
		if err := json.Unmarshal(raw, &ev); err != nil {
			return nil, fmt.Errorf("decode a system event: %w", err)
		}
		if ev.System == nil || ev.System.TaskID == "" || ev.HarnessParentID != "" {
			continue
		}
		var stored struct {
			EventID int64 `json:"event_id"`
		}
		if err := json.Unmarshal(raw, &stored); err != nil {
			return nil, fmt.Errorf("decode a system event's id: %w", err)
		}
		frames = append(frames, parentTaskFrame{eventID: stored.EventID, event: ev})
	}
	return frames, nil
}

// newestHarnessReportOnSubagent is the newest frame the parent's harness wrote
// about the subagent's task, or nil when no task_started names the subagent.
//
// A task_started names it by the session id the router stamped on it, or by
// the harness session id its row is keyed by, which older frames carry alone.
// Every later frame of the same task is about it, whether or not the router
// stamped it.
func newestHarnessReportOnSubagent(subagent *store.Session, frames []parentTaskFrame) *ParentTaskReport {
	taskIDs := map[string]bool{}
	for _, frame := range frames {
		system := frame.event.System
		if system.Subtype != "task_started" {
			continue
		}
		if system.SubagentSessionID == subagent.SessionID ||
			subagentHarnessSessionID(system.TaskID, system.SubagentHarnessSessionID) == subagent.HarnessSessionID {
			taskIDs[system.TaskID] = true
		}
	}
	var newest *ParentTaskReport
	for _, frame := range frames {
		system := frame.event.System
		if !taskIDs[system.TaskID] || len(frame.event.Raw) == 0 {
			continue
		}
		if system.Subtype != "task_started" && system.TaskStatus == "" {
			continue
		}
		newest = &ParentTaskReport{
			EventID:    frame.eventID,
			TaskID:     system.TaskID,
			Subtype:    system.Subtype,
			TaskStatus: system.TaskStatus,
			ReportedAt: frame.event.Timestamp,
		}
	}
	return newest
}

package harness

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"

	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

// A task a session's harness process started is closed on the session's own
// stream, by a terminal task status, and by nothing else: chat-core's timeline
// draws a spawn row from task_started and a finish row from the close, and the
// two are joined by task id. When the process exits under a running server,
// subagentRouter.settleUnfinished writes that close for every task still open.
// The router lives in memory, though, so when the server itself restarts the
// process dies with nobody left to write it. The startup reconcile ends the
// sub-agent rows, but the parent's timeline kept the spawn open for good, and
// so did a backgrounded shell, which has no row at all.
//
// CloseTasksLeftOpenByReconciledSessions writes those closes after the
// reconcile, reading which tasks are open from the stream itself.

// CloseTasksLeftOpenByReconciledSessions writes, on the stream of each session
// whose process died with the previous server, the close of every task that
// process started and never reported an end for. reconciled is what
// ReconcileStaleSessions answered.
//
// The streams it reads:
//   - each reconciled session that is not itself a harness sub-agent; and
//   - the parent of each reconciled sub-agent, which can be left out of the
//     reconcile by its own state, while the sub-agent it hosted was still
//     running.
//
// A session a runner still holds is in neither list: ResetStaleSessions leaves
// it, and its sub-agents, to the runner, so the tasks of a process that lives
// on are left open, and the router that reads that process after the take-back
// starts from them (subagentRouterResumingTasksLeftOpen).
//
// A failure on one session is logged and the rest are still closed; the
// failures come back joined.
func (m *Manager) CloseTasksLeftOpenByReconciledSessions(reconciled []store.Session) error {
	hostSessionIDs, err := m.sessionsThatHostedTasks(reconciled)
	var failures []error
	if err != nil {
		failures = append(failures, err)
	}
	for _, sessionID := range hostSessionIDs {
		closed, err := m.closeTasksLeftOpen(sessionID)
		if err != nil {
			failures = append(failures, fmt.Errorf("close the tasks left open on %s: %w", sessionID, err))
			continue
		}
		if closed > 0 {
			log.Printf("[reconcile] %s: closed %d task(s) its process left open", sessionID, closed)
		}
	}
	return errors.Join(failures...)
}

// sessionsThatHostedTasks is each session whose stream may hold a task the
// restart left open, once, in the order first met.
func (m *Manager) sessionsThatHostedTasks(reconciled []store.Session) ([]string, error) {
	seen := make(map[string]bool, len(reconciled))
	var out []string
	var failures []error
	for i := range reconciled {
		sess := &reconciled[i]
		if sess.ControlledBy != msg.ControlledByHarness {
			if !seen[sess.SessionID] {
				seen[sess.SessionID] = true
				out = append(out, sess.SessionID)
			}
			continue
		}
		parentID := sess.ManagerSessionID
		if parentID == "" || seen[parentID] {
			continue
		}
		seen[parentID] = true
		parent, err := m.store.GetSession(parentID)
		if err != nil {
			failures = append(failures, fmt.Errorf("read %s, the parent of reconciled sub-agent %s: %w", parentID, sess.SessionID, err))
			continue
		}
		// A sub-agent's frames are routed to its own session, so its stream
		// holds no task of a process; only a process's own session does.
		if parent.ControlledBy == msg.ControlledByHarness {
			continue
		}
		out = append(out, parentID)
	}
	return out, errors.Join(failures...)
}

// closeTasksLeftOpen writes the close of every task left open on sessionID's
// stream and answers how many it closed.
func (m *Manager) closeTasksLeftOpen(sessionID string) (int, error) {
	events, err := m.sessionEventLog().ListEvents(sessionID, 0, []string{string(msg.EventSystem)})
	if err != nil {
		return 0, fmt.Errorf("read its system events: %w", err)
	}
	open, err := tasksLeftOpen(events)
	if err != nil {
		return 0, err
	}
	for _, task := range open {
		if err := m.broadcastDerived(sessionID, taskClosedBecauseItsProcessExited(task.taskID, task.toolUseID, task.subagentSessionID)); err != nil {
			return 0, fmt.Errorf("store the close of task %s: %w", task.taskID, err)
		}
	}
	return len(open), nil
}

// openTask is a task whose latest task_started has no terminal status after it
// on the same stream.
type openTask struct {
	taskID string
	// toolUseID and subagentSessionID are from the latest task_started. Codex
	// announces one task again under each call's own id and closes it by task
	// id alone, so the latest call is as good a join as any.
	toolUseID         string
	subagentSessionID string

	// The rest is what a router needs to take the task back when a runner
	// held its process through a restart (subagentRouter.takeBackTaskLeftOpen),
	// all from the latest task_started.
	taskType                 string
	description              string
	subagentHarnessSessionID string
	parentTaskID             string
	// everyToolUseID is each call id the task was announced under since it
	// last opened, oldest first. A sub-agent's frames name the call that
	// started it, and under Codex that can be any of them.
	everyToolUseID []string
}

// openTaskOf is the task a task_started announces, without the calls it was
// announced under before.
func openTaskOf(started *msg.SystemEvent) openTask {
	return openTask{
		taskID:                   started.TaskID,
		toolUseID:                started.ToolUseID,
		subagentSessionID:        started.SubagentSessionID,
		taskType:                 started.TaskType,
		description:              started.Description,
		subagentHarnessSessionID: started.SubagentHarnessSessionID,
		parentTaskID:             started.ParentTaskID,
	}
}

// tasksLeftOpen reads a stream's system events, oldest first, and answers the
// tasks still open at its end, in the order they were last started.
//
// The rules are the client's (chat-core's timeline selector), so that what is
// closed here is exactly what a client draws as open:
//   - a task is keyed by task id; a frame naming none can never be closed, so
//     it is skipped;
//   - any frame with a terminal status closes its task, not only task_updated
//     and task_notification: the derivation reads it that way too;
//   - a task started again after a close is open again until the next close;
//   - a frame carrying a harness_parent_id is a sub-agent's, kept on this
//     stream by the router's fail-safe, and a client does not draw it.
func tasksLeftOpen(events []json.RawMessage) ([]openTask, error) {
	open := map[string]*openTask{}
	var order []string
	for _, raw := range events {
		var ev msg.Event
		if err := json.Unmarshal(raw, &ev); err != nil {
			return nil, fmt.Errorf("decode a system event: %w", err)
		}
		if ev.System == nil || ev.System.TaskID == "" || ev.HarnessParentID != "" {
			continue
		}
		sys := ev.System
		if sys.Subtype == "task_started" {
			var everyToolUseID []string
			if already, isOpen := open[sys.TaskID]; isOpen {
				everyToolUseID = already.everyToolUseID
			} else {
				order = append(order, sys.TaskID)
			}
			if sys.ToolUseID != "" && !slices.Contains(everyToolUseID, sys.ToolUseID) {
				everyToolUseID = append(everyToolUseID, sys.ToolUseID)
			}
			task := openTaskOf(sys)
			task.everyToolUseID = everyToolUseID
			open[sys.TaskID] = &task
			continue
		}
		if msg.TaskStatusIsTerminal(sys.TaskStatus) {
			delete(open, sys.TaskID)
		}
	}
	out := make([]openTask, 0, len(open))
	for _, taskID := range order {
		if task, ok := open[taskID]; ok {
			out = append(out, *task)
			// A task closed and started again sits in order twice.
			delete(open, taskID)
		}
	}
	return out, nil
}

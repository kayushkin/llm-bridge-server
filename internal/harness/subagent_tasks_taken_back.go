package harness

import (
	"encoding/json"
	"fmt"
	"log"

	"github.com/kayushkin/llm-bridge/msg"
)

// A runner can hold a session's harness process through a restart of this
// server, and the new server takes it back (adoptHeldRunnerSessions). The
// process lives on, and so do the sub-agents and backgrounded shells it was
// running, but the subagentRouter that tracked them lived in the old server's
// memory. The runner resends only the entries after the last one stored, so a
// fresh router never sees those tasks' task_started. Measured from the logs
// of 2026-12-10 to 2026-12-17: in two of 102 take-backs, six sub-agents were
// still at work. Each one's later frames were stored on its parent, its end
// found no task to settle, and five of the six rows were then written off as
// error, parent_process_exited, though their parent reported them completed.
// A sub-agent that sent no frame after the take-back left no trace in the
// logs, so six is the least it happened to.
//
// So a taken-back process gets a router that starts from the tasks the
// stream shows its process still running.

// subagentRouterResumingTasksLeftOpen is the router for a process a runner
// held through this server's restart: a new router, holding every task the
// process announced and has not ended.
//
// A failure to read the stream is logged as an ERROR and the router starts
// empty, which is how every take-back worked before: refusing the take-back
// would end a process that is still working.
func (m *Manager) subagentRouterResumingTasksLeftOpen(sessionID string) *subagentRouter {
	router := newSubagentRouter(m, sessionID)
	open, err := m.tasksLeftOpenByLatestSpawn(sessionID)
	if err != nil {
		log.Printf("[subagent] ERROR: %s: could not read which tasks its process still runs, so their frames will be stored on it: %v", sessionID, err)
		return router
	}
	for _, task := range open {
		router.takeBackTaskLeftOpen(task)
	}
	if len(open) > 0 {
		log.Printf("[subagent] %s: taken back with %d task(s) its process still runs", sessionID, len(open))
	}
	return router
}

// tasksLeftOpenByLatestSpawn is every task left open on sessionID's stream
// since its latest spawn. A task an earlier process of the session left open
// is not this process's, so it is not taken back.
//
// The start of a spawn is the status the manager writes as it registers the
// process, before the process's first entry is stored (reason
// process_spawned).
func (m *Manager) tasksLeftOpenByLatestSpawn(sessionID string) ([]openTask, error) {
	events, err := m.sessionEventLog().ListEvents(sessionID, 0, []string{string(msg.EventSystem), string(msg.EventSessionStatus)})
	if err != nil {
		return nil, fmt.Errorf("read its system and status events: %w", err)
	}
	latestSpawn, err := indexOfLatestSpawn(events)
	if err != nil {
		return nil, err
	}
	return tasksLeftOpen(events[latestSpawn+1:])
}

// indexOfLatestSpawn is the index of the last process_spawned status in
// events, or -1 when there is none.
func indexOfLatestSpawn(events []json.RawMessage) (int, error) {
	for i := len(events) - 1; i >= 0; i-- {
		var status struct {
			Type   msg.EventType `json:"type"`
			Status *struct {
				Reason msg.SessionStateReason `json:"reason"`
			} `json:"status"`
		}
		if err := json.Unmarshal(events[i], &status); err != nil {
			return 0, fmt.Errorf("decode an event: %w", err)
		}
		if status.Type == msg.EventSessionStatus && status.Status != nil && status.Status.Reason == msg.ReasonProcessSpawned {
			return i, nil
		}
	}
	return -1, nil
}

// takeBackTaskLeftOpen puts a task the stream shows still running back in the
// router, where observe would have put it had it seen the task_started: an
// agent with the session that announcement named, under every call id it was
// announced under, and any other kind with the unpromoted tasks, whose
// spawn rows are still the router's to close.
func (r *subagentRouter) takeBackTaskLeftOpen(task openTask) {
	if !msg.TaskTypeIsAgent(task.taskType) {
		r.unpromoted[task.taskID] = &unpromotedTask{taskID: task.taskID, toolUseID: task.toolUseID}
		return
	}
	takenBack := subagentTaskOf(task)
	r.byTaskID[task.taskID] = takenBack
	for _, toolUseID := range task.everyToolUseID {
		r.byToolUse[toolUseID] = takenBack
	}
}

// subagentTaskOf is the router's record of an agent's task its announcement
// left on the stream.
func subagentTaskOf(task openTask) *subagentTask {
	return &subagentTask{
		taskID:      task.taskID,
		description: task.description,
		// ensureSession sets this when it mints a row; a task taken back with
		// its row already named skips that, and route stamps it on each frame.
		harnessSessionID: subagentHarnessSessionID(task.taskID, task.subagentHarnessSessionID),
		// Empty when the mint failed at the announcement; route retries it
		// through ensureSession, as it does for a task this router saw start.
		bridgeID:     task.subagentSessionID,
		parentTaskID: task.parentTaskID,
	}
}

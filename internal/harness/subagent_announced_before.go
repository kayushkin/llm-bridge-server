package harness

import (
	"encoding/json"
	"fmt"
	"log"

	"github.com/kayushkin/llm-bridge/msg"
)

// A subagent that ends and is sent another message runs again. The harness
// announces that run under the new call's id, but Claude Code goes on
// stamping the subagent's frames with the id of the call that first started
// it. A router that saw both announcements knows both ids. One that began
// later does not: a router for a process taken back after a restart of this
// server, whose tasks left open carry only the calls since they last opened,
// or one for a new process that resumed the conversation. Each frame then
// named a call nobody had announced, and was stored on the parent. On
// 2027-01-01 one chat was given 66 messages and over 500 replies of four
// subagents that way, drawn as its own.
//
// The first announcement is still on the parent's stream, so the first frame
// that names an unknown call has it read.

// taskAnnouncedBefore is the task of a call that was announced before this
// router began, or nil when the parent's stream announces no agent under it.
func (r *subagentRouter) taskAnnouncedBefore(toolUseID string) *subagentTask {
	if r.announcedBefore == nil {
		announced, err := r.manager.agentTasksByEveryCall(r.parentID)
		if err != nil {
			r.warnOnce(toolUseID, "ERROR: could not read which subagents were started before, so their frames will be stored on it: %v", err)
			return nil
		}
		r.announcedBefore = announced
	}
	announced, ok := r.announcedBefore[toolUseID]
	if !ok {
		return nil
	}
	task := r.byTaskID[announced.taskID]
	if task == nil {
		// Nothing has said that it runs in this process. Its frames are its
		// own all the same, and it has no end for this process to report.
		task = subagentTaskOf(announced)
		task.settled = true
		r.byTaskID[announced.taskID] = task
	}
	r.byToolUse[toolUseID] = task
	log.Printf("[subagent] %s: frames naming %s are those of %s, which was first started under it", r.parentID, toolUseID, task.bridgeID)
	return task
}

// agentTasksByEveryCall reads every announcement of an agent's task on a
// session's stream, by the id of the call it was announced under.
func (m *Manager) agentTasksByEveryCall(sessionID string) (map[string]openTask, error) {
	events, err := m.sessionEventLog().ListEvents(sessionID, 0, []string{string(msg.EventSystem)})
	if err != nil {
		return nil, fmt.Errorf("read its system events: %w", err)
	}
	byCall := map[string]openTask{}
	for _, raw := range events {
		var ev msg.Event
		if err := json.Unmarshal(raw, &ev); err != nil {
			return nil, fmt.Errorf("decode a system event: %w", err)
		}
		if ev.HarnessParentID != "" || ev.System == nil || ev.System.Subtype != "task_started" ||
			ev.System.TaskID == "" || ev.System.ToolUseID == "" || !msg.TaskTypeIsAgent(ev.System.TaskType) {
			continue
		}
		byCall[ev.System.ToolUseID] = openTaskOf(ev.System)
	}
	return byCall, nil
}

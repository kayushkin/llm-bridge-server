package server

import (
	"encoding/json"
	"fmt"

	"github.com/kayushkin/llm-bridge/msg"
)

// A harness runs a subagent inside its parent's process, and the bridge
// stores the subagent's frames in the subagent's own session. Some ended up on
// the parent: until 2027-01-02, those of a subagent that was sent another
// message and ran on past a restart of the server
// (internal/harness/subagent_announced_before.go). Events are never moved, so
// a page names the session each such entry is the work of as it is read, and
// the chat can say whose words they are.

// nameSessionsOfMisplacedSubagentWork sets WorkOfSessionID on every entry of
// sessionID's page that is the work of a subagent the session started.
//
// In a subagent's own session every entry names the call in its parent that
// started it. The session itself announced no such call, so those entries get
// no session here.
func (s *Server) nameSessionsOfMisplacedSubagentWork(sessionID string, entries map[string]Entry) error {
	isWork := func(e Entry) bool { return e.HarnessParentID != "" && e.Role != "system" }
	any := false
	for _, e := range entries {
		if isWork(e) {
			any = true
			break
		}
	}
	if !any {
		return nil
	}
	sessions, err := s.store.SubagentSessionsByCall(sessionID)
	if err != nil {
		return fmt.Errorf("subagents %s started: %w", sessionID, err)
	}
	for id, e := range entries {
		if isWork(e) && sessions[e.HarnessParentID] != "" {
			e.WorkOfSessionID = sessions[e.HarnessParentID]
			entries[id] = e
		}
	}
	return nil
}

// writtenByHarness says whether the harness put a user message into the
// conversation itself. An event recorded before 2027-01-02 has no field for
// it, and says so only in Claude Code's own line.
func writtenByHarness(ev *msg.Event) bool {
	if ev.WrittenByHarness || ev.Type != msg.EventUserMessage || ev.HarnessParentID == "" || len(ev.Raw) == 0 {
		return ev.WrittenByHarness
	}
	var line struct {
		IsSynthetic bool `json:"isSynthetic"`
	}
	return json.Unmarshal(ev.Raw, &line) == nil && line.IsSynthetic
}

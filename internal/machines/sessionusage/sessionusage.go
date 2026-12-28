// Package sessionusage measures what each session's processes use on the
// machine it is called on: processor time and memory, summed over the
// session's harness and everything its agent started.
//
// Why: a busy machine says nothing about who made it so. On 2026-12-27 this
// server's machine averaged 95% CPU with eight sessions on it, and all eight
// together used an eighth of one core of its six; the database and a photo
// job used the rest. Moving a chat away would have changed nothing.
//
// A process belongs to the session named in its environment. The server gives
// every harness process its session's address (LLM_BRIDGE_SESSION_ACTIONS_URL)
// and children inherit it, so a build left running after the shell that
// started it exited still counts, which a walk down the process tree would
// miss. It reads /proc, so it measures on Linux only.
package sessionusage

import (
	"sync"

	"github.com/kayushkin/llm-bridge/msg"
)

// sessionActionsURLEnvironmentVariable is what the server names it in
// internal/access/login, which a runner does not link.
const sessionActionsURLEnvironmentVariable = "LLM_BRIDGE_SESSION_ACTIONS_URL"

// Collector takes readings. It keeps the previous one, since processor time
// is counted from it. Safe for concurrent use.
type Collector struct {
	mu       sync.Mutex
	previous *processReading
}

// NewCollector returns a Collector with no previous reading.
func NewCollector() *Collector { return &Collector{} }

// AddTo measures the sessions on this machine into stats.Sessions, which
// stays nil where they cannot be measured. A failure is named in
// stats.CollectionErrors, as machinestats names its own.
func (c *Collector) AddTo(stats *msg.MachineStats) {
	usage, err := c.collect()
	if err != nil {
		stats.CollectionErrors = append(stats.CollectionErrors, "session usage: "+err.Error())
		return
	}
	stats.Sessions = usage
}

package harness

import (
	"log"

	"github.com/kayushkin/llm-bridge-server/internal/machines/runnerprotocol"
	"github.com/kayushkin/llm-bridge/msg"
)

// Repository copies over the runner connection: the runner reports every git
// work tree under its user's ~/repos (runnerprotocol/repository_copies.go),
// and the registry hands each report to its receiver, which keeps the latest
// per machine.

// SetRepositoryCopiesReceiver sets what receives runners' repository copies.
func (r *RunnerRegistry) SetRepositoryCopiesReceiver(receiver func(machineID string, report msg.RepositoryCopiesReport)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.repositoryCopiesReceiver = receiver
}

// handleRepositoryCopies hands a repository_copies frame to the registry's
// receiver, under this connection's machine id rather than anything the
// runner says.
func (c *RunnerConnection) handleRepositoryCopies(m *runnerprotocol.RunnerMessage) {
	if m.RepositoryCopies == nil {
		log.Printf("[runner-server] repository_copies from %s with no payload", c.MachineName)
		return
	}
	c.registry.mu.RLock()
	receiver := c.registry.repositoryCopiesReceiver
	c.registry.mu.RUnlock()
	if receiver == nil {
		return
	}
	receiver(c.MachineID, *m.RepositoryCopies)
}

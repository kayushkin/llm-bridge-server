package harness

import (
	"log"
	"slices"
	"sync"

	"github.com/kayushkin/llm-bridge-server/internal/machines/runnerprotocol"
	"github.com/kayushkin/llm-bridge/msg"
)

// Harness logins on this server's own machine. A runner reports its machine's
// logins over its connection (runner_harness_logins.go); this server asks its
// own harness CLIs the same questions on the same cadence
// (machineroutes.StartLocalHarnessLoginChecks) and keeps the answer here, so
// placement, the machine page and the sign-in alert read every machine alike.

// localHarnessLoginReport is the latest answer for this machine.
type localHarnessLoginReport struct {
	mu     sync.Mutex
	logins []runnerprotocol.HarnessLogin
}

// RecordLocalHarnessLogins keeps this machine's latest login check and logs
// each harness whose state changed.
func (m *Manager) RecordLocalHarnessLogins(logins []runnerprotocol.HarnessLogin) {
	m.localHarnessLogins.mu.Lock()
	previous := m.localHarnessLogins.logins
	m.localHarnessLogins.logins = slices.Clone(logins)
	m.localHarnessLogins.mu.Unlock()
	for _, login := range logins {
		if before, ok := harnessLoginOf(previous, login); !ok || before.State != login.State {
			log.Printf("[harness-logins] this machine: %s is %s: %s", login.Harness, login.State, login.Detail)
		}
	}
}

// LocalHarnessLogins is this machine's latest login check, or nil before the
// first one finishes.
func (m *Manager) LocalHarnessLogins() []runnerprotocol.HarnessLogin {
	m.localHarnessLogins.mu.Lock()
	defer m.localHarnessLogins.mu.Unlock()
	return slices.Clone(m.localHarnessLogins.logins)
}

// MachineHarnessLogins is what is known about the harness logins of a
// machine: connected says whether anything can report for it now (always for
// this server's machine, while its runner is connected for a runner machine),
// and logins is nil when no report has arrived. A machine reached over SSH
// reports nothing.
func (m *Manager) MachineHarnessLogins(machine *msg.Machine) (logins []runnerprotocol.HarnessLogin, connected bool) {
	switch machine.Transport {
	case msg.TransportLocal:
		return m.LocalHarnessLogins(), true
	case msg.TransportRunner:
		if m.runners == nil {
			return nil, false
		}
		connection := m.runners.Get(machine.Name)
		if connection == nil || connection.MachineID != machine.ID {
			return nil, false
		}
		return connection.HarnessLogins(), true
	case msg.TransportSSH:
		return nil, false
	default:
		return nil, false
	}
}

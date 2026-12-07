package harness

import (
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/harness/sessioncgroups"
)

// sessionMemory is how the manager keeps each local harness process in a
// cgroup of its own (package sessioncgroups says why). The server installs it
// with SetSessionCgroups; until then, and when the unit does not delegate its
// cgroup, local sessions start as before, in the server's own cgroup.
type sessionMemory struct {
	mu        sync.Mutex
	hierarchy *sessioncgroups.Hierarchy
	limits    func() sessioncgroups.Limits
	// live holds the cgroup of each session whose local process is running.
	live map[string]*sessioncgroups.SessionCgroup
	// spawning marks a session whose cgroup is made and whose process is
	// being started, so a release of its previous process leaves it alone.
	spawning map[string]bool
}

// exitedProcessGrace is how long a release waits for the processes of a
// session whose output just ended to leave its cgroup: a harness closes its
// standard output a moment before it exits.
const exitedProcessGrace = 10 * time.Second

// SetSessionCgroups installs the delegated cgroup hierarchy and the limits each
// new local spawn gets, read at the spawn so a changed setting applies to the
// next process without a restart. A hierarchy that is unavailable leaves local
// sessions unlimited, and says why once, here.
func (m *Manager) SetSessionCgroups(hierarchy *sessioncgroups.Hierarchy, limits func() sessioncgroups.Limits) {
	m.memory.mu.Lock()
	m.memory.hierarchy = hierarchy
	m.memory.limits = limits
	m.memory.mu.Unlock()
	if err := hierarchy.Unavailable(); err != nil {
		log.Printf("[session-cgroups] ERROR local sessions run without a memory limit of their own, in the server's cgroup: %v", err)
		return
	}
	log.Printf("[session-cgroups] each local session runs in a cgroup of its own under %s", hierarchy.SessionsDirectory())
	m.removeFinishedSessionCgroups()
}

// SessionCgroupsUnavailable is nil when local sessions get cgroups of their
// own, and otherwise why they do not.
func (m *Manager) SessionCgroupsUnavailable() error {
	m.memory.mu.Lock()
	defer m.memory.mu.Unlock()
	if m.memory.hierarchy == nil {
		return fmt.Errorf("the server installed no session cgroups")
	}
	return m.memory.hierarchy.Unavailable()
}

// SessionCgroupHierarchy is the installed hierarchy, nil before
// SetSessionCgroups.
func (m *Manager) SessionCgroupHierarchy() *sessioncgroups.Hierarchy {
	m.memory.mu.Lock()
	defer m.memory.mu.Unlock()
	return m.memory.hierarchy
}

// cgroupForLocalSpawn returns the cgroup a local spawn of the session starts
// in, nil when sessions get none. A hierarchy that is there but cannot make
// the session's cgroup fails the spawn: starting it unlimited anyway would
// hide the fault until the next memory incident. Every non-nil answer must be
// followed by trackLocalSpawnCgroupAfterStart.
func (m *Manager) cgroupForLocalSpawn(sessionID string) (*sessioncgroups.SessionCgroup, error) {
	m.memory.mu.Lock()
	hierarchy, limits := m.memory.hierarchy, m.memory.limits
	if hierarchy == nil || hierarchy.Unavailable() != nil {
		m.memory.mu.Unlock()
		return nil, nil
	}
	if m.memory.spawning == nil {
		m.memory.spawning = make(map[string]bool)
	}
	m.memory.spawning[sessionID] = true
	m.memory.mu.Unlock()

	var wanted sessioncgroups.Limits
	if limits != nil {
		wanted = limits()
	}
	cgroup, err := hierarchy.ForSession(sessionID, wanted)
	if err != nil {
		m.memory.mu.Lock()
		delete(m.memory.spawning, sessionID)
		m.memory.mu.Unlock()
		return nil, fmt.Errorf("give session %s a cgroup of its own: %w", sessionID, err)
	}
	return cgroup, nil
}

// trackLocalSpawnCgroupAfterStart records the cgroup a session's process
// started in, so its exit can report memory kills and remove it; when the
// start failed it removes the cgroup at once.
func (m *Manager) trackLocalSpawnCgroupAfterStart(sessionID string, cgroup *sessioncgroups.SessionCgroup, startErr error) {
	if cgroup == nil {
		return
	}
	cgroup.CloseDirectory()
	m.memory.mu.Lock()
	delete(m.memory.spawning, sessionID)
	if startErr == nil {
		if m.memory.live == nil {
			m.memory.live = make(map[string]*sessioncgroups.SessionCgroup)
		}
		m.memory.live[sessionID] = cgroup
		m.memory.mu.Unlock()
		return
	}
	m.memory.mu.Unlock()
	if _, err := cgroup.RemoveIfEmpty(); err != nil {
		log.Printf("[session-cgroups] ERROR session %s: remove the cgroup of a spawn that failed: %v", sessionID, err)
	}
}

// releaseLocalSpawnCgroup runs when a session's local process has ended: it
// logs every process the kernel killed for passing the session's memory limit,
// and removes the cgroup unless something the agent started still runs in it
// or a new process of the same session has started meanwhile.
func (m *Manager) releaseLocalSpawnCgroup(sessionID string, cgroup *sessioncgroups.SessionCgroup) {
	if kills, err := cgroup.OOMKillsSinceStart(); err != nil {
		log.Printf("[session-cgroups] ERROR session %s: read memory kills from %s: %v", sessionID, cgroup.Directory(), err)
	} else if kills > 0 {
		limit, _ := cgroup.MaximumBytes()
		log.Printf("[session-cgroups] ERROR session %s: the kernel killed %d process(es) in it for passing its memory limit of %d MiB", sessionID, kills, limit>>20)
	}
	deadline := time.Now().Add(exitedProcessGrace)
	for {
		m.memory.mu.Lock()
		respawned := m.memory.spawning[sessionID] || m.memory.live[sessionID] != nil
		m.memory.mu.Unlock()
		if respawned {
			return
		}
		removed, err := cgroup.RemoveIfEmpty()
		if err != nil {
			log.Printf("[session-cgroups] ERROR session %s: %v", sessionID, err)
			return
		}
		if removed {
			break
		}
		if time.Now().After(deadline) {
			log.Printf("[session-cgroups] session %s: processes it started still run in %s; its cgroup and limit stay until they end", sessionID, cgroup.Directory())
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	m.removeFinishedSessionCgroups()
}

// releaseLocalSpawnCgroupOf takes the session's cgroup out of the live set and
// releases it in the background, so an exit's cleanup does not wait on it.
func (m *Manager) releaseLocalSpawnCgroupOf(sessionID string) {
	m.memory.mu.Lock()
	cgroup := m.memory.live[sessionID]
	delete(m.memory.live, sessionID)
	m.memory.mu.Unlock()
	if cgroup != nil {
		go m.releaseLocalSpawnCgroup(sessionID, cgroup)
	}
}

// removeFinishedSessionCgroups deletes the cgroups of earlier sessions whose
// leftover processes have since ended, keeping every session that has a
// process now or is starting one.
func (m *Manager) removeFinishedSessionCgroups() {
	m.memory.mu.Lock()
	hierarchy := m.memory.hierarchy
	keep := make(map[string]bool, len(m.memory.live)+len(m.memory.spawning))
	for sessionID := range m.memory.live {
		keep[sessionID] = true
	}
	for sessionID := range m.memory.spawning {
		keep[sessionID] = true
	}
	m.memory.mu.Unlock()
	if hierarchy == nil {
		return
	}
	if removed, err := hierarchy.RemoveEmptySessionCgroups(keep); err != nil {
		log.Printf("[session-cgroups] ERROR clearing finished session cgroups: %v", err)
	} else if removed > 0 {
		log.Printf("[session-cgroups] removed %d finished session cgroups", removed)
	}
}

// LocalFreeMemoryForSessions is how much memory a new local session could
// have now: the lower of the kernel's MemAvailable and, when sessions run in
// the service's delegated cgroup, the room left under the service's
// memory.high, past which the kernel slows every process in the service.
func (m *Manager) LocalFreeMemoryForSessions() (int64, error) {
	free, err := sessioncgroups.HostAvailableMemoryBytes()
	if err != nil {
		return 0, err
	}
	hierarchy := m.SessionCgroupHierarchy()
	if hierarchy == nil || hierarchy.Unavailable() != nil {
		return free, nil
	}
	current, high, err := hierarchy.ServiceMemory()
	if err != nil {
		return 0, err
	}
	if high > 0 && high-current < free {
		free = max(high-current, 0)
	}
	return free, nil
}

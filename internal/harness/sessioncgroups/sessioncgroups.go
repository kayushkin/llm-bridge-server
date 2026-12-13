// Package sessioncgroups gives each harness process this server starts on its
// own machine a cgroup of its own, with a memory limit, so one session's job
// cannot take the memory every other session and the server itself run in.
//
// Why: until 2026-12 every session, and everything its agent started, ran in
// the server's own cgroup (llm-bridge.service), which had one soft limit for
// all of them. On 2026-12-03 and 2026-12-04 a fan-out of outfit-fitting
// delegates each ran a Python job of 4 to 8 GB on a 16 GB machine; the
// kernel slowed every process in the service and earlyoom then killed
// unrelated Claude Code sessions. With a cgroup per session the kernel kills
// the biggest process inside the session that went over its limit, and no
// other.
//
// How: the unit delegates its cgroup to the server (Delegate=, with
// DelegateSubgroup=server so the server itself runs in a leaf of it). At
// start Discover enables the memory and pids controllers below the service's
// cgroup and makes a "sessions" cgroup beside "server"; each spawn gets
// sessions/<session id>, and the process starts inside it (clone3 with
// CLONE_INTO_CGROUP), so every child the agent starts is counted there too.
//
//	/sys/fs/cgroup/system.slice/llm-bridge.service/   memory.high from the unit
//	├── server/                                       this process and its own helpers
//	└── sessions/
//	    ├── br_…/                                     memory.max, memory.swap.max
//	    └── br_…/
package sessioncgroups

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// cgroupFilesystemRoot is where the unified cgroup hierarchy is mounted.
const cgroupFilesystemRoot = "/sys/fs/cgroup"

// serverLeafName is the cgroup the unit's DelegateSubgroup= puts the server in.
const serverLeafName = "server"

// sessionsCgroupName is the cgroup beside the server's that holds one cgroup
// per session.
const sessionsCgroupName = "sessions"

// controllersForSessions are the controllers enabled for the session cgroups:
// memory for the limit, pids so a fork loop in one session stays in it.
var controllersForSessions = []string{"memory", "pids"}

// Limits is what one session's cgroup may hold.
type Limits struct {
	// MaximumBytes is memory.max, 0 for no limit. Past it the kernel reclaims
	// what it can and then kills the biggest process in the session.
	MaximumBytes int64
	// SwapMaximumBytes is memory.swap.max: how much of the session may sit in
	// swap. 0 means none.
	SwapMaximumBytes int64
}

// memory.high is left at "max" on purpose. Measured 2026-12-07 on kernel
// 6.8: with memory.high at 85% of memory.max and no swap, a process filling
// 512 MB under a 64 MiB limit was throttled at memory.high, the kernel kept
// reclaiming its page cache to hold it under memory.max, and it sat in
// uninterruptible sleep for five minutes without ever being killed. A session
// that crawls forever is worse than one whose runaway command is killed and
// reported, so the only limit is memory.max. Swap is held to
// SwapMaximumBytes for the same reason: a session swapping under its limit
// crawls the same way.

// Hierarchy is the server's delegated cgroup tree, or why there is none.
type Hierarchy struct {
	serviceDirectory  string
	sessionsDirectory string
	unavailable       error
}

// Discover finds the cgroup this process runs in, prepares the sessions
// cgroup beside it, and starts one process in a session cgroup to prove a
// spawn can. It never fails: a server whose unit does not delegate its cgroup,
// or whose check failed, still runs, and Unavailable says why its sessions are
// not limited.
func Discover() *Hierarchy {
	own, err := ownCgroupDirectory()
	if err != nil {
		return &Hierarchy{unavailable: err}
	}
	hierarchy := discoverFrom(own)
	if hierarchy.unavailable != nil {
		return hierarchy
	}
	if err := hierarchy.startOneProcessInASessionCgroup(); err != nil {
		return &Hierarchy{unavailable: fmt.Errorf("a process could not be started in a session cgroup: %w", err)}
	}
	return hierarchy
}

func discoverFrom(ownDirectory string) *Hierarchy {
	if filepath.Base(ownDirectory) != serverLeafName {
		return &Hierarchy{unavailable: fmt.Errorf("this process runs in cgroup %s, not in a leaf named %q: the unit must set Delegate= and DelegateSubgroup=%s", ownDirectory, serverLeafName, serverLeafName)}
	}
	service := filepath.Dir(ownDirectory)
	if err := enableControllers(service); err != nil {
		return &Hierarchy{unavailable: err}
	}
	sessions := filepath.Join(service, sessionsCgroupName)
	if err := os.Mkdir(sessions, 0o755); err != nil && !errors.Is(err, os.ErrExist) {
		return &Hierarchy{unavailable: fmt.Errorf("make the sessions cgroup %s: %w", sessions, err)}
	}
	if err := enableControllers(sessions); err != nil {
		return &Hierarchy{unavailable: err}
	}
	return &Hierarchy{serviceDirectory: service, sessionsDirectory: sessions}
}

// Available reports whether sessions get cgroups of their own.
func (h *Hierarchy) Available() bool { return h != nil && h.unavailable == nil }

// Unavailable is nil when sessions get cgroups of their own, and otherwise why not.
func (h *Hierarchy) Unavailable() error {
	if h == nil {
		return errors.New("no cgroup hierarchy was discovered")
	}
	return h.unavailable
}

// SessionsDirectory is the cgroup that holds one cgroup per session.
func (h *Hierarchy) SessionsDirectory() string { return h.sessionsDirectory }

// ownCgroupDirectory reads this process's cgroup v2 path from /proc/self/cgroup.
func ownCgroupDirectory() (string, error) {
	data, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return "", fmt.Errorf("read /proc/self/cgroup: %w", err)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		// The unified hierarchy's line is "0::<path>".
		if rest, ok := strings.CutPrefix(line, "0::"); ok {
			return filepath.Join(cgroupFilesystemRoot, rest), nil
		}
	}
	return "", errors.New("/proc/self/cgroup has no unified (cgroup v2) entry")
}

// enableControllers turns on controllersForSessions for the children of directory.
func enableControllers(directory string) error {
	available, err := os.ReadFile(filepath.Join(directory, "cgroup.controllers"))
	if err != nil {
		return fmt.Errorf("read the controllers of %s: %w", directory, err)
	}
	have := strings.Fields(string(available))
	var enable []string
	for _, controller := range controllersForSessions {
		found := false
		for _, name := range have {
			if name == controller {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("cgroup %s does not offer the %s controller (it offers %q): the unit must delegate it", directory, controller, strings.TrimSpace(string(available)))
		}
		enable = append(enable, "+"+controller)
	}
	if err := writeCgroupFile(filepath.Join(directory, "cgroup.subtree_control"), strings.Join(enable, " ")); err != nil {
		return fmt.Errorf("enable %s for the children of %s: %w", strings.Join(controllersForSessions, " and "), directory, err)
	}
	return nil
}

// SessionCgroup is one session's cgroup, open for a spawn.
type SessionCgroup struct {
	directory string
	file      *os.File
	// oomKillsAtStart is memory.events' oom_kill when the spawn began, so a
	// kill can be told apart from one an earlier spawn of the session took.
	oomKillsAtStart int64
}

// ForSession makes or reuses the cgroup of one session and sets its limits.
// A cgroup left from an earlier spawn of the session is reused, with whatever
// it still holds: processes that outlived that spawn are the same session's.
func (h *Hierarchy) ForSession(sessionID string, limits Limits) (*SessionCgroup, error) {
	if err := h.Unavailable(); err != nil {
		return nil, err
	}
	if sessionID == "" || strings.ContainsAny(sessionID, "/\x00") || sessionID == "." || sessionID == ".." {
		return nil, fmt.Errorf("session id %q cannot name a cgroup", sessionID)
	}
	directory := filepath.Join(h.sessionsDirectory, sessionID)
	if err := os.Mkdir(directory, 0o755); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, fmt.Errorf("make cgroup %s: %w", directory, err)
	}
	if err := writeLimits(directory, limits); err != nil {
		return nil, err
	}
	file, err := os.Open(directory)
	if err != nil {
		return nil, fmt.Errorf("open cgroup %s: %w", directory, err)
	}
	cgroup := &SessionCgroup{directory: directory, file: file}
	cgroup.oomKillsAtStart, err = cgroup.oomKills()
	if err != nil {
		file.Close()
		return nil, err
	}
	return cgroup, nil
}

func writeLimits(directory string, limits Limits) error {
	maximum := "max"
	if limits.MaximumBytes > 0 {
		maximum = strconv.FormatInt(limits.MaximumBytes, 10)
	}
	swap := strconv.FormatInt(max(limits.SwapMaximumBytes, 0), 10)
	for _, setting := range []struct{ file, value string }{
		{"memory.high", "max"},
		{"memory.max", maximum},
		{"memory.swap.max", swap},
	} {
		if err := writeCgroupFile(filepath.Join(directory, setting.file), setting.value); err != nil {
			return fmt.Errorf("set %s of %s to %s: %w", setting.file, directory, setting.value, err)
		}
	}
	return nil
}

// Directory is the cgroup's path.
func (c *SessionCgroup) Directory() string { return c.directory }

// CloseDirectory releases the descriptor a spawn used; call it once the
// process has started (or failed to).
func (c *SessionCgroup) CloseDirectory() {
	if c != nil && c.file != nil {
		c.file.Close()
		c.file = nil
	}
}

// OOMKillsSinceStart is how many processes the kernel killed in this cgroup
// for going over its memory limit since ForSession returned it.
func (c *SessionCgroup) OOMKillsSinceStart() (int64, error) {
	now, err := c.oomKills()
	if err != nil {
		return 0, err
	}
	return now - c.oomKillsAtStart, nil
}

func (c *SessionCgroup) oomKills() (int64, error) {
	return readKeyedValue(filepath.Join(c.directory, "memory.events"), "oom_kill")
}

// MaximumBytes is the cgroup's memory.max now, 0 for no limit.
func (c *SessionCgroup) MaximumBytes() (int64, error) {
	data, err := os.ReadFile(filepath.Join(c.directory, "memory.max"))
	if err != nil {
		return 0, err
	}
	value := strings.TrimSpace(string(data))
	if value == "max" {
		return 0, nil
	}
	return strconv.ParseInt(value, 10, 64)
}

// RemoveIfEmpty deletes the cgroup once nothing runs in it, and reports
// whether it did. Processes the agent left running keep it, and with it their
// limit, until they end; RemoveEmptySessionCgroups clears it then.
func (c *SessionCgroup) RemoveIfEmpty() (bool, error) {
	c.CloseDirectory()
	return removeIfEmpty(c.directory)
}

func removeIfEmpty(directory string) (bool, error) {
	populated, err := readKeyedValue(filepath.Join(directory, "cgroup.events"), "populated")
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return true, nil
		}
		return false, err
	}
	if populated != 0 {
		return false, nil
	}
	if err := os.Remove(directory); err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, fmt.Errorf("remove cgroup %s: %w", directory, err)
	}
	return true, nil
}

// RemoveEmptySessionCgroups deletes every session cgroup nothing runs in,
// except those of the sessions named in keep (spawns in flight).
func (h *Hierarchy) RemoveEmptySessionCgroups(keep map[string]bool) (removed int, err error) {
	if !h.Available() {
		return 0, nil
	}
	entries, err := os.ReadDir(h.sessionsDirectory)
	if err != nil {
		return 0, fmt.Errorf("list %s: %w", h.sessionsDirectory, err)
	}
	var problems []error
	for _, entry := range entries {
		if !entry.IsDir() || keep[entry.Name()] {
			continue
		}
		gone, removeErr := removeIfEmpty(filepath.Join(h.sessionsDirectory, entry.Name()))
		if removeErr != nil {
			problems = append(problems, removeErr)
			continue
		}
		if gone {
			removed++
		}
	}
	return removed, errors.Join(problems...)
}

// LocalSessionHostMemory reads the sibling service that owns local chat
// processes. Its memory.high is the limit used when admitting new chats.
func (h *Hierarchy) LocalSessionHostMemory() (int64, int64, error) {
	host := Hierarchy{serviceDirectory: filepath.Join(filepath.Dir(h.serviceDirectory), "llm-bridge-session-host.service")}
	return host.ServiceMemory()
}

// ServiceMemory is the memory the whole service holds now and its memory.high
// (0 when it has none), read from the service's own cgroup.
func (h *Hierarchy) ServiceMemory() (currentBytes, highBytes int64, err error) {
	if err := h.Unavailable(); err != nil {
		return 0, 0, err
	}
	current, err := readSingleValue(filepath.Join(h.serviceDirectory, "memory.current"))
	if err != nil {
		return 0, 0, err
	}
	data, err := os.ReadFile(filepath.Join(h.serviceDirectory, "memory.high"))
	if err != nil {
		return 0, 0, err
	}
	if value := strings.TrimSpace(string(data)); value != "max" {
		highBytes, err = strconv.ParseInt(value, 10, 64)
		if err != nil {
			return 0, 0, fmt.Errorf("parse memory.high of %s: %w", h.serviceDirectory, err)
		}
	}
	return current, highBytes, nil
}

// HostAvailableMemoryBytes is the kernel's MemAvailable: memory a new process
// can have without swapping, page cache it can drop included.
func HostAvailableMemoryBytes() (int64, error) {
	file, err := os.Open("/proc/meminfo")
	if err != nil {
		return 0, err
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) >= 2 && fields[0] == "MemAvailable:" {
			kibibytes, err := strconv.ParseInt(fields[1], 10, 64)
			if err != nil {
				return 0, fmt.Errorf("parse MemAvailable: %w", err)
			}
			return kibibytes * 1024, nil
		}
	}
	if err := scanner.Err(); err != nil {
		return 0, err
	}
	return 0, errors.New("/proc/meminfo has no MemAvailable line")
}

// writeCgroupFile writes a value into a file the kernel made. It never makes
// the file: one that is missing means its controller is not enabled there.
func writeCgroupFile(path, value string) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_TRUNC, 0)
	if err != nil {
		return err
	}
	if _, err := file.WriteString(value); err != nil {
		file.Close()
		return err
	}
	return file.Close()
}

func readSingleValue(path string) (int64, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	return strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64)
}

// readKeyedValue reads "key value" lines, as memory.events and cgroup.events hold.
func readKeyedValue(path, key string) (int64, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && fields[0] == key {
			return strconv.ParseInt(fields[1], 10, 64)
		}
	}
	return 0, fmt.Errorf("%s has no %s line", path, key)
}

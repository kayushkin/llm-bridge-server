package sessioncgroups

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// fakeServiceCgroup lays out the files Discover reads and writes for a service
// cgroup that offers the given controllers, with the server in its leaf.
func fakeServiceCgroup(t *testing.T, offered string) (service, server string) {
	t.Helper()
	service = filepath.Join(t.TempDir(), "llm-bridge.service")
	server = filepath.Join(service, serverLeafName)
	if err := os.MkdirAll(server, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(service, "cgroup.controllers"), offered)
	writeFile(t, filepath.Join(service, "cgroup.subtree_control"), "")
	return service, server
}

// fakeSessionCgroup makes the files a kernel puts in a new session cgroup.
func fakeSessionCgroup(t *testing.T, sessions, name, events string) string {
	t.Helper()
	directory := filepath.Join(sessions, name)
	if err := os.Mkdir(directory, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"memory.max", "memory.high", "memory.swap.max"} {
		writeFile(t, filepath.Join(directory, file), "max")
	}
	writeFile(t, filepath.Join(directory, "memory.events"), events)
	return directory
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(data))
}

func TestDiscoverRefusesAProcessOutsideTheServerLeaf(t *testing.T) {
	service, _ := fakeServiceCgroup(t, "cpu memory pids")
	hierarchy := discoverFrom(service) // the service's own cgroup, not its leaf
	if err := hierarchy.Unavailable(); err == nil || !strings.Contains(err.Error(), "DelegateSubgroup") {
		t.Fatalf("Unavailable() = %v, want an error naming DelegateSubgroup", err)
	}
}

func TestDiscoverRefusesAServiceWithoutTheMemoryController(t *testing.T) {
	_, server := fakeServiceCgroup(t, "cpu pids")
	if err := discoverFrom(server).Unavailable(); err == nil || !strings.Contains(err.Error(), "memory") {
		t.Fatalf("Unavailable() = %v, want an error naming the memory controller", err)
	}
}

func TestDiscoverEnablesControllersAndMakesTheSessionsCgroup(t *testing.T) {
	service, server := fakeServiceCgroup(t, "cpu memory pids")
	// The sessions cgroup a real kernel would fill with its own files.
	sessions := filepath.Join(service, sessionsCgroupName)
	if err := os.Mkdir(sessions, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(sessions, "cgroup.controllers"), "memory pids")
	writeFile(t, filepath.Join(sessions, "cgroup.subtree_control"), "")

	hierarchy := discoverFrom(server)
	if err := hierarchy.Unavailable(); err != nil {
		t.Fatalf("Unavailable() = %v", err)
	}
	if got := readFile(t, filepath.Join(service, "cgroup.subtree_control")); got != "+memory +pids" {
		t.Errorf("service subtree_control = %q, want +memory +pids", got)
	}
	if got := readFile(t, filepath.Join(sessions, "cgroup.subtree_control")); got != "+memory +pids" {
		t.Errorf("sessions subtree_control = %q, want +memory +pids", got)
	}
	if hierarchy.SessionsDirectory() != sessions {
		t.Errorf("SessionsDirectory() = %q, want %q", hierarchy.SessionsDirectory(), sessions)
	}
}

func TestForSessionWritesTheLimits(t *testing.T) {
	sessions := t.TempDir()
	hierarchy := &Hierarchy{sessionsDirectory: sessions}
	session := fakeSessionCgroup(t, sessions, "br_1", "low 0\nhigh 0\nmax 0\noom 0\noom_kill 2\n")

	cgroup, err := hierarchy.ForSession("br_1", Limits{MaximumBytes: 6 << 30, SwapMaximumBytes: 1 << 30})
	if err != nil {
		t.Fatalf("ForSession: %v", err)
	}
	defer cgroup.CloseDirectory()
	if got := readFile(t, filepath.Join(session, "memory.max")); got != strconv.FormatInt(6<<30, 10) {
		t.Errorf("memory.max = %s", got)
	}
	if got := readFile(t, filepath.Join(session, "memory.high")); got != "max" {
		t.Errorf("memory.high = %s, want max (a throttled session crawls instead of being killed)", got)
	}
	if got := readFile(t, filepath.Join(session, "memory.swap.max")); got != strconv.FormatInt(1<<30, 10) {
		t.Errorf("memory.swap.max = %s", got)
	}
	// A kill an earlier spawn took is not this spawn's.
	writeFile(t, filepath.Join(session, "memory.events"), "oom_kill 3\n")
	if kills, err := cgroup.OOMKillsSinceStart(); err != nil || kills != 1 {
		t.Errorf("OOMKillsSinceStart() = %d, %v; want 1", kills, err)
	}
}

func TestForSessionWithoutLimitsLeavesMemoryOpenAndSwapShut(t *testing.T) {
	sessions := t.TempDir()
	session := fakeSessionCgroup(t, sessions, "br_2", "oom_kill 0\n")
	cgroup, err := (&Hierarchy{sessionsDirectory: sessions}).ForSession("br_2", Limits{})
	if err != nil {
		t.Fatalf("ForSession: %v", err)
	}
	defer cgroup.CloseDirectory()
	for file, want := range map[string]string{"memory.max": "max", "memory.high": "max", "memory.swap.max": "0"} {
		if got := readFile(t, filepath.Join(session, file)); got != want {
			t.Errorf("%s = %q, want %q", file, got, want)
		}
	}
}

func TestForSessionRefusesAnIDThatIsAPath(t *testing.T) {
	hierarchy := &Hierarchy{sessionsDirectory: t.TempDir()}
	for _, id := range []string{"", "..", "a/b"} {
		if _, err := hierarchy.ForSession(id, Limits{}); err == nil {
			t.Errorf("ForSession(%q) made a cgroup", id)
		}
	}
}

func TestRemoveEmptySessionCgroupsKeepsPopulatedAndKeptOnes(t *testing.T) {
	sessions := t.TempDir()
	for name, populated := range map[string]string{"busy": "1", "kept": "0"} {
		directory := filepath.Join(sessions, name)
		if err := os.Mkdir(directory, 0o755); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(directory, "cgroup.events"), "populated "+populated+"\nfrozen 0\n")
	}
	// An empty cgroup a real kernel lets rmdir take; a plain directory here
	// stands in for it, since rmdir refuses one that holds files.
	if err := os.Mkdir(filepath.Join(sessions, "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(sessions, "empty-events"), "")

	removed, err := (&Hierarchy{sessionsDirectory: sessions}).RemoveEmptySessionCgroups(map[string]bool{"kept": true})
	if err != nil {
		t.Fatalf("RemoveEmptySessionCgroups: %v", err)
	}
	if removed != 1 {
		t.Errorf("removed %d, want 1 (the empty one)", removed)
	}
	for _, name := range []string{"busy", "kept"} {
		if _, err := os.Stat(filepath.Join(sessions, name)); err != nil {
			t.Errorf("%s was removed: %v", name, err)
		}
	}
}

// TestLiveSessionCgroupKillsOnlyTheProcessOverItsLimit runs against the real
// kernel. Run it from a delegated cgroup whose leaf is named "server", e.g.:
//
//	systemd-run --user --scope -p Delegate=yes bash -c \
//	  'mkdir -p /sys/fs/cgroup$(cut -d: -f3 /proc/self/cgroup)/server &&
//	   echo $$ > /sys/fs/cgroup$(cut -d: -f3 /proc/self/cgroup)/server/cgroup.procs &&
//	   SESSIONCGROUPS_LIVE_TEST=1 go test ./internal/harness/sessioncgroups -run Live -v'
func TestLiveSessionCgroupKillsOnlyTheProcessOverItsLimit(t *testing.T) {
	if os.Getenv("SESSIONCGROUPS_LIVE_TEST") != "1" {
		t.Skip("set SESSIONCGROUPS_LIVE_TEST=1 and run from a delegated cgroup (see the comment)")
	}
	hierarchy := Discover()
	if err := hierarchy.Unavailable(); err != nil {
		t.Fatalf("Discover: %v", err)
	}
	leftOver, err := filepath.Glob(filepath.Join(hierarchy.SessionsDirectory(), "start-check-*"))
	if err != nil || len(leftOver) > 0 {
		t.Fatalf("Discover's start check left cgroups behind: %v, %v", leftOver, err)
	}
	cgroup, err := hierarchy.ForSession("live-test-session", Limits{MaximumBytes: 64 << 20})
	if err != nil {
		t.Fatalf("ForSession: %v", err)
	}
	// A shell that outlives the hog, so the cgroup's survivor is visible.
	cmd := exec.Command("bash", "-c", `python3 -c 'b = bytearray(512 << 20); print(len(b))'; echo "hog exit $?"`)
	StartIn(cmd, cgroup)
	output, runErr := cmd.CombinedOutput()
	cgroup.CloseDirectory()
	if runErr != nil {
		t.Fatalf("the shell itself died (%v); only the hog should have: %s", runErr, output)
	}
	if !strings.Contains(string(output), "hog exit 137") {
		t.Errorf("the hog was not killed by the kernel: %s", output)
	}
	kills, err := cgroup.OOMKillsSinceStart()
	if err != nil || kills < 1 {
		t.Errorf("OOMKillsSinceStart() = %d, %v; want at least 1", kills, err)
	}
	removed, err := cgroup.RemoveIfEmpty()
	if err != nil || !removed {
		t.Errorf("RemoveIfEmpty() = %v, %v; want the emptied cgroup removed", removed, err)
	}
}

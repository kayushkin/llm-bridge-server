package main

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/harness/sessioncgroups"
	"github.com/kayushkin/llm-bridge-server/internal/machines/runnerprotocol"
	"github.com/kayushkin/llm-bridge-server/internal/sessionhost"
)

func TestLocalHostChecksItsPeerAndAppliesSessionLimits(t *testing.T) {
	// Run the test binary with systemd-run --uid=$USER -p Delegate="memory pids"
	// -p DelegateSubgroup=server. Leave any real service's hierarchy alone.
	group, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		t.Fatal(err)
	}
	unit, ok := strings.CutPrefix(strings.TrimSpace(string(group)), "0::/system.slice/")
	unit = strings.TrimSuffix(unit, "/server")
	if !ok || !strings.HasPrefix(unit, "bridge-continuity-test-") || strings.Contains(unit, "/") {
		t.Skip("requires a delegated bridge-continuity-test-* service")
	}
	hierarchy := sessioncgroups.Discover()
	if err := hierarchy.Unavailable(); err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(t.TempDir(), "host.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	conn, err := net.DialTimeout("unix", socket, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	accepted, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer accepted.Close()
	for _, peer := range []net.Conn{accepted, conn} {
		if err := sessionhost.CheckPeer(peer, unit); err != nil {
			t.Fatal(err)
		}
		if err := sessionhost.CheckPeer(peer, "unrelated.service"); err == nil {
			t.Fatal("accepted wrong service")
		}
	}
	client := localClient(t.TempDir(), hierarchy)
	defer client.registry.KillAll()
	const sessionID = "br_local_cgroup_test"
	spawn := spawnFrame(sessionID, "spawn_cgroup", talkativeHarness(t)).Spawn
	spawn.MemoryMaximumBytes = 64 << 20
	if err := client.registry.Spawn(sessionID, spawn); err != nil {
		t.Fatal(err)
	}
	process := client.registry.Get(sessionID)
	maximum, err := process.cgroup.MaximumBytes()
	if err != nil || maximum != spawn.MemoryMaximumBytes {
		t.Fatalf("memory limit = %d, %v", maximum, err)
	}
	pid := process.Pid()
	client.registry.ConnectionLost(true, time.Minute)
	if !processIsAlive(pid) {
		t.Fatal("session died on disconnect")
	}
	if err := client.registry.Signal(sessionID, runnerprotocol.RunnerSignalKill); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "the process exits", func() bool { return !processIsAlive(pid) && len(client.registry.HeldSessions()) == 0 })
}

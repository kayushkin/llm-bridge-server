package main

import (
	"context"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"github.com/gorilla/websocket"
	"github.com/kayushkin/llm-bridge-server/internal/harness/sessioncgroups"
	"github.com/kayushkin/llm-bridge-server/internal/machines/runnerprotocol"
	"github.com/kayushkin/llm-bridge-server/internal/sessionhost"
)

// The local service owns the child processes, pipes and output logs. Bridge
// supplies the same executable, working directory, environment and memory
// limits it would have supplied when starting the process itself.
func runLocalHost(socket string) {
	hierarchy := sessioncgroups.Discover()
	if err := hierarchy.Unavailable(); err != nil {
		log.Fatalf("local session cgroups: %v", err)
	}
	const stateDirectory = "/var/lib/llm-bridge-session-host"
	output := filepath.Join(stateDirectory, "session-output")
	// Only a restart of this host ends the processes owning these logs.
	if err := os.RemoveAll(output); err != nil {
		log.Fatalf("clear old session output: %v", err)
	}
	client := localClient(output, hierarchy)
	dialer := websocket.Dialer{HandshakeTimeout: dialTimeout, NetDialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		conn, err := (&net.Dialer{}).DialContext(ctx, "unix", socket)
		if err != nil {
			return nil, err
		}
		if err := sessionhost.CheckPeer(conn, "llm-bridge.service"); err != nil {
			conn.Close()
			return nil, err
		}
		return conn, nil
	}}
	for {
		err := client.connectLocal(context.Background(), &dialer)
		log.Printf("local session host disconnected: %v", err)
		client.registry.ConnectionLost(client.holdSessionsWithoutServer, client.holdWithoutServer)
		time.Sleep(time.Second)
	}
}

func localClient(output string, hierarchy *sessioncgroups.Hierarchy) *Client {
	outgoing := make(chan *runnerprotocol.RunnerMessage, outgoingBuffer)
	registry := NewSubprocessRegistry(outgoing, nil, "", nil)
	registry.local = true
	registry.hierarchy = hierarchy
	registry.outputFolder = output
	return &Client{registry: registry, outgoing: outgoing}
}

func (c *Client) connectLocal(ctx context.Context, dialer *websocket.Dialer) error {
	conn, _, err := dialer.DialContext(ctx, "ws://localhost/runner", nil)
	if err != nil {
		return err
	}
	defer conn.Close()
	return c.serveConnection(ctx, conn, &runnerprotocol.RunnerMessage{
		Type: runnerprotocol.RunnerMsgHello,
		Hello: &runnerprotocol.RunnerHello{
			OS: runtime.GOOS, Arch: runtime.GOARCH, RunnerVersion: Version,
			ProtocolVersion: runnerprotocol.CurrentProtocolVersion,
			HeldSessions:    c.registry.HeldSessions(),
		},
	})
}

func (r *SubprocessRegistry) startProcess(cmd *exec.Cmd, sessionID string, spawn *runnerprotocol.RunnerSpawn) (*sessioncgroups.SessionCgroup, error) {
	if r.hierarchy == nil {
		return nil, cmd.Start()
	}
	group, err := r.hierarchy.ForSession(sessionID, sessioncgroups.Limits{MaximumBytes: spawn.MemoryMaximumBytes, SwapMaximumBytes: spawn.SwapMaximumBytes})
	if err != nil {
		return nil, fmt.Errorf("set limits for %s: %w", sessionID, err)
	}
	sessioncgroups.StartIn(cmd, group)
	err = cmd.Start()
	group.CloseDirectory()
	if err != nil {
		if _, removeErr := group.RemoveIfEmpty(); removeErr != nil {
			log.Printf("remove cgroup for %s: %v", sessionID, removeErr)
		}
		return nil, err
	}
	return group, nil
}

func (s *Subprocess) releaseCgroup() {
	if s.cgroup == nil {
		return
	}
	if kills, err := s.cgroup.OOMKillsSinceStart(); err != nil {
		log.Printf("read memory kills for %s: %v", s.sessionID, err)
	} else if kills > 0 {
		log.Printf("session %s exceeded its memory limit, %d processes killed", s.sessionID, kills)
	}
	if _, err := s.cgroup.RemoveIfEmpty(); err != nil {
		log.Printf("remove cgroup for %s: %v", s.sessionID, err)
	}
}

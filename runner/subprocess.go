package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"log"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/kayushkin/llm-bridge/msg"

	"github.com/kayushkin/llm-bridge-server/internal/childprocessenv"
	"github.com/kayushkin/llm-bridge-server/internal/harness/sessioncgroups"

	"github.com/kayushkin/llm-bridge-server/internal/machines/runnerprotocol"
)

// Subprocess wraps a single harness binary spawned for a session. The
// runner owns one Subprocess per active session_id; multiple Subprocesses
// share the same upstream WebSocket via the outgoing channel.
type Subprocess struct {
	cgroup    *sessioncgroups.SessionCgroup
	sessionID string
	cmd       *exec.Cmd
	stdin     io.WriteCloser
	writeMu   sync.Mutex // serializes writes to stdin
}

// Pid returns the subprocess PID, or 0 if it isn't running yet.
func (s *Subprocess) Pid() int {
	if s.cmd.Process == nil {
		return 0
	}
	return s.cmd.Process.Pid
}

// WriteLine writes a single line to the subprocess stdin. The runner
// preserves the canonical NDJSON contract: data is the line content
// without trailing newline, the runner appends "\n".
func (s *Subprocess) WriteLine(data string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if _, err := s.stdin.Write([]byte(data + "\n")); err != nil {
		return fmt.Errorf("subprocess %s stdin: %w", s.sessionID, err)
	}
	return nil
}

// Signal delivers an OS signal mapped from the wire signal type. Returns
// an error if the process is no longer running.
func (s *Subprocess) Signal(sig runnerprotocol.RunnerSignalType) error {
	if s.cmd.Process == nil {
		return fmt.Errorf("subprocess %s not running", s.sessionID)
	}
	switch sig {
	case runnerprotocol.RunnerSignalInterrupt:
		return s.cmd.Process.Signal(syscall.SIGINT)
	case runnerprotocol.RunnerSignalKill:
		if s.cmd.SysProcAttr != nil && s.cmd.SysProcAttr.Setpgid {
			return syscall.Kill(-s.Pid(), syscall.SIGKILL)
		}
		return s.cmd.Process.Kill()
	default:
		return fmt.Errorf("unknown signal: %s", sig)
	}
}

// SubprocessRegistry tracks active subprocesses by session ID. Methods are
// safe for concurrent use.
type SubprocessRegistry struct {
	local     bool
	hierarchy *sessioncgroups.Hierarchy
	mu        sync.Mutex
	procs     map[string]*Subprocess
	// startingStdin holds, per session whose Spawn is still running, the
	// stdin lines that arrived before its process did. The bridge sends a
	// session's first input right behind its Spawn, and Spawn runs off the
	// read loop, so the input can win: the runner used to drop it ("stdin for
	// unknown session") and the harness then waited forever for a prompt
	// (br_1792016658336160620, 2026-10-14).
	startingStdin     map[string][]string
	outgoing          chan<- *runnerprotocol.RunnerMessage // single shared sink to the WS writer
	installCurrentBin func(harness msg.Harness) (string, error)
	serverURL         string // propagated to subprocesses as LLMBRIDGE_SERVER
	services          *ServiceRegistry

	// Spawns the server gave a SpawnID, whose output is numbered and kept
	// (sequenced_session.go). outputFolder holds their logs.
	sequenced    map[string]*sequencedSession
	outputFolder string
	// connection is the context of the connection to the server, or nil
	// while there is none. A sequenced spawn sends only while it is set.
	connection context.Context
	// holdTimer limits how long held spawns work with no server.
	holdTimer *time.Timer
}

// NewSubprocessRegistry constructs a registry that ships subprocess output
// onto outgoing. installCurrentBin is invoked when a Spawn request names a
// harness whose wrapper is not on PATH, or whose wrapper on PATH is the copy
// the runner itself installed under ~/.local/bin, so that copy follows the
// bridge's; the returned absolute path is used for the exec. A wrapper
// installed anywhere else is the machine owner's and is left alone. nil
// disables both (Spawn fails fast on a missing wrapper).
//
// services owns long-lived backend daemons declared in spawn manifests
// (e.g. inber-server). Provided at construction so Spawn can ensure
// those backends are running before forking the wrapper.
//
// serverURL is exported to every spawned subprocess as LLMBRIDGE_SERVER so
// wrappers can refer back to the bridge for any side-channel needs.
func NewSubprocessRegistry(outgoing chan<- *runnerprotocol.RunnerMessage, installCurrentBin func(harness msg.Harness) (string, error), serverURL string, services *ServiceRegistry) *SubprocessRegistry {
	return &SubprocessRegistry{
		procs:             make(map[string]*Subprocess),
		startingStdin:     make(map[string][]string),
		outgoing:          outgoing,
		installCurrentBin: installCurrentBin,
		serverURL:         serverURL,
		services:          services,
		sequenced:         make(map[string]*sequencedSession),
		outputFolder:      sequencedOutputFolder(),
	}
}

// Connected records the context of a new connection to the server; Spawn
// starts sending a sequenced spawn's output under it.
func (r *SubprocessRegistry) Connected(ctx context.Context) {
	r.mu.Lock()
	r.connection = ctx
	r.mu.Unlock()
}

// Disconnected records that the connection to the server is gone.
func (r *SubprocessRegistry) Disconnected() {
	r.mu.Lock()
	r.connection = nil
	r.mu.Unlock()
}

// Signal delivers the server's signal to a session's process. Killing a
// sequenced spawn also says the server wants no more of its output.
func (r *SubprocessRegistry) Signal(sessionID string, signal runnerprotocol.RunnerSignalType) error {
	r.mu.Lock()
	process, session := r.procs[sessionID], r.sequenced[sessionID]
	r.mu.Unlock()
	if signal == runnerprotocol.RunnerSignalKill && session != nil {
		r.discardSequenced(session)
		return nil
	}
	if process == nil {
		return nil
	}
	return process.Signal(signal)
}

// Get returns the Subprocess for a session or nil if none.
// BeginSpawn marks a session as starting, so DeliverStdin holds its input
// until Spawn has a process to give it to. Call it on the read loop, before
// handing the Spawn to a goroutine.
func (r *SubprocessRegistry) BeginSpawn(sessionID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, running := r.procs[sessionID]; !running {
		r.startingStdin[sessionID] = []string{}
	}
}

// AbandonSpawn forgets a session whose Spawn failed, with any input held for it.
func (r *SubprocessRegistry) AbandonSpawn(sessionID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.startingStdin, sessionID)
}

// DeliverStdin writes a line to the session's process, or holds it while
// the session is starting. It reports false for a session that is neither.
func (r *SubprocessRegistry) DeliverStdin(sessionID, line string) (bool, error) {
	r.mu.Lock()
	if held, starting := r.startingStdin[sessionID]; starting {
		r.startingStdin[sessionID] = append(held, line)
		r.mu.Unlock()
		return true, nil
	}
	sp := r.procs[sessionID]
	r.mu.Unlock()
	if sp == nil {
		return false, nil
	}
	return true, sp.WriteLine(line)
}

func (r *SubprocessRegistry) Get(sessionID string) *Subprocess {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.procs[sessionID]
}

// Spawn forks a new harness subprocess for the given Spawn request and
// starts the I/O pump goroutines. Returns an error if the process cannot
// be started; on success the caller can immediately Send Stdin/Signal
// against the registry.
//
// On any subprocess exit (clean or error) the registry sends an Exit
// message upstream and removes the entry. Stdout/Stderr lines are
// streamed as RunnerMsgStdout / RunnerMsgStderr events.
func (r *SubprocessRegistry) Spawn(sessionID string, spawn *runnerprotocol.RunnerSpawn) error {
	r.mu.Lock()
	if _, exists := r.procs[sessionID]; exists {
		r.mu.Unlock()
		return fmt.Errorf("subprocess already exists for session %s", sessionID)
	}
	if held := r.sequenced[sessionID]; held != nil {
		// An earlier spawn of this session ended and its output is still
		// waiting for the server. A new spawn means the server has moved on.
		r.mu.Unlock()
		r.discardSequenced(held)
		r.mu.Lock()
	}
	r.mu.Unlock()

	// Ensure every long-lived backend the harness needs is running on
	// this host before we fork the wrapper. The bridge populates
	// Provision based on the harness's deployment manifest.
	if r.services != nil {
		for _, svc := range spawn.Provision {
			if err := r.services.Ensure(svc); err != nil {
				return fmt.Errorf("provision %s: %w", svc.Name, err)
			}
		}
	}

	cmd, err := r.command(sessionID, spawn)
	if err != nil {
		return err
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		stdin.Close()
		return fmt.Errorf("stdout pipe: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		stdin.Close()
		stdout.Close()
		return fmt.Errorf("stderr pipe: %w", err)
	}

	// A spawn with a SpawnID keeps its output in a log. Opened before the
	// process starts: a process whose output cannot be kept must not run.
	var sequenced *sequencedSession
	if spawn.SpawnID != "" {
		sequenced, err = r.beginSequenced(sessionID, spawn.SpawnID)
		if err != nil {
			stdin.Close()
			stdout.Close()
			stderr.Close()
			return err
		}
	}

	group, err := r.startProcess(cmd, sessionID, spawn)
	if err != nil {
		stdin.Close()
		stdout.Close()
		stderr.Close()
		if sequenced != nil {
			r.forgetSequenced(sequenced)
		}
		return fmt.Errorf("start %s: %w", cmd.Path, err)
	}

	sp := &Subprocess{
		cgroup:    group,
		sessionID: sessionID,
		cmd:       cmd,
		stdin:     stdin,
	}
	if sequenced != nil {
		sequenced.mutex.Lock()
		sequenced.process = sp
		sequenced.mutex.Unlock()
	}

	// Send the harness's start params as the first stdin line. This mirrors
	// what llm-bridge-server's local subprocess transport does — the harness
	// expects a JSON-RPC "start" request to initialize the session.
	startReq := fmt.Sprintf(`{"method":"start","params":%s}`, string(spawn.StartParams))
	if err := sp.WriteLine(startReq); err != nil {
		cmd.Process.Kill()
		if sequenced != nil {
			cmd.Process.Wait()
			sp.releaseCgroup()
			r.forgetSequenced(sequenced)
		}
		return fmt.Errorf("send start: %w", err)
	}

	// Input that arrived while the process was starting goes in first, after
	// the start line and before anything later; registering under the same
	// lock keeps that order.
	r.mu.Lock()
	for _, line := range r.startingStdin[sessionID] {
		if err := sp.WriteLine(line); err != nil {
			delete(r.startingStdin, sessionID)
			r.mu.Unlock()
			cmd.Process.Kill()
			if sequenced != nil {
				cmd.Process.Wait()
				sp.releaseCgroup()
				r.forgetSequenced(sequenced)
			}
			return fmt.Errorf("deliver input that arrived during the spawn: %w", err)
		}
	}
	delete(r.startingStdin, sessionID)
	r.procs[sessionID] = sp
	connection := r.connection
	r.mu.Unlock()

	log.Printf("[runner] spawned %s (session=%s pid=%d)", cmd.Path, sessionID, sp.Pid())

	if sequenced != nil {
		stdoutDone := make(chan struct{})
		go r.pumpSequencedStdout(sequenced, stdout, stdoutDone)
		go r.pumpSequencedStderr(sessionID, stderr)
		go r.waitSequencedExit(sequenced, sp, stdout, stdoutDone)
		if connection != nil {
			r.startSending(connection, sequenced, 0)
		}
		return nil
	}

	go r.pumpStdout(sessionID, stdout)
	go r.pumpStderr(sessionID, stderr)
	go r.waitExit(sessionID, sp)

	return nil
}

// pumpStdout reads NDJSON lines from a subprocess stdout and ships each
// upstream as a Stdout RunnerMessage. Exits when the pipe closes.
func (r *SubprocessRegistry) pumpStdout(sessionID string, stdout io.ReadCloser) {
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 0, 1024*1024), 4*1024*1024) // up to 4MB lines
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			continue
		}
		r.outgoing <- &runnerprotocol.RunnerMessage{
			Type:      runnerprotocol.RunnerMsgStdout,
			SessionID: sessionID,
			Stdout:    &runnerprotocol.RunnerStdout{Data: line},
		}
	}
	if err := scanner.Err(); err != nil {
		log.Printf("[runner] stdout scanner error (session=%s): %v", sessionID, err)
	}
}

// pumpStderr ships subprocess stderr lines upstream, line by line, for
// server-side logging. Not parsed.
func (r *SubprocessRegistry) pumpStderr(sessionID string, stderr io.ReadCloser) {
	scanner := bufio.NewScanner(stderr)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			continue
		}
		r.outgoing <- &runnerprotocol.RunnerMessage{
			Type:      runnerprotocol.RunnerMsgStderr,
			SessionID: sessionID,
			Stderr:    &runnerprotocol.RunnerStderr{Data: line},
		}
	}
}

// waitExit blocks until the subprocess exits, then sends an Exit message
// and deregisters the subprocess. Always runs exactly once per Spawn.
func (r *SubprocessRegistry) waitExit(sessionID string, sp *Subprocess) {
	err := sp.cmd.Wait()
	exitCode := 0
	errStr := ""
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			exitCode = exitErr.ExitCode()
		} else {
			errStr = err.Error()
		}
	}
	r.mu.Lock()
	delete(r.procs, sessionID)
	r.mu.Unlock()
	log.Printf("[runner] exit session=%s code=%d err=%q", sessionID, exitCode, errStr)
	r.outgoing <- &runnerprotocol.RunnerMessage{
		Type:      runnerprotocol.RunnerMsgExit,
		SessionID: sessionID,
		Exit:      &runnerprotocol.RunnerExit{ExitCode: exitCode, Error: errStr},
	}
}

// KillAll terminates every active subprocess. Used on shutdown / WS
// disconnect when we cannot deliver further messages to or from the
// server. Does not send Exit messages — by the time KillAll is called,
// the WS is gone.
func (r *SubprocessRegistry) KillAll() {
	r.mu.Lock()
	procs := make([]*Subprocess, 0, len(r.procs))
	for _, sp := range r.procs {
		procs = append(procs, sp)
	}
	r.mu.Unlock()
	for _, sp := range procs {
		if sp.cmd.Process != nil {
			sp.cmd.Process.Kill()
		}
	}
	// The sequenced spawns' processes were killed above; their logs go too,
	// since nothing will be left to hand back.
	r.mu.Lock()
	sessions := make([]*sequencedSession, 0, len(r.sequenced))
	for _, session := range r.sequenced {
		sessions = append(sessions, session)
	}
	r.mu.Unlock()
	for _, session := range sessions {
		r.discardSequenced(session)
	}
}

func (r *SubprocessRegistry) command(sessionID string, spawn *runnerprotocol.RunnerSpawn) (*exec.Cmd, error) {
	if r.local {
		if spawn.SpawnID == "" || !filepath.IsAbs(spawn.BinaryPath) {
			return nil, fmt.Errorf("local session %s requires a spawn id and an absolute executable path", sessionID)
		}
		cmd := exec.Command(spawn.BinaryPath)
		cmd.Dir = spawn.WorkingDir
		cmd.Env = childprocessenv.RemoveServerSecrets(spawn.Env)
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		return cmd, nil
	}

	// Every session gets the session commands as they are on the bridge now.
	if _, err := installCurrentSessionTools(r.serverURL); err != nil {
		log.Printf("[runner] WARNING: could not update the session commands for session %s; it gets the copies on disk, if any: %v", sessionID, err)
	}

	// A session given computer use gets the tool as it is on the bridge now.
	if spawn.ComputerUse {
		if _, err := installCurrentComputerUseTool(r.serverURL); err != nil {
			log.Printf("[runner] WARNING: could not update the computer-use tool for session %s; it runs the copy on disk: %v", sessionID, err)
		}
	}

	binPath, err := r.remoteBinary(spawn)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(binPath)
	if spawn.WorkingDir != "" {
		cmd.Dir = spawn.WorkingDir
	}
	// The child gets this runner's environment, less the server's own secrets.
	// A runner on another machine holds none of them; one started beside the
	// server on the same machine must not pass them to an agent either way.
	//
	// Always propagate LLMBRIDGE_SERVER so wrappers can fall back to the
	// bridge's harness-proxy for service-style harnesses (inber, hermes).
	// Spawn-supplied Env wins for everything else.
	cmd.Env = append(childprocessenv.EnvironmentWithoutServerSecrets(), "LLMBRIDGE_SERVER="+r.serverURL)
	if spawn.WorkingDir != "" {
		// exec sets PWD to the working directory by itself only when Env is
		// left unset, and this code used to rely on that.
		if workingDirectory, err := filepath.Abs(spawn.WorkingDir); err == nil {
			cmd.Env = append(cmd.Env, "PWD="+workingDirectory)
		}
	}
	if len(spawn.Env) > 0 {
		cmd.Env = append(cmd.Env, spawn.Env...)
	}
	// The session commands come first on PATH, so the agent runs the copies
	// that match this bridge.
	sessionToolsPath, haveSessionTools, err := pathWithSessionTools(cmd.Env)
	if err != nil {
		return nil, fmt.Errorf("find the session commands: %w", err)
	}
	if haveSessionTools {
		cmd.Env = append(cmd.Env, sessionToolsPath)
	}

	return cmd, nil
}

func (r *SubprocessRegistry) remoteBinary(spawn *runnerprotocol.RunnerSpawn) (string, error) {
	if spawn.BinaryPath != "" {
		return spawn.BinaryPath, nil
	}
	bin := msg.HarnessBinaryName(spawn.Harness)
	if bin == "" {
		return "", fmt.Errorf("unknown harness type: %s", spawn.Harness)
	}
	resolved, lookErr := exec.LookPath(bin)
	managed, managedErr := harnessBinaryPath(spawn.Harness)
	runnerInstalled := managedErr == nil && resolved == managed
	if lookErr == nil && !runnerInstalled {
		return resolved, nil
	}
	if r.installCurrentBin == nil {
		if lookErr != nil {
			return "", fmt.Errorf("binary not found on PATH: %s (no fetch hook configured)", bin)
		}
		return resolved, nil
	}
	installed, err := r.installCurrentBin(spawn.Harness)
	if err == nil {
		return installed, nil
	}
	if lookErr != nil {
		return "", fmt.Errorf("binary not found on PATH: %s; auto-fetch failed: %w", bin, err)
	}
	log.Printf("[runner] WARNING: could not check %s against the bridge, running the copy on disk, which may be out of date: %v", resolved, err)
	return resolved, nil
}

package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"github.com/kayushkin/llm-bridge-server/internal/authstoreclient"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"

	"github.com/kayushkin/llm-bridge-server/internal/machines/runnerprotocol"
)

// PingIntervalSecs is the app-level ping cadence advertised to runners in
// the Welcome message. The runner sends a WebSocket ping at this rate; the
// server's pong handler resets the read deadline to keep the conn alive.
const RunnerPingIntervalSecs = 30

// runnerWriteTimeout bounds how long a single WS write may block before
// the connection is considered dead.
const runnerWriteTimeout = 10 * time.Second

// runnerOutgoingBuffer is the per-connection write queue depth. Sized to
// absorb short network stalls; once full, message producers (RunnerProcess
// Send/Kill, etc.) return an error rather than block indefinitely.
const runnerOutgoingBuffer = 256

// errRunnerAcceptOvertaken ends an accept whose runner dialed again before the
// server was done with it.
var errRunnerAcceptOvertaken = errors.New("the runner dialed again before this connection was ready; the later connection takes its place")

// RunnerRegistry tracks every llm-bridge-runner currently dialed in to
// this server. Indexed by Machine.Name (the canonical name resolved
// from the bearer token at handshake) so the harness manager can route
// Spawn requests to the right connection. Methods are safe for
// concurrent use.
type RunnerRegistry struct {
	localMachineID string
	mu             sync.RWMutex
	conns          map[string]*RunnerConnection // machineName → connection
	// latestAccepts is the connection whose Hello came last for each machine,
	// from that Hello until it closes, registered or not (beginAccept).
	latestAccepts map[string]*RunnerConnection // machineID → connection

	// machineStatsReceiver gets each machine_stats frame, filed under the
	// machine the runner's token belongs to. Nil drops them.
	machineStatsReceiver func(machineID string, stats msg.MachineStats)
	// repositoryCopiesReceiver gets each repository_copies frame, filed the
	// same way (runner_repository_copies.go). Nil drops them.
	repositoryCopiesReceiver func(machineID string, report msg.RepositoryCopiesReport)

	// heldSessions settles the spawns a reconnecting runner says it kept:
	// which the server takes back, and from where. Nil takes none back.
	heldSessions func(connection *RunnerConnection, held []runnerprotocol.RunnerHeldSession) []runnerprotocol.RunnerAdoptSession
	// holdPolicy says whether runners are asked to keep their processes when
	// the connection drops, and how long those may work with no server. Nil
	// asks for no holding.
	holdPolicy func() (hold bool, holdFor time.Duration)

	// startedAt and absentSince say since when a machine has had no runner
	// connected: since it was last seen to go, or since this server started.
	startedAt         time.Time
	absentSince       map[string]time.Time     // machineID → when its connection closed
	firstRegistration map[string]chan struct{} // machine ID → callers waiting at startup

	// diskUsageDeletionReceiver records a deletion a runner reports
	// finished; disconnectReceiver is told when a runner connection closes.
	// Nil drops them (runner_disk_usage.go).
	diskUsageDeletionReceiver func(machineID string, deletion msg.DiskUsageDeletion)
	disconnectReceiver        func(machineID string)
}

// SetLocalMachine enables the local session host on the machine that
// owns the private socket. Terminal sessions still use a direct PTY.
func (r *RunnerRegistry) SetLocalMachine(machineID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.localMachineID = machineID
}

func (r *RunnerRegistry) LocalHostConfigured() bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.localMachineID != ""
}

func (r *RunnerRegistry) LocalHostConnected() bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	conn := r.connectionByIDLocked(r.localMachineID)
	return conn != nil && conn.local && conn.Hello.ProtocolVersion >= runnerprotocol.ProtocolVersionSequencedOutput
}

func (r *RunnerRegistry) UsesHost(machine *msg.Machine, mode msg.SessionMode) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return machine.Transport == msg.TransportRunner || (mode != msg.SessionModePTY && machine.Transport == msg.TransportLocal && r.localMachineID != "" && r.localMachineID == machine.ID)
}

// RestartWouldStopProcess uses the policy this connection actually received.
// A setting change only takes effect on the next welcome.
func (m *Manager) RestartWouldStopProcess(sessionID string) bool {
	process := m.Get(sessionID)
	if hosted, ok := process.(*RunnerProcess); ok && hosted.sequenced() && hosted.conn.keepsSessions {
		return false
	}
	return process != nil
}

// SetHeldSessionsHandler sets what settles a reconnecting runner's held spawns.
func (r *RunnerRegistry) SetHeldSessionsHandler(handler func(connection *RunnerConnection, held []runnerprotocol.RunnerHeldSession) []runnerprotocol.RunnerAdoptSession) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.heldSessions = handler
}

// SetHoldPolicy sets what decides whether runners hold their sessions.
func (r *RunnerRegistry) SetHoldPolicy(policy func() (hold bool, holdFor time.Duration)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.holdPolicy = policy
}

// HoldPolicy is what the server currently asks of runners.
func (r *RunnerRegistry) HoldPolicy() (hold bool, holdFor time.Duration) {
	r.mu.RLock()
	policy := r.holdPolicy
	r.mu.RUnlock()
	if policy == nil {
		return false, 0
	}
	return policy()
}

// MachineHasNoRunnerSince reports whether no runner is connected for the
// machine, and since when.
func (r *RunnerRegistry) MachineHasNoRunnerSince(machineID string) (time.Time, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.connectionByIDLocked(machineID) != nil {
		return time.Time{}, false
	}
	if since, seen := r.absentSince[machineID]; seen {
		return since, true
	}
	return r.startedAt, true
}

func (r *RunnerRegistry) connectionByIDLocked(machineID string) *RunnerConnection {
	for _, connection := range r.conns {
		if connection.MachineID == machineID {
			return connection
		}
	}
	return nil
}

// SetMachineStatsReceiver sets what receives runners' machine stats.
func (r *RunnerRegistry) SetMachineStatsReceiver(receiver func(machineID string, stats msg.MachineStats)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.machineStatsReceiver = receiver
}

// NewRunnerRegistry constructs an empty registry.
func NewRunnerRegistry() *RunnerRegistry {
	return &RunnerRegistry{
		conns:             make(map[string]*RunnerConnection),
		latestAccepts:     make(map[string]*RunnerConnection),
		startedAt:         time.Now(),
		absentSince:       make(map[string]time.Time),
		firstRegistration: make(map[string]chan struct{}),
	}
}

// StartupRunnerWait returns nil when there is no reason to wait. Otherwise
// the channel closes after the runner hands back any live sessions, or when
// the server's reconnect window ends. The normal spawn path then reports
// any missing runner. Retries cannot extend the deadline.
func (r *RunnerRegistry) StartupRunnerWait(machineID string) <-chan struct{} {
	r.mu.Lock()
	defer r.mu.Unlock()
	remaining := time.Until(r.startedAt.Add(runnerReturnMargin))
	if _, disconnected := r.absentSince[machineID]; disconnected || remaining <= 0 {
		return nil
	}
	if r.connectionByIDLocked(machineID) != nil {
		return nil
	}
	if ready := r.firstRegistration[machineID]; ready != nil {
		return ready
	}
	ready := make(chan struct{})
	r.firstRegistration[machineID] = ready
	log.Printf("[runner-server] waiting for machine %s to reconnect after restart", machineID)
	time.AfterFunc(remaining, func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.firstRegistration[machineID] != nil {
			log.Printf("[runner-server] machine %s did not reconnect within %s of startup", machineID, runnerReturnMargin)
			r.endStartupWaitLocked(machineID)
		}
	})
	return ready
}

func (r *RunnerRegistry) endStartupWaitLocked(machineID string) {
	if ready := r.firstRegistration[machineID]; ready != nil {
		close(ready)
		delete(r.firstRegistration, machineID)
	}
}

// Get returns the active connection for a machine name, or nil if no
// runner is currently registered under that name.
func (r *RunnerRegistry) Get(machineName string) *RunnerConnection {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.conns[machineName]
}

// List returns a snapshot of all currently connected runners.
func (r *RunnerRegistry) List() []*RunnerConnection {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]*RunnerConnection, 0, len(r.conns))
	for _, c := range r.conns {
		out = append(out, c)
	}
	return out
}

// beginAccept makes c the machine's latest accept, which overtakes any earlier
// one still being settled: a runner dials again only after giving up on the
// connection before, so only the latest has a runner at the other end. It
// returns the connection registered for the machine until now, nil for none,
// which the caller closes. Both happen under one lock, so what it returns is
// always older than c.
func (r *RunnerRegistry) beginAccept(c *RunnerConnection) (registered *RunnerConnection) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if earlier := r.latestAccepts[c.MachineID]; earlier != nil {
		close(earlier.overtaken)
	}
	r.latestAccepts[c.MachineID] = c
	return r.conns[c.MachineName]
}

// registerUnlessOvertaken makes c the machine's connection and reports whether
// it did. It leaves the registry as it is when a later accept for the machine
// has begun, however long c took to get here.
func (r *RunnerRegistry) registerUnlessOvertaken(c *RunnerConnection) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if c.isOvertaken() {
		return false
	}
	r.conns[c.MachineName] = c
	r.endStartupWaitLocked(c.MachineID)
	return true
}

// deregister removes a connection. No-op if a newer one has taken its slot.
func (r *RunnerRegistry) deregister(c *RunnerConnection) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.latestAccepts[c.MachineID] == c {
		delete(r.latestAccepts, c.MachineID)
	}
	if r.conns[c.MachineName] == c {
		delete(r.conns, c.MachineName)
		r.absentSince[c.MachineID] = time.Now()
	}
}

// RunnerConnection represents one live runner WebSocket session. It owns
// its WS conn, runs a single writer goroutine, and dispatches incoming
// per-session messages to RunnerProcess instances.
type RunnerConnection struct {
	keepsSessions bool
	local         bool
	MachineName   string
	MachineID     string                      // resolved at accept time from the bearer token
	Hello         *runnerprotocol.RunnerHello // received at handshake
	ConnectedAt   time.Time

	conn     *websocket.Conn
	registry *RunnerRegistry
	outgoing chan *runnerprotocol.RunnerMessage

	// overtaken closes when a later Hello arrives for the same machine. From
	// then on this connection must not register, nor touch the machine's
	// sessions.
	overtaken chan struct{}

	mu       sync.Mutex
	sessions map[string]*RunnerProcess // sessionID → RunnerProcess
	closed   bool

	// diskUsageWaiters holds a channel per disk-usage request awaiting its
	// answer; closedSignal closes with the connection, ending every wait.
	diskUsageWaiters map[string]chan *msg.DiskUsageAnswer
	closedSignal     chan struct{}

	// harnessLogins is the runner's latest login report, nil until its
	// first; claudeLoginWaiters holds a channel per Claude login step
	// awaiting the runner's next frame (runner_harness_logins.go).
	harnessLogins      []runnerprotocol.HarnessLogin
	claudeLoginWaiters map[string]chan *runnerprotocol.RunnerClaudeOAuthRecovery
}

// isOvertaken reports whether a later accept for the machine has begun.
func (c *RunnerConnection) isOvertaken() bool {
	select {
	case <-c.overtaken:
		return true
	default:
		return false
	}
}

// SessionCount is how many sessions this runner is running for the server.
func (c *RunnerConnection) SessionCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.sessions)
}

// MachineName getter for external use.
// (Field is exported but accessor reads better at call sites.)
func (c *RunnerConnection) Name() string { return c.MachineName }

// Send queues a message for the writer goroutine. Returns an error if
// the connection is closed or the outgoing buffer is full (i.e. the
// peer is too slow / stalled).
func (c *RunnerConnection) Send(m *runnerprotocol.RunnerMessage) error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return fmt.Errorf("runner connection closed")
	}
	c.mu.Unlock()
	select {
	case c.outgoing <- m:
		return nil
	default:
		return fmt.Errorf("runner outgoing buffer full")
	}
}

// registerSession associates a RunnerProcess with this connection so
// incoming per-session messages can be routed to it.
func (c *RunnerConnection) registerSession(p *RunnerProcess) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sessions[p.sessionID] = p
}

// deregisterSession removes a session and closes its events channel.
func (c *RunnerConnection) deregisterSession(sessionID string) {
	c.mu.Lock()
	p := c.sessions[sessionID]
	delete(c.sessions, sessionID)
	c.mu.Unlock()
	if p != nil {
		p.closeEvents()
	}
}

// close shuts the connection down. All open sessions are torn down.
// Idempotent.
func (c *RunnerConnection) close() {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	if c.closedSignal != nil {
		close(c.closedSignal)
	}
	sessions := make([]*RunnerProcess, 0, len(c.sessions))
	for _, p := range c.sessions {
		sessions = append(sessions, p)
	}
	c.sessions = nil
	c.mu.Unlock()

	c.conn.Close()
	for _, p := range sessions {
		p.closeEvents()
	}
	c.registry.deregister(c)
	c.registry.mu.RLock()
	disconnected := c.registry.disconnectReceiver
	c.registry.mu.RUnlock()
	if disconnected != nil {
		disconnected(c.MachineID)
	}
}

// AcceptRunner wraps a freshly-upgraded WebSocket. The caller has already
// authenticated the bearer token against a Machine row; this method reads
// the Hello, sanity-checks it against the resolved machine, sends Welcome,
// and runs the read+write loop until the connection closes.
func (r *RunnerRegistry) AcceptRunner(ctx context.Context, conn *websocket.Conn, machine *msg.Machine, serverVersion string) error {
	conn.SetReadLimit(8 * 1024 * 1024) // 8MB per frame max

	conn.SetReadDeadline(time.Now().Add(15 * time.Second))
	var hello runnerprotocol.RunnerMessage
	if err := conn.ReadJSON(&hello); err != nil {
		return fmt.Errorf("read hello: %w", err)
	}
	if hello.Type != runnerprotocol.RunnerMsgHello || hello.Hello == nil {
		_ = sendError(conn, "bad_hello", "expected hello message")
		return fmt.Errorf("expected hello, got %s", hello.Type)
	}

	hold, holdFor := r.HoldPolicy()
	rc := &RunnerConnection{
		keepsSessions: hold && hello.Hello.ProtocolVersion >= runnerprotocol.ProtocolVersionSequencedOutput,
		local:         machine.Transport == msg.TransportLocal,
		MachineName:   machine.Name,
		MachineID:     machine.ID,
		Hello:         hello.Hello,
		ConnectedAt:   time.Now(),
		conn:          conn,
		registry:      r,
		outgoing:      make(chan *runnerprotocol.RunnerMessage, runnerOutgoingBuffer),
		sessions:      make(map[string]*RunnerProcess),

		overtaken:    make(chan struct{}),
		closedSignal: make(chan struct{}),
	}

	runnerVersion := hello.Hello.ProtocolVersion
	if runnerVersion == 0 {
		runnerVersion = 1
	}
	if runnerVersion < runnerprotocol.CurrentProtocolVersion-1 {
		_ = sendError(conn, "runner_too_old", fmt.Sprintf("this server speaks runner protocol %d and the one before it; this runner speaks %d and must be updated", runnerprotocol.CurrentProtocolVersion, runnerVersion))
		return fmt.Errorf("runner on %s speaks protocol %d, older than this server accepts", machine.Name, runnerVersion)
	}

	// An older connection for this machine goes first, so the sessions it
	// carried are torn down before any of them is taken back on this one.
	if prev := r.beginAccept(rc); prev != nil {
		log.Printf("[runner-server] replacing stale connection for %s", rc.MachineName)
		prev.close()
	}

	// Held spawns are settled before the connection is offered for new
	// spawns, so nothing can start a second process for a session whose
	// first is about to be handed back.
	var adopt []runnerprotocol.RunnerAdoptSession
	r.mu.RLock()
	heldSessions := r.heldSessions
	r.mu.RUnlock()
	if heldSessions != nil && runnerVersion >= runnerprotocol.ProtocolVersionSequencedOutput {
		adopt = heldSessions(rc, hello.Hello.HeldSessions)
	}
	if rc.isOvertaken() {
		rc.close()
		return errRunnerAcceptOvertaken
	}

	welcome := &runnerprotocol.RunnerMessage{
		Type: runnerprotocol.RunnerMsgWelcome,
		Welcome: &runnerprotocol.RunnerWelcome{
			MachineID:                 machine.ID,
			MachineName:               machine.Name,
			ServerVersion:             serverVersion,
			PingIntervalSecs:          RunnerPingIntervalSecs,
			AcceptedAt:                time.Now(),
			ProtocolVersion:           runnerprotocol.CurrentProtocolVersion,
			HoldSessionsWithoutServer: hold,
			HoldWithoutServerSeconds:  int(holdFor / time.Second),
			Adopt:                     adopt,
		},
	}
	if err := writeRunnerJSON(conn, welcome); err != nil {
		rc.close()
		return fmt.Errorf("send welcome: %w", err)
	}

	// Wake pending starts only after adoption and the welcome both succeeded.
	if !r.registerUnlessOvertaken(rc) {
		rc.close()
		return errRunnerAcceptOvertaken
	}
	deadline := time.Duration(RunnerPingIntervalSecs*3) * time.Second
	conn.SetReadDeadline(time.Now().Add(deadline))
	// Runner sends WS pings every PingIntervalSecs; server (this side)
	// auto-replies pong via the default control-frame handler. The
	// gorilla default Ping handler does NOT extend the read deadline,
	// so we override it: every incoming ping is also our liveness
	// signal. Without this, the server read times out 90s after
	// connection regardless of how many pings the runner sends.
	conn.SetPingHandler(func(message string) error {
		conn.SetReadDeadline(time.Now().Add(deadline))
		return conn.WriteControl(
			websocket.PongMessage,
			[]byte(message),
			time.Now().Add(runnerWriteTimeout),
		)
	})
	conn.SetPongHandler(func(string) error {
		conn.SetReadDeadline(time.Now().Add(deadline))
		return nil
	})

	connCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	go rc.writer(connCtx)
	err := rc.reader()
	cancel()
	rc.close()
	return err
}

// reader reads RunnerMessages until the connection dies. Per-session
// messages are dispatched to the matching RunnerProcess.
func (c *RunnerConnection) reader() error {
	for {
		var m runnerprotocol.RunnerMessage
		if err := c.conn.ReadJSON(&m); err != nil {
			return fmt.Errorf("read: %w", err)
		}
		switch m.Type {
		case runnerprotocol.RunnerMsgStdout:
			c.handleStdout(&m)
		case runnerprotocol.RunnerMsgStderr:
			if m.Stderr != nil {
				log.Printf("[runner:%s/%s stderr] %s", c.MachineName, m.SessionID, m.Stderr.Data)
			}
		case runnerprotocol.RunnerMsgExit:
			c.handleExit(&m)
		case runnerprotocol.RunnerMsgPong:
			// Read deadline is reset by SetPongHandler.
		case runnerprotocol.RunnerMsgPing:
			_ = c.Send(&runnerprotocol.RunnerMessage{Type: runnerprotocol.RunnerMsgPong})
		case runnerprotocol.RunnerMsgMachineStats:
			c.handleMachineStats(&m)
		case runnerprotocol.RunnerMsgDiskUsage:
			c.handleDiskUsage(&m)
		case runnerprotocol.RunnerMsgHarnessLogins:
			c.handleHarnessLogins(&m)
		case runnerprotocol.RunnerMsgRepositoryCopies:
			c.handleRepositoryCopies(&m)
		case runnerprotocol.RunnerMsgClaudeOAuthRecovery:
			c.handleClaudeLoginStep(&m)
		default:
			log.Printf("[runner-server] unexpected message from %s: %s", c.MachineName, m.Type)
		}
	}
}

// handleMachineStats hands a machine_stats frame to the registry's receiver,
// under this connection's machine id rather than anything the runner says.
func (c *RunnerConnection) handleMachineStats(m *runnerprotocol.RunnerMessage) {
	if m.MachineStats == nil {
		log.Printf("[runner-server] machine_stats from %s with no payload", c.MachineName)
		return
	}
	c.registry.mu.RLock()
	receiver := c.registry.machineStatsReceiver
	c.registry.mu.RUnlock()
	if receiver == nil {
		return
	}
	receiver(c.MachineID, m.MachineStats.Stats)
}

// handleStdout parses a runner stdout line as msg.Event and forwards it
// to the matching RunnerProcess events channel.
func (c *RunnerConnection) handleStdout(m *runnerprotocol.RunnerMessage) {
	if m.Stdout == nil || m.SessionID == "" {
		return
	}
	c.mu.Lock()
	p := c.sessions[m.SessionID]
	c.mu.Unlock()
	if p == nil {
		return
	}
	if p.sequenced() {
		p.acceptSequencedOutput(m.Stdout)
		return
	}
	var ev msg.Event
	if err := json.Unmarshal([]byte(m.Stdout.Data), &ev); err != nil {
		log.Printf("[runner-server] %s/%s: parse stdout: %v (line=%q)", c.MachineName, m.SessionID, err, m.Stdout.Data)
		return
	}
	select {
	case p.events <- ev:
	default:
		// Drop on a full event channel — the manager's readEvents loop
		// owns it and is expected to drain promptly. If it can't, the
		// session is wedged and dropping is the lesser evil.
		log.Printf("[runner-server] %s/%s: events buffer full, dropping event", c.MachineName, m.SessionID)
	}
}

// handleExit closes the matching session's events channel.
func (c *RunnerConnection) handleExit(m *runnerprotocol.RunnerMessage) {
	if m.SessionID == "" {
		return
	}
	if m.Exit != nil && m.Exit.Error != "" {
		log.Printf("[runner-server] %s/%s exited: code=%d err=%s", c.MachineName, m.SessionID, m.Exit.ExitCode, m.Exit.Error)
	}
	c.mu.Lock()
	p := c.sessions[m.SessionID]
	c.mu.Unlock()
	if p != nil && p.sequenced() && m.Exit != nil && m.Exit.Sequence != 0 {
		// The exit is an entry like any other: it takes its turn after the
		// lines before it, and the session is closed when it is reached.
		p.acceptSequencedExit(m.Exit)
		return
	}
	c.deregisterSession(m.SessionID)
}

// writer drains outgoing onto the WS conn until the conn dies or ctx
// cancels.
func (c *RunnerConnection) writer(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case m := <-c.outgoing:
			if err := writeRunnerJSON(c.conn, m); err != nil {
				log.Printf("[runner-server] %s: write failed: %v", c.MachineName, err)
				return
			}
		}
	}
}

// writeRunnerJSON marshals m and writes it as a single text frame. Used
// by both the registry (handshake) and the per-connection writer.
func writeRunnerJSON(conn *websocket.Conn, m *runnerprotocol.RunnerMessage) error {
	conn.SetWriteDeadline(time.Now().Add(runnerWriteTimeout))
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return conn.WriteMessage(websocket.TextMessage, data)
}

// sendError sends a RunnerError message and is best-effort — used during
// handshake rejection just before closing.
func sendError(conn *websocket.Conn, code, message string) error {
	return writeRunnerJSON(conn, &runnerprotocol.RunnerMessage{
		Type: runnerprotocol.RunnerMsgError,
		Err:  &runnerprotocol.RunnerError{Code: code, Message: message},
	})
}

// RunnerProcess satisfies HarnessProcess for sessions backed by a remote
// runner. Send/SendCommand/Interrupt/Kill all translate to messages on
// the underlying RunnerConnection's outgoing channel; Events are pushed
// to it by the connection's reader goroutine.
type RunnerProcess struct {
	sessionID string
	conn      *RunnerConnection
	events    chan msg.Event
	closeOnce sync.Once

	// The rest is set only for a sequenced spawn (runner_sequenced.go).
	spawnID string
	store   *store.Store
	// incoming holds entries accepted from the runner and not yet handled.
	incoming chan sequencedEntry
	// handled is how the manager says it has finished the event it was given.
	handled chan struct{}
	// done is closed when the session is torn down on this connection.
	done chan struct{}
	// lastAccepted is the newest entry taken from the runner; only the
	// connection's reader touches it.
	lastAccepted uint64
	// currentSequence is the entry whose event the manager is handling now.
	currentSequence atomic.Uint64
}

// PID returns 0 — the local PID lives on the runner machine and isn't
// reported back. Callers use this only for cosmetic display; 0 is fine.
func (p *RunnerProcess) PID() int { return 0 }

// SessionID returns the bridge session identifier this process serves.
func (p *RunnerProcess) SessionID() string { return p.sessionID }

// Events returns the channel of events streamed back from the remote
// harness. Closed when the remote subprocess exits or the runner
// disconnects.
func (p *RunnerProcess) Events() <-chan msg.Event { return p.events }

// Send writes a user message to the remote harness via the runner. Pass
// blocks=nil for text-only input; pass message="" with blocks for multimodal
// input.
func (p *RunnerProcess) Send(message string, blocks []msg.ContentBlock) error {
	return p.sendRequest("message", MessageParams{Content: message, Blocks: blocks})
}

// SendCommand sends a control command (compact, resume, etc.).
func (p *RunnerProcess) SendCommand(cmd string) error {
	return p.sendRequest(cmd, nil)
}

// SendJSONRPC routes a generic JSON-RPC request through the runner WS to
// the remote harness's stdin. params is preserved byte-for-byte by
// json.RawMessage's marshaller.
func (p *RunnerProcess) SendJSONRPC(method string, params json.RawMessage) error {
	return p.sendRequest(method, params)
}

// Interrupt asks the runner to deliver SIGINT to the subprocess.
func (p *RunnerProcess) Interrupt() error {
	return p.conn.Send(&runnerprotocol.RunnerMessage{
		Type:      runnerprotocol.RunnerMsgSignal,
		SessionID: p.sessionID,
		Signal:    &runnerprotocol.RunnerSignal{Signal: runnerprotocol.RunnerSignalInterrupt},
	})
}

// Kill asks the runner to terminate the subprocess and tears down the
// local events channel. The Exit message coming back from the runner
// will trigger deregisterSession, closing the channel through the
// reader path; this Kill also closes early so callers don't block if
// the runner is unresponsive.
func (p *RunnerProcess) Kill() error {
	err := p.conn.Send(&runnerprotocol.RunnerMessage{
		Type:      runnerprotocol.RunnerMsgSignal,
		SessionID: p.sessionID,
		Signal:    &runnerprotocol.RunnerSignal{Signal: runnerprotocol.RunnerSignalKill},
	})
	if p.sequenced() {
		// The server has given this spawn up. Recorded so a runner that
		// never got the signal is not handed it back after a restart.
		if endErr := p.store.EndRunnerSpawn(p.sessionID, p.spawnID); endErr != nil {
			log.Printf("[runner-server] %s/%s: %v", p.conn.MachineName, p.sessionID, endErr)
		}
	}
	p.conn.deregisterSession(p.sessionID)
	return err
}

// sendRequest builds a JSON-RPC frame matching the harness's stdin
// protocol and ships it as a Stdin runner message.
func (p *RunnerProcess) sendRequest(method string, params any) error {
	req := Request{Method: method}
	if params != nil {
		data, err := json.Marshal(params)
		if err != nil {
			return err
		}
		req.Params = data
	}
	data, err := json.Marshal(req)
	if err != nil {
		return err
	}
	return p.conn.Send(&runnerprotocol.RunnerMessage{
		Type:      runnerprotocol.RunnerMsgStdin,
		SessionID: p.sessionID,
		Stdin:     &runnerprotocol.RunnerStdin{Data: string(data)},
	})
}

// closeEvents closes the events channel exactly once, releasing the
// reader in the harness manager. For a sequenced spawn the goroutine that
// writes to the channel closes it, on seeing done.
func (p *RunnerProcess) closeEvents() {
	p.closeOnce.Do(func() {
		if p.sequenced() {
			close(p.done)
			return
		}
		close(p.events)
	})
}

// startRunner asks the runner registered for inst.Machine.Name to spawn
// the session's harness binary. Returns a HarnessProcess wired into the
// connection so subsequent Send/Kill calls flow through the WS.
//
// Spawn carries Provision — the deployment manifest for service-style
// harnesses (e.g. inber-server). The runner ensures every Provision
// service is installed and running before forking the wrapper, so an
// instance on a remote machine actually deploys the harness's stack
// there rather than expecting it to already exist.
func (m *Manager) startRunner(ctx context.Context, sess *store.Session, inst *msg.Instance, credentialID string, sessionEnvironment []string) (HarnessProcess, error) {
	if m.runners == nil {
		return nil, fmt.Errorf("runner registry not configured")
	}
	if inst.Machine == nil {
		return nil, fmt.Errorf("instance %s missing Machine for runner spawn", inst.ID)
	}
	conn := m.runners.Get(inst.Machine.Name)
	if conn == nil || conn.local {
		return nil, fmt.Errorf("no runner connected for machine %q", inst.Machine.Name)
	}

	params := buildStartParams(sess, credentialID)
	// Not verified here — the path is on the runner's host, not on this one.
	workDir, _ := WorkingDirForSession(sess, inst)

	publicURL := m.publicServerURL
	if publicURL == "" {
		// Empty PublicURL falls back to whatever the runner connected
		// to. For SSH-tunneled deployments the runner's server_url is
		// http://localhost:<port>, which is reachable from the runner
		// (it's the same tunnel) but not from anywhere else — fine
		// here since the runner is the only consumer of these URLs.
		publicURL = "http://localhost:8160"
	}
	reason := "session:" + sess.SessionID
	var credential *authstoreclient.Resolved
	if credentialID != "" {
		resolved, err := resolveAuthCredential(m.authClient, credentialID, reason)
		if err != nil {
			return nil, err
		}
		credential = resolved
	}
	mctx := ManifestContext{
		ServerURL:  publicURL,
		OS:         conn.Hello.OS,
		Arch:       conn.Hello.Arch,
		Credential: credential,
		AuthClient: m.authClient,
		Reason:     reason,
	}
	provision, err := BuildProvision(msg.Harness(sess.Harness), mctx)
	if err != nil {
		// Fail fast — an instance whose harness needs deployment but
		// can't produce a valid manifest (missing credential, etc.)
		// would silently fall back to "wrapper crashes on connect"
		// otherwise.
		return nil, fmt.Errorf("build provision manifest: %w", err)
	}

	return m.spawnOnRunner(conn, sess.SessionID, &runnerprotocol.RunnerSpawn{
		Harness: msg.Harness(sess.Harness), WorkingDir: workDir, StartParams: params, Provision: provision, Env: sessionEnvironment, ComputerUse: sessionHasComputerUse(sess),
	})
}

func (r *RunnerRegistry) connectionByID(machineID string) *RunnerConnection {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.connectionByIDLocked(machineID)
}

func (m *Manager) spawnOnRunner(conn *RunnerConnection, sessionID string, request *runnerprotocol.RunnerSpawn) (HarnessProcess, error) {
	var err error
	rp := &RunnerProcess{
		sessionID: sessionID,
		conn:      conn,
		events:    make(chan msg.Event, 100),
	}
	// A runner that numbers output gets a spawn id, and the spawn is recorded
	// before it is asked for: a server that stops right after asking must
	// still know the spawn when the runner reports holding it.
	spawnID := ""
	if conn.Hello.ProtocolVersion >= runnerprotocol.ProtocolVersionSequencedOutput && m.store != nil {
		spawnID, err = newRunnerSpawnID()
		if err != nil {
			return nil, err
		}
		if err := m.store.RecordRunnerSpawn(sessionID, spawnID, conn.MachineID); err != nil {
			return nil, err
		}
		rp = newSequencedRunnerProcess(sessionID, spawnID, conn, m.store, 0)
	}
	conn.registerSession(rp)

	request.SpawnID = spawnID
	spawn := &runnerprotocol.RunnerMessage{Type: runnerprotocol.RunnerMsgSpawn, SessionID: sessionID, Spawn: request}
	if err := conn.Send(spawn); err != nil {
		if spawnID != "" {
			if endErr := m.store.EndRunnerSpawn(sessionID, spawnID); endErr != nil {
				log.Printf("[runner-server] %s/%s: %v", conn.MachineName, sessionID, endErr)
			}
		}
		conn.deregisterSession(sessionID)
		return nil, fmt.Errorf("send spawn: %w", err)
	}

	return rp, nil
}

// RunnerComputerUse is the computer-use tool the runner on machineName
// reported when it connected, or nil when it is not connected or reported none.
func (m *Manager) RunnerComputerUse(machineName string) *runnerprotocol.ComputerUseTool {
	if m.runners == nil {
		return nil
	}
	conn := m.runners.Get(machineName)
	if conn == nil || conn.Hello == nil {
		return nil
	}
	return conn.Hello.ComputerUse
}

// sessionHasComputerUse reads harness_config "computer_use", which the server
// set to true only after giving the session the runner's tool.
func sessionHasComputerUse(sess *store.Session) bool {
	var cfg struct {
		ComputerUse bool `json:"computer_use"`
	}
	if len(sess.HarnessConfig) == 0 || json.Unmarshal(sess.HarnessConfig, &cfg) != nil {
		return false
	}
	return cfg.ComputerUse
}

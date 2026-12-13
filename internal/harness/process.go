package harness

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"github.com/kayushkin/llm-bridge-server/internal/harness/sessioncgroups"
	"io"
	"log"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/creack/pty"
	"github.com/kayushkin/llm-bridge-server/internal/childprocessenv"
	"github.com/kayushkin/llm-bridge-server/internal/ndjson"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

// HarnessProcess is the runtime handle for a spawned harness session,
// abstracting over the underlying transport (local subprocess, SSH, or
// remote runner over WebSocket). The Manager treats every active session
// as a HarnessProcess so the read/dispatch path is transport-agnostic.
type HarnessProcess interface {
	PID() int
	SessionID() string
	Events() <-chan msg.Event
	// Send writes a user message to the harness. Exactly one of message or
	// blocks should be non-empty: message for text-only input, blocks for
	// multimodal input (text/image/document/audio/video). Setting both is
	// rejected at the HTTP boundary so this layer can stay pass-through.
	Send(message string, blocks []msg.ContentBlock) error
	SendCommand(cmd string) error
	// SendJSONRPC writes a generic JSON-RPC request to the harness's stdin.
	// Used for methods that take params (e.g. resolve_hook). PTY-mode
	// processes return an error; runner-backed processes route via WS.
	SendJSONRPC(method string, params json.RawMessage) error
	Interrupt() error
	Kill() error
}

// Request is sent to harness subprocess via stdin.
type Request struct {
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
}

// StartParams for the "start" method. BridgeSessionID is the routing identifier
// on the wire. HarnessSessionID is the harness-internal id (e.g. Claude Code
// session UUID) the bridge should use when resuming — bridges with their own
// state.db (codex) ignore this and consult their local chain instead;
// state.db-less bridges (jig, aider, openclaw, nanoclaw) use it directly for
// their --resume / equivalent arg.
type StartParams struct {
	BridgeSessionID  string `json:"bridge_session_id"`
	HarnessSessionID string `json:"harness_session_id,omitempty"`
	DisplayName      string `json:"display_name,omitempty"`
	AgentID          string `json:"agent_id,omitempty"`
	CredentialID     string `json:"credential_id,omitempty"`
	Prompt           string `json:"prompt,omitempty"`
	Resume           bool   `json:"resume,omitempty"`
	Fork             string `json:"fork,omitempty"` // parent harness_session_id (the harness UUID to fork from)
	WorkDir          string `json:"work_dir,omitempty"`
	// Model is the registry id the harness must spawn on, decided centrally
	// (internal/server/model_selection.go) and carried here TYPED rather than
	// as an untyped key in the config blob. ModelSelection says which layer
	// chose it. The blob merge in buildStartParams still copies both keys, so
	// a bridge that only reads the blob sees the same values.
	Model          msg.ModelID         `json:"model,omitempty"`
	ModelSelection *msg.ModelSelection `json:"model_selection,omitempty"`
}

// MessageParams for the "message" method. BridgeSessionID is added so a single
// bridge process can host multiple sessions; old bridges (which assume one
// session per process) ignore it harmlessly. Either Content or Blocks carries
// the user's turn — bridges that don't yet support multimodal input ignore
// Blocks and process Content as before.
type MessageParams struct {
	BridgeSessionID string             `json:"bridge_session_id,omitempty"`
	Content         string             `json:"content"`
	Blocks          []msg.ContentBlock `json:"blocks,omitempty"`
}

// InterruptParams for the "interrupt" method.
type InterruptParams struct {
	BridgeSessionID string `json:"bridge_session_id,omitempty"`
}

// CommandParams for generic commands like "compact" / "resume".
type CommandParams struct {
	BridgeSessionID string `json:"bridge_session_id,omitempty"`
}

// CompactParams for the "compact" method. Summary is the optional instruction
// for what the compaction should keep; every harness that supports it declares
// the same `summary` field and reads it out of the params (Claude Code turns it
// into "/compact <summary>", the inber bridge forwards it to inber's own
// compact endpoint).
type CompactParams struct {
	BridgeSessionID string `json:"bridge_session_id,omitempty"`
	Summary         string `json:"summary,omitempty"`
}

// BuildCompactParams renders the params for a "compact" request.
//
// The summary belongs in the params and nowhere else. bridge-server used to
// put it in the method name — it sent "compact:<summary>" — and no harness
// matches that: every one of them switches on the exact string "compact", so a
// compact request carrying a summary was answered with "unknown method" and the
// session was never compacted at all. The one implementation that did accept
// the prefixed form is cmd/mock-harness, which is why the conformance suite
// never saw it fail. The `summary` field the harnesses do read had, in turn,
// no producer: SendCommand only ever sent CommandParams.
//
// With no summary this is byte-identical to what SendCommand sent, so a compact
// with no instruction reaches every harness exactly as it did before.
func BuildCompactParams(bridgeSessionID, summary string) (json.RawMessage, error) {
	return json.Marshal(CompactParams{
		BridgeSessionID: bridgeSessionID,
		Summary:         summary,
	})
}

// buildStartParams creates the start request params for a harness subprocess.
// BridgeSessionID is the stable routing key. HarnessSessionID is the
// harness-internal id (e.g. Claude Code session UUID) when known — bridges
// without state.db use it for their --resume arg.
// Returns merged JSON: base start params + any harness-specific config from the session.
func buildStartParams(sess *store.Session, credentialID string) json.RawMessage {
	params := StartParams{
		BridgeSessionID:  sess.SessionID,
		HarnessSessionID: sess.HarnessSessionID,
		DisplayName:      sess.DisplayName,
		AgentID:          sess.AgentID,
		CredentialID:     credentialID,
		Resume:           sess.HarnessSessionID != "",
	}
	if params.Resume && sess.DisplayName != "" && sess.DisplayName[0] == '/' {
		params.WorkDir = sess.DisplayName
	}
	if sess.ParentID != "" {
		params.Fork = sess.ParentID
	}
	params.Model, params.ModelSelection = modelSelectionFromHarnessConfig(sess.HarnessConfig)

	data, _ := json.Marshal(params)

	// Merge harness-specific config into the start params so the harness
	// receives its own flags without the server needing to understand them.
	if len(sess.HarnessConfig) > 0 {
		var base map[string]json.RawMessage
		json.Unmarshal(data, &base)
		var extra map[string]json.RawMessage
		if json.Unmarshal(sess.HarnessConfig, &extra) == nil {
			for k, v := range extra {
				base[k] = v
			}
		}
		data, _ = json.Marshal(base)
	}

	return data
}

// modelSelectionFromHarnessConfig lifts the centrally decided model out of the
// session's config blob into the typed StartParams fields. Absence is reported
// as absence — an empty id and a nil selection — never guessed. The blob has
// already been validated by the spawn chokepoint's injector by the time this
// runs, which is why an unparseable blob is reported as absent here rather
// than failing a second time.
func modelSelectionFromHarnessConfig(raw json.RawMessage) (msg.ModelID, *msg.ModelSelection) {
	if len(raw) == 0 {
		return "", nil
	}
	var cfg struct {
		Model          msg.ModelID         `json:"model"`
		ModelSelection *msg.ModelSelection `json:"model_selection"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return "", nil
	}
	return cfg.Model, cfg.ModelSelection
}

// Process represents a running harness subprocess.
type Process struct {
	mu        sync.Mutex
	cmd       *exec.Cmd
	stdin     io.WriteCloser
	stdout    io.ReadCloser
	sessionID string
	events    chan msg.Event
	done      chan struct{}
}

// BridgeSessionIDEnvironmentVariable carries the bridge's id for the session
// (br_…) into every local harness child, and through it into every command
// the agent runs. The harness's own id (CLAUDE_CODE_SESSION_ID) is not enough:
// only Claude Code sets one, and the bridge's routes are keyed by this id.
// What reads it: deploy-gate, whose detached deploys send their outcome to
// the session that started them, because the restart they cause can leave
// that session idle with nothing to wake it.
//
// It goes in here, on the local spawns only, and not in the session
// environment that StartOnInstance refuses on ssh and runner transports: it
// is an address, not a credential, and a remote session is no worse for
// lacking it.
const BridgeSessionIDEnvironmentVariable = "LLM_BRIDGE_SESSION_ID"

func localSessionEnvironment(environment []string, sessionID, credentialID string, sessionEnvironment []string) []string {
	environment = append(environment, BridgeSessionIDEnvironmentVariable+"="+sessionID)
	if credentialID != "" {
		environment = append(environment, "LLMBRIDGE_CREDENTIAL_ID="+credentialID)
	}
	environment = append(environment, sessionEnvironment...)
	return environment
}

// StartProcess spawns a harness bridge subprocess.
// If credentialID is non-empty, it's passed to the subprocess via LLMBRIDGE_CREDENTIAL_ID env var.
//
// sessionEnvironment is appended to the child's environment after the
// server's secrets are removed and after LLMBRIDGE_CREDENTIAL_ID: the
// variables that belong to this one session, such as its session agent token.
//
// workingDir is the directory the wrapper runs in; empty inherits
// bridge-server's own. It is the wrapper that moves, not just the agent it
// forks, because that is what the ssh transport's "cd <dir> && <bin>" and the
// runner's WorkingDir have always meant — and because the wrapper resolves
// paths of its own against its current directory, and a harness that keeps
// per-directory state finds none of it from somewhere else.
//
// cgroup, when not nil, is the session's own cgroup (package sessioncgroups):
// the wrapper starts inside it, and so does everything it and its agent start.
func StartProcess(ctx context.Context, binPath string, sess *store.Session, credentialID string, sessionEnvironment []string, workingDir string, cgroup *sessioncgroups.SessionCgroup) (*Process, error) {
	cmd := exec.Command(binPath)
	cmd.Dir = workingDir
	cmd.Env = localSessionEnvironment(childprocessenv.EnvironmentWithoutServerSecrets(), sess.SessionID, credentialID, sessionEnvironment)
	cmd.Stderr = os.Stderr // Surface harness subprocess errors
	// Put the wrapper in its own process group so Kill can reap the whole
	// tree. The wrapper (e.g. llm-bridge-claudecode) forks the real agent
	// (claude) as a child; without a dedicated group the wrapper inherits
	// bridge-server's group and a child-only SIGKILL orphans claude (PPID→1)
	// instead of killing it, leaking ~250MB per session. With Setpgid the new
	// pgid equals the wrapper pid, so Kill can signal -pgid safely.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	sessioncgroups.StartIn(cmd, cgroup)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("stdin pipe: %w", err)
	}

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		stdin.Close()
		return nil, fmt.Errorf("stdout pipe: %w", err)
	}

	if err := cmd.Start(); err != nil {
		stdin.Close()
		stdout.Close()
		return nil, fmt.Errorf("start: %w", err)
	}

	p := &Process{
		cmd:       cmd,
		stdin:     stdin,
		stdout:    stdout,
		sessionID: sess.SessionID,
		events:    make(chan msg.Event, 100),
		done:      make(chan struct{}),
	}

	params := buildStartParams(sess, credentialID)
	if err := p.sendRequest("start", params); err != nil {
		p.Kill()
		return nil, fmt.Errorf("send start: %w", err)
	}

	// Start reading stdout
	go p.readLoop()

	return p, nil
}

// PID returns the process ID.
func (p *Process) PID() int {
	if p.cmd.Process == nil {
		return 0
	}
	return p.cmd.Process.Pid
}

// SessionID returns the session ID.
func (p *Process) SessionID() string {
	return p.sessionID
}

// Events returns the event channel.
func (p *Process) Events() <-chan msg.Event {
	return p.events
}

// Send writes a user message to the harness. Pass blocks=nil for text-only
// input; pass message="" with blocks for multimodal input.
func (p *Process) Send(message string, blocks []msg.ContentBlock) error {
	return p.sendRequest("message", MessageParams{
		BridgeSessionID: p.sessionID,
		Content:         message,
		Blocks:          blocks,
	})
}

// SendCommand sends a command (compact, resume, etc.).
func (p *Process) SendCommand(cmd string) error {
	return p.sendRequest(cmd, CommandParams{BridgeSessionID: p.sessionID})
}

// SendJSONRPC writes a JSON-RPC request with arbitrary params to the
// harness's stdin. params is a pre-marshalled JSON document; passing it as
// json.RawMessage to the marshaller preserves it byte-for-byte.
func (p *Process) SendJSONRPC(method string, params json.RawMessage) error {
	return p.sendRequest(method, params)
}

// Interrupt sends SIGINT to pause the harness.
func (p *Process) Interrupt() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cmd.Process == nil {
		return fmt.Errorf("process not running")
	}
	return p.cmd.Process.Signal(syscall.SIGINT)
}

// Kill terminates the process.
func (p *Process) Kill() error {
	p.mu.Lock()
	defer p.mu.Unlock()

	close(p.done)

	if p.stdin != nil {
		p.stdin.Close()
	}
	if p.cmd.Process != nil {
		killProcessTree(p.cmd.Process.Pid)
	}
	return p.cmd.Wait()
}

// killProcessTree SIGKILLs the whole process group led by pid. The harness
// wrapper is spawned as a process-group leader (Setpgid in StartProcess), so
// its pgid equals its pid and the negative-pgid signal reaps the wrapper, the
// forked agent (claude), and any sidecar together. The pgid==pid guard means
// we only ever group-kill a process we made a group leader — never
// bridge-server's own group — and we fall back to a direct kill if the group
// lookup fails (e.g. the process already exited).
func killProcessTree(pid int) {
	if pgid, err := syscall.Getpgid(pid); err == nil && pgid == pid {
		_ = syscall.Kill(-pgid, syscall.SIGKILL)
		return
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
}

// sendRequest writes a JSON request to stdin.
func (p *Process) sendRequest(method string, params any) error {
	p.mu.Lock()
	defer p.mu.Unlock()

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

	data = append(data, '\n')
	_, err = p.stdin.Write(data)
	return err
}

// readLoop reads NDJSON events from stdout. It terminates only when stdout
// reaches EOF or fails — closing p.events is how the manager learns the
// process exited (see Manager.readEvents), so a malformed or oversized line
// must never end the loop.
func (p *Process) readLoop() {
	defer close(p.events)

	reader := bufio.NewReaderSize(p.stdout, 1024*1024)

	for {
		select {
		case <-p.done:
			return
		default:
		}

		line, err := ndjson.ReadLine(reader, ndjson.MaxLineBytes)

		if err == ndjson.ErrLineTooLong {
			log.Printf("[harness] session %s: dropping event line above the %d-byte ceiling; session continues", p.sessionID, ndjson.MaxLineBytes)
			continue
		}

		if len(line) > 0 {
			var event msg.Event
			if jsonErr := json.Unmarshal(line, &event); jsonErr != nil {
				log.Printf("[harness] session %s: unparseable event line (%d bytes): %v", p.sessionID, len(line), jsonErr)
			} else {
				select {
				case p.events <- event:
				case <-p.done:
					return
				}
			}
		}

		if err != nil {
			if err != io.EOF {
				log.Printf("[harness] session %s: stdout read error: %v", p.sessionID, err)
			}
			return
		}
	}
}

// PTYProcess is a HarnessProcess for sessions started in pty mode. It
// wraps a harness binary running inside a pseudoterminal so a remote
// attacher can read raw bytes and inject keystrokes via the WebSocket
// /sessions/{id}/attach endpoint. There are no msg.Events to translate
// — the upstream CLI's TUI is what's on the wire — so Events() returns
// a closed channel and the existing readEvents() loop is a no-op for
// these processes.
type PTYProcess struct {
	mu        sync.Mutex
	cmd       *exec.Cmd
	tty       *os.File // server side of the pty (read+write)
	sessionID string
	events    chan msg.Event
	done      chan struct{}
	exitErr   error
	exitOnce  sync.Once
}

// ptySessionModel reads the model the server resolved into
// harness_config.model before the spawn (injectModelSelection). An empty or
// absent one is no model; a config that cannot be read refuses the spawn
// rather than starting the CLI on a model nobody chose.
func ptySessionModel(sess *store.Session) (string, error) {
	if len(sess.HarnessConfig) == 0 {
		return "", nil
	}
	var cfg struct {
		Model *json.RawMessage `json:"model"`
	}
	if err := json.Unmarshal(sess.HarnessConfig, &cfg); err != nil {
		return "", fmt.Errorf("pty spawn for %s: read harness_config: %w", sess.SessionID, err)
	}
	if cfg.Model == nil {
		return "", nil
	}
	var model string
	if err := json.Unmarshal(*cfg.Model, &model); err != nil {
		return "", fmt.Errorf("pty spawn for %s: harness_config.model is not a string: %w", sess.SessionID, err)
	}
	return model, nil
}

// StartProcessPTY spawns a harness bridge subprocess inside a pty. The
// child sees LLMBRIDGE_PTY_MODE=1 in its environment; pty-capable
// harnesses are expected to detect that and exec into their upstream
// CLI so the pty fd is wired straight through to the user's TUI.
//
// extraEnv is appended to the child's environment after the canonical
// LLMBRIDGE_* and credential variables. Used by the manager to inject
// OTel telemetry endpoints (set by the per-session sidecar) so the
// upstream CLI's telemetry exporter has somewhere to land.
//
// workingDir is the directory the child runs in; empty inherits
// bridge-server's own. The caller must pass the same directory it gave the
// OTel sidecar as LLMBRIDGE_PTY_CWD. A child and a sidecar that disagree about
// the working directory leave the session's telemetry being read out of a
// directory nothing is writing to — the harness resolves the rest, but it can
// only do so from a directory that matches the child's.
//
// On TransportLocal only — SSH/runner paths reject pty mode upstream.
//
// cgroup is as for StartProcess.
func StartProcessPTY(ctx context.Context, binPath string, sess *store.Session, credentialID string, extraEnv []string, workingDir string, cgroup *sessioncgroups.SessionCgroup) (*PTYProcess, error) {
	cmd := exec.Command(binPath)
	cmd.Dir = workingDir
	cmd.Env = append(childprocessenv.EnvironmentWithoutServerSecrets(), "LLMBRIDGE_PTY_MODE=1", BridgeSessionIDEnvironmentVariable+"="+sess.SessionID)
	if credentialID != "" {
		cmd.Env = append(cmd.Env, "LLMBRIDGE_CREDENTIAL_ID="+credentialID)
	}
	if hid := sess.HarnessSessionID; hid != "" {
		// Resume hint passed via env so the pty-mode harness can pick
		// the right session without us shoehorning a JSON-RPC handshake
		// across the tty (where the user is going to be typing).
		cmd.Env = append(cmd.Env, "LLMBRIDGE_PTY_RESUME_ID="+hid)
	}
	model, err := ptySessionModel(sess)
	if err != nil {
		return nil, err
	}
	if model != "" {
		// The pty wrapper passes it to the CLI as --model. Without it the
		// CLI started on its own default, not the session's model.
		cmd.Env = append(cmd.Env, "LLMBRIDGE_PTY_MODEL="+model)
	}
	if len(extraEnv) > 0 {
		cmd.Env = append(cmd.Env, extraEnv...)
	}

	// StartWithSize sets the pty dimensions before exec, so the child sees
	// a 24x80 terminal from byte zero. With the previous Start+Setsize
	// sequence the pty was 0x0 at exec time; TUIs like `claude` query
	// their tty size during startup and bail out immediately on a 0x0
	// terminal, which made the integration test flash green in 60ms with
	// "pty read: input/output error" and never actually run claude. The
	// follow-up resize control messages from attach (child 3) still work
	// the same way.
	sessioncgroups.StartIn(cmd, cgroup) // pty keeps the SysProcAttr it finds, adding Setsid and Setctty
	tty, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: 24, Cols: 80})
	if err != nil {
		return nil, fmt.Errorf("pty start: %w", err)
	}

	closed := make(chan msg.Event)
	close(closed)

	p := &PTYProcess{
		cmd:       cmd,
		tty:       tty,
		sessionID: sess.SessionID,
		events:    closed,
		done:      make(chan struct{}),
	}

	go func() {
		err := cmd.Wait()
		p.exitOnce.Do(func() {
			p.exitErr = err
			tty.Close()
			close(p.done)
		})
	}()

	return p, nil
}

// PID returns the child process ID.
func (p *PTYProcess) PID() int {
	if p.cmd.Process == nil {
		return 0
	}
	return p.cmd.Process.Pid
}

// SessionID returns the bridge session ID.
func (p *PTYProcess) SessionID() string { return p.sessionID }

// Events satisfies HarnessProcess. PTY mode emits no canonical events;
// the channel is pre-closed so callers that range over it return
// immediately without blocking.
func (p *PTYProcess) Events() <-chan msg.Event { return p.events }

// Send writes the user's typed message into the pseudoterminal as if
// they had typed it themselves and pressed Enter. Used by the bridge
// /sessions/{id}/send endpoint so the Composer (and any other client
// that doesn't want to wire up a WebSocket) can still drive pty
// sessions.
//
// Blocks (multimodal content) are rejected — there's no terminal
// representation for an image attachment, and silently stripping them
// would mislead the caller into thinking the send was complete.
//
// The Enter keypress ("\r") is written as a SEPARATE pty write after a
// short settle delay. Writing "message\r" in one burst doesn't work:
// claude's Ink-based TUI coalesces a fast multi-byte read into a paste,
// where the trailing \r is treated as a literal newline in the input
// box rather than a submit. A real terminal types the text then sends
// Enter as a discrete later event — the delay reproduces that so the
// TUI's input loop processes the text, settles, then sees Enter as a
// distinct keypress and submits. (This is the same trick tmux
// send-keys / expect use to drive interactive CLIs.)
//
// ptySubmitDelay is deliberately generous: the cost is one slow path
// on an explicit user send, and an Ink re-render under load can take
// tens of ms. Trailing CR/LF in the message is stripped so we don't
// double-submit or leave a stray blank line.
const ptySubmitDelay = 120 * time.Millisecond

func (p *PTYProcess) Send(message string, blocks []msg.ContentBlock) error {
	if len(blocks) > 0 {
		return fmt.Errorf("multimodal blocks are not supported in pty mode")
	}
	if p.tty == nil {
		return fmt.Errorf("pty fd not open")
	}
	body := strings.TrimRight(message, "\r\n")
	if _, err := p.tty.Write([]byte(body)); err != nil {
		return fmt.Errorf("pty write: %w", err)
	}
	time.Sleep(ptySubmitDelay)
	if _, err := p.tty.Write([]byte("\r")); err != nil {
		return fmt.Errorf("pty write enter: %w", err)
	}
	return nil
}

// SendCommand is a no-op for pty sessions for the same reason as Send.
func (p *PTYProcess) SendCommand(cmd string) error {
	return fmt.Errorf("command %q not supported in pty mode", cmd)
}

// SendJSONRPC is unsupported in pty mode — the harness has no JSON-RPC
// stdin channel.
func (p *PTYProcess) SendJSONRPC(method string, params json.RawMessage) error {
	return fmt.Errorf("method %q not supported in pty mode", method)
}

// Interrupt sends SIGINT to the foreground process group of the pty,
// mirroring what Ctrl-C in a terminal would do.
func (p *PTYProcess) Interrupt() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cmd.Process == nil {
		return fmt.Errorf("process not running")
	}
	return p.cmd.Process.Signal(syscall.SIGINT)
}

// Kill terminates the pty session: closes the tty fd and SIGKILLs the
// child. Blocks until cmd.Wait completes (via the goroutine started in
// StartProcessPTY) so callers can rely on resources being released.
func (p *PTYProcess) Kill() error {
	p.mu.Lock()
	if p.cmd.Process != nil {
		// pty.StartWithSize sets Setsid, so the child is its own session and
		// group leader — reap the whole group so a forked agent child can't
		// linger after the wrapper dies.
		killProcessTree(p.cmd.Process.Pid)
	}
	p.mu.Unlock()
	<-p.done
	return p.exitErr
}

// PTY returns the server-side pseudoterminal fd for read/write by the
// attach hub. Owned by the PTYProcess — do not close from the caller.
func (p *PTYProcess) PTY() *os.File { return p.tty }

// Done is closed when the underlying process exits.
func (p *PTYProcess) Done() <-chan struct{} { return p.done }

// StartSSHProcess spawns a harness bridge subprocess via SSH.
// args should be the full SSH arguments including target and remote command.
// credentialID is passed to the remote harness via the start params JSON.
func StartSSHProcess(ctx context.Context, args []string, sess *store.Session, credentialID string) (*Process, error) {
	cmd := exec.Command("ssh", args...)
	cmd.Env = childprocessenv.EnvironmentWithoutServerSecrets()
	cmd.Stderr = os.Stderr

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("stdin pipe: %w", err)
	}

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		stdin.Close()
		return nil, fmt.Errorf("stdout pipe: %w", err)
	}

	if err := cmd.Start(); err != nil {
		stdin.Close()
		stdout.Close()
		return nil, fmt.Errorf("start ssh: %w", err)
	}

	p := &Process{
		cmd:       cmd,
		stdin:     stdin,
		stdout:    stdout,
		sessionID: sess.SessionID,
		events:    make(chan msg.Event, 100),
		done:      make(chan struct{}),
	}

	params := buildStartParams(sess, credentialID)
	if err := p.sendRequest("start", params); err != nil {
		p.Kill()
		return nil, fmt.Errorf("send start: %w", err)
	}

	go p.readLoop()

	return p, nil
}

package harness

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/kayushkin/llm-bridge-server/internal/harness/sessioncgroups"
	"log"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/authstoreclient"

	"github.com/kayushkin/llm-bridge-server/internal/childprocessenv"
	"github.com/kayushkin/llm-bridge-server/internal/ids"
	"github.com/kayushkin/llm-bridge-server/internal/machines/runnerprotocol"
	sessionlogclient "github.com/kayushkin/llm-bridge-server/internal/sessionlog/client"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

// sessionMsgState tracks per-session message-id assignment for the manager.
// The manager owns the single-threaded event channel for a session, so this
// is the right place to mint canonical bridge MessageIDs and reconcile them
// against harness-native ids on resume/replay.
type sessionMsgState struct {
	bridgeMsgID      string                          // currently-open assistant bridge id, "" between turns
	harnessMsgID     string                          // last-seen harness id for the open bridge message
	harnessToBridge  map[string]string               // harness id → bridge id, for resume reconciliation
	toolUseToMessage map[string]store.ToolUseBinding // tool_use_id → bubble ids, for task_progress correlation
	clientRequestID  string                          // caller's per-turn id from the latest user_message, "" between turns
	turnID           string                          // bridge-minted per-turn id, "" between turns
	turnPromptText   string                          // text of the prompt that opened the current turn, "" between turns; used to recognize Claude Code's OTel echo of that prompt
	// unstartedPrompts are prompts sent into the session whose OTel echo has
	// not arrived yet, oldest first, so an echo can find the client_request_id
	// of the prompt Claude Code actually started. See AssignMessageID.
	unstartedPrompts []unstartedPrompt
}

// unstartedPrompt is a prompt sent into a session that Claude Code has not yet
// reported starting.
type unstartedPrompt struct {
	text            string
	clientRequestID string
}

// unstartedPromptsKept bounds sessionMsgState.unstartedPrompts: a harness with
// no OTel echo never removes its prompts by echo.
const unstartedPromptsKept = 8

// StoredEvent pairs an event with its database row ID, assigned at insert time.
type StoredEvent struct {
	msg.Event
	RowID int64
}

// Manager handles harness subprocess lifecycle.
type Manager struct {
	modelListPrice      func(string) (float64, float64, bool)
	codexHistorySyncs   sync.Map // bridge session ID -> serialized history sync state
	sshProbes           sshReachabilityProbes
	localHarnessLogins  localHarnessLoginReport
	mu                  sync.RWMutex
	processes           map[string]HarnessProcess     // sessionID → process
	processStartedAt    map[string]time.Time          // sessionID → when its current process was registered (see ProcessStartedAt)
	subscribers         map[string][]chan StoredEvent // sessionID → SSE subscriber channels
	msgState            map[string]*sessionMsgState   // sessionID → message-id assignment state
	attachHubs          map[string]*AttachHub         // sessionID → fan-out hub for pty sessions
	derivation          map[string]*derivationState   // sessionID → convenience-event derivation state
	processCleanups     map[string]chan struct{}      // sessionID → closed when the current process's exit cleanup (readEvents / watchPTYExit) has finished
	budgetHalted        map[string]bool               // sessionID → already announced this session's spend-ceiling breach (see budget.go)
	ptySidecars         map[string]*ptySidecar        // sessionID → the PTY session's sidecar (ptySidecarStarters; nil for non-PTY sessions)
	pending             *pendingHooks                 // awaiting_resolution hooks indexed by sessionID, request_id
	store               *store.Store
	logStore            atomic.Pointer[sessionEventLogHolder]   // the session event log (log-store); see SetSessionEventLog
	sessionEventStore   atomic.Pointer[sessionEventStoreHolder] // where events are stored and read back; see SetSessionEventStore
	runners             *RunnerRegistry                         // optional; nil disables TransportRunner spawns
	authClient          *authstoreclient.Client
	publicServerURL     string                      // public bridge URL runners use for /api/runner/binary fetches
	localBridgeURL      string                      // localhost URL the per-session OTel sidecar POSTs translated events to; derived from ListenAddr at startup
	ptyRingBytes        int                         // configured ring buffer size for pty late-attach replay
	turnEnd             TurnEndObserver             // optional; notified after each turn-end event is derived and fanned out
	unpromptedTurnStart UnpromptedTurnStartObserver // optional; notified when the harness opens a turn nobody sent
	sessionInfo         SessionInfoObserver         // optional; notified when a harness reports its session info
	missedMessagesTold  MissedMessagesToldObserver  // optional; notified when a resumed conversation has read what it missed
	sessionStatus       SessionStatusObserver       // optional; notified after each session status is written
	memory              sessionMemory               // each local harness process's own cgroup; see SetSessionCgroups

	// folderResolver maps a session purpose to its sidebar folder, using the
	// same env-defaults-plus-DB-overrides mapping the HTTP layer uses. Owned by
	// the server (the manager has no config of its own) and installed at
	// startup; nil leaves promoted sessions unfiled rather than guessing a
	// folder name the user never configured.
	folderResolver func(purpose string) string

	// ptyReapedByIdleReaper marks a terminal-mode session whose process the
	// idle reaper killed, so watchPTYExit does not overwrite the state the
	// reaper recorded with its own pty_exited. Set by ReapIdleProcess before
	// the kill, taken by watchPTYExit.
	ptyReapedByIdleReaper map[string]bool
}

// SetFolderResolver installs the purpose→sidebar-folder mapping. The manager
// needs it to file sessions it promotes out of a harness process (subagents),
// which are created below the HTTP layer that normally owns folder placement.
func (m *Manager) SetFolderResolver(resolve func(purpose string) string) {
	m.folderResolver = resolve
}

// folderForPurpose resolves the sidebar folder for a session purpose, or "" if
// no resolver is installed or the purpose is unmapped.
func (m *Manager) folderForPurpose(purpose string) string {
	if m.folderResolver == nil {
		return ""
	}
	return m.folderResolver(purpose)
}

// TurnEndObserver is called once per turn-end, after the terminating event
// and everything derived from it have been broadcast. state is the session
// state derivation settled on for that turn.
//
// Observers run on their own goroutine and must not assume the session is
// still in state by the time they act — a new turn can open underneath them.
// They are advisory: the derivation state machine stays authoritative, and
// an observer that wants to change state goes through
// Manager.ApplyDerivedSessionState, which bounds the write.
type TurnEndObserver func(bridgeID string, ev *msg.Event, state msg.SessionState)

// SetTurnEndObserver registers the turn-end observer. Passing nil clears it.
// Called once at wiring time, before any session starts.
func (m *Manager) SetTurnEndObserver(fn TurnEndObserver) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.turnEnd = fn
}

// UnpromptedTurnStartObserver is called when the harness itself opens a turn:
// a user_message that came out of the harness process rather than through
// POST /sessions/{id}/send. Claude Code does this when a background agent
// finishes and its <task-notification> is fed back in.
//
// A turn started by /send is deliberately NOT reported: that handler closes
// the session's open questions itself, as answered with the message, and an
// observer racing it would record them as dismissed instead. Nor is a
// user_message replayed from a pty rollout (Extensions["source"]="rollout"),
// which re-reads history on every resume and would close questions that no new
// turn has passed.
//
// Runs on its own goroutine, after the event and its derivations are out.
type UnpromptedTurnStartObserver func(bridgeID string, ev *msg.Event)

// SetUnpromptedTurnStartObserver registers it. Passing nil clears it. Called
// once at wiring time, before any session starts.
func (m *Manager) SetUnpromptedTurnStartObserver(fn UnpromptedTurnStartObserver) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.unpromptedTurnStart = fn
}

// isRolloutReplay reports whether a harness event was read back from a pty
// rollout file rather than observed as it happened.
func isRolloutReplay(ev *msg.Event) bool {
	source, ok := ev.Extensions["source"]
	return ok && string(source) == `"rollout"`
}

// SessionInfoObserver is called when a harness reports its session info
// (Claude Code's init: tools, model, cwd…), after the info is persisted. It
// runs on its own goroutine, so a slow observer never stalls the stream.
type SessionInfoObserver func(bridgeID string, info *msg.SessionInfo)

// SetSessionInfoObserver registers the session-info observer. Passing nil
// clears it. Called once at wiring time, before any session starts.
func (m *Manager) SetSessionInfoObserver(fn SessionInfoObserver) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sessionInfo = fn
}

// MissedMessagesToldObserver is called when a harness reports that the
// conversation it resumed has read the messages it missed
// (msg.SystemSubtypeMissedMessagesTold). It runs on the session's event
// stream, so it has returned before the process's cleanup ends and a handoff
// can follow.
type MissedMessagesToldObserver func(bridgeID string)

// SetMissedMessagesToldObserver registers the observer. Called once at wiring
// time, before any session starts.
func (m *Manager) SetMissedMessagesToldObserver(fn MissedMessagesToldObserver) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.missedMessagesTold = fn
}

// SessionStatusObserver is called after each session status is written, with
// the status as written. It is called on the path that wrote the status, in
// the order the statuses were written, so it must return at once; one with
// work to do queues it.
type SessionStatusObserver func(bridgeID string, status msg.SessionStatus)

// SetSessionStatusObserver registers the session-status observer. Passing
// nil clears it. Called once at wiring time, before any session starts.
func (m *Manager) SetSessionStatusObserver(fn SessionStatusObserver) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sessionStatus = fn
}

// ApplyDerivedSessionState writes a session state decided outside the raw
// event stream: the turn-end signal classifier, whose verdict arrives after a
// network round trip, and signal dismissal, which arrives when the user acts.
// It reports whether the state actually changed.
//
// allowedFrom names the states the caller's decision was formed about; the
// write is dropped when the session has since moved to anything else, so a
// late verdict can never overwrite a fresher truth. Passing no allowedFrom
// drops the write rather than treating it as unbounded.
//
// The transition is followed by the status it produced, which is what writes
// the session row. Until 2026-10-19 only the session_state went out, so the
// row kept its old state until some later event happened to emit a status —
// and after a turn has ended there often is none.
func (m *Manager) ApplyDerivedSessionState(bridgeID string, next msg.SessionState, reason msg.SessionStateReason, allowedFrom ...msg.SessionState) bool {
	m.mu.Lock()
	d := m.derivation[bridgeID]
	m.mu.Unlock()
	if d == nil {
		return false
	}
	d.publishMu.Lock()
	defer d.publishMu.Unlock()
	ev := d.applyExternalState(next, reason, allowedFrom...)
	if ev == nil {
		return false
	}
	var harnessName msg.Harness
	if sess, err := m.store.GetSession(bridgeID); err == nil && sess != nil {
		harnessName = sess.Harness
	}
	ev.Harness = harnessName
	m.publishDerived(bridgeID, []msg.Event{*ev})
	if err := m.broadcastCurrentStatus(bridgeID, d, harnessName); err != nil {
		log.Printf("[harness] %s: status after %s → %s not written: %v", bridgeID, ev.State.Previous, next, err)
	}
	return true
}

// NewManager creates a harness manager.
//
// publicServerURL is the externally-reachable URL runners use to fetch
// backend binaries (manifest BinaryURL) — same URL the runner is already
// connected to via WS. May be empty when no remote runners are in play.
//
// localBridgeURL is the localhost-reachable URL bridge-server listens on,
// used to point the per-PTY OTel sidecar at the /sidecar/event endpoint.
// Distinct from publicServerURL: sidecar IPC is always loopback, and
// publicServerURL may be a HTTPS hostname behind a reverse proxy that
// the sidecar can't reach. Empty disables the PTY OTel sidecar.
//
// ptyRingBytes is the per-session ring buffer size used for late-attach
// replay on pty sessions. <=0 falls back to the package default.
//
// The manager writes no event until SetSessionEventLog names the session
// event log: until then every write and read of it fails with
// ErrSessionEventLogNotEnabled.
func NewManager(st *store.Store, publicServerURL, localBridgeURL string, ptyRingBytes int, authClient *authstoreclient.Client) *Manager {
	m := &Manager{
		processes:        make(map[string]HarnessProcess),
		processStartedAt: make(map[string]time.Time),
		processCleanups:  make(map[string]chan struct{}),
		subscribers:      make(map[string][]chan StoredEvent),
		msgState:         make(map[string]*sessionMsgState),
		attachHubs:       make(map[string]*AttachHub),
		derivation:       make(map[string]*derivationState),
		budgetHalted:     make(map[string]bool),
		ptySidecars:      make(map[string]*ptySidecar),

		ptyReapedByIdleReaper: make(map[string]bool),
		pending:               newPendingHooks(),
		store:                 st,
		runners:               NewRunnerRegistry(),
		authClient:            authClient,
		publicServerURL:       publicServerURL,
		localBridgeURL:        localBridgeURL,
		ptyRingBytes:          ptyRingBytes,
	}
	m.runners.SetHeldSessionsHandler(m.adoptHeldRunnerSessions)
	return m
}

// SetRunnerHoldPolicy sets what decides whether runners are asked to keep
// their processes running when their connection to this server drops, and for
// how long those may work alone. Until it is set, no runner is asked to.
func (m *Manager) SetRunnerHoldPolicy(policy func() (hold bool, holdFor time.Duration)) {
	m.runners.SetHoldPolicy(policy)
}

// PendingHooks returns the awaiting_resolution HookEvents currently
// outstanding for the session. Returns nil for sessions with none.
// Used by the /sessions/:id/hooks/pending HTTP endpoint so the UI can
// recover the banner state on a fresh connection.
func (m *Manager) PendingHooks(sessionID string) []msg.Event {
	return m.pending.list(sessionID)
}

// AttachHubFor returns the per-session attach hub for a pty session, or
// nil if no pty hub is registered (events-mode session, or pty session
// whose process has already exited). Hubs are created in lockstep with
// pty processes by StartOnInstance and torn down by watchPTYExit.
func (m *Manager) AttachHubFor(sessionID string) *AttachHub {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.attachHubs[sessionID]
}

// Runners returns the runner registry so the HTTP layer can mount the
// /api/runner/ws endpoint against it.
func (m *Manager) Runners() *RunnerRegistry {
	return m.runners
}

// loadMsgState rehydrates message-id state for a session from the DB. Called
// when a process starts so that resume-replays from the harness can be mapped
// back to their original bridge MessageIDs. Caller must hold m.mu.
func (m *Manager) loadMsgState(bridgeID string) *sessionMsgState {
	st := &sessionMsgState{
		harnessToBridge:  make(map[string]string),
		toolUseToMessage: make(map[string]store.ToolUseBinding),
	}
	if mp, err := m.SessionEvents().HarnessToBridgeMap(bridgeID); err == nil {
		st.harnessToBridge = mp
	}
	if mp, err := m.SessionEvents().ToolUseToMessageMap(bridgeID); err == nil {
		st.toolUseToMessage = mp
	}
	// Recover in-flight turn state so events emitted after a process restart
	// get stamped with the same TurnID/MessageID as events from before the
	// restart, instead of being left unstamped until the next user_message.
	// Reads log-store (Phase II.A cutover); bridge-server's local events
	// table is still dual-written but no longer the source for this query.
	if turn, err := m.RecoverInFlightTurn(bridgeID); err == nil && turn != nil {
		st.turnID = turn.TurnID
		st.clientRequestID = turn.ClientRequestID
		st.bridgeMsgID = turn.BridgeMessageID
		st.harnessMsgID = turn.HarnessMessageID
	} else if err != nil {
		log.Printf("[harness] RecoverInFlightTurn %s: %v", bridgeID, err)
	}
	m.msgState[bridgeID] = st
	return st
}

// AssignMessageID stamps an event with its canonical bridge MessageID,
// extracts and records the harness-native id, stamps a bridge-minted TurnID
// on every event in the turn, and tracks turn boundaries.
//
// Rules:
//   - user_message: mints a fresh MessageID for the user bubble and opens a new
//     turn (fresh TurnID, closing any open assistant bubble) — UNLESS it is
//     Claude Code's OTel echo of the prompt that opened the currently-open turn
//     (source=otel + matching text), in which case it attaches to that turn
//     instead of minting a second one (Bug 3). The echo is never dropped: in
//     PTY mode the OTel copy is the only record of the user's input. The turn
//     a user_message opens carries the client_request_id turnClientRequestID
//     picks for it.
//   - assistant-side events (stream/thinking/tool_call/tool_result/plan/approval/result):
//     reuse an existing bridge MessageID when the harness id has been seen
//     before (resume case); split when the harness id changes mid-turn;
//     otherwise mint a new MessageID on the first event of a bubble.
//   - result/error: stamp with the in-flight MessageID, then close the turn
//     (clear MessageID, TurnID, ClientRequestID, turnPromptText state).
//   - system events: no MessageID. TurnID is stamped when one is in-flight.
//   - everything else (session_info, harness_id_set): no MessageID.
//
// TurnID is stamped on every event while a turn is open, including system
// events that don't belong to a message bubble — that's the coarser
// correlator for init/task_progress/retry alongside the bubble(s) they
// accompany.
func (m *Manager) AssignMessageID(bridgeID string, ev *msg.Event) {
	hid := msg.HarnessMessageIDOf(ev)
	ev.HarnessMessageID = hid

	m.mu.Lock()
	defer m.mu.Unlock()

	st := m.msgState[bridgeID]
	if st == nil {
		st = m.loadMsgState(bridgeID)
	}

	switch ev.Type {
	case msg.EventUserMessage:
		if ev.MessageID == "" {
			ev.MessageID = ids.NewMessageID()
		}
		// Bug-3 guard: Claude Code reports every prompt twice — once via the
		// harness/rollout stream and again, ~1s later, via its OTel exporter
		// tagged extensions.source=="otel". That echo is the SAME logical
		// prompt, not a new turn, so it must attach to the currently-open
		// turn instead of minting a second turn_id (which orphaned the real
		// prompt's turn and split one prompt into two rendered turns). We do
		// NOT drop the echo: in PTY mode keystrokes never pass through /send,
		// so the OTel copy is the only record of what the user typed. Match
		// on source=otel + text equal to the prompt that opened the open
		// turn. See docs/findings/2026-07-27-interrupt-dual-emit-turn-hijack.md §3.
		if st.turnID != "" && isOTelUserEcho(ev, st.turnPromptText) {
			// Attach to the open turn: leave turn/bubble state untouched so
			// the open assistant bubble isn't closed. ev.TurnID is stamped
			// from st.turnID at the tail of this method.
			st.takeUnstartedPrompt(userMessageText(ev))
			break
		}
		// Latch the caller's per-turn id so we can stamp it on downstream
		// events coming back from the harness.
		st.clientRequestID = turnClientRequestID(st, ev)
		st.bridgeMsgID = ""
		st.harnessMsgID = ""
		// Open a new turn and remember its originating prompt so the OTel
		// echo of it can be recognized above.
		st.turnID = ids.NewTurnID()
		st.turnPromptText = userMessageText(ev)

	case msg.EventStream, msg.EventBlock, msg.EventThinking, msg.EventToolCall,
		msg.EventToolResult, msg.EventPlan, msg.EventApproval:
		ev.MessageID = m.assignAssistantID(st, hid, ev.MessageID)
		if ev.ClientRequestID == "" {
			ev.ClientRequestID = st.clientRequestID
		}
		// Record tool_use_id → bubble so later task_progress events (which
		// carry tool_use_id but no harness message id of their own) can be
		// resolved back to the right message bubble.
		if ev.ToolCall != nil && ev.ToolCall.ToolID != "" {
			st.toolUseToMessage[ev.ToolCall.ToolID] = store.ToolUseBinding{
				BridgeMessageID:  ev.MessageID,
				HarnessMessageID: ev.HarnessMessageID,
			}
		}
		if ev.ToolResult != nil && ev.ToolResult.ToolID != "" {
			if _, exists := st.toolUseToMessage[ev.ToolResult.ToolID]; !exists {
				st.toolUseToMessage[ev.ToolResult.ToolID] = store.ToolUseBinding{
					BridgeMessageID:  ev.MessageID,
					HarnessMessageID: ev.HarnessMessageID,
				}
			}
		}

	case msg.EventResult, msg.EventError:
		ev.MessageID = m.assignAssistantID(st, hid, ev.MessageID)
		if ev.ClientRequestID == "" {
			ev.ClientRequestID = st.clientRequestID
		}
		// Stamp TurnID before clearing state.
		if ev.TurnID == "" {
			ev.TurnID = st.turnID
		}
		st.dropUnstartedPromptsOf(ev.ClientRequestID)
		st.bridgeMsgID = ""
		st.harnessMsgID = ""
		st.clientRequestID = ""
		st.turnID = ""
		st.turnPromptText = ""
		return

	case msg.EventSystem:
		// task_progress (and any future system event that carries a
		// tool_use_id correlator) gets resolved back to the bubble it
		// narrates. System events don't get their own MessageID minted,
		// but inherited ones make them show up alongside the bubble.
		if ev.System != nil && ev.System.ToolUseID != "" {
			if bind, ok := st.toolUseToMessage[ev.System.ToolUseID]; ok {
				if ev.MessageID == "" {
					ev.MessageID = bind.BridgeMessageID
				}
				if ev.HarnessMessageID == "" {
					ev.HarnessMessageID = bind.HarnessMessageID
				}
			}
		}

	default:
		// session_info / harness_id_set / unknown: no MessageID.
	}

	if ev.TurnID == "" {
		ev.TurnID = st.turnID
	}
}

// isOTelUserEcho reports whether ev is Claude Code's OTel echo of the prompt
// that opened the currently-open turn. Claude Code reports every prompt twice
// — once via the harness/rollout stream and again, ~1s later, via its OTel
// exporter tagged extensions.source=="otel". The echo carries the same prompt
// text, so it must attach to the open turn rather than mint a second turn_id.
// openPrompt is the text of the prompt that opened the current turn ("" when no
// turn is open); an empty openPrompt never matches, so a content-less state can
// never cause a false attach. Matching only against the OPEN turn's prompt is
// deliberate: an echo arriving after the turn has already closed opens its own
// (degenerate) turn, which the render edge dedupes by source — see the finding.
func isOTelUserEcho(ev *msg.Event, openPrompt string) bool {
	if openPrompt == "" || !isOTelSourced(ev) {
		return false
	}
	return userMessageText(ev) == openPrompt
}

// turnClientRequestID picks the client_request_id of the turn a user_message
// opens. A prompt sent into the session carries its own, and is kept until
// its OTel echo arrives. An OTel user_message is what Claude Code actually
// started, and arrives in the order Claude Code runs prompts, which need not
// be the order they were sent:
//   - the echo of a prompt sent earlier takes that prompt's id, even when a
//     later send has opened a turn since (two sends in one moment);
//   - a prompt Claude Code started by itself (a task notification) while a
//     turn is open keeps the open turn's id, because Claude Code answers the
//     open prompt in that same run, with one result.
//
// Without this, the turn's id was lost and a chat link never saw the end of
// the turn it started, so the person's reply was never sent.
func turnClientRequestID(st *sessionMsgState, ev *msg.Event) string {
	if !isOTelSourced(ev) {
		st.unstartedPrompts = append(st.unstartedPrompts, unstartedPrompt{text: userMessageText(ev), clientRequestID: ev.ClientRequestID})
		if len(st.unstartedPrompts) > unstartedPromptsKept {
			st.unstartedPrompts = st.unstartedPrompts[len(st.unstartedPrompts)-unstartedPromptsKept:]
		}
		return ev.ClientRequestID
	}
	if ev.ClientRequestID != "" {
		return ev.ClientRequestID
	}
	if prompt, found := st.takeUnstartedPrompt(userMessageText(ev)); found {
		return prompt.clientRequestID
	}
	if st.turnID != "" {
		return st.clientRequestID
	}
	return ""
}

// takeUnstartedPrompt removes and returns the oldest unstarted prompt with
// text; an empty text matches nothing.
func (st *sessionMsgState) takeUnstartedPrompt(text string) (unstartedPrompt, bool) {
	if text == "" {
		return unstartedPrompt{}, false
	}
	for index, prompt := range st.unstartedPrompts {
		if prompt.text == text {
			st.unstartedPrompts = append(st.unstartedPrompts[:index:index], st.unstartedPrompts[index+1:]...)
			return prompt, true
		}
	}
	return unstartedPrompt{}, false
}

// dropUnstartedPromptsOf removes the unstarted prompts a turn with
// clientRequestID has answered: Claude Code reports no echo of a prompt it
// takes into a run already going.
func (st *sessionMsgState) dropUnstartedPromptsOf(clientRequestID string) {
	if clientRequestID == "" {
		return
	}
	st.unstartedPrompts = slices.DeleteFunc(st.unstartedPrompts, func(prompt unstartedPrompt) bool {
		return prompt.clientRequestID == clientRequestID
	})
}

// isOTelSourced reports whether ev carries extensions.source=="otel", the tag
// the claudecode harness/sidecar stamps on OTel-derived events so consumers can
// dedupe them against the same logical signal arriving via the stream-json path.
func isOTelSourced(ev *msg.Event) bool {
	return ev != nil && string(ev.Extensions["source"]) == `"otel"`
}

// userMessageText returns the prompt text carried by a user_message event, or
// "" when absent. Both the /send path and the OTel translator put the prompt in
// Result.Text.
func userMessageText(ev *msg.Event) string {
	if ev == nil || ev.Result == nil {
		return ""
	}
	return ev.Result.Text
}

// assignAssistantID picks the bridge MessageID for an assistant-side event.
// Caller must hold m.mu.
//
// preStamped is the value already on ev.MessageID before assignment. When
// non-empty, the adapter has already done the harness_id → bridge_id
// mapping itself (Phase III.B); we honor its choice and update internal
// state to match so split-detection and resume-reconciliation stay
// consistent for any downstream events the adapter doesn't pre-stamp.
// When empty, fall back to the legacy assign-here behavior.
func (m *Manager) assignAssistantID(st *sessionMsgState, hid, preStamped string) string {
	if preStamped != "" {
		st.bridgeMsgID = preStamped
		if hid != "" {
			st.harnessToBridge[hid] = preStamped
			st.harnessMsgID = hid
		}
		return preStamped
	}

	// Resume reconciliation: if we've seen this harness id before in this
	// session, reuse the bridge id we minted then. Re-emitted events thus
	// land back in their original bubble.
	if hid != "" {
		if existing, ok := st.harnessToBridge[hid]; ok {
			st.bridgeMsgID = existing
			st.harnessMsgID = hid
			return existing
		}
	}

	// Split detection: harness moved to a new message inside the same turn.
	if hid != "" && st.harnessMsgID != "" && st.harnessMsgID != hid {
		st.bridgeMsgID = ""
	}

	if st.bridgeMsgID == "" {
		st.bridgeMsgID = ids.NewMessageID()
	}
	if hid != "" {
		st.harnessToBridge[hid] = st.bridgeMsgID
		st.harnessMsgID = hid
	}
	return st.bridgeMsgID
}

// Available checks if a harness binary is in PATH.
func Available(h msg.Harness) (string, bool) {
	bin := msg.HarnessBinaryName(h)
	if bin == "" {
		return "", false
	}
	path, err := exec.LookPath(bin)
	return path, err == nil
}

// Start spawns a new harness session (local, no credential binding).
func (m *Manager) Start(ctx context.Context, sess *store.Session) (*Process, error) {
	h := msg.Harness(sess.Harness)
	binPath, ok := Available(h)
	if !ok {
		return nil, fmt.Errorf("harness binary not found: %s", msg.HarnessBinaryName(h))
	}

	proc, err := StartProcess(ctx, binPath, sess, "", nil, "", nil)
	if err != nil {
		return nil, err
	}

	m.mu.Lock()
	m.processes[sess.SessionID] = proc
	m.processStartedAt[sess.SessionID] = time.Now()
	cleanupDone := m.trackProcessCleanupLocked(sess.SessionID)
	m.mu.Unlock()

	// Update session with PID. `starting` — the subprocess exists and has not
	// emitted its first event yet, which is exactly what the enum says that
	// moment is. The derivation moves it on from here.
	m.store.UpdateSessionPID(sess.SessionID, proc.PID())
	m.ForceSessionState(sess.SessionID, msg.SessionStarting, msg.ReasonProcessSpawned)

	// Start event reader goroutine
	go m.runProcessCleanupTracked(sess.SessionID, cleanupDone, func() { m.readEvents(proc) })

	return proc, nil
}

// Get returns a running process by session ID.
func (m *Manager) Get(sessionID string) HarnessProcess {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.processes[sessionID]
}

// LocalProcessCount is how many harness processes run on this server's own
// machine, including those in the local session host.
func (m *Manager) LocalProcessCount() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	count := 0
	for _, process := range m.processes {
		if hosted, remote := process.(*RunnerProcess); !remote || hosted.conn.local {
			count++
		}
	}
	return count
}

// Stop sends interrupt signal to pause session.
func (m *Manager) Stop(sessionID string) error {
	proc := m.Get(sessionID)
	if proc == nil {
		return fmt.Errorf("session not running: %s", sessionID)
	}
	return proc.Interrupt()
}

// Kill terminates the session.
func (m *Manager) Kill(sessionID string) error {
	proc := m.Get(sessionID)
	if proc == nil {
		return fmt.Errorf("session not running: %s", sessionID)
	}

	m.mu.Lock()
	delete(m.processes, sessionID)
	delete(m.processStartedAt, sessionID)
	m.mu.Unlock()

	return proc.Kill()
}

// KillAndWaitForCleanup kills the session's process and returns once that
// process's exit cleanup has finished, or an error when it has not within
// timeout. A caller that starts a new process for the same session right
// after a kill must use this, not Kill.
//
// Kill only signals. The cleanup runs afterwards in the process's own
// goroutine — readEvents for events mode, watchPTYExit for pty, which first
// waits about two seconds for the OTel sidecar to flush — and it removes the
// session's process entry, sets its PID to 0 and, for pty, records the
// session completed with reason pty_exited. A mode switch used to start the
// new process before that ran, so the old process's cleanup landed on the
// new one: switching from pty back to events left a running session reading
// completed, which the server's forced end state then held against every
// later event.
//
// A session with no process, or whose cleanup already finished, returns at
// once.
func (m *Manager) KillAndWaitForCleanup(sessionID string, timeout time.Duration) error {
	m.mu.Lock()
	cleanupDone := m.processCleanups[sessionID]
	m.mu.Unlock()
	// Kill's error means there was no process to signal; whether its cleanup
	// is still running is what cleanupDone answers.
	_ = m.Kill(sessionID)
	if cleanupDone == nil {
		return nil
	}
	select {
	case <-cleanupDone:
		return nil
	case <-time.After(timeout):
		return fmt.Errorf("session %s: the previous process's exit cleanup did not finish within %s", sessionID, timeout)
	}
}

// trackProcessCleanupLocked records a fresh cleanup channel as the session's
// current one and returns it. Caller holds m.mu.
func (m *Manager) trackProcessCleanupLocked(sessionID string) chan struct{} {
	cleanupDone := make(chan struct{})
	m.processCleanups[sessionID] = cleanupDone
	return cleanupDone
}

// runProcessCleanupTracked runs a process's reader or exit watcher, then
// marks its cleanup finished. The map entry is removed only while it is
// still this process's, so a newer process's channel is left alone.
func (m *Manager) runProcessCleanupTracked(sessionID string, cleanupDone chan struct{}, run func()) {
	defer func() {
		// The process is gone: report memory kills in its cgroup and remove it.
		m.releaseLocalSpawnCgroupOf(sessionID)
		// Everything the harness wrote up to now, this process reported
		// itself; the external activity watcher imports only what comes
		// after. Set before the cleanup counts as finished, so the watcher
		// (which skips a session while HasProcessOrCleanup) never sees the
		// process gone and the mark not yet moved.
		if m.store != nil {
			if err := m.store.AdvanceExternalActivityMark(sessionID, time.Now()); err != nil {
				log.Printf("[harness] ERROR session %s: record where its process stopped writing: %v; a terminal run of it may re-import this process's last turn", sessionID, err)
			}
		}
		m.mu.Lock()
		if m.processCleanups[sessionID] == cleanupDone {
			delete(m.processCleanups, sessionID)
		}
		m.mu.Unlock()
		close(cleanupDone)
	}()
	run()
}

// HasProcessOrCleanup reports whether the bridge has a process for the
// session, or one whose exit cleanup has not finished. Either way what the
// harness writes for it is the bridge's own, not a terminal run's.
func (m *Manager) HasProcessOrCleanup(sessionID string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	_, running := m.processes[sessionID]
	_, cleaning := m.processCleanups[sessionID]
	return running || cleaning
}

// Send writes a message to the harness stdin. Pass blocks=nil for text-only
// input; pass message="" with blocks for multimodal input.
func (m *Manager) Send(sessionID string, message string, blocks []msg.ContentBlock) error {
	proc := m.Get(sessionID)
	if proc == nil {
		return fmt.Errorf("session not running: %s", sessionID)
	}
	return proc.Send(message, blocks)
}

// SendCommand sends a command (compact, resume, etc.) to the harness.
func (m *Manager) SendCommand(sessionID string, cmd string) error {
	proc := m.Get(sessionID)
	if proc == nil {
		return fmt.Errorf("session not running: %s", sessionID)
	}
	return proc.SendCommand(cmd)
}

// SendJSONRPC forwards a generic JSON-RPC request to the harness's stdin.
// Used for methods that take parameters and aren't covered by Send /
// SendCommand (e.g. resolve_hook).
func (m *Manager) SendJSONRPC(sessionID, method string, params json.RawMessage) error {
	proc := m.Get(sessionID)
	if proc == nil {
		return fmt.Errorf("session not running: %s", sessionID)
	}
	return proc.SendJSONRPC(method, params)
}

// Subscribe creates a new event channel for SSE consumers.
// The returned channel receives all events for the session.
// Call Unsubscribe when done.
func (m *Manager) Subscribe(sessionID string) chan StoredEvent {
	ch := make(chan StoredEvent, 100)
	m.mu.Lock()
	m.subscribers[sessionID] = append(m.subscribers[sessionID], ch)
	m.mu.Unlock()
	return ch
}

// Unsubscribe removes an SSE subscriber channel.
func (m *Manager) Unsubscribe(sessionID string, ch chan StoredEvent) {
	m.mu.Lock()
	defer m.mu.Unlock()
	subs := m.subscribers[sessionID]
	for i, s := range subs {
		if s == ch {
			m.subscribers[sessionID] = append(subs[:i], subs[i+1:]...)
			close(ch)
			return
		}
	}
}

// HasProcess returns true if a harness process is running for the session.
func (m *Manager) HasProcess(sessionID string) bool {
	return m.Get(sessionID) != nil
}

// ListActiveSessions returns the bridge_session_id of every harness process
// currently running. Used for fan-out broadcasts (e.g. set_bypass_permissions
// when the global toggle flips). Snapshot semantics — the returned slice is
// a copy and may be stale by the time the caller acts on it.
func (m *Manager) ListActiveSessions() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]string, 0, len(m.processes))
	for id := range m.processes {
		out = append(out, id)
	}
	return out
}

// ProcessStartedAt reports when the session's current process was
// registered, and false when it has none. Anything the harness holds in
// memory, such as a pending ScheduleWakeup, belongs to this process only:
// an event logged before this time came from a process that is gone.
func (m *Manager) ProcessStartedAt(sessionID string) (time.Time, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	startedAt, ok := m.processStartedAt[sessionID]
	return startedAt, ok
}

// readEvents reads the events of a process this server started, with a
// router that has seen none of its tasks yet.
func (m *Manager) readEvents(proc HarnessProcess) {
	m.readEventsRoutingSubagentsWith(proc, newSubagentRouter(m, proc.SessionID()))
}

// readEventsOfProcessTakenBack reads the events of a process a runner held
// through this server's restart, with a router that starts from the tasks the
// process was running when it was taken back.
func (m *Manager) readEventsOfProcessTakenBack(proc HarnessProcess) {
	m.readEventsRoutingSubagentsWith(proc, m.subagentRouterResumingTasksLeftOpen(proc.SessionID()))
}

// readEventsRoutingSubagentsWith reads events from process, persists them,
// updates state, and fans out to all SSE subscribers. subagents routes the
// frames of the process's sub-agents to their own sessions.
func (m *Manager) readEventsRoutingSubagentsWith(proc HarnessProcess, subagents *subagentRouter) {
	bridgeID := proc.SessionID()
	harnessIDSet := false

	for event := range proc.Events() {
		// Drop harness-emitted EventSessionState entirely. SessionState
		// is derived centrally from the raw event stream + server-only
		// context (pause/abort calls, permission-store hook state,
		// subprocess lifecycle, provider rate-limit signals). Harnesses
		// don't have that context — letting them write SessionState
		// produces drift between what the harness thinks and what the
		// server knows. Logged once per occurrence so a misbehaving
		// harness is visible without spamming.
		if event.Type == msg.EventSessionState {
			log.Printf("[harness] dropping harness-emitted EventSessionState from %s (state=%q): SessionState is derived centrally", event.Harness, func() string {
				if event.State != nil {
					return string(event.State.State)
				}
				return ""
			}())
			eventHandled(proc)
			continue
		}

		// A harness may run subagents inside the parent's process and emit their
		// frames on the same stream. routeID is the session the event actually
		// belongs to — the parent for its own frames, a promoted subagent
		// session for a subagent's. It equals bridgeID for every harness that
		// doesn't do this, which is the whole existing fleet.
		subagents.observe(&event)
		routeID := subagents.route(&event)

		// Per the event contract, HarnessSessionID is the harness-native id and
		// must never equal BridgeSessionID. If it does, the harness bridge is
		// emitting bridge_id in the harness slot — surface loudly and discard
		// the value rather than persisting a poisoned harness_session_id.
		harnessID := event.HarnessSessionID
		if harnessID != "" && harnessID == bridgeID {
			log.Printf("[harness] CONTRACT VIOLATION: %s emitted event.HarnessSessionID == BridgeSessionID (%s); discarding", event.Harness, bridgeID)
			harnessID = ""
		}

		// On first event with a harness_session_id, persist it on the session row.
		// bridge_session_id stays stable across the conversation. Only the
		// parent's own frames carry the process's harness id — a subagent frame
		// carries it too (CC stamps every frame with the parent's session_id),
		// but writing it onto the subagent's row would overwrite the row's own
		// dedupe key with the parent's UUID and collide the two sessions.
		if routeID == bridgeID && !harnessIDSet && harnessID != "" {
			harnessIDSet = m.recordHarnessSessionID(bridgeID, harnessID)
		}

		// Force bridge_session_id to the routed value. Bridges should already be
		// setting it correctly for their own frames; defend against drift.
		event.BridgeSessionID = routeID

		// Assign canonical bridge MessageID and capture harness id. Message
		// numbering is per-session, so a subagent's messages number within its
		// own session rather than punching holes in the parent's sequence.
		m.AssignMessageID(routeID, &event)
		m.priceCodexCall(&event)

		// Persist event keyed by bridge_id (stable PK) and capture row ID.
		var rowID int64
		if data, err := json.Marshal(event); err == nil {
			// An event that came as a numbered entry from a runner is stored
			// with its number, in one write: see runner_sequenced.go.
			if spawnID, sequence, sequenced := entryBeingHandled(proc); sequenced {
				rowID, err = m.SessionEvents().StoreSessionEventAdvancingRunnerSpawn(sessionEventRecord(routeID, &event, event.MessageID, event.HarnessMessageID, data), bridgeID, spawnID, sequence)
			} else {
				rowID, err = m.SessionEvents().StoreSessionEvent(sessionEventRecord(routeID, &event, event.MessageID, event.HarnessMessageID, data))
			}
			if err != nil {
				log.Printf("[harness] failed to store event: %v", err)
			}
		}

		m.recordWhatEventSaysOfItsSession(routeID, &event)

		m.sendToSubscribersEvictingSlowOnes(routeID, StoredEvent{Event: event, RowID: rowID})

		// Convenience-event derivation runs AFTER the raw event has
		// been fanned out so subscribers see cause before effect on
		// Last-Event-ID replay. See msg/CONVENIENCE-EVENTS.md.
		m.deriveAndBroadcast(routeID, &event)
		subagents.addCallCost(&event)

		if event.Type == msg.EventUserMessage && !isRolloutReplay(&event) {
			m.mu.RLock()
			observer := m.unpromptedTurnStart
			m.mu.RUnlock()
			if observer != nil {
				startedTurn := event
				go observer(routeID, &startedTurn)
			}
		}
		eventHandled(proc)
	}

	m.tearDownSessionsOfExitedProcess(proc, subagents)
}

// recordWhatEventSaysOfItsSession keeps what an event says about its
// session outside the stream: the session info a harness reports, which
// hooks wait on a resolution, and that the messages a resumed conversation
// missed were read. SessionState row updates are owned by the derivation path
// (deriveAndBroadcast → WriteSessionStatus), never by this.
func (m *Manager) recordWhatEventSaysOfItsSession(sessionID string, event *msg.Event) {
	if event.Type == msg.EventHook {
		// Track awaiting_resolution → completed transitions so a freshly
		// connected client can recover the pending set without a full
		// event-stream replay (see /sessions/:id/hooks/pending).
		m.pending.record(sessionID, event)
		return
	}
	if event.Type == msg.EventSystem && event.System != nil && event.System.Subtype == msg.SystemSubtypeMissedMessagesTold {
		m.mu.RLock()
		observer := m.missedMessagesTold
		m.mu.RUnlock()
		if observer != nil {
			observer(sessionID)
		}
		return
	}
	if event.Type != msg.EventSessionInfo || event.Info == nil {
		return
	}
	if err := m.store.SetSessionInfo(sessionID, event.Info); err != nil {
		log.Printf("[harness] failed to persist session info: %v", err)
	}
	m.mu.RLock()
	observer := m.sessionInfo
	m.mu.RUnlock()
	if observer != nil {
		go observer(sessionID, event.Info)
	}
}

// recordHarnessSessionID writes the harness's own id for the session onto its
// row, on the first frame that carries one, and tells the session's
// subscribers with a harness_id_set event so frontends learn it. It answers
// whether the row now holds the id; a failure is logged, and the next frame
// carrying the id tries again.
func (m *Manager) recordHarnessSessionID(bridgeID, harnessID string) bool {
	if err := m.store.SetHarnessSessionID(bridgeID, harnessID); err != nil {
		log.Printf("[harness] failed to set harness_session_id on %s: %v", bridgeID, err)
		return false
	}
	idEvent := msg.Event{
		Type:             msg.EventSystem,
		BridgeSessionID:  bridgeID,
		HarnessSessionID: harnessID,
		Timestamp:        time.Now(),
		System:           &msg.SystemEvent{Subtype: "harness_id_set", Message: harnessID},
	}
	data, err := json.Marshal(idEvent)
	if err != nil {
		log.Printf("[harness] ERROR: encode the harness_id_set event for %s: %v", bridgeID, err)
		return true
	}
	rowID, err := m.SessionEvents().StoreSessionEvent(sessionEventRecord(bridgeID, &idEvent, "", "", data))
	if err != nil {
		log.Printf("[harness] failed to store harness_id_set event for %s: %v", bridgeID, err)
	}
	stored := StoredEvent{Event: idEvent, RowID: rowID}
	m.mu.RLock()
	for _, ch := range m.subscribers[bridgeID] {
		select {
		case ch <- stored:
		default:
		}
	}
	m.mu.RUnlock()
	return true
}

// sendToSubscribersEvictingSlowOnes fans an event out to the session's SSE
// subscribers. Sends are parallel so one slow client can't starve the
// others, and each has a bounded timeout. On timeout the subscriber is
// evicted — its SSE stream closes, the client reconnects with Last-Event-ID,
// and the store replays missed events.
func (m *Manager) sendToSubscribersEvictingSlowOnes(sessionID string, stored StoredEvent) {
	m.mu.RLock()
	subs := make([]chan StoredEvent, len(m.subscribers[sessionID]))
	copy(subs, m.subscribers[sessionID])
	m.mu.RUnlock()
	if len(subs) == 0 {
		return
	}

	const sendTimeout = 5 * time.Second
	var evictMu sync.Mutex
	var evicted []chan StoredEvent
	var wg sync.WaitGroup
	for _, ch := range subs {
		wg.Add(1)
		go func(c chan StoredEvent) {
			defer wg.Done()
			timer := time.NewTimer(sendTimeout)
			defer timer.Stop()
			select {
			case c <- stored:
			case <-timer.C:
				evictMu.Lock()
				evicted = append(evicted, c)
				evictMu.Unlock()
			}
		}(ch)
	}
	wg.Wait()
	if len(evicted) == 0 {
		return
	}

	m.mu.Lock()
	remaining := m.subscribers[sessionID]
	for _, dead := range evicted {
		for i, s := range remaining {
			if s == dead {
				remaining = append(remaining[:i], remaining[i+1:]...)
				close(dead)
				break
			}
		}
	}
	m.subscribers[sessionID] = remaining
	m.mu.Unlock()
	log.Printf("[harness] evicted %d slow SSE subscribers on session %s", len(evicted), sessionID)
}

// tearDownSessionsOfExitedProcess runs when a process's events end: it closes
// all subscriber channels of the process's session and of every sub-agent it
// hosted, and drops their per-session state. Subagent sessions live and die
// with the process that hosts them, so they are torn down here too: their
// per-session maps would otherwise leak for the lifetime of the server, and
// any subagent still marked running (the process died before its task
// reported a terminal status) would sit at "running" forever.
func (m *Manager) tearDownSessionsOfExitedProcess(proc HarnessProcess, subagents *subagentRouter) {
	bridgeID := proc.SessionID()
	m.mu.Lock()
	for _, id := range append(subagents.sessionIDs(), bridgeID) {
		for _, ch := range m.subscribers[id] {
			close(ch)
		}
		delete(m.subscribers, id)
		// A session taken back from a runner gets a new handle only after
		// this teardown has finished (adoptHeldRunnerSessions waits for it),
		// so the handle in the map is still this one. The check keeps it so
		// if that ever changes.
		if id != bridgeID || m.processes[id] == proc {
			delete(m.processes, id)
			delete(m.processStartedAt, id)
		}
		delete(m.msgState, id)
		delete(m.derivation, id)
	}
	// The loop above already cleared the per-session maps for bridgeID and
	// every subagent it hosted. budgetHalted is not one of them: it is
	// per-process announcement bookkeeping, not the verdict — the verdict is
	// the persisted spend against the persisted ceiling, which
	// SessionOverBudget reads. Dropping it here means a session that comes
	// back and breaches again says so again. Only the parent can hold one; a
	// subagent has no ceiling of its own.
	delete(m.budgetHalted, bridgeID)
	m.mu.Unlock()
	m.pending.drop(bridgeID)
	subagents.settleUnfinished()
	// The process reported its subagents' work as well as its own, so the
	// watcher reads their transcripts from here on, as it does this session's
	// (runProcessCleanupTracked).
	for _, id := range subagents.sessionIDs() {
		if err := m.store.AdvanceExternalActivityMark(id, time.Now()); err != nil {
			log.Printf("[harness] ERROR session %s: record where its parent's process stopped writing: %v; a later run of it outside the bridge may be imported twice in part", id, err)
		}
	}

	if err := m.store.UpdateSessionPID(bridgeID, 0); err != nil {
		log.Printf("[harness] ERROR: clear the process id of %s after its process exited: %v", bridgeID, err)
	}
}

// eventHandled tells a process whose output is numbered that the event it
// last gave has been dealt with, so it may give the next and acknowledge.
func eventHandled(proc HarnessProcess) {
	if sequenced, ok := proc.(interface{ EventHandled() }); ok {
		sequenced.EventHandled()
	}
}

// entryBeingHandled names the runner spawn and entry the event now being
// handled came as, for a process whose output is numbered.
func entryBeingHandled(proc HarnessProcess) (spawnID string, sequence uint64, sequenced bool) {
	if source, ok := proc.(interface {
		EntryBeingHandled() (string, uint64, bool)
	}); ok {
		return source.EntryBeingHandled()
	}
	return "", 0, false
}

// deriveAndBroadcast runs the convenience-event derivation against
// src, persists any derived events, and fans them out to the same
// subscriber set as the raw stream. Mirrors the persistence + fan-out
// tail of readEvents but bypasses AssignMessageID (derived events
// don't belong to a message bubble — they're bookkeeping like
// session_state).
// ForceSessionState records a state the SERVER decided on rather than one
// an event implied, then persists and broadcasts it exactly as a derived
// transition. Returns false when the session already held that state with
// that reason, so the caller can answer without claiming a change that did
// not happen.
//
// The interrupt handler is the caller this exists for. The user pressing
// Stop produces no harness event, so before this the handler wrote the
// session row behind the derivation's back: the derivation kept holding
// tool_running, the next event computed its transition from a state the
// session had left, and no SSE subscriber ever heard the interrupt — only
// derive() broadcasts. Every client learned about it by refetching, which
// is why bridge-ui carried a localStorage set of interrupted ids instead.
//
// reason is written onto the status whichever branch runs. It used to be
// lost whenever the process had already gone (about 95% of idle reaps): Kill
// makes readEvents exit and drop the derivation, and the branch for a session
// with no derivation wrote a bare {state, changed_at}.
func (m *Manager) ForceSessionState(bridgeID string, state msg.SessionState, reason msg.SessionStateReason) (changed bool, err error) {
	return m.ForceSessionStateWithDetail(bridgeID, state, reason, "")
}

// ForceSessionStateWithDetail is ForceSessionState with the cause in words,
// written to the status as ReasonDetail — the spawn error under
// ReasonSpawnFailed, which until 2026-10-19 went nowhere at all.
func (m *Manager) ForceSessionStateWithDetail(bridgeID string, state msg.SessionState, reason msg.SessionStateReason, reasonDetail string) (changed bool, err error) {
	m.mu.Lock()
	d := m.derivation[bridgeID]
	m.mu.Unlock()

	sess, sessErr := m.store.GetSession(bridgeID)
	var harnessName msg.Harness
	if sessErr == nil && sess != nil {
		harnessName = sess.Harness
	}

	if d == nil {
		// No live derivation — the process is gone, so there is no state
		// machine to keep honest and nothing can be in flight. The status is
		// the state and why; the next derivation seeds itself from the row.
		now := time.Now()
		status := &msg.SessionStatus{State: state, Reason: reason, ReasonDetail: reasonDetail, ChangedAt: now}
		if sessErr == nil && sess != nil && sess.Status != nil && sess.Status.State == state {
			// The state did not change, so neither does when it last did.
			// Still written: the reason may be new, and a spawn into a row
			// already at starting must still restart the reaper's clock,
			// which runs from updated_at.
			if !sess.Status.ChangedAt.IsZero() {
				status.ChangedAt = sess.Status.ChangedAt
			}
		}
		err := m.broadcastDerived(bridgeID, &msg.Event{
			Type:      msg.EventSessionStatus,
			Harness:   harnessName,
			Timestamp: now,
			Status:    status,
		})
		return err == nil, err
	}

	// Held across the decision and the write, so a batch derive() built
	// before this cannot land after it. See derivationState.publishMu.
	d.publishMu.Lock()
	defer d.publishMu.Unlock()

	prev, changed := d.forceState(state, reason, reasonDetail)
	if !changed {
		return false, nil
	}

	if prev != state {
		m.broadcastDerived(bridgeID, &msg.Event{
			Type:            msg.EventSessionState,
			Harness:         harnessName,
			BridgeSessionID: bridgeID,
			Timestamp:       time.Now(),
			State: &msg.StateEvent{
				State:    state,
				Previous: prev,
				Reason:   string(reason),
			},
		})
	}
	if err := m.broadcastCurrentStatus(bridgeID, d, harnessName); err != nil {
		return false, err
	}
	return true, nil
}

// ReapIdleProcess kills a session's quiet harness process for the idle reaper,
// and records the state the session is left in with reason idle_reaped. It
// returns that state.
//
// The kill is the reaper's whole purpose and is unconditional: a warm Claude
// Code process holds about 150MB, and a pile of them took the host down on
// 2026-05-29. What changed on 2026-10-19 is only what the row says afterwards.
// It used to say aborted whatever the session had been doing, so every
// autoworker that finished its work and went quiet — 903 of them from
// 2026-10-05 to 2026-10-19 — was recorded as if someone had stopped it. See
// sessionStateAfterIdleReap for the mapping.
//
// The state is read before the kill: the kill makes the event pump exit and
// drop the derivation, after which only the row is left to read.
func (m *Manager) ReapIdleProcess(bridgeID string) (msg.SessionState, error) {
	m.mu.Lock()
	d := m.derivation[bridgeID]
	if _, isPTY := m.processes[bridgeID].(*PTYProcess); isPTY {
		m.ptyReapedByIdleReaper[bridgeID] = true
	}
	m.mu.Unlock()
	prior := m.persistedSessionState(bridgeID)
	if d != nil {
		prior = d.currentState()
	}
	// Kill fails when the process has already exited; the state is recorded
	// all the same, so the row says what happened and the watchdog does not
	// go looking for the process.
	_ = m.Kill(bridgeID)
	next := sessionStateAfterIdleReap(prior)
	_, err := m.ForceSessionState(bridgeID, next, msg.ReasonIdleReaped)
	return next, err
}

// sessionStateAfterIdleReap is the state a session is left in when the idle
// reaper kills its process while it was in prior.
//
//   - idle → completed: the turn ended and nothing came after it. A message
//     still starts the session again.
//   - completed → completed: a person marked it done; reaping changes nothing.
//   - awaiting_user, awaiting_permission (and its old name waiting_on_approval)
//     → unchanged: the question really is unanswered, and the answer is what
//     restarts the session.
//   - error → error: the reap is not what went wrong, and the error stays
//     readable.
//   - anything else (paused, starting, and in terminal mode whatever state
//     the row last held) → aborted, as before: the process was taken away
//     with work unfinished or never begun.
func sessionStateAfterIdleReap(prior msg.SessionState) msg.SessionState {
	switch prior {
	case msg.SessionIdle, msg.SessionCompleted:
		return msg.SessionCompleted
	case msg.SessionAwaitingUser, msg.SessionAwaitingPermission, msg.SessionWaitingApproval, msg.SessionError:
		return prior
	}
	return msg.SessionAborted
}

// broadcastCurrentStatus emits the derivation's status as it stands now, for
// the two callers that change a session's state outside derive(): a forced
// state and the settle reconcile. It is what writes the session row.
func (m *Manager) broadcastCurrentStatus(bridgeID string, d *derivationState, harnessName msg.Harness) error {
	d.mu.Lock()
	status := d.statusLocked()
	d.lastStatus = status
	d.statusEmitted = true
	d.mu.Unlock()
	return m.broadcastDerived(bridgeID, &msg.Event{
		Type:      msg.EventSessionStatus,
		Harness:   harnessName,
		Timestamp: time.Now(),
		Status:    &status,
	})
}

func (m *Manager) deriveAndBroadcast(bridgeID string, src *msg.Event) {
	m.mu.Lock()
	d := m.derivation[bridgeID]
	if d == nil {
		// Seed the fresh derivation's prev from the canonical persisted
		// sessions.state row. Without this, a derivation recreated after
		// a bridge-server restart resets prev to idle and suppresses the
		// closing transition on the next EventResult, leaving a row stuck
		// at tool_running/running (the F1 settle bug).
		d = newDerivationStateSeeded(m.persistedSessionState(bridgeID))
		// The reason too, so a status this derivation emits before its first
		// transition (a tool list changing, say) does not drop it.
		d.seedStateReason(m.persistedSessionStatus(bridgeID))
		// Seed the spend accumulators from the same row, for the same
		// reason one step further: a derivation is thrown away when its
		// harness process exits, which happens on every stop, crash, idle
		// reap and bridge-server restart — not only when the session ends.
		// Unseeded, the next run reports api_spend_total from zero, the
		// persisted MAX() ignores every dollar under the previous
		// high-water mark, and a session's ceiling re-arms once per resume.
		totalUSD, detail := m.persistedSpend(bridgeID)
		d.seedAPISpend(detail.APISpendUSD, detail.Calls, detail.Usage, detail.ByModel, detail.ByQuerySource)
		d.seedSessionCost(totalUSD, detail.TurnResultUSD, detail.TurnResultACU)
		m.derivation[bridgeID] = d
	}
	m.mu.Unlock()

	// Deciding and writing are one step; see derivationState.publishMu.
	d.publishMu.Lock()
	defer d.publishMu.Unlock()

	// Read before anything below writes the row: the settle reconcile asks
	// whether the row was stale when this terminal event arrived, and the
	// session_status derive() emits would already have corrected it.
	terminal := src.Type == msg.EventResult || src.Type == msg.EventError
	var stateBeforeEvent msg.SessionState
	if terminal {
		stateBeforeEvent = m.persistedSessionState(bridgeID)
	}

	derived := d.derive(src)

	// Track whether the derivation emitted a session_state transition for
	// src. When it did, the persisted row is written by publishDerived and no
	// reconcile is needed. When it did NOT (next==prev), a terminal event may
	// still leave the persisted row stale — reconciled below.
	emittedState := m.publishDerived(bridgeID, derived)

	// The turn-end observer runs after the derived events are out, so a
	// consumer that reacts to a turn ending never races the state event that
	// announced it. Async because observers do slow work (the signal
	// classifier calls a model): readEvents owns the session's only event
	// channel, and blocking it here would stall the whole stream.
	if terminal {
		m.mu.RLock()
		observer := m.turnEnd
		m.mu.RUnlock()
		if observer != nil {
			go observer(bridgeID, src, d.currentState())
		}
	}

	// F1 server-side settle reconcile. A terminal event (EventResult/
	// EventError) whose derived transition was suppressed (next==prev)
	// can leave the persisted sessions.state row lying at a holding value
	// — e.g. a direct write on send/resume (manager.go Start/Resume) or a
	// pre-seed restart. Correct the row (and broadcast) ONLY when it
	// actually disagrees with the settled truth, so no-ops don't spam.
	//
	// NOTE: the OTHER settle failure — a hung harness that never emits any
	// terminator at all — is handled by the reaper and the
	// TURN_IDLE_TIMEOUT watchdog in llm-bridge-claudecode, not here.
	if terminal && !emittedState {
		m.reconcileSettledSessionState(bridgeID, d, stateBeforeEvent)
	}
}

// publishDerived persists derived events, writes any session-state
// transition through to the session row, enforces the spend ceiling, and
// fans the events out to the same subscriber set as the raw stream.
//
// It reports whether any of them was a session_state transition, which is
// what tells deriveAndBroadcast the persisted row is already current and
// needs no settle reconcile.
func (m *Manager) publishDerived(bridgeID string, derived []msg.Event) (emittedSessionState bool) {
	for i := range derived {
		ev := &derived[i]

		// A session_state transition does not write the session row itself.
		// Every transition changes the status, so derive() follows it with a
		// session_status in the same batch, and broadcasting THAT is the one
		// place the row is written (state and status together).
		if ev.Type == msg.EventSessionState && ev.State != nil {
			emittedSessionState = true
		}
		m.broadcastDerived(bridgeID, ev)

		// The spend ceiling is checked here because this is the only
		// place the running per-session dollar total exists: the
		// derivation produces session_cost, nothing upstream carries
		// a cumulative figure, and no harness knows what its ceiling is.
		m.enforceBudget(bridgeID, ev)
	}
	return emittedSessionState
}

// broadcastDerived persists a derived (or reconcile) event to the local
// store and log-store, then fans it out to the session's SSE
// subscribers. It stamps BridgeSessionID but does NOT write
// sessions.state — callers own the state write so the single-source-of-
// truth update stays explicit at each call site.
func (m *Manager) broadcastDerived(bridgeID string, ev *msg.Event) error {
	ev.BridgeSessionID = bridgeID

	var rowID int64
	var storeErr error
	if ev.Type == msg.EventSessionStatus {
		// A status is stored together with the session row it describes, and
		// comes back stamped with its own row id as AsOf — see
		// store.WriteSessionStatus. Nothing else writes a session's state.
		rowID, storeErr = m.SessionEvents().WriteSessionStatus(bridgeID, ev)
		if storeErr != nil {
			// The write rolled back, and its AsOf names the row id it would
			// have had, which bridge.db hands to the next event. Sent on, the
			// status would claim to be as of a row that says something else,
			// in log-store and on every subscriber, so it goes nowhere.
			// Hook-only sessions (no sessions row) hit this on every status.
			log.Printf("[harness] failed to write session status for %s, not sent to log-store or subscribers: %v", bridgeID, storeErr)
			return storeErr
		}
		m.mu.RLock()
		observer := m.sessionStatus
		m.mu.RUnlock()
		if observer != nil && ev.Status != nil {
			observer(bridgeID, *ev.Status)
		}
	} else if data, err := json.Marshal(ev); err == nil {
		rowID, storeErr = m.SessionEvents().StoreSessionEvent(sessionEventRecord(bridgeID, ev, "", "", data))
		if storeErr != nil {
			log.Printf("[harness] failed to store derived event: %v", storeErr)
		}
	}
	m.sendToSubscribers(bridgeID, StoredEvent{Event: *ev, RowID: rowID})
	return storeErr
}

// sendToSubscribers hands a stored event to every stream open on the session.
func (m *Manager) sendToSubscribers(bridgeID string, stored StoredEvent) {
	m.mu.RLock()
	subs := make([]chan StoredEvent, len(m.subscribers[bridgeID]))
	copy(subs, m.subscribers[bridgeID])
	m.mu.RUnlock()
	for _, ch := range subs {
		select {
		case ch <- stored:
		default:
			// Drop on a full channel — replay path covers it.
		}
	}
}

// persistedSessionState reads the canonical sessions.state row for
// bridgeID and returns it as a SessionState. Missing row (fresh session)
// or empty state falls back to idle; a real read error is logged loudly
// (fail-fast) and also falls back to idle so the event loop stays live.
func (m *Manager) persistedSessionState(bridgeID string) msg.SessionState {
	sess, err := m.store.GetSession(bridgeID)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			log.Printf("[harness] persistedSessionState: read session %s: %v", bridgeID, err)
		}
		return msg.SessionIdle
	}
	if sess == nil || sess.State == "" {
		return msg.SessionIdle
	}
	return msg.SessionState(sess.State)
}

// persistedSessionStatus reads the session row's whole status. A missing row
// or one written before statuses existed reads as the zero status.
func (m *Manager) persistedSessionStatus(bridgeID string) msg.SessionStatus {
	sess, err := m.store.GetSession(bridgeID)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			log.Printf("[harness] persistedSessionStatus: read session %s: %v", bridgeID, err)
		}
		return msg.SessionStatus{}
	}
	if sess == nil || sess.Status == nil {
		return msg.SessionStatus{}
	}
	return *sess.Status
}

// persistedSpend reads the cumulative spend already recorded for bridgeID.
// Missing row (fresh session) reads as zero, which is the correct seed for
// one. A real read error is logged loudly and also reads as zero: refusing to
// derive at all would take the session's whole event stream down, and the
// GREATEST() in RecordSessionCostReadingCeiling is what stops a zero seed from walking the
// recorded figure backwards.
func (m *Manager) persistedSpend(bridgeID string) (float64, store.SessionSpendDetail) {
	totalUSD, detail, err := m.store.SessionSpend(bridgeID)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			log.Printf("[harness] persistedSpend: read spend for %s: %v", bridgeID, err)
		}
		return 0, store.SessionSpendDetail{}
	}
	return totalUSD, detail
}

// reconcileSettledSessionState corrects a persisted sessions.state row
// that still reads a holding value (running / tool_running /
// awaiting_permission / ...) after the turn has actually settled. Called
// only on a terminal event whose derived transition was suppressed
// (next==prev), so it fires exactly when the in-memory prev already
// matched the settled state but the persisted row diverged.
//
// stored is the row's state as it read BEFORE the terminal event was derived.
//
// It gates on the persisted row (a) being a holding state — so a late
// stray result cannot clobber a legitimate completed/aborted/paused row
// — and (b) differing from the settled truth, so a row already correct
// triggers no redundant write or broadcast. d.currentState() is the
// settled target: derive() leaves d.sessionState at the terminal value
// even when it suppressed the transition (prev already equalled next).
func (m *Manager) reconcileSettledSessionState(bridgeID string, d *derivationState, stored msg.SessionState) {
	settled := d.currentState()

	sess, err := m.store.GetSession(bridgeID)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			log.Printf("[harness] reconcileSettledSessionState: read session %s: %v", bridgeID, err)
		}
		return
	}
	if sess == nil {
		return
	}
	if stored == settled || !isHoldingSessionState(stored) {
		return
	}

	log.Printf("[harness] reconciled stale session state for %s: %s → %s (turn settled, transition was suppressed)", bridgeID, stored, settled)

	m.broadcastDerived(bridgeID, &msg.Event{
		Type:            msg.EventSessionState,
		Harness:         sess.Harness,
		BridgeSessionID: bridgeID,
		Timestamp:       time.Now(),
		State: &msg.StateEvent{
			State:    settled,
			Previous: stored,
			Reason:   string(msg.ReasonTurnSettledReconcile),
		},
	})
	// No session_status here: the one derive() emitted for this same terminal
	// event has already written the row. What was missing, and what this
	// supplies, is the session_state a consumer of transitions never heard.
}

// BroadcastEvent assigns a MessageID on ev (mutating it), persists, and fans
// out an event that originates from the bridge server itself (not from
// harness stdout). Used by the /send handler to publish user_message events
// so other SSE subscribers see them without an extra round-trip.
func (m *Manager) BroadcastEvent(ev *msg.Event) (int64, error) {
	rowID, err := m.storeEventAndFanOut(ev)
	if err != nil {
		return 0, err
	}

	// Drive convenience-event derivation off bridge-originated events too.
	// /send's user_message is the canonical case: without this, the
	// state machine never sees turn_started, so the closing →idle
	// transition on EventResult is suppressed (prev==next==idle) and
	// agent_state events disappear for the whole turn.
	m.deriveAndBroadcast(ev.BridgeSessionID, ev)

	return rowID, nil
}

// StoreEventWithoutMovingState persists ev and fans it out like
// BroadcastEvent, and leaves the session's state, status and turn ends as
// they are. It is for an event that is a record and not news of the session's
// work, such as a note the server leaves about a turn it could not retry.
func (m *Manager) StoreEventWithoutMovingState(ev *msg.Event) (int64, error) {
	return m.storeEventAndFanOut(ev)
}

// storeEventAndFanOut is the part of BroadcastEvent every caller shares:
// stamp, persist, and send to the session's subscribers.
func (m *Manager) storeEventAndFanOut(ev *msg.Event) (int64, error) {
	bridgeID := ev.BridgeSessionID
	if bridgeID == "" {
		return 0, fmt.Errorf("BroadcastEvent: bridge_session_id is required")
	}

	// Stamp Harness from the session row when the caller didn't set it.
	// Bridge-originated events (user_message from /send, derived state
	// transitions, system bookkeeping) all flow through here without a
	// harness adapter to fill this field, but the session row carries
	// the canonical harness — copy it so downstream consumers can route
	// per-harness UI without re-querying the session.
	if ev.Harness == "" {
		if sess, err := m.store.GetSession(bridgeID); err == nil && sess != nil {
			ev.Harness = sess.Harness
		}
	}

	m.AssignMessageID(bridgeID, ev)

	data, err := json.Marshal(ev)
	if err != nil {
		return 0, err
	}
	rowID, err := m.SessionEvents().StoreSessionEvent(sessionEventRecord(bridgeID, ev, ev.MessageID, ev.HarnessMessageID, data))
	if err != nil {
		return 0, err
	}

	// Mirror readEvents: hook events drive the awaiting_resolution →
	// completed pending map so a freshly-connected client can hydrate the
	// banner via /sessions/:id/hooks/pending. Required for bridge-emitted
	// hook events (e.g. the PreToolUse permission-prehook handler) since
	// those don't pass through the harness stdout reader.
	if ev.Type == msg.EventHook {
		m.pending.record(bridgeID, ev)
	}

	stored := StoredEvent{Event: *ev, RowID: rowID}
	m.mu.RLock()
	subs := make([]chan StoredEvent, len(m.subscribers[bridgeID]))
	copy(subs, m.subscribers[bridgeID])
	m.mu.RUnlock()
	for _, ch := range subs {
		select {
		case ch <- stored:
		default:
			// Drop on a full subscriber channel — replay path covers reconnect.
		}
	}

	return rowID, nil
}

// ReconcileStaleSessions resets every session a previous process left in an
// active state to idle, storing each one's status event with its row, and
// returns the sessions it reset.
func (m *Manager) ReconcileStaleSessions() ([]store.Session, error) {
	reconciled, err := m.SessionEvents().ReconcileSessions(msg.ActiveSessionStates()...)
	if err != nil {
		return nil, err
	}
	sessions := make([]store.Session, len(reconciled))
	for i := range reconciled {
		sessions[i] = reconciled[i].Session
	}
	return sessions, nil
}

// RecoverInFlightTurn reads log-store to reconstruct turn-level state for a
// session whose process is restarting. Replaces the legacy
// store.RecoverInFlightTurn local-DB query as part of Phase II.A cutover.
// Returns (nil, nil) when no turn is in flight; errors propagate.
func (m *Manager) RecoverInFlightTurn(bridgeID string) (*store.InFlightTurnState, error) {
	ts, err := m.sessionEventLog().GetTurnState(bridgeID)
	if err != nil {
		return nil, fmt.Errorf("turn-state: %w", err)
	}
	if !ts.InFlight || ts.LastUserMessageEventID == 0 {
		return nil, nil
	}

	userEvents, err := m.sessionEventLog().ListEvents(bridgeID, 0, []string{"user_message"})
	if err != nil {
		return nil, fmt.Errorf("user_message events: %w", err)
	}
	if len(userEvents) == 0 {
		return nil, nil
	}
	var userEv msg.Event
	if err := json.Unmarshal(userEvents[len(userEvents)-1], &userEv); err != nil {
		return nil, fmt.Errorf("decode user_message: %w", err)
	}
	if userEv.TurnID == "" {
		return nil, nil
	}
	st := &store.InFlightTurnState{
		TurnID:          userEv.TurnID,
		ClientRequestID: userEv.ClientRequestID,
	}

	assistTypes := []string{"block", "stream", "thinking", "tool_call", "tool_result", "plan", "approval", "result"}
	assistEvents, err := m.sessionEventLog().ListEvents(bridgeID, int64(ts.LastUserMessageEventID), assistTypes)
	if err != nil {
		return nil, fmt.Errorf("assistant events: %w", err)
	}
	for i := len(assistEvents) - 1; i >= 0; i-- {
		var e msg.Event
		if err := json.Unmarshal(assistEvents[i], &e); err != nil {
			continue
		}
		if e.MessageID != "" {
			st.BridgeMessageID = e.MessageID
			st.HarnessMessageID = e.HarnessMessageID
			break
		}
	}
	return st, nil
}

// InterruptedTurn returns the most recent turn when no terminator follows its
// user_message, along with how many tool calls that turn had already run.
// Returns nil when the last turn is balanced or when no user_message exists.
// Replaces store.InterruptedTurn's local-DB query.
func (m *Manager) InterruptedTurn(bridgeID string) (*store.InterruptedTurn, error) {
	ts, err := m.sessionEventLog().GetTurnState(bridgeID)
	if err != nil {
		return nil, fmt.Errorf("turn-state: %w", err)
	}
	if !ts.InFlight || ts.LastUserMessageEventID == 0 {
		return nil, nil
	}
	events, err := m.sessionEventLog().ListEvents(bridgeID, 0, []string{"user_message"})
	if err != nil {
		return nil, fmt.Errorf("user_message events: %w", err)
	}
	if len(events) == 0 {
		return nil, nil
	}
	var ev msg.Event
	if err := json.Unmarshal(events[len(events)-1], &ev); err != nil {
		return nil, fmt.Errorf("decode user_message: %w", err)
	}
	if ev.Result == nil {
		return nil, nil
	}
	// Counted from the user_message that opened the turn, so tool calls from
	// earlier, completed turns cannot make this turn look like it did work.
	toolCalls, err := m.sessionEventLog().ListEvents(bridgeID, int64(ts.LastUserMessageEventID), []string{"tool_call"})
	if err != nil {
		return nil, fmt.Errorf("tool_call events: %w", err)
	}
	return &store.InterruptedTurn{
		UserMessageEventID:  ts.LastUserMessageEventID,
		UserMessageText:     ev.Result.Text,
		ToolCallsAlreadyRun: len(toolCalls),
	}, nil
}

// StillInterrupted checks whether the original turn still needs a replay
// after the runner and harness have come back.
func (m *Manager) StillInterrupted(sessionID string, turn store.InterruptedTurn) (bool, error) {
	state, err := m.sessionEventLog().GetTurnState(sessionID)
	if err != nil {
		return false, err
	}
	return state.InFlight && state.LastUserMessageEventID == turn.UserMessageEventID, nil
}

// RecentTurnTexts pairs user_message events with following result events to
// produce up to limit recent (user, assistant) text pairs, oldest first.
// Replaces store.RecentTurnTexts.
func (m *Manager) RecentTurnTexts(bridgeID string, limit int) ([]store.TurnText, error) {
	events, err := m.sessionEventLog().ListEvents(bridgeID, 0, []string{"user_message", "result"})
	if err != nil {
		return nil, fmt.Errorf("events: %w", err)
	}
	var turns []store.TurnText
	var pending *store.TurnText
	for _, raw := range events {
		var ev msg.Event
		if err := json.Unmarshal(raw, &ev); err != nil {
			continue
		}
		text := ""
		if ev.Result != nil {
			text = ev.Result.Text
		}
		text = truncateRunes(text, 2000)
		if ev.Type == msg.EventUserMessage {
			if pending != nil {
				turns = append(turns, *pending)
			}
			pending = &store.TurnText{User: text}
			continue
		}
		if pending == nil {
			pending = &store.TurnText{Assistant: text}
		} else {
			pending.Assistant = text
		}
		turns = append(turns, *pending)
		pending = nil
	}
	if pending != nil {
		turns = append(turns, *pending)
	}
	if limit > 0 && len(turns) > limit {
		turns = turns[len(turns)-limit:]
	}
	return turns, nil
}

// ListToolCallInputs returns the raw tool_call.input JSON for every tool_call
// in the session, oldest first. Empty/null inputs are skipped. Replaces
// store.ListToolCallInputs.
func (m *Manager) ListToolCallInputs(bridgeID string) ([]json.RawMessage, error) {
	events, err := m.sessionEventLog().ListEvents(bridgeID, 0, []string{"tool_call"})
	if err != nil {
		return nil, fmt.Errorf("tool_call events: %w", err)
	}
	out := make([]json.RawMessage, 0, len(events))
	for _, raw := range events {
		var holder struct {
			ToolCall struct {
				Input json.RawMessage `json:"input"`
			} `json:"tool_call"`
		}
		if err := json.Unmarshal(raw, &holder); err != nil {
			continue
		}
		if len(holder.ToolCall.Input) == 0 || string(holder.ToolCall.Input) == "null" {
			continue
		}
		out = append(out, holder.ToolCall.Input)
	}
	return out, nil
}

// ToolEventInOrder is one tool_call or tool_result of a session; exactly one
// of the two is set.
type ToolEventInOrder struct {
	Call   *msg.ToolCallEvent
	Result *msg.ToolResultEvent
}

// ListToolEventsInOrder returns every tool_call and tool_result in the
// session, oldest first, as log-store holds them.
func (m *Manager) ListToolEventsInOrder(bridgeID string) ([]ToolEventInOrder, error) {
	events, err := m.sessionEventLog().ListEvents(bridgeID, 0, []string{"tool_call", "tool_result"})
	if err != nil {
		return nil, fmt.Errorf("tool events: %w", err)
	}
	out := make([]ToolEventInOrder, 0, len(events))
	for _, raw := range events {
		var holder struct {
			ToolCall   *msg.ToolCallEvent   `json:"tool_call"`
			ToolResult *msg.ToolResultEvent `json:"tool_result"`
		}
		if err := json.Unmarshal(raw, &holder); err != nil {
			return nil, fmt.Errorf("decode tool event: %w", err)
		}
		switch {
		case holder.ToolCall != nil:
			out = append(out, ToolEventInOrder{Call: holder.ToolCall})
		case holder.ToolResult != nil:
			out = append(out, ToolEventInOrder{Result: holder.ToolResult})
		}
	}
	return out, nil
}

func truncateRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}

// ActiveCount returns the number of running processes.
func (m *Manager) ActiveCount() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.processes)
}

func (m *Manager) startLocalSession(ctx context.Context, sess *store.Session, inst *msg.Instance, binPath, workingDir, credentialID string, sessionEnvironment []string) (HarnessProcess, error) {
	if m.runners.UsesHost(inst.Machine, sess.Mode) {
		conn := m.runners.connectionByID(inst.Machine.ID)
		if conn == nil || !conn.local || conn.Hello.ProtocolVersion < runnerprotocol.ProtocolVersionSequencedOutput {
			return nil, fmt.Errorf("local session host for machine %s is unavailable", inst.Machine.ID)
		}
		m.memory.mu.Lock()
		readLimits := m.memory.limits
		m.memory.mu.Unlock()
		var limits sessioncgroups.Limits
		if readLimits != nil {
			limits = readLimits()
		}
		return m.spawnOnRunner(conn, sess.SessionID, &runnerprotocol.RunnerSpawn{
			Harness: msg.Harness(sess.Harness), BinaryPath: binPath, WorkingDir: workingDir, StartParams: buildStartParams(sess, credentialID),
			Env:                localSessionEnvironment(childprocessenv.EnvironmentWithoutServerSecrets(), sess.SessionID, credentialID, sessionEnvironment),
			MemoryMaximumBytes: limits.MaximumBytes, SwapMaximumBytes: limits.SwapMaximumBytes,
		})
	}
	cgroup, limited, cgroupErr := m.cgroupForLocalSpawn(sess.SessionID)
	if cgroupErr != nil {
		return nil, cgroupErr
	}
	proc, err := StartProcess(ctx, binPath, sess, credentialID, sessionEnvironment, workingDir, cgroup)
	if limited {
		m.trackLocalSpawnCgroupAfterStart(sess.SessionID, cgroup, err)
	}
	return proc, err
}

// StartOnInstance spawns a harness session on a specific instance with credential binding.
// Dispatches by the bound machine's Transport: TransportLocal forks a
// subprocess on this host; TransportSSH wraps it in an ssh client;
// TransportRunner sends a Spawn message over a registered runner WS.
//
// inst.Machine must be populated by the caller (startOnInstance helper in
// the server package handles this).
//
// sessionEnvironment holds variables for this session's harness child only
// (the session agent token and the gateway URL, when the session acts for a
// principal). A local child receives them in its environment, and a runner
// child through RunnerSpawn.Env. The ssh transport has no way to deliver them,
// so a session that has any is refused there rather than started without them.
func (m *Manager) StartOnInstance(ctx context.Context, sess *store.Session, inst *msg.Instance, credentialID string, sessionEnvironment []string) (HarnessProcess, error) {
	if inst.Machine == nil {
		return nil, fmt.Errorf("instance %s missing Machine; caller must populate it before StartOnInstance", inst.ID)
	}
	if len(sessionEnvironment) > 0 && inst.Machine.Transport == msg.TransportSSH {
		return nil, fmt.Errorf("session %s needs %d session environment variables in its harness child, and instance %s uses the %s transport, which cannot deliver them; start it on a local or runner instance",
			sess.SessionID, len(sessionEnvironment), inst.ID, inst.Machine.Transport)
	}
	h := msg.Harness(sess.Harness)

	// One reading of the session's working directory, shared by every branch
	// below. The local branches also have to prove it exists before spawning;
	// ssh and runner name a path on another host and must not be checked here.
	// workingDirOwner names the record that supplied the path, so a refusal
	// tells the operator which of session/instance/machine to go and edit.
	workingDir, workingDirOwner := WorkingDirForSession(sess, inst)

	var proc HarnessProcess
	var err error

	if sess.Mode == msg.SessionModePTY {
		// PTY mode: only TransportLocal in v1. SSH/runner pty forwarding
		// is in scope but adds an extra hop and protocol layer; defer
		// until child 5+ once local pty has bedded in.
		if inst.Machine.Transport != msg.TransportLocal {
			return nil, fmt.Errorf("pty mode requires local transport; instance %s is %s", inst.ID, inst.Machine.Transport)
		}
		binPath, ok := Available(h)
		if !ok {
			return nil, fmt.Errorf("harness binary not found: %s", msg.HarnessBinaryName(h))
		}
		if err := verifyLocalWorkingDir(workingDirOwner, workingDir); err != nil {
			return nil, err
		}

		// Spawn the per-session sidecar first, so a Claude Code PTY child
		// sees OTEL_EXPORTER_OTLP_ENDPOINT etc. at spawn time. Sidecar
		// failure is non-fatal — the user's session should still come up
		// without the dash's view of it. Log loudly so the gap is visible.
		//
		// localBridgeURL is the loopback URL bridge-server listens on; the
		// sidecar POSTs translated msg.Events to {localBridgeURL}/sidecar/event/{bridge_id}.
		// When empty (misconfigured deployment), the sidecar is skipped
		// and telemetry is silently disabled for PTY sessions — log once
		// per session so the gap surfaces.
		var sidecarEnv []string
		startSidecar, reportsEvents := ptySidecarStarters[h]
		switch {
		case !reportsEvents:
			log.Printf("[sidecar] %s has no pty sidecar; PTY session %s sends the dash no events", h, sess.SessionID)
		case m.localBridgeURL == "":
			log.Printf("[sidecar] localBridgeURL not configured; PTY session %s starts without a sidecar and sends the dash no events", sess.SessionID)
		default:
			// Tell the sidecar the same directory the child gets.
			// How the harness uses it to find the session's files is
			// the harness's own business; the contract this layer owes is
			// only that the two agree.
			ptyCwd := ptyChildWorkingDir(workingDir)
			sc, env, err := startSidecar(binPath, sess.SessionID, m.localBridgeURL, ptyCwd, sess.HarnessSessionID)
			if err != nil {
				log.Printf("[sidecar] ERROR start failed for %s (continuing without events): %v", sess.SessionID, err)
			} else {
				sidecarEnv = env
				m.mu.Lock()
				m.ptySidecars[sess.SessionID] = sc
				m.mu.Unlock()
				log.Printf("[sidecar] spawned for %s PTY session %s, endpoint=%q, cwd=%s, resume=%s", h, sess.SessionID, sc.endpointURL, ptyCwd, sess.HarnessSessionID)
			}
		}

		var cgroup *sessioncgroups.SessionCgroup
		var limited bool
		cgroup, limited, err = m.cgroupForLocalSpawn(sess.SessionID)
		if err == nil {
			proc, err = StartProcessPTY(ctx, binPath, sess, credentialID, append(sidecarEnv, sessionEnvironment...), workingDir, cgroup)
			if limited {
				m.trackLocalSpawnCgroupAfterStart(sess.SessionID, cgroup, err)
			}
		}
		if err != nil {
			// PTY launch failed — sidecar is now orphaned. Stop it.
			m.mu.Lock()
			if sc := m.ptySidecars[sess.SessionID]; sc != nil {
				sc.stop()
				delete(m.ptySidecars, sess.SessionID)
			}
			m.mu.Unlock()
		}
	} else {
		switch inst.Machine.Transport {
		case msg.TransportSSH:
			proc, err = m.startSSH(ctx, sess, inst, credentialID)
		case msg.TransportRunner:
			proc, err = m.startRunner(ctx, sess, inst, credentialID, sessionEnvironment)
		default:
			// Local transport
			binPath, ok := Available(h)
			if !ok {
				return nil, fmt.Errorf("harness binary not found: %s", msg.HarnessBinaryName(h))
			}
			if err := verifyLocalWorkingDir(workingDirOwner, workingDir); err != nil {
				return nil, err
			}
			proc, err = m.startLocalSession(ctx, sess, inst, binPath, workingDir, credentialID, sessionEnvironment)
		}
	}

	if err != nil {
		return nil, err
	}

	m.mu.Lock()
	m.processes[sess.SessionID] = proc
	m.processStartedAt[sess.SessionID] = time.Now()
	cleanupDone := m.trackProcessCleanupLocked(sess.SessionID)
	m.mu.Unlock()

	m.store.UpdateSessionPID(sess.SessionID, proc.PID())
	m.ForceSessionState(sess.SessionID, msg.SessionStarting, msg.ReasonProcessSpawned)

	if sess.Mode == msg.SessionModePTY {
		// PTY processes have no event channel to drain; readEvents would
		// see the pre-closed Events() channel and immediately tear the
		// process out of the manager map, breaking the attach hub. Watch
		// for child exit instead so we still clean up state when the pty
		// dies.
		if pp, ok := proc.(*PTYProcess); ok {
			hub := NewAttachHub(pp, m.ptyRingBytes)
			m.mu.Lock()
			m.attachHubs[sess.SessionID] = hub
			m.mu.Unlock()
			go m.runProcessCleanupTracked(sess.SessionID, cleanupDone, func() { m.watchPTYExit(pp) })
		} else {
			// No watcher means no cleanup to wait for.
			go m.runProcessCleanupTracked(sess.SessionID, cleanupDone, func() {})
		}
	} else {
		go m.runProcessCleanupTracked(sess.SessionID, cleanupDone, func() { m.readEvents(proc) })
	}

	return proc, nil
}

// watchPTYExit waits for a pty session's child to exit, then drops it
// from the manager map and resets the session row's state. Mirrors the
// cleanup tail of readEvents, minus the SSE subscriber fan-out (pty
// sessions don't broadcast msg.Events).
//
// The attach hub's own watchExit goroutine handles client teardown; we
// just unregister it here so attempts to attach after the pty died fall
// through to a clean 404/closed-hub error.
func (m *Manager) watchPTYExit(p *PTYProcess) {
	<-p.Done()
	bridgeID := p.SessionID()

	m.mu.Lock()
	delete(m.processes, bridgeID)
	delete(m.processStartedAt, bridgeID)
	delete(m.msgState, bridgeID)
	delete(m.attachHubs, bridgeID)
	sidecar := m.ptySidecars[bridgeID]
	delete(m.ptySidecars, bridgeID)
	reapedByIdleReaper := m.ptyReapedByIdleReaper[bridgeID]
	delete(m.ptyReapedByIdleReaper, bridgeID)
	m.mu.Unlock()

	// Stop the OTel sidecar after the PTY child exits. The sidecar's
	// internal flush window (~2s) is honored by stop() so trailing
	// telemetry batches still land before the receiver closes.
	if sidecar != nil {
		sidecar.stop()
	}

	m.store.UpdateSessionPID(bridgeID, 0)
	if reapedByIdleReaper {
		// The reaper records the state itself, with reason idle_reaped;
		// pty_exited would hide why the process went.
		return
	}
	m.ForceSessionState(bridgeID, msg.SessionCompleted, msg.ReasonPTYExited)
}

// startSSH spawns a harness process on a remote machine via SSH. Reads
// the connection details from inst.Machine.
func (m *Manager) startSSH(ctx context.Context, sess *store.Session, inst *msg.Instance, credentialID string) (*Process, error) {
	binName := msg.HarnessBinaryName(msg.Harness(sess.Harness))
	if binName == "" {
		return nil, fmt.Errorf("unknown harness type: %s", sess.Harness)
	}
	mach := inst.Machine

	// Build SSH command
	args := []string{}

	if mach.SSHKeyPath != "" {
		args = append(args, "-i", mach.SSHKeyPath)
	}

	port := mach.SSHPort
	if port == 0 {
		port = 22
	}
	if port != 22 {
		args = append(args, "-p", strconv.Itoa(port))
	}

	// Disable host key checking for automated use (consider making this configurable)
	args = append(args, "-o", "StrictHostKeyChecking=accept-new")
	args = append(args, "-o", "BatchMode=yes")

	// Add user@host
	target := mach.Hostname
	if mach.SSHUser != "" {
		target = mach.SSHUser + "@" + mach.Hostname
	}
	args = append(args, target)

	// Remote command: cd to the resolved working dir and run the harness.
	// Not verified here — the path is on mach, not on this host.
	workDir, _ := WorkingDirForSession(sess, inst)
	remoteCmd := binName
	if workDir != "" {
		remoteCmd = fmt.Sprintf("cd %s && %s", workDir, binName)
	}
	args = append(args, remoteCmd)

	return StartSSHProcess(ctx, args, sess, credentialID)
}

// HistoryEvents returns a harness session's whole transcript as events, read
// by the wrapper's -import-history, without storing them anywhere.
func (m *Manager) HistoryEvents(ctx context.Context, h msg.Harness, harnessSessionID string) ([]msg.Event, error) {
	binPath, ok := Available(h)
	if !ok {
		return nil, fmt.Errorf("harness binary not found: %s", msg.HarnessBinaryName(h))
	}
	return runImportHistory(ctx, binPath, harnessSessionID)
}

// runImportHistory runs `<wrapper> -import-history <id>` and parses its
// NDJSON. A line that is not an event is skipped, as ImportHistory always
// did.
func runImportHistory(ctx context.Context, binPath, harnessSessionID string) ([]msg.Event, error) {
	cmd := exec.CommandContext(ctx, binPath, "-import-history", harnessSessionID)
	cmd.Env = childprocessenv.EnvironmentWithoutServerSecrets()
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("exec %s -import-history: %w", binPath, err)
	}
	var events []msg.Event
	scanner := bufio.NewScanner(bytes.NewReader(out))
	scanner.Buffer(make([]byte, 0, 1024*1024), 10*1024*1024)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		var event msg.Event
		if err := json.Unmarshal(line, &event); err != nil {
			continue
		}
		events = append(events, event)
	}
	return events, scanner.Err()
}

// ChangedSessions asks a harness wrapper for the sessions whose files changed
// after since (`-changed-since`), in -discover's shape. -discover reads every
// transcript, which for Claude Code takes minutes, so it runs once at
// startup; this is the cheap question the external activity watcher repeats.
func (m *Manager) ChangedSessions(ctx context.Context, h msg.Harness, since time.Time) ([]msg.StoredSession, error) {
	binPath, ok := Available(h)
	if !ok {
		return nil, fmt.Errorf("harness binary not found: %s", msg.HarnessBinaryName(h))
	}
	cmd := exec.CommandContext(ctx, binPath, "-changed-since", since.UTC().Format(time.RFC3339Nano))
	cmd.Env = childprocessenv.EnvironmentWithoutServerSecrets()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("exec %s -changed-since: %w: %s", binPath, err, bytes.TrimSpace(stderr.Bytes()))
	}
	var sessions []msg.StoredSession
	if err := json.Unmarshal(out, &sessions); err != nil {
		return nil, fmt.Errorf("parse %s -changed-since output: %w", binPath, err)
	}
	return sessions, nil
}

// DiscoverSessions runs -discover for each harness in harnesses whose wrapper
// is installed here, and answers every session they report. The caller names
// the harnesses: the list of those that can discover is the harness catalog's
// discover_sessions capability, which this package cannot import.
func (m *Manager) DiscoverSessions(ctx context.Context, harnesses []msg.Harness) ([]msg.StoredSession, error) {
	var all []msg.StoredSession
	for _, hType := range harnesses {
		binPath, ok := Available(hType)
		if !ok {
			continue
		}

		sessions, err := runDiscover(ctx, binPath)
		if err != nil {
			log.Printf("[harness] discover %s: %v", hType, err)
			continue
		}
		all = append(all, sessions...)
	}

	return all, nil
}

// runDiscover executes a harness binary with -discover and parses the JSON output.
func runDiscover(ctx context.Context, binPath string) ([]msg.StoredSession, error) {
	cmd := exec.CommandContext(ctx, binPath, "-discover")
	cmd.Env = childprocessenv.EnvironmentWithoutServerSecrets()
	cmd.Stderr = os.Stderr

	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("exec %s -discover: %w", binPath, err)
	}

	var sessions []msg.StoredSession
	if err := json.Unmarshal(out, &sessions); err != nil {
		return nil, fmt.Errorf("parse discover output: %w", err)
	}

	return sessions, nil
}

// ImportHistory runs a harness with -import-history and pushes events to log-store.
// Used to import conversation history for discovered sessions. The harness has no
// concept of bridge sessions, so each emitted event leaves bridge_session_id empty;
// the manager owns that mapping and stamps it here before pushing to log-store.
//
// It declines to import a transcript log-store already holds — see
// logStoreAlreadyHoldsTranscript for why the question goes to log-store and
// not to this process's own database. A declined import returns (0, nil):
// nothing was written and nothing went wrong.
func (m *Manager) ImportHistory(ctx context.Context, bridgeSessionID string, h msg.Harness, harnessSessionID string) (int, error) {
	if bridgeSessionID == "" {
		return 0, fmt.Errorf("ImportHistory: bridge_session_id is required")
	}
	if holder, held := m.logStoreAlreadyHoldsTranscript(harnessSessionID); held {
		log.Printf(
			"[import-history] %s: log-store already holds this transcript as session %s (%d events); not importing it again under %s",
			harnessSessionID, holder.SessionID, holder.EventCount, bridgeSessionID,
		)
		return 0, nil
	}
	binPath, ok := Available(h)
	if !ok {
		return 0, fmt.Errorf("harness binary not found: %s", msg.HarnessBinaryName(h))
	}

	events, err := runImportHistory(ctx, binPath, harnessSessionID)
	if err != nil {
		return 0, err
	}
	var imported int
	for _, event := range events {
		event.BridgeSessionID = bridgeSessionID
		if _, err := m.sessionEventLog().PushEvent(event); err != nil {
			log.Printf("[import-history] failed to push event: %v", err)
			continue
		}
		imported++
	}
	return imported, nil
}

// logStoreAlreadyHoldsTranscript asks log-store whether a harness session's
// transcript is already durable there, and names the log-store session that
// holds it.
//
// The dedupe key has to live in the store that receives the write. Discovery
// asks THIS process's database whether a session is new and then writes the
// consequence into log-store, so a gateway booted with a fresh database and
// the default log-store URL re-imports every transcript on disk. That is not
// hypothetical: on 2026-08-01 a canary booted out of a worktree with an
// isolated LLMBRIDGE_DB_PATH but no LLMBRIDGE_LOG_STORE_URL pushed 2,863
// duplicate sessions into the production store in two minutes. Discovery
// finds 7,815 sessions on this host today.
//
// Bridge ids cannot answer the question — discovery mints a fresh one on every
// import, which is the whole mechanism. The harness-native id is the only id
// both services record, and log-store keys an index on it.
//
// It FAILS OPEN, deliberately, in all three of these cases:
//
//   - the session names no harness id, so there is nothing to ask about;
//   - log-store is unreachable or errors;
//   - log-store holds a session row for the id but no events behind it.
//
// Failing open means importing, which is exactly today's behavior, so an
// outage costs duplicates rather than a transcript. Failing closed would drop
// history on the floor whenever log-store hiccuped, and nothing would ever
// go back for it.
func (m *Manager) logStoreAlreadyHoldsTranscript(harnessSessionID string) (sessionlogclient.HeldSession, bool) {
	if harnessSessionID == "" {
		return sessionlogclient.HeldSession{}, false
	}
	held, err := m.sessionEventLog().SessionsHoldingHarnessSessionID(harnessSessionID)
	if err != nil {
		log.Printf(
			"[import-history] %s: could not ask log-store whether it already holds this transcript (%v); importing, which may duplicate it",
			harnessSessionID, err,
		)
		return sessionlogclient.HeldSession{}, false
	}
	for _, h := range held {
		// A projection row with no events behind it is not a transcript.
		if h.EventCount > 0 {
			return h, true
		}
	}
	return sessionlogclient.HeldSession{}, false
}

// machineReachabilityFreshFor is how long one SSH login probe's answer is
// served before a machine is probed again. A var so tests can shorten it.
var machineReachabilityFreshFor = 30 * time.Second

// sshReachabilityProbe is one machine's last SSH probe, or the one running.
type sshReachabilityProbe struct {
	done      chan struct{}
	reachable bool
	checkedAt time.Time
}

// sshReachabilityProbes holds each SSH machine's last probe, by machine id, so
// the browser's status reads cost at most one ssh login per machine per
// machineReachabilityFreshFor however many tabs ask.
type sshReachabilityProbes struct {
	mutex  sync.Mutex
	probes map[string]*sshReachabilityProbe
}

// ReachabilityOfMachine reports whether a machine is reachable and when that
// was checked. Local machines are trivially reachable; runner machines are
// reachable iff a runner is currently registered for them, read now; SSH
// machines run a login probe whose answer is shared for
// machineReachabilityFreshFor, and concurrent askers share one probe.
func (m *Manager) ReachabilityOfMachine(mach *msg.Machine) (reachable bool, checkedAt time.Time) {
	if mach == nil {
		return false, time.Now()
	}
	switch mach.Transport {
	case msg.TransportLocal:
		return true, time.Now()
	case msg.TransportRunner:
		return m.runners != nil && m.runners.Get(mach.Name) != nil, time.Now()
	case msg.TransportSSH:
		// below
	default:
		return false, time.Now()
	}

	key := mach.ID
	m.sshProbes.mutex.Lock()
	if m.sshProbes.probes == nil {
		m.sshProbes.probes = map[string]*sshReachabilityProbe{}
	}
	if probe := m.sshProbes.probes[key]; probe != nil {
		select {
		case <-probe.done:
			if time.Since(probe.checkedAt) < machineReachabilityFreshFor {
				m.sshProbes.mutex.Unlock()
				return probe.reachable, probe.checkedAt
			}
		default:
			m.sshProbes.mutex.Unlock()
			<-probe.done
			return probe.reachable, probe.checkedAt
		}
	}
	probe := &sshReachabilityProbe{done: make(chan struct{})}
	m.sshProbes.probes[key] = probe
	m.sshProbes.mutex.Unlock()

	probe.reachable = probeSSHLogin(mach)
	probe.checkedAt = time.Now()
	close(probe.done)
	return probe.reachable, probe.checkedAt
}

// probeSSHLogin runs one quick login on an SSH machine.
func probeSSHLogin(mach *msg.Machine) bool {
	args := []string{}
	if mach.SSHKeyPath != "" {
		args = append(args, "-i", mach.SSHKeyPath)
	}
	port := mach.SSHPort
	if port == 0 {
		port = 22
	}
	if port != 22 {
		args = append(args, "-p", strconv.Itoa(port))
	}
	args = append(args, "-o", "StrictHostKeyChecking=accept-new")
	args = append(args, "-o", "BatchMode=yes")
	args = append(args, "-o", "ConnectTimeout=5")

	target := mach.Hostname
	if mach.SSHUser != "" {
		target = mach.SSHUser + "@" + mach.Hostname
	}
	args = append(args, target, "echo", "ok")

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, "ssh", args...)
	cmd.Env = childprocessenv.EnvironmentWithoutServerSecrets()
	err := cmd.Run()
	return err == nil
}

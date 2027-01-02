package harness

import (
	"log"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

// subagentPurpose tags sessions promoted out of a parent harness process, and
// is also the key folderForPurpose maps to the sidebar folder they land in.
const subagentPurpose = "subagent"

// subagentTask is one harness subagent, as announced by the parent's
// task_started narration and identified thereafter by the tool_use_id of the
// Task call that spawned it.
type subagentTask struct {
	taskID      string
	description string
	// harnessSessionID is the harness's own session id for the subagent, when
	// the harness gives it one (msg.SystemEvent.SubagentHarnessSessionID).
	harnessSessionID string
	// parentTaskID is the task of the subagent that started this one, empty
	// when the session itself did. The subagent's session is still linked to
	// the parent session, whose process it runs in: what tells whether a
	// subagent can still be working is that process (WatchdogTick,
	// Store.ResetStaleSessions), and an outer subagent has none.
	parentTaskID string
	bridgeID     string // the subagent's own session, once minted
	// spend is what the subagent's model calls have cost, nil until the first
	// one is priced. See subagent_cost.go.
	spend *derivationState
	// settled is true from a terminal task_updated/task_notification until the
	// parent starts the task again. A subagent can run more than once: the
	// parent sends a finished one a message, the harness announces the same
	// task again, and a second end follows.
	settled bool
	// sessionExistedBeforeThisProcess is true when this router found the
	// subagent's row already there: an earlier process of the same parent ran
	// it, or discovery read its transcript first.
	sessionExistedBeforeThisProcess bool
}

// unpromotedTask is a task the router deliberately gave no session — a
// backgrounded shell today, and any kind msg.TaskTypeIsAgent declines.
//
// It is tracked for one reason only: a client draws a spawn row from
// task_started whatever the kind, and closes it on a terminal task status. When
// the process dies before that status arrives, nothing else is left alive to
// send one, so the row stays open forever and the live status line keeps
// listing a shell that is not running.
type unpromotedTask struct {
	taskID    string
	toolUseID string
}

// subagentRouter demuxes one harness process's event stream into per-subagent
// bridge sessions.
//
// Claude Code runs a Task subagent inside the parent's process and writes the
// subagent's frames onto the same stdout, stamped with the parent's
// session_id. The only field that separates them is parent_tool_use_id, which
// the adapter carries through as Event.HarnessParentID. Without this demux
// every subagent's work collapses onto the parent session and the only record
// that the subagent ever had a parent is the parent's own narration — which is
// how ~1000 subagent rows ended up with no link to what spawned them.
//
// The router mints one session per subagent, linked to the parent through
// manager_session_id, and re-points that subagent's frames at it. The parent's
// task_started / task_progress narration deliberately stays on the parent: the
// parent is the one narrating "I spawned a task".
//
// One router per harness process, owned and driven entirely by that process's
// readEvents goroutine, so it holds no locks of its own.
type subagentRouter struct {
	manager  *Manager
	parentID string

	parent    *store.Session // cached parent row; lineage fields are read from it
	byToolUse map[string]*subagentTask
	byTaskID  map[string]*subagentTask
	warned    map[string]bool

	// Tasks that got no session, kept apart from the two maps above on
	// purpose. byToolUse is the promoted set — sessionIDs() iterates it to tear
	// down per-session state, and ensureSession retries a failed mint from it —
	// so an entry with no session in there would be a session id waiting to be
	// asked for and never supplied. This list answers one narrower question
	// instead: which spawn rows are still open.
	//
	// Keyed by task id, because the closing frames name the task. route() asks
	// it by tool_use_id for one thing only, whether a frame naming an unknown
	// call came from a backgrounded shell, and the frame stays on the parent
	// either way; a walk of the few open tasks answers that.
	unpromoted map[string]*unpromotedTask

	// announcedBefore is every call an agent's task was announced under on the
	// parent's stream, read the first time a frame names a call this router
	// did not see announced; nil until then. See subagent_announced_before.go.
	announcedBefore map[string]openTask
}

func newSubagentRouter(m *Manager, parentBridgeID string) *subagentRouter {
	return &subagentRouter{
		manager:    m,
		parentID:   parentBridgeID,
		byToolUse:  make(map[string]*subagentTask),
		byTaskID:   make(map[string]*subagentTask),
		warned:     make(map[string]bool),
		unpromoted: make(map[string]*unpromotedTask),
	}
}

// observe reads the parent's task narration for the facts the demux needs.
// Called for every event before routing, on the parent's stream only —
// task_started and friends never carry a parent_tool_use_id.
func (r *subagentRouter) observe(ev *msg.Event) {
	if ev.Type != msg.EventSystem || ev.System == nil {
		return
	}
	switch ev.System.Subtype {
	case "task_started":
		// task_started is the only frame that ties a tool_use_id to a task_id,
		// and the task_id is what builds the dedupe key shared with discovery.
		// Verified against a live capture: it always precedes the subagent's
		// own frames.
		if ev.System.ToolUseID == "" || ev.System.TaskID == "" {
			return
		}
		// Only an agent gets a session. Claude Code backgrounds a shell command
		// through these same frames, so tracking every task promoted `sleep 2`
		// to a linked subagent session — 'agent-bhrfxpye5', display name
		// "Trigger on-demand discovery and watch for links", observed live.
		//
		// An unrecognized kind is logged rather than passed over quietly: it is
		// either a task kind we should be promoting and are not, or one we
		// should keep ignoring, and only the log makes that visible.
		if !msg.TaskTypeIsAgent(ev.System.TaskType) {
			if ev.System.TaskType != msg.TaskTypeLocalBash && !r.warned[ev.System.TaskType] {
				r.warned[ev.System.TaskType] = true
				log.Printf("[subagent] %s: not promoting task_type=%q to a session (task=%s, %q); if that is an agent kind, add it to msg.TaskTypeIsAgent",
					r.parentID, ev.System.TaskType, ev.System.TaskID, ev.System.Description)
			}
			// No session, but the spawn row it just opened is still ours to
			// close. Every kind lands here, not only local_bash: an unknown kind
			// draws the same row and hangs the same way, and the warning above
			// already says we do not recognize it.
			if _, ok := r.unpromoted[ev.System.TaskID]; !ok {
				r.unpromoted[ev.System.TaskID] = &unpromotedTask{
					taskID:    ev.System.TaskID,
					toolUseID: ev.System.ToolUseID,
				}
			}
			return
		}
		if existing, ok := r.byToolUse[ev.System.ToolUseID]; ok {
			// Claude Code repeats task_started for a task it has already
			// announced. The second one must carry the same session id as the
			// first, not an empty field.
			//
			// It also sends the same frame, with the same ids, when the parent
			// sends a finished subagent a message and it runs again. Measured
			// on one parent: started, completed, then started and completed
			// three more times over half an hour. Read as a plain repeat, each
			// later end was thrown away as already settled, and the row was
			// left wherever the subagent's own frames had put it.
			r.startAgainIfEnded(existing)
			ev.System.SubagentSessionID = existing.bridgeID
			return
		}
		if existing, ok := r.byTaskID[ev.System.TaskID]; ok {
			// The same task under a new call id. Codex announces a subagent
			// thread once when it starts and again each time the parent sends
			// it input, every time with that call's own id, and ends it by
			// task id alone. One task per call left every call but the last
			// open, so a thread Codex had reported completed was written off
			// as error when the parent's process exited.
			r.byToolUse[ev.System.ToolUseID] = existing
			r.startAgainIfEnded(existing)
			ev.System.SubagentSessionID = r.ensureSession(ev.System.ToolUseID, existing)
			return
		}
		task := &subagentTask{
			taskID:           ev.System.TaskID,
			description:      ev.System.Description,
			harnessSessionID: ev.System.SubagentHarnessSessionID,
			parentTaskID:     ev.System.ParentTaskID,
		}
		r.byToolUse[ev.System.ToolUseID] = task
		r.byTaskID[ev.System.TaskID] = task
		// Mint here, at the announcement, rather than when the subagent's first
		// frame arrives. This is the event that tells a client a subagent
		// exists, and the pump marshals it a few lines further on, so the id has
		// to exist by now or the client is left holding a harness-scoped task id
		// and nothing to follow.
		//
		// It also settles a task that dies before emitting a single frame. Under
		// the old lazy mint such a task never got a row, and settle and
		// settleUnfinished both skip a task with no row — so its terminal status
		// went nowhere and it later reappeared through discovery as an unlinked
		// orphan.
		ev.System.SubagentSessionID = r.ensureSession(ev.System.ToolUseID, task)
		// A row that was already there may hold the end of an earlier run, in
		// a process of this parent that has since exited. This announcement
		// says the subagent is running again.
		if task.bridgeID != "" && task.sessionExistedBeforeThisProcess &&
			isSessionEndState(r.manager.persistedSessionState(task.bridgeID)) {
			r.recordStartedAgain(task)
		}

	case "task_updated", "task_notification":
		// The closing frames name their task too, so they can carry the link as
		// cheaply as the opening one. A client that shows the finish separately
		// from the spawn then has the same id on both rows.
		if task := r.byTaskID[ev.System.TaskID]; task != nil {
			ev.System.SubagentSessionID = task.bridgeID
		}
		r.settle(ev)
		r.forgetClosedUnpromoted(ev)
	}
}

// forgetClosedUnpromoted drops a tracked unpromoted task once the harness has
// closed it, so the list holds only the spawns still open.
//
// The promoted list cannot do this — its entries carry the session id that
// teardown and a retried mint both still need after the task ends — which is
// the whole reason these are two lists and not one.
func (r *subagentRouter) forgetClosedUnpromoted(ev *msg.Event) {
	if ev.System.TaskID == "" || !msg.TaskStatusIsTerminal(ev.System.TaskStatus) {
		// Same rule settle() applies: a status this build does not recognize is
		// not a close. Forgetting the task on one would leave its spawn row with
		// nothing left to shut it.
		return
	}
	delete(r.unpromoted, ev.System.TaskID)
}

// startAgainIfEnded reopens a task the parent had reported ended and now
// announces again, so that its next end is recorded like its first.
func (r *subagentRouter) startAgainIfEnded(task *subagentTask) {
	if !task.settled {
		return
	}
	task.settled = false
	if task.bridgeID == "" {
		return
	}
	r.recordStartedAgain(task)
}

// recordStartedAgain moves a subagent's session out of the end its last run
// left it in. The server has to say so itself: the end a parent reported holds
// against the subagent's own frames (derivationState.endedByParentTask), and a
// harness that sends none of them, as Codex does, would otherwise read
// completed for the whole of its second run.
//
// The state and reason are the ones a message opening a turn derives, which is
// what this is: the parent sent the subagent input.
func (r *subagentRouter) recordStartedAgain(task *subagentTask) {
	if _, err := r.manager.ForceSessionState(task.bridgeID, msg.SessionModelGenerating, msg.ReasonTurnStarted); err != nil {
		log.Printf("[subagent] %s: recording that %s started again failed: %v", r.parentID, task.bridgeID, err)
	}
}

// warnOnce logs one line per distinct subagent. A failure that recurs on every
// frame of the same task would otherwise fill the log with one line per frame.
func (r *subagentRouter) warnOnce(toolUseID, format string, args ...any) {
	if r.warned[toolUseID] {
		return
	}
	r.warned[toolUseID] = true
	log.Printf("[subagent] %s: "+format, append([]any{r.parentID}, args...)...)
}

// ensureSession returns the subagent's own bridge session id, minting it on
// first call. It returns "" when the session cannot be created, and every
// caller keeps the frame on the parent in that case rather than dropping it.
//
// observe calls this the moment task_started names the task; route calls it
// again for a task whose mint failed there, so a transient store error costs
// one event's link instead of stranding the subagent for the life of the
// process.
func (r *subagentRouter) ensureSession(toolUseID string, task *subagentTask) string {
	if task.bridgeID != "" {
		return task.bridgeID
	}
	parent, err := r.parentSession()
	if err != nil {
		r.warnOnce(toolUseID, "load parent session: %v", err)
		return ""
	}

	// The dedupe key must match what discovery derives for the same subagent,
	// so the live row and the discovered one converge instead of doubling up.
	// A harness that gives the subagent a session of its own (Codex: a thread)
	// names it, and discovery keys on that id. Claude Code names none, and
	// discovery derives the key from the transcript's filename,
	// subagents/agent-<task_id>.jsonl.
	task.harnessSessionID = subagentHarnessSessionID(task.taskID, task.harnessSessionID)
	displayName := task.description
	if displayName == "" {
		displayName = task.taskID
	}

	bridgeID, created, err := r.manager.store.EnsureSubagentSession(
		parent, task.harnessSessionID, displayName, r.manager.folderForPurpose(subagentPurpose))
	if err != nil {
		r.warnOnce(toolUseID, "create session for task %s: %v", task.taskID, err)
		return ""
	}
	task.bridgeID = bridgeID
	task.sessionExistedBeforeThisProcess = !created
	if created {
		log.Printf("[subagent] %s spawned %s (task=%s, %q)", r.parentID, bridgeID, task.taskID, displayName)
	}
	return bridgeID
}

// subagentHarnessSessionID is the harness session id a subagent's row is
// keyed by: the one the harness named for it (Codex: a thread), or for a
// harness that names none (Claude Code) the one discovery derives from the
// transcript's filename, subagents/agent-<task_id>.jsonl.
func subagentHarnessSessionID(taskID, namedByHarness string) string {
	if namedByHarness != "" {
		return namedByHarness
	}
	return "agent-" + taskID
}

// settle closes out a subagent session when the parent reports its task
// reached a terminal status. Nothing else would ever settle it: the subagent's
// own frames carry no result event, so without this its session row would sit
// at "running" forever.
func (r *subagentRouter) settle(ev *msg.Event) {
	if ev.System.TaskID == "" {
		return
	}
	task := r.byTaskID[ev.System.TaskID]
	if task == nil || task.bridgeID == "" || task.settled {
		return
	}

	// The adapter normalizes the status onto TaskStatus. This used to
	// json.Unmarshal ev.Raw to recover it, because the canonical type could
	// not carry it — a second parser of Claude Code's wire format living in a
	// layer that should not know that format at all, and one that would have
	// gone quietly wrong the day CC renamed the field.
	if !msg.TaskStatusIsTerminal(ev.System.TaskStatus) {
		// in_progress, empty, and any status a harness adds later: not
		// terminal, so the subagent keeps running. Settling on an unknown
		// status would park a session that is still working.
		return
	}

	state, reason := subagentEndState(ev.System.TaskStatus)
	task.settled = true
	if _, err := r.manager.ForceSessionState(task.bridgeID, state, reason); err != nil {
		log.Printf("[subagent] %s: recording %s's end (%s) failed: %v", r.parentID, task.bridgeID, reason, err)
	}
}

// subagentEndState is the state and reason a subagent session ends in, read
// from the terminal status its parent reported for its task. A subagent has no
// turn of its own to end, so this is the only word on how it finished.
//
//   - completed → completed. It used to be idle, which says "between turns,
//     may continue" about a task that can never continue: every claude-code
//     subagent since 2026-10-05 sat idle under a parent that said completed.
//   - failed → error.
//   - cancelled → aborted. Claude Code maps its own stopped and killed onto
//     cancelled: the task was taken away, which is what aborted means
//     (killed on purpose), not a fault of the subagent's own.
//
// Call only with a terminal status (msg.TaskStatusIsTerminal).
func subagentEndState(taskStatus string) (msg.SessionState, msg.SessionStateReason) {
	switch taskStatus {
	case msg.TaskStatusCompleted:
		return msg.SessionCompleted, msg.ReasonTaskCompleted
	case msg.TaskStatusCancelled:
		return msg.SessionAborted, msg.ReasonTaskCancelled
	default:
		return msg.SessionError, msg.ReasonTaskFailed
	}
}

// route returns the bridge session id an event belongs to: the subagent's own
// session when the frame carries a parent_tool_use_id, the parent otherwise.
//
// A priced model call is the exception. It names its subagent the same way and
// stays with the parent, whose process made it and whose ceiling it counts
// toward; addCallCost tells the subagent its share.
//
// It falls back to the parent — today's behavior — whenever the subagent
// cannot be identified, so an unrecognized frame is still recorded somewhere
// rather than dropped. Each distinct unknown id is logged once; a steady
// stream of those means CC changed the ordering guarantee that task_started
// precedes the subagent's frames.
func (r *subagentRouter) route(ev *msg.Event) string {
	if ev.HarnessParentID == "" || ev.Type == msg.EventAPICall {
		return r.parentID
	}
	if r.isCallOfUnpromotedTask(ev.HarnessParentID) {
		// A backgrounded shell's tool_progress frames name its call as
		// their parent. Its frames belong on the parent, so this is not the
		// fail-safe at work. Until 2026-12-17 each one was logged as a frame
		// before its task_started: 416 of the 425 such lines from
		// 2026-12-10 to 2026-12-17, which hid the few that meant something.
		return r.parentID
	}
	task := r.taskOfCall(ev.HarnessParentID)
	if task == nil {
		r.warnOnce(ev.HarnessParentID, "frame with parent_tool_use_id=%s arrived before its task_started; routing to parent", ev.HarnessParentID)
		return r.parentID
	}
	// Normally observe already minted this at task_started; the call here
	// retries a mint that failed then.
	if bridgeID := r.ensureSession(ev.HarnessParentID, task); bridgeID != "" {
		// Claude Code puts the parent's native session id on every frame. The
		// promoted row and its transcript use the subagent's synthetic id, so
		// keep that id on the stored event too. ImportHistory indexes live
		// events by this field before it decides whether to import the same
		// transcript again. ev.Raw still holds the harness's original frame.
		ev.HarnessSessionID = task.harnessSessionID
		r.nameSenderOfSubagentMessage(ev, task)
		return bridgeID
	}
	return r.parentID
}

// taskOfCall is the agent's task a frame names by the call that started it,
// or nil when no announcement on the parent's stream does.
func (r *subagentRouter) taskOfCall(toolUseID string) *subagentTask {
	if task := r.byToolUse[toolUseID]; task != nil {
		return task
	}
	return r.taskAnnouncedBefore(toolUseID)
}

// nameSenderOfSubagentMessage records who wrote a message a subagent was
// given: the agent that started it, which is the only one that can write to
// it. A message the harness put there itself has no sender.
func (r *subagentRouter) nameSenderOfSubagentMessage(ev *msg.Event, task *subagentTask) {
	if ev.Type != msg.EventUserMessage || ev.WrittenByHarness || ev.SenderSessionID != "" {
		return
	}
	if outer := r.byTaskID[task.parentTaskID]; outer != nil && outer.bridgeID != "" {
		ev.SenderSessionID, ev.SenderSessionDisplayName = outer.bridgeID, outer.description
		return
	}
	ev.SenderSessionID = r.parentID
	// The cached row holds the name the parent had when it started its first
	// subagent, and a chat is often named after that.
	parent, err := r.manager.store.GetSession(r.parentID)
	if err != nil {
		log.Printf("[subagent] %s: read its name for a message it sent %s: %v", r.parentID, task.bridgeID, err)
		return
	}
	ev.SenderSessionDisplayName = parent.DisplayName
}

// isCallOfUnpromotedTask reports whether toolUseID is the call that started a
// task the router gave no session and that is still open.
func (r *subagentRouter) isCallOfUnpromotedTask(toolUseID string) bool {
	for _, task := range r.unpromoted {
		if task.toolUseID == toolUseID {
			return true
		}
	}
	return false
}

// sessionIDs returns every subagent session this process promoted, so the
// caller can tear down their per-session state alongside the parent's.
func (r *subagentRouter) sessionIDs() []string {
	// By task id, which holds each task once; byToolUse holds a task once for
	// every call id it was announced under.
	out := make([]string, 0, len(r.byTaskID))
	for _, task := range r.byTaskID {
		if task.bridgeID != "" {
			out = append(out, task.bridgeID)
		}
	}
	return out
}

// settleUnfinished closes out every task whose host process exited before it
// reported a terminal status — a kill, a crash, or the turn watchdog firing.
// Without it a promoted subagent's row stays at "running" with nothing left
// alive to ever move it, which is the same stuck-state class the F1 settle
// reconcile exists to prevent on parent sessions.
//
// It covers the unpromoted tasks too. A backgrounded shell gets no row and no
// session, so for a while it read as nothing to close — but it does get a spawn
// row on the parent's timeline and a line on the live status surface, and both
// of those are closed by a terminal task status arriving on the parent's stream
// and by nothing else.
//
// It emits a terminal task event on the parent as well as writing the subagent's
// row. Writing the row alone was not enough and read as a smaller bug than it
// was: the parent's stream is where a client learns that a task closed, so a
// silent row update left the spawn open forever on the parent's timeline and
// left the live status line showing a subagent that had been dead since the
// process died. One event settles all three.
//
// Measured on this host: 12 of 20 unfinished spawns in the 40 most recent
// sessions were followed by a fresh init, i.e. the process died with tasks in
// flight. This is the common case, not the rare one.
func (r *subagentRouter) settleUnfinished() {
	for toolUseID, task := range r.byToolUse {
		// One close per task. A task announced under several call ids sits in
		// this map once for each, and the first one met settles it.
		if task.settled {
			continue
		}
		task.settled = true

		if err := r.manager.broadcastDerived(r.parentID, taskClosedBecauseItsProcessExited(task.taskID, toolUseID, task.bridgeID)); err != nil {
			log.Printf("[subagent] %s: storing the close of task %s failed: %v", r.parentID, task.taskID, err)
		}

		if task.bridgeID == "" {
			continue
		}
		if _, err := r.manager.ForceSessionState(task.bridgeID, msg.SessionError, msg.ReasonParentProcessExited); err != nil {
			log.Printf("[subagent] %s: recording that %s's process exited failed: %v", r.parentID, task.bridgeID, err)
		}
	}

	// The same close for the tasks that never got a session. There is no row to
	// write and no session to name — only the parent's stream, which is the one
	// thing a client reads to learn a task ended. Measured on this host over the
	// 40 most recent sessions: 20 spawns were left open, and 10-11 of them were
	// backgrounded shells no code path could ever close.
	for _, task := range r.unpromoted {
		if err := r.manager.broadcastDerived(r.parentID, taskClosedBecauseItsProcessExited(task.taskID, task.toolUseID, "")); err != nil {
			log.Printf("[subagent] %s: storing the close of task %s failed: %v", r.parentID, task.taskID, err)
		}
		delete(r.unpromoted, task.taskID)
	}
}

// taskClosedBecauseItsProcessExited is the close the server writes on a
// parent's stream for a task its harness process never reported an end for,
// because the process exited first. Two paths write it: settleUnfinished, when
// this server sees the process exit, and
// CloseTasksLeftOpenByReconciledSessions, when the process died with the
// previous server and this one finds the task still open in the log. Both
// build it here so that a client cannot tell the two apart.
//
// Canceled, not failed: the task did not report a failure, it was taken away
// mid-flight. This is the same canonical status the adapter maps Claude Code's
// own "stopped"/"killed" onto.
//
// subagentSessionID is the task's own session, and empty for a task that has
// none, such as a backgrounded shell.
func taskClosedBecauseItsProcessExited(taskID, toolUseID, subagentSessionID string) *msg.Event {
	return &msg.Event{
		Type:      msg.EventSystem,
		Timestamp: time.Now(),
		System: &msg.SystemEvent{
			Subtype:           "task_updated",
			TaskID:            taskID,
			ToolUseID:         toolUseID,
			TaskStatus:        msg.TaskStatusCancelled,
			SubagentSessionID: subagentSessionID,
			Message:           "the harness process exited before this task reported a status",
		},
	}
}

// parentSession loads and caches the parent row. The subagent inherits its
// harness, instance, folder and tree position from it.
func (r *subagentRouter) parentSession() (*store.Session, error) {
	if r.parent != nil {
		return r.parent, nil
	}
	parent, err := r.manager.store.GetSession(r.parentID)
	if err != nil {
		return nil, err
	}
	r.parent = parent
	return parent, nil
}

package sessions

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/access/requestcaller"
	"github.com/kayushkin/llm-bridge-server/internal/harness"
	"github.com/kayushkin/llm-bridge-server/internal/httpjson"
	"github.com/kayushkin/llm-bridge-server/internal/orchestrator/homesession"
	"github.com/kayushkin/llm-bridge-server/internal/sessions/messagesender"
	"github.com/kayushkin/llm-bridge-server/internal/sessions/sessionanswer"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

// A session is one chat, and what runs it can change. POST
// /sessions/{id}/handoff moves it to another instance (another harness,
// another machine, or both) or changes its model where it is. The session
// keeps its id, its events, its spend and everything that points at it. The
// harness conversation underneath starts at the next message, a new one or one
// the chat left earlier. It is told what the chat said
// (session_handoff_context.go) and has the settings that carry over
// (session_handoff_settings.go).

// handoffRefusal is why a session cannot be handed off: the route's answer,
// and what the options list shows beside an instance.
type handoffRefusal struct {
	status        int
	code, message string
}

func (refusal *handoffRefusal) Error() string { return refusal.message }

func refuseHandoff(status int, code, format string, arguments ...any) error {
	return &handoffRefusal{status: status, code: code, message: fmt.Sprintf(format, arguments...)}
}

// handoffFailureAnswer is the route's answer to an error on the way.
func handoffFailureAnswer(sessionID string, err error) sessionanswer.Answer {
	var refusal *handoffRefusal
	switch {
	case errors.As(err, &refusal):
		return sessionanswer.JSONError(refusal.status, refusal.code, refusal.message)
	case errors.Is(err, store.ErrSessionChangedBeforeHandoff):
		return sessionanswer.JSONError(http.StatusConflict, "session_changed", err.Error())
	}
	log.Printf("[handoff] ERROR %s: %v", sessionID, err)
	return sessionanswer.JSONError(http.StatusInternalServerError, "handoff_failed", err.Error())
}

// checkSessionCanBeHandedOff refuses a session that is not this server's to
// move, or that is in the middle of something a move would end.
func checkSessionCanBeHandedOff(session *store.Session) error {
	state := msg.SessionState(session.State)
	switch {
	case session.ControlledBy == msg.ControlledByHarness:
		return refuseHandoff(http.StatusConflict, "not_bridge_controlled", "this session runs inside its parent's harness process; hand off the session that started it")
	case session.Purpose == store.AccountChatPurpose || session.Purpose == store.AccountAgentPurpose:
		return refuseHandoff(http.StatusConflict, "account_chat_chooses_its_own_model", "an account chat's profile decides what its replies run on")
	case session.Origin == homesession.Origin:
		return refuseHandoff(http.StatusConflict, "orchestrator_chooses_its_own_instance", "the orchestrator's settings decide what its chat runs on (orchestrator.home_session_model_role)")
	case state.IsBlockedOnUser() && state != msg.SessionAwaitingUser:
		return refuseHandoff(http.StatusConflict, "session_waiting_on_permission", "the session waits for a permission to be allowed or refused; answer that first")
	case state.IsActive():
		return refuseHandoff(http.StatusConflict, "session_busy", "the session is working (%s); wait for it to finish, or stop it first", state)
	}
	return nil
}

// HandleHandoffSession is POST /sessions/{id}/handoff.
func (s *Service) HandleHandoffSession(w http.ResponseWriter, r *http.Request) {
	var request msg.HandoffSessionRequest
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		httpjson.WriteJSONError(w, http.StatusBadRequest, "invalid_body", err.Error())
		return
	}
	// A page that is closed on the way must not leave the session with no
	// process and no new place.
	s.handOffOnRequest(context.WithoutCancel(r.Context()), r.PathValue("id"), request, handoffRequesterOf(r)).Write(w)
}

// handoffRequester is who asked for a handoff: the principal, and the
// session whose agent asked in its name, when it was not the person.
type handoffRequester struct {
	principalID      string
	agentOfSessionID string
}

func handoffRequesterOf(r *http.Request) handoffRequester {
	requester := handoffRequester{principalID: messagesender.SenderIDsOfRequest(r).PrincipalID}
	if caller, ok := requestcaller.FromRequest(r); ok {
		requester.agentOfSessionID = caller.SessionAgentTokenOfSessionID
	}
	return requester
}

// checkRequest refuses what an agent may not decide. It must say why, since
// the chat's person reads it afterwards, and it may not choose another model:
// which harness and model answers a chat is the person's choice, offered to
// them with a hand_off_session button.
func (requester handoffRequester) checkRequest(request msg.HandoffSessionRequest) error {
	if requester.agentOfSessionID == "" {
		return nil
	}
	if strings.TrimSpace(request.Reason) == "" {
		return refuseHandoff(http.StatusBadRequest, "reason_required", "an agent that hands a session off gives a reason, which the chat shows")
	}
	if request.Model != "" {
		return refuseHandoff(http.StatusForbidden, "person_chooses_the_model", "an agent may not change a chat's model; offer it to the person with a hand_off_session button")
	}
	return nil
}

// checkPlan refuses the same of the harness, once the instance is read.
func (requester handoffRequester) checkPlan(plan handoffPlan) error {
	if requester.agentOfSessionID != "" && (plan.to.Harness != plan.from.Harness || plan.to.Model != plan.from.Model) {
		return refuseHandoff(http.StatusForbidden, "person_chooses_the_harness",
			"this would change what answers the chat from %s to %s, which an agent may not do; offer it to the person with a hand_off_session button",
			describeRunsOn(plan.from), describeRunsOn(plan.to))
	}
	return nil
}

// HandOffSession hands a session off as a person asked for it with a button.
func (s *Service) HandOffSession(ctx context.Context, sessionID string, request msg.HandoffSessionRequest, principalID string) sessionanswer.Answer {
	return s.handOffOnRequest(ctx, sessionID, request, handoffRequester{principalID: principalID})
}

func (s *Service) handOffOnRequest(ctx context.Context, sessionID string, request msg.HandoffSessionRequest, requester handoffRequester) sessionanswer.Answer {
	if err := requester.checkRequest(request); err != nil {
		return handoffFailureAnswer(sessionID, err)
	}
	defer s.lockDelivery(sessionID)()
	session, err := s.Store.GetSession(sessionID)
	if errors.Is(err, sql.ErrNoRows) {
		return sessionanswer.JSONError(http.StatusNotFound, "session_not_found", fmt.Sprintf("session %s does not exist", sessionID))
	}
	if err != nil {
		return handoffFailureAnswer(sessionID, err)
	}
	if err := checkSessionCanBeHandedOff(session); err != nil {
		return handoffFailureAnswer(sessionID, err)
	}
	var unanswered *unansweredMessage
	if request.ResendUnansweredMessage {
		if unanswered, err = s.messageRefusedForUsageLimit(session); err != nil {
			return handoffFailureAnswer(sessionID, err)
		}
		if unanswered == nil {
			return sessionanswer.JSONError(http.StatusConflict, "no_unanswered_message", "no message of this session waits on an answer a usage limit held back")
		}
		// Asked before the move, so a session with nothing left to spend is
		// not moved for a message it may not send.
		if refusal, over := s.overBudgetSendAnswer(sessionID); over {
			return refusal
		}
	}

	from, err := s.runsOn(session)
	if err != nil {
		return handoffFailureAnswer(sessionID, err)
	}
	answer := msg.HandoffSessionResponse{}
	to := from
	if request.InstanceID == "" || request.InstanceID == session.InstanceID {
		if to.Model, err = s.changeModelInPlace(ctx, session, request.Model); err != nil {
			return handoffFailureAnswer(sessionID, err)
		}
	} else {
		cause := msg.SessionHandoffRequested
		if usageLimitRefusing(session) != nil {
			cause = msg.SessionHandoffUsageLimit
		}
		plan, err := s.planHandoff(ctx, session, from, request.InstanceID, request.Model)
		if err != nil {
			return handoffFailureAnswer(sessionID, err)
		}
		if err := requester.checkPlan(plan); err != nil {
			return handoffFailureAnswer(sessionID, err)
		}
		plan.reason = strings.TrimSpace(request.Reason)
		handoff, err := s.handOff(session, plan, cause, requester, unanswered)
		if err != nil {
			return handoffFailureAnswer(sessionID, err)
		}
		answer.Handoff, to = &handoff, handoff.To
	}
	if unanswered != nil {
		if sent := s.sendAgainAfterHandoff(ctx, session, *unanswered, from, to); !sent.Sent() {
			answer.ResendError = fmt.Sprintf("the message was not sent again (%d): %s", sent.Status, sent.Body)
		}
	}
	moved, err := s.Store.GetSession(sessionID)
	if err != nil {
		return handoffFailureAnswer(sessionID, err)
	}
	answer.Session = *moved
	return sessionanswer.JSON(http.StatusOK, answer)
}

// runsOn is what the session runs on now. An instance that was deleted is
// named without its machine: the session can still be handed off.
func (s *Service) runsOn(session *store.Session) (msg.SessionRunsOn, error) {
	model, err := modelOfSession(session)
	if err != nil {
		return msg.SessionRunsOn{}, err
	}
	runsOn := msg.SessionRunsOn{Harness: session.Harness, InstanceID: session.InstanceID, Model: model}
	instance, err := s.HarnessStore().GetInstanceWithMachine(session.InstanceID)
	if errors.Is(err, sql.ErrNoRows) {
		return runsOn, nil
	}
	if err != nil {
		return msg.SessionRunsOn{}, fmt.Errorf("read instance %s of session %s: %w", session.InstanceID, session.SessionID, err)
	}
	runsOn.MachineID, runsOn.MachineName = instance.MachineID, instance.Machine.Name
	return runsOn, nil
}

// handoffPlan is a handoff that nothing refuses, before anything is changed.
type handoffPlan struct {
	from, to msg.SessionRunsOn
	next     *store.Session
	option   placementOption
	// fromWorkingDir is the folder the session runs in now, and toWorkingDir
	// the one it will.
	fromWorkingDir, toWorkingDir string
	// matchingFolder is toWorkingDir when it was found on another machine as
	// the match of fromWorkingDir, and empty otherwise.
	matchingFolder string
	// reason is why, in the words of whoever asked, or empty.
	reason string
}

// planHandoff checks that the session can run on the instance and works out
// how: its settings, its folder and the conversation it carries on.
func (s *Service) planHandoff(ctx context.Context, session *store.Session, from msg.SessionRunsOn, instanceID, model string) (handoffPlan, error) {
	instance, err := s.HarnessStore().GetInstanceWithMachine(instanceID)
	if errors.Is(err, sql.ErrNoRows) {
		return handoffPlan{}, refuseHandoff(http.StatusNotFound, "instance_not_found", "instance %s does not exist", instanceID)
	}
	if err != nil {
		return handoffPlan{}, fmt.Errorf("read instance %s: %w", instanceID, err)
	}
	if err := checkInstanceTakesHandoffs(session, instance); err != nil {
		return handoffPlan{}, err
	}
	readings, err := s.Store.LatestMachineStats()
	if err != nil {
		return handoffPlan{}, err
	}
	option, err := s.placementOptionFor(ctx, *instance, readings, false)
	if err != nil {
		return handoffPlan{}, err
	}
	if why := option.whyNot(nil); why != "" {
		return handoffPlan{}, refuseHandoff(http.StatusConflict, "machine_unavailable", "%s cannot take the session: %s", option.machineName, why)
	}
	next, err := s.sessionAsItWouldRunOn(ctx, session, instance, model)
	if err != nil {
		return handoffPlan{}, err
	}
	subject, err := s.grantSubjectOfSession(session)
	if err != nil {
		return handoffPlan{}, err
	}
	if err := s.checkPrincipalMayRunHere(ctx, subject, next, instance); err != nil {
		status, code := grantGateStatus(err)
		return handoffPlan{}, refuseHandoff(status, code, "%v", err)
	}
	if err := s.MachineRoutes.CheckComputerUse(next, instance, s.Harness.RunnerComputerUse); err != nil {
		return handoffPlan{}, refuseHandoff(http.StatusConflict, "computer_use_unavailable", "%v", err)
	}
	plan := handoffPlan{from: from, next: next, option: option}
	plan.to = msg.SessionRunsOn{Harness: instance.HarnessType, InstanceID: instance.ID, MachineID: instance.MachineID, MachineName: instance.Machine.Name}
	if plan.to.Model, err = modelOfSession(next); err != nil {
		return handoffPlan{}, err
	}
	if err := s.planConversationAndFolder(session, instance, &plan); err != nil {
		return handoffPlan{}, err
	}
	return plan, nil
}

// planConversationAndFolder decides which harness conversation the session
// carries on, and in which folder. One it goes back to runs where it ran,
// since Claude Code finds a conversation by its folder.
func (s *Service) planConversationAndFolder(session *store.Session, instance *msg.Instance, plan *handoffPlan) error {
	previousInstance, err := s.HarnessStore().GetInstanceWithMachine(session.InstanceID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("read instance %s: %w", session.InstanceID, err)
	}
	plan.fromWorkingDir, _ = harness.WorkingDirForSession(session, previousInstance)
	next := plan.next
	next.HarnessSessionID, next.Info = "", nil
	next.ParentID = "" //nolint:staticcheck // a fork's first start passes ParentID to --fork, and that conversation stays behind
	earlier, found, err := s.earlierConversationOn(session, instance)
	if err != nil {
		return err
	}
	switch {
	case found:
		next.HarnessSessionID, next.WorkingDir = earlier.FromHarnessSessionID, earlier.FromWorkingDir
	case plan.from.MachineID == plan.to.MachineID:
		next.WorkingDir = plan.fromWorkingDir
	default:
		next.WorkingDir = ""
		if plan.fromWorkingDir != "" && plan.from.MachineID != "" {
			matching, _, err := s.MachineRoutes.MatchingRepositoryFolder(plan.from.MachineID, plan.fromWorkingDir, plan.to.MachineID)
			if err != nil {
				return fmt.Errorf("find the folder on %s that matches %s: %w", plan.to.MachineName, plan.fromWorkingDir, err)
			}
			next.WorkingDir, plan.matchingFolder = matching, matching
		}
	}
	plan.toWorkingDir, _ = harness.WorkingDirForSession(next, instance)
	return nil
}

// earlierConversationOn is the newest handoff that took the session off this
// instance, when the instance's harness can carry on the conversation it left
// there. In a terminal nothing can tell that conversation what it missed, so
// a new one starts.
func (s *Service) earlierConversationOn(session *store.Session, instance *msg.Instance) (store.SessionHandoffRecord, bool, error) {
	if !harnessesThatTakeMissedMessages[instance.HarnessType] || session.Mode == msg.SessionModePTY {
		return store.SessionHandoffRecord{}, false, nil
	}
	handoffs, err := s.Store.SessionHandoffs(session.SessionID)
	if err != nil {
		return store.SessionHandoffRecord{}, false, err
	}
	for index := len(handoffs) - 1; index >= 0; index-- {
		if handoffs[index].From.InstanceID == instance.ID && handoffs[index].FromHarnessSessionID != "" {
			return handoffs[index], true, nil
		}
	}
	return store.SessionHandoffRecord{}, false, nil
}

// sessionLeftConversation says whether the session moved off this harness
// conversation at a handoff and runs in another one now.
func (s *Service) sessionLeftConversation(sessionID, harnessSessionID string) (bool, error) {
	if harnessSessionID == "" {
		return false, nil
	}
	leftBy, left, err := s.Store.SessionThatLeftHarnessSession(harnessSessionID)
	if err != nil || !left || leftBy != sessionID {
		return false, err
	}
	session, err := s.Store.GetSession(sessionID)
	if err != nil {
		return false, fmt.Errorf("read session %s: %w", sessionID, err)
	}
	return session.HarnessSessionID != harnessSessionID, nil
}

// handOff ends the session's process and moves the session. No process starts
// here: the next message starts it. sentAgain is the message the caller sends
// next, or nil. Caller holds the session's delivery lock.
func (s *Service) handOff(session *store.Session, plan handoffPlan, cause msg.SessionHandoffCause, requester handoffRequester, sentAgain *unansweredMessage) (msg.SessionHandoff, error) {
	now := time.Now().UTC()
	told := contextOfHandoff{session: session, from: plan.from, to: plan.to, fromWorkingDir: plan.fromWorkingDir,
		toWorkingDir: plan.matchingFolder, resumedHarnessSessionID: plan.next.HarnessSessionID, handedOffAt: now}
	if sentAgain != nil && sentAgain.toolCalls == 0 {
		told.leaveOutEventID = sentAgain.message.EventID
	}
	// Written before the process ends, so a chat that cannot be read leaves
	// the session as it was.
	carriedContext, err := s.carriedContext(told)
	if err != nil {
		return msg.SessionHandoff{}, fmt.Errorf("write down what the chat said: %w", err)
	}
	placement, err := s.placementAfterHandoff(session.SessionID, plan, cause, now)
	if err != nil {
		return msg.SessionHandoff{}, err
	}
	if err := s.Harness.KillAndWaitForCleanup(session.SessionID, harnessCleanupTimeout); err != nil {
		return msg.SessionHandoff{}, refuseHandoff(http.StatusConflict, "previous_process_still_exiting", "%v", err)
	}
	throughEventID, err := s.Harness.SessionEvents().MaxEventRowID(session.SessionID)
	if err != nil {
		return msg.SessionHandoff{}, fmt.Errorf("read the newest event of %s: %w", session.SessionID, err)
	}
	record, err := s.Store.HandOffSession(session, plan.next, placement, store.SessionHandoffRecord{
		SessionHandoff: msg.SessionHandoff{SessionID: session.SessionID, From: plan.from, To: plan.to, Cause: cause,
			FromWorkingDir: plan.fromWorkingDir, ToWorkingDir: plan.toWorkingDir, ThroughEventID: throughEventID,
			RequestedByPrincipalID: requester.principalID, RequestedByAgentOfSessionID: requester.agentOfSessionID, Reason: plan.reason},
		CarriedContext: carriedContext,
	})
	if err != nil {
		return msg.SessionHandoff{}, err
	}
	log.Printf("[handoff] %s: %s, from %s to %s (%s)", session.SessionID, record.ID, plan.from.InstanceID, plan.to.InstanceID, cause)
	// A question to the person still waits on them; anything else, an error
	// included, was about the run that ended.
	state := msg.SessionIdle
	if msg.SessionState(session.State) == msg.SessionAwaitingUser {
		state = msg.SessionAwaitingUser
	}
	if _, err := s.Harness.ForceSessionState(session.SessionID, state, msg.ReasonHandedOff); err != nil {
		return msg.SessionHandoff{}, fmt.Errorf("%s was handed off, and recording its state failed: %w", session.SessionID, err)
	}
	settingChanges, err := s.settingChangesInWords(session, plan.next)
	if err != nil {
		return msg.SessionHandoff{}, fmt.Errorf("%s was handed off, and saying which settings changed failed: %w", session.SessionID, err)
	}
	message := fmt.Sprintf("Handed off from %s to %s.", describeRunsOn(plan.from), describeRunsOn(plan.to))
	if plan.reason != "" {
		message += " " + plan.reason
	}
	message = withSentences(message, settingChanges)
	return record.SessionHandoff, s.noteRunChange(session.SessionID, msg.SystemSubtypeSessionHandedOff, message,
		&msg.SessionRunChange{From: plan.from, To: plan.to, HandoffID: record.ID, Cause: cause, SettingChanges: settingChanges,
			Reason: plan.reason, RequestedByAgentOfSessionID: requester.agentOfSessionID})
}

// placementAfterHandoff is the session's placement record as the handoff
// leaves it: what it was placed for stays, and where it runs changes, with
// what its agent is told about that.
func (s *Service) placementAfterHandoff(sessionID string, plan handoffPlan, cause msg.SessionHandoffCause, now time.Time) (msg.SessionPlacement, error) {
	placement, recorded, err := s.Store.SessionPlacementOf(sessionID)
	if err != nil {
		return msg.SessionPlacement{}, err
	}
	if !recorded {
		placement = msg.SessionPlacement{Needs: []msg.PlacementNeed{}}
	}
	placement.SessionID = sessionID
	placement.InstanceID, placement.MachineID, placement.MachineName = plan.to.InstanceID, plan.to.MachineID, plan.to.MachineName
	placement.DecidedAt, placement.AwaitingFirstMessage = now, false
	placement.DecidedBy = msg.PlacementDecidedByCaller
	placement.Candidates = []msg.PlacementCandidate{plan.option.candidate("")}
	placement.Reason = "it was handed off here from " + describeRunsOn(plan.from)
	if cause == msg.SessionHandoffCreditsRequired {
		placement.DecidedBy = msg.PlacementDecidedByServer
		placement.Reason += ", where the provider wanted usage credits before it answered"
	}
	if plan.reason != "" {
		placement.Reason += ": " + plan.reason
	}
	placement.AwayFromHome = len(placement.Repositories) > 0 && placement.Repositories[0].HomeMachineID != "" &&
		placement.Repositories[0].HomeMachineID != placement.MachineID
	placement.NoteForAgent = placementNoteForAgent(placement, "it was handed off")
	return placement, nil
}

// noteRunChange writes the line in the chat that says what the session runs
// on changed. It is no news of the session's work, so it moves no state.
func (s *Service) noteRunChange(sessionID, subtype, message string, change *msg.SessionRunChange) error {
	if _, err := s.Harness.StoreEventWithoutMovingState(&msg.Event{
		Type: msg.EventSystem, BridgeSessionID: sessionID, Timestamp: time.Now(),
		System: &msg.SystemEvent{Subtype: subtype, Message: message, RunChange: change},
	}); err != nil {
		return fmt.Errorf("write the %s notice of %s: %w", subtype, sessionID, err)
	}
	return nil
}

// changeModelInPlace gives the session another model on the instance it runs
// on, where its harness carries on the same conversation, and answers the
// model's id.
func (s *Service) changeModelInPlace(ctx context.Context, session *store.Session, model string) (string, error) {
	if model == "" {
		return "", refuseHandoff(http.StatusBadRequest, "nothing_changes", "name another instance, another model, or both")
	}
	previousModel, err := modelOfSession(session)
	if err != nil {
		return "", err
	}
	instance, err := s.HarnessStore().GetInstance(session.InstanceID)
	if err != nil {
		return "", fmt.Errorf("read instance %s of session %s: %w", session.InstanceID, session.SessionID, err)
	}
	next, err := s.sessionAsItWouldRunOn(ctx, session, instance, model)
	if err != nil {
		return "", err
	}
	nextModel, err := modelOfSession(next)
	if err != nil {
		return "", err
	}
	if nextModel == previousModel {
		return "", refuseHandoff(http.StatusBadRequest, "nothing_changes", "the session already runs %s on this instance", nextModel)
	}
	if err := s.Store.UpdateSessionHarnessConfig(session.SessionID, next.HarnessConfig); err != nil {
		return "", fmt.Errorf("record the model of %s: %w", session.SessionID, err)
	}
	if s.Harness.Get(session.SessionID) != nil {
		was, err := modelSettingsOf(session)
		if err != nil {
			return "", err
		}
		is, err := modelSettingsOf(next)
		if err != nil {
			return "", err
		}
		if err := s.sendConfigToHarness(session.SessionID, was.changesFor(is)); err != nil {
			return "", refuseHandoff(http.StatusConflict, "harness_refused_config", "%v", err)
		}
	}
	settingChanges, err := s.settingChangesInWords(session, next)
	if err != nil {
		return "", err
	}
	return nextModel, s.noteModelChange(session, previousModel, settingChanges)
}

// sendConfigToHarness tells the session's running process what changed in its
// settings.
func (s *Service) sendConfigToHarness(sessionID string, request ConfigSessionRequest) error {
	params, err := json.Marshal(request)
	if err != nil {
		return err
	}
	return s.Harness.SendCommand(sessionID, "config:"+string(params))
}

// noteModelChange writes the line saying the session's model changed, when it
// did and the chat has said something: before the first message, choosing a
// model is not a change. The new model is read back from the row.
// settingChanges are what settingChangesInWords says changed with it.
func (s *Service) noteModelChange(session *store.Session, previousModel string, settingChanges []string) error {
	stored, err := s.Store.GetSession(session.SessionID)
	if err != nil {
		return err
	}
	model, err := modelOfSession(stored)
	if err != nil || model == previousModel {
		return err
	}
	turns, err := s.Harness.SessionEvents().CountUserTurns(session.SessionID)
	if err != nil {
		return fmt.Errorf("count the turns of %s: %w", session.SessionID, err)
	}
	if turns == 0 {
		return nil
	}
	to, err := s.runsOn(stored)
	if err != nil {
		return err
	}
	from := to
	from.Model = previousModel
	message := fmt.Sprintf("The model changed to %s.", to.Model)
	if previousModel != "" {
		message = fmt.Sprintf("The model changed from %s to %s.", previousModel, to.Model)
	}
	return s.noteRunChange(session.SessionID, msg.SystemSubtypeSessionModelChanged, withSentences(message, settingChanges),
		&msg.SessionRunChange{From: from, To: to, SettingChanges: settingChanges})
}

// withSentences is a message with sentences after it.
func withSentences(message string, sentences []string) string {
	return strings.Join(append([]string{message}, sentences...), " ")
}

// noteFork writes the line in the forked session that points at the fork.
func (s *Service) noteFork(parent, forked *store.Session) error {
	from, err := s.runsOn(parent)
	if err != nil {
		return err
	}
	to, err := s.runsOn(forked)
	if err != nil {
		return err
	}
	return s.noteRunChange(parent.SessionID, msg.SystemSubtypeSessionForked,
		fmt.Sprintf("Forked to %s, as session %s.", describeRunsOn(to), forked.SessionID),
		&msg.SessionRunChange{From: from, To: to, ForkedSessionID: forked.SessionID})
}

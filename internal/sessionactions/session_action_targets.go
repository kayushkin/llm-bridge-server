package sessionactions

// The session actions that act on another session: send_to_session sends it a
// message, stop_session stops it and hand_off_session moves it to another
// harness, machine or model. They exist for an agent that manages
// other sessions from its own, such as producer's orchestrator, so the person
// can approve the next step in one of them with a press.
//
// The target is named by its id and checked at offer and again at confirm: it
// must exist, must not be the session the button is in, and must be one the
// button's session's principal could reach through the routes: its own, or
// any session when principal-store says that principal is an administrator.
// So a button can reach no session its own session's owner could not. Its display name is in Command for the
// person to read, never used to find it.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/kayushkin/llm-bridge-server/internal/access/requestcaller"
	"github.com/kayushkin/llm-bridge-server/internal/sessions/messagesender"
	"github.com/kayushkin/llm-bridge-server/internal/textutil"

	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

// sessionActionTypeActsOnAnotherSession says whether an action type names a
// target session.
func sessionActionTypeActsOnAnotherSession(actionType msg.SessionActionType) bool {
	return actionType == msg.SessionActionSendToSession || actionType == msg.SessionActionStopSession || actionType == msg.SessionActionHandOffSession
}

// targetSessionOfAction reads the session an offer names and holds it to the
// rules above.
func (s *Service) targetSessionOfAction(ctx context.Context, session *store.Session, offer msg.SessionActionOffer) (*store.Session, *sessionActionRefusal) {
	if offer.TargetSessionID == session.SessionID {
		return nil, &sessionActionRefusal{http.StatusBadRequest, "target_is_this_session", fmt.Sprintf(
			"target_session_id %s is the session the button is in; a %s button acts on another session", offer.TargetSessionID, offer.Type)}
	}
	target, err := s.Store.GetSession(offer.TargetSessionID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, &sessionActionRefusal{http.StatusNotFound, "unknown_target_session", fmt.Sprintf("there is no session %s", offer.TargetSessionID)}
	}
	if err != nil {
		return nil, &sessionActionRefusal{http.StatusInternalServerError, "read_target_session", fmt.Sprintf("session %s could not be read: %v", offer.TargetSessionID, err)}
	}
	reachable, refusal := s.sessionPrincipalMayReachTarget(ctx, session, target)
	if refusal != nil {
		return nil, refusal
	}
	if !reachable {
		// The same answer as a missing session, as the routes give a principal
		// who reaches someone else's.
		return nil, &sessionActionRefusal{http.StatusNotFound, "unknown_target_session", fmt.Sprintf(
			"there is no session %s that %s, the principal of session %s, may reach", offer.TargetSessionID, textutil.OrNone(session.PrincipalID), session.SessionID)}
	}
	if offer.Type == msg.SessionActionSendToSession && target.ControlledBy == msg.ControlledByHarness {
		return nil, &sessionActionRefusal{http.StatusConflict, "target_not_bridge_controlled", fmt.Sprintf(
			"session %s is a subagent its parent harness process controls, so it cannot be sent a message; send it to the session that started it, %s", target.SessionID, textutil.OrNone(target.ParentID))}
	}
	return target, nil
}

// sessionPrincipalMayReachTarget applies the routes' rule to the principal
// of the session the button is in: a session reaches a target with its own
// principal, and an administrator's session reaches any target. Whether a
// principal is an administrator is principal-store's answer, read through
// the same cache the request gate uses.
//
// A session a connected server started for one of its users reaches only the
// sessions in that user's scope — its principal's, started through the same
// peer (peer_users.go) — unless both its principal and the peer are
// administrators, as the request gate rules.
func (s *Service) sessionPrincipalMayReachTarget(ctx context.Context, session, target *store.Session) (bool, *sessionActionRefusal) {
	origin, throughPeer, err := s.Store.SessionPeerOriginOfLineage(session.SessionID)
	if err != nil {
		return false, &sessionActionRefusal{http.StatusInternalServerError, "session_peer_origin_lookup_failed", err.Error()}
	}
	if !throughPeer && target.PrincipalID == session.PrincipalID {
		return true, nil
	}
	if throughPeer && (requestcaller.SessionScope{PrincipalID: session.PrincipalID, ThroughPeerPrincipalID: origin.PeerPrincipalID}).Reaches(s.Store, target) {
		return true, nil
	}
	if session.PrincipalID == "" {
		return false, nil
	}
	owner, credentialError := s.ServerReads.CallerForPrincipalID(ctx, session.PrincipalID, "session "+session.SessionID+" belongs to")
	if credentialError != nil {
		return false, &sessionActionRefusal{credentialError.Status, credentialError.Code, credentialError.Message}
	}
	if !throughPeer {
		return owner.IsAdministrator, nil
	}
	peer, credentialError := s.ServerReads.CallerForPrincipalID(ctx, origin.PeerPrincipalID, "session "+session.SessionID+" was started through")
	if credentialError != nil {
		return false, &sessionActionRefusal{credentialError.Status, credentialError.Code, credentialError.Message}
	}
	return owner.IsAdministrator && peer.IsAdministrator, nil
}

// describeTargetSessionAction writes Command for an action on another
// session: the target's id and name, and what is done to it.
func (s *Service) describeTargetSessionAction(ctx context.Context, session *store.Session, offer msg.SessionActionOffer) (string, *sessionActionRefusal) {
	target, refusal := s.targetSessionOfAction(ctx, session, offer)
	if refusal != nil {
		return "", refusal
	}
	if offer.Type == msg.SessionActionStopSession {
		return fmt.Sprintf("stop session %s (%q, now %s): kill its harness process and mark it aborted", target.SessionID, target.DisplayName, target.State), nil
	}
	if offer.Type == msg.SessionActionHandOffSession {
		return s.describeHandOffSessionAction(target, offer)
	}
	return fmt.Sprintf("send session %s (%q) this message, as if the person had typed it there:\n%s%s",
		target.SessionID, target.DisplayName, offer.Message, describeSessionActionMessageInputs(offer.Inputs)), nil
}

// sendToSessionAction sends the message, with the typed values in place,
// through POST /sessions/{id}/send, so the target takes it as it takes a
// person's message: over-budget refusal, harness start, archive reopening and
// all. The message names the session that wrote it as its sender.
func (s *Service) sendToSessionAction(offering *store.Session, offer msg.SessionActionOffer, inputValues map[string]string) SessionActionOutcome {
	message := FillSessionActionMessageInputs(offer.Message, inputValues)
	output, err := s.SendMessageInternally(offer.TargetSessionID, message, messagesender.WrittenBySession(offering.SessionID))
	if err != nil {
		return SessionActionOutcome{Output: output, ResultSessionID: offer.TargetSessionID, Err: err}
	}
	return SessionActionOutcome{Output: s.describeTargetSessionStateAfter("Sent the message to", offer.TargetSessionID), ResultSessionID: offer.TargetSessionID}
}

// stopSessionAction stops the target the way POST /sessions/{id}/stop does.
func (s *Service) stopSessionAction(offer msg.SessionActionOffer) SessionActionOutcome {
	if err := s.Sessions.StopSession(offer.TargetSessionID); err != nil {
		return SessionActionOutcome{ResultSessionID: offer.TargetSessionID, Err: fmt.Errorf("stop of %s failed: %w", offer.TargetSessionID, err)}
	}
	return SessionActionOutcome{Output: s.describeTargetSessionStateAfter("Stopped", offer.TargetSessionID), ResultSessionID: offer.TargetSessionID}
}

// describeHandOffSessionAction says where the target would go. Whether it can
// is asked when the button is pressed: a target in the middle of a turn now
// may be done by then.
func (s *Service) describeHandOffSessionAction(target *store.Session, offer msg.SessionActionOffer) (string, *sessionActionRefusal) {
	if offer.InstanceID == "" && offer.Model == "" {
		return "", &sessionActionRefusal{http.StatusBadRequest, "invalid_session_action_offer", "a hand_off_session names an instance_id, a model, or both"}
	}
	var changes []string
	if offer.InstanceID != "" {
		instance, err := s.HarnessStore().GetInstanceWithMachine(offer.InstanceID)
		if errors.Is(err, sql.ErrNoRows) {
			return "", &sessionActionRefusal{http.StatusNotFound, "instance_not_found", fmt.Sprintf("instance %s does not exist", offer.InstanceID)}
		}
		if err != nil {
			return "", &sessionActionRefusal{http.StatusInternalServerError, "read_instance", fmt.Sprintf("instance %s could not be read: %v", offer.InstanceID, err)}
		}
		changes = append(changes, fmt.Sprintf("to %s on %s (instance %s)", instance.HarnessType, instance.Machine.Name, instance.ID))
	}
	if offer.Model != "" {
		changes = append(changes, "with model "+offer.Model)
	}
	described := fmt.Sprintf("hand session %s (%q, now %s) off %s; it keeps its chat, and its next message starts there",
		target.SessionID, target.DisplayName, target.State, strings.Join(changes, " "))
	if offer.Message != "" {
		described += "; reason: " + offer.Message
	}
	return described, nil
}

// handOffSessionAction moves the target the way POST /sessions/{id}/handoff
// does, as the person who pressed the button.
func (s *Service) handOffSessionAction(session *store.Session, offer msg.SessionActionOffer) SessionActionOutcome {
	outcome := SessionActionOutcome{ResultSessionID: offer.TargetSessionID}
	answer := s.Sessions.HandOffSession(context.Background(), offer.TargetSessionID,
		msg.HandoffSessionRequest{InstanceID: offer.InstanceID, Model: offer.Model, Reason: offer.Message}, session.PrincipalID)
	if !answer.Sent() {
		outcome.Err = fmt.Errorf("the handoff of %s was refused (%d): %s", offer.TargetSessionID, answer.Status, answer.Body)
		return outcome
	}
	outcome.Output = s.describeTargetSessionStateAfter("Handed off", offer.TargetSessionID)
	return outcome
}

// describeTargetSessionStateAfter is the output of a run that worked: what it
// did and the state the target is in now, read back from the store.
func (s *Service) describeTargetSessionStateAfter(what, targetSessionID string) string {
	target, err := s.Store.GetSession(targetSessionID)
	if err != nil {
		return fmt.Sprintf("%s session %s, whose state could not be read back: %v", what, targetSessionID, err)
	}
	return fmt.Sprintf("%s session %s (%q); its state is now %s", what, target.SessionID, target.DisplayName, target.State)
}

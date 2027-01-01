package sessions

// Draining before a restart. deploy.sh waits for running turns and background
// agents to finish before it stops this server (GET /restart-readiness), but
// a busy server could keep starting new turns and never finish. So the deploy
// first asks the server to drain (POST /restart-drain): while it drains, a
// message that would start a turn is held instead of sent. The held message is
// kept in table held_messages and shown in its session's conversation as a
// message_held_for_restart system event, and it is sent once the drain ends:
// by this process when the deploy calls the drain off (DELETE /restart-drain)
// or the drain runs out, or by the restarted server at start
// (DeliverMessagesHeldBeforeRestart). Turns already running, and the turns a
// harness starts on its own to finish background work, are not held.

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/httpjson"
	"github.com/kayushkin/llm-bridge-server/internal/sessions/messagesender"

	serverids "github.com/kayushkin/llm-bridge-server/internal/ids"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

// maximumRestartDrain is the longest drain a caller may ask for. A drain the
// deploy never calls off ends by itself at the time it asked for, so a deploy
// that died mid-wait cannot hold messages for longer than this.
const maximumRestartDrain = 2 * time.Hour

// RestartDrainState is whether this server is draining before a restart.
type RestartDrainState struct {
	mu        sync.Mutex
	draining  bool
	startedAt time.Time
	until     time.Time
	reason    string
	// expiry ends the drain at until, unless something ends it first.
	expiry *time.Timer
	// delivering lets one delivery pass run at a time.
	delivering sync.Mutex
}

// RestartDrainView is the drain's state as the routes answer it.
type restartDrainView struct {
	Draining  bool       `json:"draining"`
	StartedAt *time.Time `json:"started_at,omitempty"`
	Until     *time.Time `json:"until,omitempty"`
	Reason    string     `json:"reason,omitempty"`
}

func (s *Service) RestartDrainView() restartDrainView {
	s.RestartDrain.mu.Lock()
	defer s.RestartDrain.mu.Unlock()
	if !s.RestartDrain.draining {
		return restartDrainView{}
	}
	startedAt, until := s.RestartDrain.startedAt, s.RestartDrain.until
	return restartDrainView{Draining: true, StartedAt: &startedAt, Until: &until, Reason: s.RestartDrain.reason}
}

type startRestartDrainRequest struct {
	MaximumSeconds int    `json:"maximum_seconds"`
	Reason         string `json:"reason"`
}

// HandleStartRestartDrain serves POST /restart-drain: start holding new turns
// for at most maximum_seconds. Asking again while draining moves the end to
// the new limit.
func (s *Service) HandleStartRestartDrain(w http.ResponseWriter, r *http.Request) {
	var request startRestartDrainRequest
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		httpjson.WriteJSONError(w, http.StatusBadRequest, "invalid_body", err.Error())
		return
	}
	limit := time.Duration(request.MaximumSeconds) * time.Second
	if limit <= 0 || limit > maximumRestartDrain {
		httpjson.WriteJSONError(w, http.StatusBadRequest, "invalid_maximum_seconds",
			fmt.Sprintf("maximum_seconds must be between 1 and %d", int(maximumRestartDrain.Seconds())))
		return
	}
	if request.Reason == "" {
		httpjson.WriteJSONError(w, http.StatusBadRequest, "reason_required", "say why the server is draining; the log keeps it")
		return
	}
	s.StartRestartDrain(limit, request.Reason)
	httpjson.WriteJSON(w, s.RestartDrainView())
}

func (s *Service) StartRestartDrain(limit time.Duration, reason string) {
	drain := &s.RestartDrain
	drain.mu.Lock()
	defer drain.mu.Unlock()
	now := time.Now().UTC()
	if !drain.draining {
		drain.startedAt = now
	}
	drain.draining = true
	drain.until = now.Add(limit)
	drain.reason = reason
	if drain.expiry != nil {
		drain.expiry.Stop()
	}
	drain.expiry = time.AfterFunc(limit, func() { s.EndRestartDrain("its time ran out") })
	log.Printf("[restart-drain] holding new turns until %s: %s", drain.until.Format(time.RFC3339), reason)
}

// HandleEndRestartDrain serves DELETE /restart-drain: stop holding new turns
// and send the messages held so far.
func (s *Service) HandleEndRestartDrain(w http.ResponseWriter, r *http.Request) {
	s.EndRestartDrain("the caller ended it")
	httpjson.WriteJSON(w, s.RestartDrainView())
}

func (s *Service) EndRestartDrain(why string) {
	drain := &s.RestartDrain
	drain.mu.Lock()
	wasDraining := drain.draining
	drain.draining = false
	if drain.expiry != nil {
		drain.expiry.Stop()
		drain.expiry = nil
	}
	drain.mu.Unlock()
	if wasDraining {
		log.Printf("[restart-drain] ended because %s; sending the held messages", why)
	}
	go s.deliverHeldMessages()
}

// HoldMessageIfRestartDraining holds a message instead of sending it when the
// server is draining, and reports whether it did. It records the message and
// puts a message_held_for_restart event in the session's conversation. The
// check and the record happen under the drain's lock, so a message is either
// held before the drain ends, and sent by the delivery that follows, or not
// held at all.
func (s *Service) HoldMessageIfRestartDraining(sessionID string, request msg.SendMessageRequest, sender messagesender.SenderIDs, source string) (heldMessageID string, held bool, err error) {
	drain := &s.RestartDrain
	drain.mu.Lock()
	if !drain.draining {
		drain.mu.Unlock()
		return "", false, nil
	}
	heldMessageID = serverids.NewHeldMessageID()
	err = s.Store.HoldMessage(store.HeldMessage{HeldMessageID: heldMessageID, SessionID: sessionID,
		Request: request, SenderPrincipalID: sender.PrincipalID, SenderSessionID: sender.SessionID, Source: source, HeldAt: time.Now()})
	drain.mu.Unlock()
	if err != nil {
		return "", false, err
	}
	log.Printf("[restart-drain] held %s for session %s (%s)", heldMessageID, sessionID, source)
	if err := s.broadcastHeldMessageEvent(sessionID, msg.SystemSubtypeMessageHeldForRestart, heldMessageID, request.Message); err != nil {
		return heldMessageID, true, fmt.Errorf("held %s but could not show it in the conversation: %w", heldMessageID, err)
	}
	return heldMessageID, true, nil
}

func (s *Service) broadcastHeldMessageEvent(sessionID, subtype, heldMessageID, message string) error {
	_, err := s.Harness.BroadcastEvent(&msg.Event{
		Type:            msg.EventSystem,
		BridgeSessionID: sessionID,
		Timestamp:       time.Now().UTC(),
		System:          &msg.SystemEvent{Subtype: subtype, HeldMessageID: heldMessageID, Message: message},
	})
	return err
}

// writeHeldMessageAnswer answers a send that was held.
func writeHeldMessageAnswer(w http.ResponseWriter, heldMessageID string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	json.NewEncoder(w).Encode(msg.SendMessageResponse{Status: msg.SendStatusHeld, HeldMessageID: heldMessageID})
}

// DeliverMessagesHeldBeforeRestart sends the messages a previous process held
// while it drained before its restart. Called once from main at start.
func (s *Service) DeliverMessagesHeldBeforeRestart() {
	go s.deliverHeldMessages()
}

// Keep each session's messages in order. Leave them unclaimed while its
// runner reconnects so another restart cannot lose them. A slow runner
// must not delay messages for machines that are already available.
func (s *Service) deliverHeldMessages() {
	s.RestartDrain.delivering.Lock()
	defer s.RestartDrain.delivering.Unlock()
	held, err := s.Store.UnclaimedHeldMessages()
	if err != nil {
		log.Printf("[restart-drain] ERROR: reading held messages: %v", err)
		return
	}
	waitBySession := make(map[string]<-chan struct{})
	batches := make(map[<-chan struct{}][]store.HeldMessage)
	for _, message := range held {
		wait, checked := waitBySession[message.SessionID]
		if !checked {
			wait = s.heldMessageRunnerWait(message.SessionID)
			waitBySession[message.SessionID] = wait
		}
		batches[wait] = append(batches[wait], message)
	}
	var deliveries sync.WaitGroup
	for wait, messages := range batches {
		deliveries.Go(func() {
			if wait != nil {
				<-wait
			}
			s.claimAndSendHeldMessages(messages)
		})
	}
	deliveries.Wait()
}

// Lookup errors go through the regular send so the conversation records
// why delivery failed.
func (s *Service) heldMessageRunnerWait(sessionID string) <-chan struct{} {
	session, err := s.Store.GetSession(sessionID)
	if err != nil {
		log.Printf("[restart-drain] looking up session %s before delivery: %v", sessionID, err)
		return nil
	}
	if session.InstanceID == "" || s.HarnessStore() == nil {
		return nil
	}
	instance, err := s.HarnessStore().GetInstanceWithMachine(session.InstanceID)
	if err != nil {
		log.Printf("[restart-drain] looking up instance %s before delivery: %v", session.InstanceID, err)
		return nil
	}
	if !s.Harness.Runners().UsesHost(instance.Machine, session.Mode) {
		return nil
	}
	return s.Harness.Runners().StartupRunnerWait(instance.MachineID)
}

func (s *Service) claimAndSendHeldMessages(held []store.HeldMessage) {
	for _, message := range held {
		if s.RestartDrainView().Draining {
			log.Printf("[restart-drain] a new drain began; %s and later held messages wait for it to end", message.HeldMessageID)
			return
		}
		claimed, err := s.Store.ClaimHeldMessage(message.HeldMessageID)
		if err != nil {
			log.Printf("[restart-drain] ERROR: %v", err)
			continue
		}
		if !claimed {
			continue
		}
		s.deliverHeldMessage(message)
	}
}

func (s *Service) deliverHeldMessage(message store.HeldMessage) {
	answer := s.SendMessageFromThisServer(context.Background(), message.SessionID, message.Request,
		messagesender.SenderIDs{PrincipalID: message.SenderPrincipalID, SessionID: message.SenderSessionID})
	status, body := answer.Status, answer.Body
	outcome, subtype, detail := store.HeldMessageDelivered, msg.SystemSubtypeHeldMessageDelivered, ""
	if status == http.StatusAccepted {
		log.Printf("[restart-drain] held %s for session %s was held again: a new drain began while it was sent", message.HeldMessageID, message.SessionID)
		if err := s.Store.RecordHeldMessageDelivery(message.HeldMessageID, store.HeldMessageHeldAgain, status, string(body)); err != nil {
			log.Printf("[restart-drain] ERROR: %v", err)
		}
		return
	}
	if status < 200 || status > 299 {
		outcome, subtype = store.HeldMessageDeliveryFailed, msg.SystemSubtypeHeldMessageDeliveryFailed
		detail = fmt.Sprintf("the send answered %d: %s", status, body)
		log.Printf("[restart-drain] ERROR: held %s for session %s was not sent: %s", message.HeldMessageID, message.SessionID, detail)
	} else {
		log.Printf("[restart-drain] sent held %s to session %s", message.HeldMessageID, message.SessionID)
	}
	if err := s.Store.RecordHeldMessageDelivery(message.HeldMessageID, outcome, status, string(body)); err != nil {
		log.Printf("[restart-drain] ERROR: %v", err)
	}
	if err := s.broadcastHeldMessageEvent(message.SessionID, subtype, message.HeldMessageID, detail); err != nil {
		log.Printf("[restart-drain] ERROR: telling session %s how held %s went: %v", message.SessionID, message.HeldMessageID, err)
	}
}

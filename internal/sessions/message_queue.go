package sessions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strings"
	"sync"

	"github.com/kayushkin/llm-bridge-server/internal/httpjson"
	"github.com/kayushkin/llm-bridge-server/internal/sessions/messagesender"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

type queueChange struct {
	Revision int64  `json:"revision"`
	Action   string `json:"action"`
	Index    *int   `json:"index,omitempty"`
	Message  string `json:"message,omitempty"`
}

func (change queueChange) apply(queue *store.MessageQueue, sender messagesender.SenderIDs) error {
	if queue.Revision != change.Revision {
		return store.ErrQueueChanged
	}
	text := strings.TrimSpace(change.Message)
	if (change.Action == "add" || change.Action == "edit") && text == "" {
		return errors.New("enter a message")
	}
	switch change.Action {
	case "add":
		queue.Messages = append(queue.Messages, store.QueuedMessage{Message: text, SenderPrincipalID: sender.PrincipalID, SenderSessionID: sender.SessionID})
	case "pause":
		queue.Paused = true
	case "resume":
		queue.Paused = false
		queue.Problem = ""
	default:
		if change.Index == nil || *change.Index < 0 || *change.Index >= len(queue.Messages) {
			return errors.New("select a queued message")
		}
		i := *change.Index
		switch {
		case change.Action == "edit":
			queue.Messages[i] = store.QueuedMessage{Message: text, SenderPrincipalID: sender.PrincipalID, SenderSessionID: sender.SessionID}
		case change.Action == "remove":
			queue.Messages = slices.Delete(queue.Messages, i, i+1)
			if len(queue.Messages) == 0 {
				queue.Problem = ""
			}
		case change.Action == "up" && i > 0:
			queue.Messages[i], queue.Messages[i-1] = queue.Messages[i-1], queue.Messages[i]
		case change.Action == "down" && i+1 < len(queue.Messages):
			queue.Messages[i], queue.Messages[i+1] = queue.Messages[i+1], queue.Messages[i]
		case change.Action == "send":
			// Delivery removes the message only after the normal send accepts it.
		default:
			return errors.New("invalid queue action or position")
		}
	}
	return nil
}

// Serialize the idle check through the send with direct messages and other
// turn-end callbacks. BroadcastEvent moves the session into its new turn.
func (s *Service) lockDelivery(id string) func() {
	value, _ := s.deliveryLocks.LoadOrStore(id, &sync.Mutex{})
	lock, ok := value.(*sync.Mutex)
	if !ok {
		panic("delivery lock is not a mutex")
	}
	lock.Lock()
	return lock.Unlock
}

func writeQueueError(w http.ResponseWriter, err error) {
	if errors.Is(err, store.ErrQueueChanged) {
		httpjson.WriteJSONError(w, http.StatusConflict, "queue_changed", err.Error())
		return
	}
	httpjson.WriteJSONError(w, http.StatusInternalServerError, "queue_failed", err.Error())
}

func (s *Service) HandleMessageQueue(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, err := s.Store.GetSession(id); err != nil {
		httpjson.WriteSessionReadError(w, id, err)
		return
	}
	defer s.lockDelivery(id)()
	queue, err := s.Store.MessageQueue(id)
	if err != nil {
		writeQueueError(w, err)
		return
	}
	httpjson.WriteJSON(w, queue)
}

func (s *Service) HandleChangeMessageQueue(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var change queueChange
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&change); err != nil {
		httpjson.WriteJSONError(w, 400, "invalid_body", err.Error())
		return
	}
	defer s.lockDelivery(id)()
	session, err := s.Store.GetSession(id)
	if err != nil {
		httpjson.WriteSessionReadError(w, id, err)
		return
	}
	if session.ControlledBy == msg.ControlledByHarness || session.Purpose == store.AccountChatPurpose || session.Purpose == store.AccountAgentPurpose {
		httpjson.WriteJSONError(w, 409, "queue_unavailable", "this chat does not accept queued messages")
		return
	}
	queue, err := s.Store.MessageQueue(id)
	if err != nil {
		writeQueueError(w, err)
		return
	}
	if err := change.apply(&queue, messagesender.SenderIDsOfRequest(r)); err != nil {
		if errors.Is(err, store.ErrQueueChanged) {
			writeQueueError(w, err)
			return
		}
		httpjson.WriteJSONError(w, 400, "invalid_change", err.Error())
		return
	}
	if change.Action == "send" {
		err = s.deliverQueuedMessage(r.Context(), session, &queue, *change.Index, true)
	} else {
		err = s.Store.SaveMessageQueue(id, &queue)
		if err == nil && (change.Action == "add" || change.Action == "resume") {
			err = s.deliverQueuedMessage(r.Context(), session, &queue, 0, false)
		}
	}
	if err != nil {
		writeQueueError(w, err)
		return
	}
	httpjson.WriteJSON(w, queue)
}

func (s *Service) pausePendingMessages(id string) error {
	queue, err := s.Store.MessageQueue(id)
	if err != nil {
		return err
	}
	if queue.Paused || len(queue.Messages) == 0 {
		return nil
	}
	queue.Paused = true
	return s.Store.SaveMessageQueue(id, &queue)
}

func (s *Service) advanceQueue(id string) error {
	defer s.lockDelivery(id)()
	queue, err := s.Store.MessageQueue(id)
	if err != nil {
		return err
	}
	if queue.Paused || len(queue.Messages) == 0 {
		return nil
	}
	session, err := s.Store.GetSession(id)
	if err != nil {
		return err
	}
	return s.deliverQueuedMessage(context.Background(), session, &queue, 0, false)
}

func (s *Service) deliverQueuedMessage(ctx context.Context, session *store.Session, queue *store.MessageQueue, index int, now bool) error {
	state := msg.SessionState(session.State)
	// Background tasks can outlive the turn that launched them.
	busy := (state.IsActive() && state != msg.SessionBackgroundTasksRunning) || (state.IsBlockedOnUser() && state != msg.SessionAwaitingUser)
	if len(queue.Messages) == 0 || (!now && (queue.Paused || busy)) {
		return nil
	}
	id := session.SessionID
	// A crash after forwarding to the harness cannot prove delivery. Leave
	// the text paused for review instead of risking a second execution.
	paused := queue.Paused
	queue.Paused = true
	queue.Problem = "Delivery in progress. If interrupted, check the conversation before retrying."
	if err := s.Store.SaveMessageQueue(id, queue); err != nil {
		return err
	}
	message := queue.Messages[index]
	err := s.sendQueuedMessage(ctx, id, message, now && busy)
	if err != nil {
		log.Printf("[queue] %s: %v", id, err)
		queue.Problem = err.Error()
	} else {
		queue.Messages = slices.Delete(queue.Messages, index, index+1)
		queue.Paused = paused
		queue.Problem = ""
	}
	return s.Store.SaveMessageQueue(id, queue)
}

func (s *Service) sendQueuedMessage(ctx context.Context, id string, message store.QueuedMessage, interrupt bool) error {
	if interrupt {
		if err := s.interruptTurn(id); err != nil {
			return fmt.Errorf("could not interrupt: %w", err)
		}
	}
	answer := s.sendUnderDeliveryLock(ctx, id, SendMessageRequest{Message: message.Message},
		messagesender.SenderIDs{PrincipalID: message.SenderPrincipalID, SessionID: message.SenderSessionID})
	if !answer.Sent() {
		return fmt.Errorf("send failed (%d): %s", answer.Status, strings.TrimSpace(string(answer.Body)))
	}
	return nil
}

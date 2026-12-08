package sessionsubscriptions

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/eventtriggers"
	"github.com/kayushkin/llm-bridge-server/internal/incomingmessages"
	"github.com/kayushkin/llm-bridge/msg"
)

const (
	// sweepInterval is how often every open subscription is read even with
	// nothing new, and checked for expiry and for a session that ended.
	sweepInterval = 30 * time.Second
	// readBatchSize is the most messages one subscription reads at a time.
	readBatchSize = 100
	// maximumFailedAttempts is how many sends in a row may fail for a reason
	// that may pass before the subscription ends.
	maximumFailedAttempts = 5
)

// Run sends what each open subscription waits for, until ctx ends.
func (service *Service) Run(ctx context.Context) {
	wake, stopWaking := service.dependencies.Feed.Wake()
	defer stopWaking()
	sweep := time.NewTicker(sweepInterval)
	defer sweep.Stop()
	sweeping := true
	for {
		if more := service.serveOpenSubscriptions(ctx, sweeping); more {
			// A subscription read a full batch: read on at once.
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-wake:
			sweeping = false
		case <-sweep.C:
			sweeping = true
		}
	}
}

// serveOpenSubscriptions serves each open subscription once, and reports
// whether one has more to read. A sweep also ends the expired ones and those
// whose session ended.
func (service *Service) serveOpenSubscriptions(ctx context.Context, sweeping bool) bool {
	open, err := service.store.listOpen(ctx)
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("[session-subscriptions] ERROR read the open subscriptions: %v", err)
		}
		return false
	}
	more := false
	for _, subscription := range open {
		readFullBatch, err := service.serve(ctx, subscription, sweeping)
		if err != nil && ctx.Err() == nil {
			log.Printf("[session-subscriptions] ERROR %s of session %s: %v", subscription.ID, subscription.SessionID, err)
		}
		more = more || readFullBatch
	}
	return more
}

// serve reads the messages after the subscription's position, sends each one
// that matches, and moves its position on. It reports whether it read a full
// batch.
func (service *Service) serve(ctx context.Context, subscription Subscription, sweeping bool) (bool, error) {
	if sweeping {
		if ended, err := service.endIfOver(ctx, subscription); ended || err != nil {
			return false, err
		}
	}
	messages, err := service.dependencies.Feed.ReadAfter(ctx, subscription.MessageKind, subscription.CheckedThrough, readBatchSize)
	if err != nil || len(messages) == 0 {
		return false, err
	}
	checkedThrough := subscription.CheckedThrough
	for _, message := range messages {
		value, matched := matches(subscription, message)
		if matched {
			var stop bool
			if subscription, stop, err = service.deliver(ctx, subscription, message, value); stop || err != nil {
				return false, errors.Join(err, service.store.advance(ctx, subscription.ID, checkedThrough))
			}
		}
		checkedThrough = message.Position
	}
	err = service.store.advance(ctx, subscription.ID, checkedThrough)
	return err == nil && len(messages) == readBatchSize, err
}

// matches reports whether the message meets the subscription, and answers it
// as its kind's Go type. A session is never sent its own stop: each would
// wake it, and the stop that followed would wake it again.
func matches(subscription Subscription, message incomingmessages.Message) (any, bool) {
	kind, _ := eventtriggers.FindMessageKind(message.Kind)
	decoded, err := eventtriggers.DecodeMessage(kind, message.Body)
	if err != nil {
		log.Printf("[session-subscriptions] ERROR %s message at position %d does not decode, passed over: %v", message.Kind, message.Position, err)
		return nil, false
	}
	matched, err := eventtriggers.Matches(subscription.trigger(), decoded)
	if err != nil {
		log.Printf("[session-subscriptions] ERROR %s: %v", subscription.ID, err)
		return nil, false
	}
	value := decoded.Value()
	if stop, isStop := value.(incomingmessages.SessionStoppedWorking); isStop && stop.SessionID == subscription.SessionID {
		return nil, false
	}
	return value, matched
}

// endIfOver ends a subscription whose time ran out, telling its session, or
// whose session ended for good, and reports whether it ended.
func (service *Service) endIfOver(ctx context.Context, subscription Subscription) (bool, error) {
	if !service.dependencies.Now().Before(subscription.ExpiresAt) {
		ended, err := service.store.end(ctx, subscription.ID, EndExpired, "", service.dependencies.Now())
		if !ended || err != nil {
			return true, err
		}
		if answer := service.dependencies.SendToSession(ctx, subscription.SessionID, expiryReport(subscription)); !answer.Sent() {
			return true, fmt.Errorf("expired, and the session was not told: %d %s", answer.Status, strings.TrimSpace(string(answer.Body)))
		}
		log.Printf("[session-subscriptions] %s of session %s expired after %d of %d", subscription.ID, subscription.SessionID, subscription.Deliveries, subscription.MaximumDeliveries)
		return true, nil
	}
	gone, why, err := service.sessionEnded(subscription.SessionID)
	if !gone || err != nil {
		return false, err
	}
	log.Printf("[session-subscriptions] %s ended: %s", subscription.ID, why)
	_, err = service.store.end(ctx, subscription.ID, EndSessionEnded, why, service.dependencies.Now())
	return true, err
}

// sessionEnded reports whether the session was stopped for good — aborted,
// marked done, or gone — and how. Idle, or reaped for being quiet, is not.
func (service *Service) sessionEnded(sessionID string) (bool, string, error) {
	session, err := service.dependencies.ReadSession(sessionID)
	if errors.Is(err, sql.ErrNoRows) || err == nil && session == nil {
		return true, "the session " + sessionID + " no longer exists", nil
	}
	if err != nil {
		return false, "", fmt.Errorf("read the session: %w", err)
	}
	if session.Status == nil {
		return false, "", nil
	}
	switch {
	case session.Status.State == msg.SessionAborted:
		return true, fmt.Sprintf("the session %s was aborted (%s)", sessionID, session.Status.Reason), nil
	case session.Status.State == msg.SessionCompleted && session.Status.Reason == msg.ReasonMarkDoneUser:
		return true, "the session " + sessionID + " was marked done", nil
	}
	return false, "", nil
}

// deliver sends one matching message into the session and records it. It
// answers the subscription as it stands after, and whether to stop serving it
// this round: it ended, or the send failed and the message waits for the next.
func (service *Service) deliver(ctx context.Context, subscription Subscription, message incomingmessages.Message, value any) (Subscription, bool, error) {
	if gone, why, err := service.sessionEnded(subscription.SessionID); gone || err != nil {
		if err == nil {
			_, err = service.store.end(ctx, subscription.ID, EndSessionEnded, why, service.dependencies.Now())
		}
		return subscription, true, err
	}
	answer := service.dependencies.SendToSession(ctx, subscription.SessionID, deliveryReport(subscription, message, value))
	detail := fmt.Sprintf("sending position %d answered %d: %s", message.Position, answer.Status, strings.TrimSpace(string(answer.Body)))
	switch {
	case answer.Sent():
		updated, err := service.store.recordDelivery(ctx, subscription.ID, message.Position, service.dependencies.Now(), answer.Status == http.StatusAccepted)
		if err != nil {
			return subscription, true, err
		}
		log.Printf("[session-subscriptions] %s sent position %d to session %s (%d of %d)", subscription.ID, message.Position, subscription.SessionID, updated.Deliveries, updated.MaximumDeliveries)
		return updated, updated.EndedAt != nil, nil
	case answer.Status >= http.StatusInternalServerError:
		attempts, err := service.store.recordFailedAttempt(ctx, subscription.ID)
		if err == nil && attempts >= maximumFailedAttempts {
			_, err = service.store.end(ctx, subscription.ID, EndDeliveryFailed, fmt.Sprintf("%d sends in a row failed; the last %s", attempts, detail), service.dependencies.Now())
		}
		return subscription, true, errors.Join(err, errors.New(detail))
	default:
		_, err := service.store.end(ctx, subscription.ID, EndDeliveryFailed, detail, service.dependencies.Now())
		return subscription, true, errors.Join(err, errors.New(detail))
	}
}

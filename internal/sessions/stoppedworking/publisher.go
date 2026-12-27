// Package stoppedworking hands the incoming messages feed one
// session_stopped_working message each time a session's state changes to one
// where no work is in flight (msg.SessionState.IsActive is false): its turn
// ended, it waits on a person, it was paused, or it ended.
//
// The harness manager calls Observe with every status it writes, in order and
// on the path that wrote it, so Observe only decides and queues; one worker
// (Run) reads the session's row and hands the message to the feed. The queue
// is in memory: a stop observed just before this process ends is never handed
// over. A reader that must not miss one reads the session's state too.
package stoppedworking

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/incomingmessages"
	"github.com/kayushkin/llm-bridge/msg"
)

// firstSightWindow is how recent a stop must be to be handed over when it is
// the first status this process sees for its session. Without it every
// session's old state would be handed over again at each start, the first
// time anything rewrites its status.
const firstSightWindow = 2 * time.Minute

// queueLength bounds the stops waiting for the worker. Past it a stop is
// dropped, and the log says so.
const queueLength = 1024

// acceptAttempts and acceptRetryDelay bound how hard the worker tries to hand
// one message to a feed that refuses it, so a database outage costs a few
// seconds a message rather than stalling the queue for good.
const acceptAttempts = 3

var acceptRetryDelay = 2 * time.Second

// Dependencies are what the publisher reads and writes.
type Dependencies struct {
	// ReadSession reads the session row a status belongs to.
	ReadSession func(sessionID string) (*msg.ManagedSession, error)
	// Accept hands a message to the incoming messages feed.
	Accept func(ctx context.Context, kind string, body []byte, deliveredBy string) (incomingmessages.Acceptance, error)
	// Now is the clock; nil is time.Now.
	Now func() time.Time
}

// Publisher turns session statuses into session_stopped_working messages.
type Publisher struct {
	dependencies Dependencies
	queue        chan stop

	mu sync.Mutex
	// lastChangedAt is the ChangedAt of the newest status seen for each
	// session, in any state, since this process started. A status whose
	// ChangedAt matches it rewrote the same state and is not a new stop.
	lastChangedAt map[string]time.Time
}

type stop struct {
	sessionID string
	status    msg.SessionStatus
}

// New makes a publisher. Nothing is handed over until Run is running.
func New(dependencies Dependencies) *Publisher {
	if dependencies.Now == nil {
		dependencies.Now = time.Now
	}
	return &Publisher{dependencies: dependencies, queue: make(chan stop, queueLength), lastChangedAt: map[string]time.Time{}}
}

// Observe is the harness manager's session status observer. It returns at
// once: it decides whether the status is a new stop and queues it for Run.
func (publisher *Publisher) Observe(sessionID string, status msg.SessionStatus) {
	if status.State == "" || status.ChangedAt.IsZero() {
		return
	}
	publisher.mu.Lock()
	previous, seen := publisher.lastChangedAt[sessionID]
	publisher.lastChangedAt[sessionID] = status.ChangedAt
	if status.State == msg.SessionCompleted || status.State == msg.SessionError || status.State == msg.SessionAborted {
		// A session that ended keeps no entry: if it is resumed, its next
		// status is a working one, which records its time again.
		delete(publisher.lastChangedAt, sessionID)
	}
	publisher.mu.Unlock()
	if status.State.IsActive() {
		return
	}
	if status.Reason == msg.ReasonHandedOff {
		// The chat moved to another harness; nothing in it ended just now.
		return
	}
	if seen && previous.Equal(status.ChangedAt) {
		return
	}
	if !seen && publisher.dependencies.Now().Sub(status.ChangedAt) > firstSightWindow {
		return
	}
	select {
	case publisher.queue <- stop{sessionID: sessionID, status: status}:
	default:
		log.Printf("[stopped-working] ERROR the queue holds %d stops; dropped %s %s at %s", queueLength, sessionID, status.State, status.ChangedAt.Format(time.RFC3339Nano))
	}
}

// Run hands each queued stop to the feed, in order, until ctx ends.
func (publisher *Publisher) Run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case queued := <-publisher.queue:
			if err := publisher.publish(ctx, queued); err != nil {
				log.Printf("[stopped-working] ERROR %s %s at %s was not handed to the feed: %v", queued.sessionID, queued.status.State, queued.status.ChangedAt.Format(time.RFC3339Nano), err)
			}
		}
	}
}

func (publisher *Publisher) publish(ctx context.Context, queued stop) error {
	session, err := publisher.dependencies.ReadSession(queued.sessionID)
	if err != nil {
		return fmt.Errorf("read the session: %w", err)
	}
	if session == nil {
		return fmt.Errorf("the session has no row")
	}
	if session.Purpose == "oneshot" {
		// The one-shot router's own model calls: dozens a minute at times,
		// and nothing anyone waits on.
		return nil
	}
	root := session
	if session.RootSessionID != "" && session.RootSessionID != session.SessionID {
		if root, err = publisher.dependencies.ReadSession(session.RootSessionID); err != nil {
			return fmt.Errorf("read the root session %s: %w", session.RootSessionID, err)
		}
		if root == nil {
			return fmt.Errorf("the root session %s has no row", session.RootSessionID)
		}
	}
	body, err := json.Marshal(Message(*session, *root, queued.status))
	if err != nil {
		return err
	}
	for attempt := 1; ; attempt++ {
		_, err = publisher.dependencies.Accept(ctx, incomingmessages.SessionStoppedWorkingKind, body, "")
		if err == nil || attempt == acceptAttempts {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(acceptRetryDelay):
		}
	}
}

// Message is the session_stopped_working message for a session, the session
// at the top of its tree (the session itself when nobody manages it) and the
// status it stopped with. Its status id is the session, the state and when
// the state changed, so the same stop handed over twice is kept once.
func Message(session, root msg.ManagedSession, status msg.SessionStatus) incomingmessages.SessionStoppedWorking {
	return incomingmessages.SessionStoppedWorking{
		StatusID:         session.SessionID + ":" + string(status.State) + ":" + status.ChangedAt.UTC().Format(time.RFC3339Nano),
		SessionID:        session.SessionID,
		State:            string(status.State),
		Reason:           string(status.Reason),
		ReasonDetail:     status.ReasonDetail,
		ChangedAt:        status.ChangedAt,
		PrincipalID:      session.PrincipalID,
		ManagerSessionID: session.ManagerSessionID,
		Purpose:          session.Purpose,
		Origin:           session.Origin,
		RootSessionID:    root.SessionID,
		RootOrigin:       root.Origin,
		Harness:          string(session.Harness),
		Title:            session.DisplayName,
	}
}

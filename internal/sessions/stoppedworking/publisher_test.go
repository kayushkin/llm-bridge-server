package stoppedworking

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/incomingmessages"
	"github.com/kayushkin/llm-bridge/msg"
)

type recordingFeed struct {
	mu       sync.Mutex
	messages []incomingmessages.SessionStoppedWorking
	failures int
}

func (feed *recordingFeed) accept(_ context.Context, kind string, body []byte, _ string) (incomingmessages.Acceptance, error) {
	feed.mu.Lock()
	defer feed.mu.Unlock()
	if feed.failures > 0 {
		feed.failures--
		return incomingmessages.Acceptance{}, errors.New("the database is restarting")
	}
	if kind != incomingmessages.SessionStoppedWorkingKind {
		return incomingmessages.Acceptance{}, errors.New("wrong kind " + kind)
	}
	var message incomingmessages.SessionStoppedWorking
	if err := json.Unmarshal(body, &message); err != nil {
		return incomingmessages.Acceptance{}, err
	}
	feed.messages = append(feed.messages, message)
	return incomingmessages.Acceptance{Position: int64(len(feed.messages))}, nil
}

func (feed *recordingFeed) handedOver() []incomingmessages.SessionStoppedWorking {
	feed.mu.Lock()
	defer feed.mu.Unlock()
	return append([]incomingmessages.SessionStoppedWorking(nil), feed.messages...)
}

var now = time.Date(2026, 12, 7, 20, 0, 0, 0, time.UTC)

func newTestPublisher(t *testing.T, feed *recordingFeed, purpose string) *Publisher {
	t.Helper()
	acceptRetryDelay = time.Millisecond
	publisher := New(Dependencies{
		ReadSession: func(sessionID string) (*msg.ManagedSession, error) {
			return &msg.ManagedSession{SessionID: sessionID, Purpose: purpose, Origin: "frontend", Harness: msg.HarnessClaudeCode, DisplayName: "Fix the flaky test", PrincipalID: "principal_000001"}, nil
		},
		Accept: feed.accept,
		Now:    func() time.Time { return now },
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { publisher.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return publisher
}

func waitForMessages(t *testing.T, feed *recordingFeed, count int) []incomingmessages.SessionStoppedWorking {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for len(feed.handedOver()) < count && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	// Long enough for one that should not come to show up.
	time.Sleep(50 * time.Millisecond)
	return feed.handedOver()
}

func status(state msg.SessionState, reason msg.SessionStateReason, changedAt time.Time) msg.SessionStatus {
	return msg.SessionStatus{State: state, Reason: reason, ChangedAt: changedAt}
}

// A turn that runs and ends is one stop; the statuses written while it ran,
// and a rewrite of the idle status after it, are none.
func TestATurnThatEndsIsOneStop(t *testing.T) {
	feed := &recordingFeed{}
	publisher := newTestPublisher(t, feed, "chat")
	started := now.Add(-time.Minute)
	ended := now.Add(-time.Second)
	publisher.Observe("br_1", status(msg.SessionRunning, msg.ReasonTurnStarted, started))
	publisher.Observe("br_1", status(msg.SessionToolRunning, msg.ReasonToolCalled, started.Add(time.Second)))
	publisher.Observe("br_1", status(msg.SessionIdle, msg.ReasonTurnComplete, ended))
	publisher.Observe("br_1", status(msg.SessionIdle, msg.ReasonTurnComplete, ended))
	messages := waitForMessages(t, feed, 1)
	if len(messages) != 1 {
		t.Fatalf("handed over %+v; want one stop", messages)
	}
	message := messages[0]
	if message.SessionID != "br_1" || message.State != "idle" || message.Reason != "turn_complete" || message.Purpose != "chat" || message.Title != "Fix the flaky test" || message.PrincipalID != "principal_000001" {
		t.Fatalf("message %+v", message)
	}
	if message.StatusID != "br_1:idle:"+ended.Format(time.RFC3339Nano) {
		t.Fatalf("status id %q", message.StatusID)
	}
}

// After a restart the first status seen for a session may rewrite a state it
// took on long ago; that is not a stop. A stop from a moment ago is.
func TestAnOldStateSeenFirstIsNotAStop(t *testing.T) {
	feed := &recordingFeed{}
	publisher := newTestPublisher(t, feed, "chat")
	publisher.Observe("br_old", status(msg.SessionAwaitingUser, msg.ReasonTurnCompleteSignalQuestion, now.Add(-3*time.Hour)))
	publisher.Observe("br_new", status(msg.SessionAwaitingPermission, msg.ReasonPermissionRequested, now.Add(-10*time.Second)))
	messages := waitForMessages(t, feed, 1)
	if len(messages) != 1 || messages[0].SessionID != "br_new" {
		t.Fatalf("handed over %+v; want only br_new", messages)
	}
}

// A runner's clock may be off, so once a session has been seen, any change
// of its ChangedAt is a stop, however far it is from this server's clock.
func TestAChangeIsAStopWhateverTheClockSays(t *testing.T) {
	feed := &recordingFeed{}
	publisher := newTestPublisher(t, feed, "chat")
	skewed := now.Add(-time.Hour)
	publisher.Observe("br_runner", status(msg.SessionRunning, msg.ReasonTurnStarted, skewed))
	publisher.Observe("br_runner", status(msg.SessionIdle, msg.ReasonTurnComplete, skewed.Add(time.Minute)))
	if messages := waitForMessages(t, feed, 1); len(messages) != 1 {
		t.Fatalf("handed over %+v; want the idle", messages)
	}
}

func TestOneShotCallsAreNotHandedOver(t *testing.T) {
	feed := &recordingFeed{}
	publisher := newTestPublisher(t, feed, "oneshot")
	publisher.Observe("br_oneshot", status(msg.SessionIdle, msg.ReasonTurnComplete, now))
	if messages := waitForMessages(t, feed, 0); len(messages) != 0 {
		t.Fatalf("handed over %+v", messages)
	}
}

// A feed that refuses once is asked again.
func TestAFeedThatRefusesIsAskedAgain(t *testing.T) {
	feed := &recordingFeed{failures: 1}
	publisher := newTestPublisher(t, feed, "chat")
	publisher.Observe("br_1", status(msg.SessionCompleted, msg.ReasonMarkDoneUser, now))
	if messages := waitForMessages(t, feed, 1); len(messages) != 1 || messages[0].State != "completed" {
		t.Fatalf("handed over %+v", messages)
	}
}

// A session that ended and is resumed stops again.
func TestAResumedSessionStopsAgain(t *testing.T) {
	feed := &recordingFeed{}
	publisher := newTestPublisher(t, feed, "chat")
	publisher.Observe("br_1", status(msg.SessionCompleted, msg.ReasonMarkDoneUser, now.Add(-time.Minute)))
	publisher.Observe("br_1", status(msg.SessionRunning, msg.ReasonTurnStarted, now.Add(-30*time.Second)))
	publisher.Observe("br_1", status(msg.SessionIdle, msg.ReasonTurnComplete, now))
	messages := waitForMessages(t, feed, 2)
	if len(messages) != 2 || messages[0].State != "completed" || messages[1].State != "idle" {
		t.Fatalf("handed over %+v", messages)
	}
}

// A delegate's stop names the session at the top of its tree and where that
// one came from, so a reader can tell work the scheduler started from a
// person's.
func TestADelegatesStopNamesItsRoot(t *testing.T) {
	feed := &recordingFeed{}
	acceptRetryDelay = time.Millisecond
	sessions := map[string]*msg.ManagedSession{
		"br_job":      {SessionID: "br_job", Purpose: "chat", Origin: "scheduler", Harness: msg.HarnessClaudeCode},
		"br_delegate": {SessionID: "br_delegate", Purpose: "chat", Origin: "bridge-agent", Harness: msg.HarnessCodex, ManagerSessionID: "br_job", RootSessionID: "br_job"},
	}
	publisher := New(Dependencies{
		ReadSession: func(sessionID string) (*msg.ManagedSession, error) {
			session, found := sessions[sessionID]
			if !found {
				return nil, errors.New("no session " + sessionID)
			}
			return session, nil
		},
		Accept: feed.accept,
		Now:    func() time.Time { return now },
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go publisher.Run(ctx)

	publisher.Observe("br_delegate", status(msg.SessionModelGenerating, msg.ReasonTurnStarted, now.Add(-time.Second)))
	publisher.Observe("br_delegate", status(msg.SessionIdle, msg.ReasonTurnComplete, now))
	messages := waitForMessages(t, feed, 1)
	if len(messages) != 1 {
		t.Fatalf("handed over %d messages, want 1: %+v", len(messages), messages)
	}
	got := messages[0]
	if got.SessionID != "br_delegate" || got.ManagerSessionID != "br_job" || got.RootSessionID != "br_job" || got.RootOrigin != "scheduler" || got.Origin != "bridge-agent" || got.Harness != string(msg.HarnessCodex) {
		t.Errorf("message = %+v", got)
	}
}

// A root that cannot be read stops the message rather than sending one that
// names no root: a reader would take the stop for a session nobody manages.
func TestAStopWhoseRootCannotBeReadIsNotHandedOver(t *testing.T) {
	feed := &recordingFeed{}
	publisher := New(Dependencies{
		ReadSession: func(sessionID string) (*msg.ManagedSession, error) {
			if sessionID == "br_delegate" {
				return &msg.ManagedSession{SessionID: "br_delegate", Purpose: "chat", RootSessionID: "br_gone"}, nil
			}
			return nil, errors.New("no session " + sessionID)
		},
		Accept: feed.accept,
		Now:    func() time.Time { return now },
	})
	err := publisher.publish(context.Background(), stop{sessionID: "br_delegate", status: status(msg.SessionIdle, msg.ReasonTurnComplete, now)})
	if err == nil || len(feed.handedOver()) != 0 {
		t.Errorf("publish = %v, handed over %d; want an error and nothing", err, len(feed.handedOver()))
	}
}

// Moving a chat to another harness ends no work, so nobody waiting for it is
// told; the next turn's end is a stop as always.
func TestAHandoffIsNotAStop(t *testing.T) {
	feed := &recordingFeed{}
	publisher := newTestPublisher(t, feed, "chat")
	publisher.Observe("br_1", status(msg.SessionIdle, msg.ReasonHandedOff, now.Add(-time.Minute)))
	publisher.Observe("br_1", status(msg.SessionRunning, msg.ReasonTurnStarted, now.Add(-30*time.Second)))
	publisher.Observe("br_1", status(msg.SessionIdle, msg.ReasonTurnComplete, now))
	if messages := waitForMessages(t, feed, 1); len(messages) != 1 || messages[0].Reason != "turn_complete" {
		t.Fatalf("handed over %+v; want only the turn's end", messages)
	}
}

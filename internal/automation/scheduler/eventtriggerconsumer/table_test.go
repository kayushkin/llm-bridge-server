package eventtriggerconsumer

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/cron"
	"github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/db"
	"github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/db/dbtest"
	"github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/eventtriggers"
	"github.com/kayushkin/llm-bridge-server/internal/incomingmessages"
	"github.com/kayushkin/llm-bridge-server/postgresstorage"
	"github.com/kayushkin/llm-bridge-server/postgresstorage/postgrestest"
)

// lockedStarter is a starter the reader's goroutines may share: busyFor
// answers busy that many times for a job before it starts it.
type lockedStarter struct {
	mu      sync.Mutex
	busyFor map[int64]int
	started []string
	nextRun int64
}

func (s *lockedStarter) StartTriggeredRun(jobID int64, message eventtriggers.Message) (cron.TriggeredRunOutcome, int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.busyFor[jobID] > 0 {
		s.busyFor[jobID]--
		return cron.TriggeredRunJobBusy, 0, nil
	}
	s.started = append(s.started, message.IdempotencyKey())
	s.nextRun++
	return cron.TriggeredRunStarted, s.nextRun, nil
}

func (s *lockedStarter) startedSoFar() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.started...)
}

func acceptChatMessage(t *testing.T, feed *incomingmessages.Feed, eventID, platform string) {
	t.Helper()
	body, _ := json.Marshal(incomingmessages.ChatMessageReceived{EventID: eventID, Platform: platform, Body: "hi"})
	if _, err := feed.Accept(context.Background(), incomingmessages.ChatMessageReceivedKind, body, ""); err != nil {
		t.Fatal(err)
	}
}

func waitForStarts(t *testing.T, starter *lockedStarter, want int) []string {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		started := starter.startedSoFar()
		if len(started) >= want {
			return started
		}
		if time.Now().After(deadline) {
			t.Fatalf("started %v; want %d runs", started, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A message accepted into the incoming_messages table starts the job whose
// trigger it matches; one the job could not take yet starts it once the job
// is free; and after a restart the reader goes on from its saved position.
func TestAnEventTriggerFiresFromTheTable(t *testing.T) {
	store, _ := dbtest.NewStoreAndPool(t)
	module, err := incomingmessages.Module()
	if err != nil {
		t.Fatal(err)
	}
	feed := incomingmessages.New(postgrestest.NewDatabase(t, module).Open(module, postgresstorage.ScanTimestampsInUTC))
	listening, stopListening := context.WithCancel(context.Background())
	defer stopListening()
	go feed.Listen(listening)

	job, err := store.CreateJobFull(db.Job{Name: "answer on discord", Type: "agent", Agent: "claude-code", Prompt: "{{.body}}", Enabled: true,
		EventTrigger: &eventtriggers.Trigger{MessageKind: incomingmessages.ChatMessageReceivedKind,
			Conditions: []eventtriggers.Condition{{Field: "platform", Equals: json.RawMessage(`"discord"`)}}}})
	if err != nil {
		t.Fatal(err)
	}
	// Accepted before the reader ever ran: the first start begins after it.
	acceptChatMessage(t, feed, "$before", "discord")

	starter := &lockedStarter{busyFor: map[int64]int{job.ID: 1}}
	now := time.Now()
	clock := &sync.Mutex{}
	consumer := &Consumer{Store: store, Starter: starter, Now: func() time.Time {
		clock.Lock()
		defer clock.Unlock()
		return now
	}}
	reading, stopReading := context.WithCancel(context.Background())
	if err := consumer.Start(reading, feed); err != nil {
		t.Fatal(err)
	}
	acceptChatMessage(t, feed, "$telegram", "telegram")
	acceptChatMessage(t, feed, "$busy-then-free", "discord")
	acceptChatMessage(t, feed, "$second", "discord")
	if started := waitForStarts(t, starter, 1); started[0] != "$second" {
		t.Fatalf("started %v; want $second first, while the job was busy for $busy-then-free", started)
	}
	// The busy message waits RetryDelay; move the clock past it.
	clock.Lock()
	now = now.Add(RetryDelay + time.Second)
	clock.Unlock()
	if started := waitForStarts(t, starter, 2); started[1] != "$busy-then-free" {
		t.Fatalf("started %v; want $busy-then-free once the job was free", started)
	}
	stopReading()

	position, saved, err := store.EventTriggerReaderPosition(incomingmessages.ChatMessageReceivedKind)
	if err != nil || !saved || position != 4 {
		t.Fatalf("saved position %d, %v, %v; want 4", position, saved, err)
	}
	acceptChatMessage(t, feed, "$while-stopped", "discord")
	resumed, stopResumed := context.WithCancel(context.Background())
	defer stopResumed()
	if err := consumer.Start(resumed, feed); err != nil {
		t.Fatal(err)
	}
	started := waitForStarts(t, starter, 3)
	time.Sleep(200 * time.Millisecond)
	if started = starter.startedSoFar(); len(started) != 3 || started[2] != "$while-stopped" {
		t.Fatalf("after the restart started %v; want only $while-stopped more", started)
	}
	for _, key := range []string{"$second", "$busy-then-free", "$while-stopped"} {
		if delivered, err := store.EventTriggerDelivered(job.ID, key); err != nil || !delivered {
			t.Errorf("%s not recorded as delivered: %v %v", key, delivered, err)
		}
	}
}

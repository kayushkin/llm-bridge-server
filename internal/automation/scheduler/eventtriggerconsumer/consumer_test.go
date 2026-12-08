package eventtriggerconsumer

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/cron"
	"github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/db"
	"github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/eventtriggers"
	"github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/executor"
	"github.com/kayushkin/llm-bridge-server/internal/incomingmessages"
)

type fakeStore struct {
	jobs      []db.Job
	listErr   error
	delivered map[int64]map[string]int64
}

func (s *fakeStore) ListJobs() ([]db.Job, error) { return s.jobs, s.listErr }
func (s *fakeStore) EventTriggerDelivered(jobID int64, key string) (bool, error) {
	_, found := s.delivered[jobID][key]
	return found, nil
}
func (s *fakeStore) RecordEventTriggerDelivery(jobID int64, key string, runID int64) error {
	if s.delivered[jobID] == nil {
		s.delivered[jobID] = map[string]int64{}
	}
	s.delivered[jobID][key] = runID
	return nil
}

func (s *fakeStore) EventTriggerReaderPosition(string) (int64, bool, error) { return 0, false, nil }
func (s *fakeStore) SetEventTriggerReaderPosition(string, int64) error      { return nil }
func (s *fakeStore) ScheduleEventTriggerRetry(string, int64, time.Time) error {
	return nil
}
func (s *fakeStore) DueEventTriggerRetries(string, time.Time) ([]db.EventTriggerRetry, error) {
	return nil, nil
}
func (s *fakeStore) RemoveEventTriggerRetry(string, int64) error { return nil }

type fakeStarter struct {
	outcomes map[int64]cron.TriggeredRunOutcome
	err      error
	started  []int64
	nextRun  int64
}

func (s *fakeStarter) StartTriggeredRun(jobID int64, message eventtriggers.Message) (cron.TriggeredRunOutcome, int64, error) {
	if s.err != nil {
		return 0, 0, s.err
	}
	outcome := s.outcomes[jobID]
	if outcome != cron.TriggeredRunStarted {
		return outcome, 0, nil
	}
	s.started = append(s.started, jobID)
	s.nextRun++
	return outcome, s.nextRun, nil
}

func chatMessageKind(t *testing.T) eventtriggers.MessageKind {
	subject, known := eventtriggers.FindMessageKind(incomingmessages.ChatMessageReceivedKind)
	if !known {
		t.Fatal("chat_message_received unknown")
	}
	return subject
}

func directMessage(t *testing.T, eventID, platform string) []byte {
	data, err := json.Marshal(incomingmessages.ChatMessageReceived{EventID: eventID, Platform: platform, IsDirectMessage: true, Body: "hi"})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func triggeredJob(id int64, platform string) db.Job {
	return db.Job{ID: id, Name: "j", Type: "agent", Enabled: true, Prompt: "{{.body}}", EventTrigger: &eventtriggers.Trigger{
		MessageKind: incomingmessages.ChatMessageReceivedKind,
		Conditions:  []eventtriggers.Condition{{Field: "platform", Equals: json.RawMessage(`"` + platform + `"`)}},
	}}
}

func newConsumer(jobs ...db.Job) (*Consumer, *fakeStore, *fakeStarter) {
	store := &fakeStore{jobs: jobs, delivered: map[int64]map[string]int64{}}
	starter := &fakeStarter{outcomes: map[int64]cron.TriggeredRunOutcome{}}
	return &Consumer{Store: store, Starter: starter}, store, starter
}

func TestAMessageStartsOnlyTheJobsItMatches(t *testing.T) {
	disabled := triggeredJob(3, "discord")
	disabled.Enabled = false
	scheduled := db.Job{ID: 4, Name: "cron", Type: "agent", Enabled: true, Schedule: "* * * * *"}
	consumer, store, starter := newConsumer(triggeredJob(1, "discord"), triggeredJob(2, "telegram"), disabled, scheduled)

	if got := consumer.Handle(chatMessageKind(t), directMessage(t, "$a", "discord")); got != Done {
		t.Fatalf("disposition = %v, want Done", got)
	}
	if len(starter.started) != 1 || starter.started[0] != 1 {
		t.Fatalf("started %v, want only job 1", starter.started)
	}
	if store.delivered[1]["$a"] != 1 {
		t.Fatalf("delivery of $a to job 1 not recorded: %v", store.delivered)
	}
}

func TestARedeliveredMessageStartsNothingTwice(t *testing.T) {
	consumer, _, starter := newConsumer(triggeredJob(1, "discord"))
	consumer.Handle(chatMessageKind(t), directMessage(t, "$a", "discord"))
	consumer.Handle(chatMessageKind(t), directMessage(t, "$a", "discord"))
	if len(starter.started) != 1 {
		t.Fatalf("started %v, want one run", starter.started)
	}
}

// A busy job asks for the message again; the job that did start is recorded,
// so the redelivery starts only the busy one.
func TestABusyJobAsksForTheMessageAgain(t *testing.T) {
	consumer, _, starter := newConsumer(triggeredJob(1, "discord"), triggeredJob(2, "discord"))
	starter.outcomes[2] = cron.TriggeredRunJobBusy
	if got := consumer.Handle(chatMessageKind(t), directMessage(t, "$a", "discord")); got != Redeliver {
		t.Fatalf("disposition = %v, want Redeliver", got)
	}
	starter.outcomes[2] = cron.TriggeredRunStarted
	if got := consumer.Handle(chatMessageKind(t), directMessage(t, "$a", "discord")); got != Done {
		t.Fatalf("second disposition = %v, want Done", got)
	}
	if len(starter.started) != 2 || starter.started[0] != 1 || starter.started[1] != 2 {
		t.Fatalf("started %v, want job 1 then job 2", starter.started)
	}
}

func TestAJobThatCannotRunAnyMoreDropsTheMessage(t *testing.T) {
	consumer, _, starter := newConsumer(triggeredJob(1, "discord"))
	starter.outcomes[1] = cron.TriggeredRunNotRunnable
	if got := consumer.Handle(chatMessageKind(t), directMessage(t, "$a", "discord")); got != Done {
		t.Fatalf("disposition = %v, want Done", got)
	}
}

func TestFailuresAskForTheMessageAgain(t *testing.T) {
	consumer, store, _ := newConsumer(triggeredJob(1, "discord"))
	store.listErr = errors.New("database is locked")
	if got := consumer.Handle(chatMessageKind(t), directMessage(t, "$a", "discord")); got != Redeliver {
		t.Fatalf("list failure: disposition = %v, want Redeliver", got)
	}
	consumer, _, starter := newConsumer(triggeredJob(1, "discord"))
	starter.err = errors.New("create run: disk full")
	if got := consumer.Handle(chatMessageKind(t), directMessage(t, "$a", "discord")); got != Redeliver {
		t.Fatalf("start failure: disposition = %v, want Redeliver", got)
	}
}

func TestAnUndecodableMessageIsDiscarded(t *testing.T) {
	consumer, _, _ := newConsumer(triggeredJob(1, "discord"))
	if got := consumer.Handle(chatMessageKind(t), []byte(`{"is_direct_message":"yes"}`)); got != Discard {
		t.Fatalf("disposition = %v, want Discard", got)
	}
}

func messageKind(t *testing.T, name string) eventtriggers.MessageKind {
	kind, known := eventtriggers.FindMessageKind(name)
	if !known {
		t.Fatalf("%s unknown", name)
	}
	return kind
}

func encoded(t *testing.T, message any) []byte {
	data, err := json.Marshal(message)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// A job that follows another job's runs is started by them, and never by
// its own: one that named itself would start itself for ever.
func TestAJobIsNotStartedByItsOwnRun(t *testing.T) {
	follows := func(id, jobID int64) db.Job {
		return db.Job{ID: id, Name: "follower", Type: "shell", Enabled: true, Command: "true", EventTrigger: &eventtriggers.Trigger{
			MessageKind: incomingmessages.SchedulerRunFinishedKind,
			Conditions:  []eventtriggers.Condition{{Field: "job_id", Equals: json.RawMessage(fmt.Sprint(jobID))}},
		}}
	}
	consumer, _, starter := newConsumer(follows(7, 3), follows(8, 8))
	kind := messageKind(t, incomingmessages.SchedulerRunFinishedKind)
	consumer.Handle(kind, encoded(t, incomingmessages.SchedulerRunFinished{RunID: 100, JobID: 3, Status: "success"}))
	consumer.Handle(kind, encoded(t, incomingmessages.SchedulerRunFinished{RunID: 101, JobID: 8, Status: "success"}))
	if len(starter.started) != 1 || starter.started[0] != 7 {
		t.Fatalf("started %v, want only job 7, by job 3's run", starter.started)
	}
}

// A job that follows session stops is not started by the stop of a session an
// agent job started, nor of one under it.
func TestSessionsTheSchedulerStartedStartNoJob(t *testing.T) {
	everyStop := db.Job{ID: 5, Name: "leftover check", Type: "shell", Enabled: true, Command: "true", EventTrigger: &eventtriggers.Trigger{MessageKind: incomingmessages.SessionStoppedWorkingKind}}
	consumer, _, starter := newConsumer(everyStop)
	kind := messageKind(t, incomingmessages.SessionStoppedWorkingKind)
	stop := func(statusID, origin, rootOrigin string) []byte {
		return encoded(t, incomingmessages.SessionStoppedWorking{StatusID: statusID, SessionID: statusID, State: "completed", Origin: origin, RootOrigin: rootOrigin})
	}
	consumer.Handle(kind, stop("br_job", executor.AgentSessionOrigin, executor.AgentSessionOrigin))
	consumer.Handle(kind, stop("br_delegate", "bridge-agent", executor.AgentSessionOrigin))
	consumer.Handle(kind, stop("br_chat", "frontend", "frontend"))
	if len(starter.started) != 1 {
		t.Fatalf("started %v, want one run, for the chat", starter.started)
	}
}

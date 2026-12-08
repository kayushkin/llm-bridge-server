// Package eventtriggerconsumer reads the kinds of incoming message jobs can be
// triggered by, from the incoming_messages module, and starts a run of every
// job whose event_trigger a message matches. It keeps its own position for
// each kind in the scheduler module.
package eventtriggerconsumer

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/cron"
	"github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/db"
	"github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/eventtriggers"
	"github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/executor"
	"github.com/kayushkin/llm-bridge-server/internal/incomingmessages"
)

// RetryDelay is how long a message waits before it is handled again, when a
// job it matched was still running or the database could not be read.
const RetryDelay = 30 * time.Second

// Store is what the consumer reads and writes in the scheduler's database.
type Store interface {
	ListJobs() ([]db.Job, error)
	EventTriggerDelivered(jobID int64, idempotencyKey string) (bool, error)
	RecordEventTriggerDelivery(jobID int64, idempotencyKey string, runID int64) error
	EventTriggerReaderPosition(messageKind string) (int64, bool, error)
	SetEventTriggerReaderPosition(messageKind string, position int64) error
	ScheduleEventTriggerRetry(messageKind string, position int64, nextAttemptAt time.Time) error
	DueEventTriggerRetries(messageKind string, now time.Time) ([]db.EventTriggerRetry, error)
	RemoveEventTriggerRetry(messageKind string, position int64) error
}

// RunStarter starts one run for one message; cron.Scheduler is one.
type RunStarter interface {
	StartTriggeredRun(jobID int64, message eventtriggers.Message) (cron.TriggeredRunOutcome, int64, error)
}

// Disposition is what becomes of a message once it is handled.
type Disposition int

const (
	// Done: every matching job ran or will never run for it.
	Done Disposition = iota
	// Redeliver: a matching job is still running, or the database failed;
	// handle the message again after RetryDelay. Jobs it already started
	// are recorded, so the next try does not start them twice.
	Redeliver
	// Discard: the message does not decode, and no later try will.
	Discard
)

// Consumer matches messages against triggered jobs.
type Consumer struct {
	Store   Store
	Starter RunStarter
	// Now is the clock; nil is the system clock.
	Now func() time.Time
}

// Handle decides what one message starts and what becomes of it.
func (c *Consumer) Handle(kind eventtriggers.MessageKind, data []byte) Disposition {
	message, err := eventtriggers.DecodeMessage(kind, data)
	if err != nil {
		log.Printf("event triggers: discarding a %s message: %v", kind.Name, err)
		return Discard
	}
	jobs, err := c.Store.ListJobs()
	if err != nil {
		log.Printf("event triggers: %s message %s: list jobs: %v", kind.Name, message.IdempotencyKey(), err)
		return Redeliver
	}
	key := message.IdempotencyKey()
	disposition := Done
	for _, job := range jobs {
		if !job.Enabled || job.EventTrigger == nil || job.EventTrigger.MessageKind != kind.Name || comesOfSchedulerWork(job, message.Value()) {
			continue
		}
		matched, err := eventtriggers.Matches(*job.EventTrigger, message)
		if err != nil {
			// Validate refuses such a trigger when it is saved; one that got
			// through anyway must not stop the other jobs.
			log.Printf("event triggers: job %d (%s): %v", job.ID, job.Name, err)
			continue
		}
		if !matched {
			continue
		}
		delivered, err := c.Store.EventTriggerDelivered(job.ID, key)
		if err != nil {
			log.Printf("event triggers: job %d (%s), message %s: %v", job.ID, job.Name, key, err)
			disposition = Redeliver
			continue
		}
		if delivered {
			continue
		}
		outcome, runID, err := c.Starter.StartTriggeredRun(job.ID, message)
		if errors.Is(err, cron.ErrRunsSwitchedOff) {
			// Dropped for this job, as a cron tick is while runs are off:
			// switching runs on again must not start a backlog.
			log.Printf("event triggers: job %d (%s), message %s: not run: %v", job.ID, job.Name, key, err)
			continue
		}
		if err != nil {
			log.Printf("event triggers: job %d (%s), message %s: %v", job.ID, job.Name, key, err)
			disposition = Redeliver
			continue
		}
		switch outcome {
		case cron.TriggeredRunJobBusy:
			disposition = Redeliver
		case cron.TriggeredRunStarted:
			if err := c.Store.RecordEventTriggerDelivery(job.ID, key, runID); err != nil {
				// The run is going. Unrecorded, a redelivery of this message
				// would start the job again, and nothing else would say why.
				log.Printf("event triggers: job %d (%s) run %d for message %s started but was not recorded: %v", job.ID, job.Name, runID, key, err)
			}
		}
	}
	return disposition
}

// comesOfSchedulerWork reports whether a message comes of work the scheduler
// started, so that it must not start the job: the job's own run finishing, or
// a session stopping in a tree any agent job started. Either would let one run
// start the next for ever — an agent job that follows session stops would
// follow its own sessions, and two such jobs each other's.
//
// It cannot see a session a job's command started some other way (ask,
// bridge-agent): a job that does that and follows session stops needs a
// condition that leaves those sessions out.
func comesOfSchedulerWork(job db.Job, message any) bool {
	switch message := message.(type) {
	case incomingmessages.SchedulerRunFinished:
		return message.JobID == job.ID
	case incomingmessages.SessionStoppedWorking:
		return message.Origin == executor.AgentSessionOrigin || message.RootOrigin == executor.AgentSessionOrigin
	}
	return false
}

// IncomingMessages is the part of the incoming_messages module the consumer
// reads.
type IncomingMessages interface {
	LastPosition(ctx context.Context, kind string) (int64, error)
	Get(ctx context.Context, position int64) (incomingmessages.Message, error)
	Follow(ctx context.Context, follower incomingmessages.Follower, position int64)
}

// How the consumer reads.
const (
	readBatchSize     = 100
	readSweepInterval = 30 * time.Second
	// retrySweepInterval is how often due retries are looked for.
	retrySweepInterval = 5 * time.Second
)

// Start reads every kind in eventtriggers.MessageKinds after the reader's
// saved position, and the messages waiting to be tried again, until ctx
// ends. The first time, with no saved position, a kind's reader starts after
// the newest message, so turning event triggers on does not replay what came
// before. An error is a position that could not be read or saved; nothing
// has started then.
func (c *Consumer) Start(ctx context.Context, feed IncomingMessages) error {
	for _, kind := range eventtriggers.MessageKinds {
		position, saved, err := c.Store.EventTriggerReaderPosition(kind.Name)
		if err != nil {
			return err
		}
		if !saved {
			if position, err = feed.LastPosition(ctx, kind.Name); err != nil {
				return err
			}
			if err := c.Store.SetEventTriggerReaderPosition(kind.Name, position); err != nil {
				return err
			}
		}
		log.Printf("event triggers: reading %s messages after position %d", kind.Name, position)
		kind := kind
		go feed.Follow(ctx, incomingmessages.Follower{
			Name:          "scheduler event triggers",
			Kind:          kind.Name,
			BatchSize:     readBatchSize,
			SweepInterval: readSweepInterval,
			RetryDelay:    RetryDelay,
			Handle: func(ctx context.Context, messages []incomingmessages.Message) error {
				return c.HandleBatch(kind, messages)
			},
		}, position)
		go c.retryDueMessages(ctx, feed, kind)
	}
	return nil
}

// HandleBatch handles each message, schedules again the ones a job could not
// take yet, and saves the reader's position at the last one. An error leaves
// the position where it was, and the batch comes again: a message already
// started a job is recorded, so it starts nothing the second time.
func (c *Consumer) HandleBatch(kind eventtriggers.MessageKind, messages []incomingmessages.Message) error {
	for _, message := range messages {
		if c.Handle(kind, message.Body) == Redeliver {
			if err := c.Store.ScheduleEventTriggerRetry(kind.Name, message.Position, c.now().Add(RetryDelay)); err != nil {
				return err
			}
		}
	}
	return c.Store.SetEventTriggerReaderPosition(kind.Name, messages[len(messages)-1].Position)
}

// RetryDue handles once more each message of kind due to be tried again.
func (c *Consumer) RetryDue(ctx context.Context, feed IncomingMessages, kind eventtriggers.MessageKind) error {
	retries, err := c.Store.DueEventTriggerRetries(kind.Name, c.now())
	if err != nil {
		return err
	}
	for _, retry := range retries {
		message, err := feed.Get(ctx, retry.Position)
		if err != nil {
			return fmt.Errorf("reading %s message %d to try again: %w", kind.Name, retry.Position, err)
		}
		if c.Handle(kind, message.Body) == Redeliver {
			log.Printf("event triggers: %s message %s (position %d) still waits on a job, after %d tries; trying again in %s", kind.Name, message.SourceMessageID, message.Position, retry.Attempts, RetryDelay)
			if err := c.Store.ScheduleEventTriggerRetry(kind.Name, retry.Position, c.now().Add(RetryDelay)); err != nil {
				return err
			}
			continue
		}
		if err := c.Store.RemoveEventTriggerRetry(kind.Name, retry.Position); err != nil {
			return err
		}
	}
	return nil
}

func (c *Consumer) retryDueMessages(ctx context.Context, feed IncomingMessages, kind eventtriggers.MessageKind) {
	ticker := time.NewTicker(retrySweepInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		if err := c.RetryDue(ctx, feed, kind); err != nil && ctx.Err() == nil {
			log.Printf("event triggers: ERROR: trying %s messages again: %v", kind.Name, err)
		}
	}
}

func (c *Consumer) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now().UTC()
}

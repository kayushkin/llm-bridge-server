package cron

import (
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/db"
	"github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/eventtriggers"
	"github.com/kayushkin/llm-bridge-server/internal/incomingmessages"
)

// A job's next run is the first time its cron line names after now, in the
// zone the scheduler fires it in, and after any hold, since a tick inside a
// hold is skipped.
func TestNextRunAtFollowsTheCronLineAndSkipsAHold(t *testing.T) {
	s := New(nil)
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.Local)
	job := db.Job{Name: "dump", Schedule: "30 3 * * *", Type: "shell", Enabled: true}

	next, scheduled := s.NextRunAt(job, now)
	want := time.Date(2026, 12, 8, 3, 30, 0, 0, time.Local).UTC()
	if !scheduled || !next.Equal(want) || next.Location() != time.UTC {
		t.Fatalf("got %v %v, want %v in UTC", next, scheduled, want)
	}

	holdUntil := time.Date(2026, 12, 9, 4, 0, 0, 0, time.Local)
	job.HoldUntil = &holdUntil
	next, scheduled = s.NextRunAt(job, now)
	want = time.Date(2026, 12, 10, 3, 30, 0, 0, time.Local).UTC()
	if !scheduled || !next.Equal(want) {
		t.Fatalf("on hold: got %v %v, want %v", next, scheduled, want)
	}
}

// Nothing starts these on a schedule, so none has a next run.
func TestNextRunAtIsNoneWhenNothingStartsTheJobOnASchedule(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	running := New(nil)
	switchedOff := New(nil)
	switchedOff.SwitchRunsOff("another process runs the jobs")
	trigger := &eventtriggers.Trigger{MessageKind: incomingmessages.ChatMessageReceivedKind}

	cases := []struct {
		name      string
		scheduler *Scheduler
		job       db.Job
	}{
		{"switched off", running, db.Job{Schedule: "* * * * *", Enabled: false}},
		{"event trigger", running, db.Job{EventTrigger: trigger, Enabled: true}},
		{"schedule does not parse", running, db.Job{Schedule: "every tuesday", Enabled: true}},
		{"runs switched off here", switchedOff, db.Job{Schedule: "* * * * *", Enabled: true}},
	}
	for _, c := range cases {
		if next, scheduled := c.scheduler.NextRunAt(c.job, now); scheduled {
			t.Errorf("%s: got a next run at %v", c.name, next)
		}
	}
}

package cron

import (
	"github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/db/dbtest"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/db"
	"github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/executor"
	"github.com/kayushkin/llm-bridge-server/internal/incomingmessages"
)

func testStore(t *testing.T) *db.Store {
	t.Helper()
	s := dbtest.NewStore(t)
	return s
}

func TestRunJobNow(t *testing.T) {
	store := testStore(t)
	called := false
	sched := NewWithExecutor(store, func(cmd string, timeout time.Duration) executor.Result {
		called = true
		return executor.Result{Status: "success", Output: "mock output"}
	})

	job, err := store.CreateJob("test", "* * * * *", "echo hi")
	if err != nil {
		t.Fatal(err)
	}

	run, err := sched.RunJobNow(job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !called {
		t.Fatal("executor not called")
	}
	if run.Status != "success" || run.Output != "mock output" {
		t.Fatalf("unexpected run: %+v", run)
	}
}

func TestRunJobNowNotFound(t *testing.T) {
	store := testStore(t)
	sched := New(store)
	_, err := sched.RunJobNow(999)
	if err == nil {
		t.Fatal("expected error for nonexistent job")
	}
}

func TestDisabledJobsNotScheduled(t *testing.T) {
	store := testStore(t)
	callCount := 0
	sched := NewWithExecutor(store, func(cmd string, timeout time.Duration) executor.Result {
		callCount++
		return executor.Result{Status: "success", Output: ""}
	})

	job, _ := store.CreateJob("disabled", "* * * * *", "echo")
	disabled := false
	store.UpdateJob(job.ID, db.JobPatch{Enabled: &disabled})

	if err := sched.Start(); err != nil {
		t.Fatal(err)
	}
	defer sched.Stop()

	// The disabled job should not have been added to cron
	// 1 entry = the hold-clearing periodic task; the disabled job should NOT be added
	entries := sched.cron.Entries()
	if len(entries) != 1 {
		t.Fatalf("expected 1 cron entry (hold-clearer only) for disabled job, got %d", len(entries))
	}
}

func TestReloadPicksUpChanges(t *testing.T) {
	store := testStore(t)
	sched := New(store)

	if err := sched.Start(); err != nil {
		t.Fatal(err)
	}

	// Initially 1 entry (hold-clearer only)
	if len(sched.cron.Entries()) != 1 {
		t.Fatalf("expected 1 entry (hold-clearer), got %d", len(sched.cron.Entries()))
	}

	store.CreateJob("new", "* * * * *", "echo")
	sched.Reload()

	if len(sched.cron.Entries()) != 2 {
		t.Fatalf("expected 2 entries after reload (job + hold-clearer), got %d", len(sched.cron.Entries()))
	}

	sched.Stop()
}

func TestInvalidScheduleLogsWarning(t *testing.T) {
	store := testStore(t)
	// Manually insert a job with bad schedule via SQL
	store.CreateJob("bad", "not-a-cron-expr", "echo")

	sched := New(store)
	// Start should not fail, just log warning
	if err := sched.Start(); err != nil {
		t.Fatal(err)
	}
	sched.Stop()

	// The bad job should not appear; only the hold-clearer entry
	if len(sched.cron.Entries()) != 1 {
		t.Fatalf("expected 1 entry (hold-clearer only) for invalid schedule, got %d", len(sched.cron.Entries()))
	}
}

// TestAJobCreatedDisabledIsNeverScheduled — the point of being able to create
// a job in the off position. TestDisabledJobsNotScheduled above reaches the
// same end state by create-then-PATCH, which leaves the job armed in between;
// on a "* * * * *" schedule that window is long enough to fire. This asserts
// the job is never added to cron at all, so there is no window.
func TestAJobCreatedDisabledIsNeverScheduled(t *testing.T) {
	store := testStore(t)
	ran := 0
	sched := NewWithExecutor(store, func(string, time.Duration) executor.Result {
		ran++
		return executor.Result{Status: "success"}
	})

	if _, err := store.CreateJobFull(db.Job{
		Name: "born-off", Schedule: "* * * * *", Command: "echo",
		Type: "shell", Enabled: false,
	}); err != nil {
		t.Fatal(err)
	}

	if err := sched.Start(); err != nil {
		t.Fatal(err)
	}
	defer sched.Stop()

	// 1 entry = the hold-clearing periodic task, and nothing else.
	if got := len(sched.cron.Entries()); got != 1 {
		t.Fatalf("cron has %d entries, want 1 (the hold-clearer alone)", got)
	}
}

// The run-finished observer is told of a run once its finish is recorded,
// with the finish time the store holds.
func TestTheObserverIsToldOfAFinishedRun(t *testing.T) {
	store := testStore(t)
	sched := NewWithExecutor(store, func(string, time.Duration) executor.Result {
		return executor.Result{Status: "error", Output: "exit status 1"}
	})
	var told []incomingmessages.SchedulerRunFinished
	sched.SetRunFinishedObserver(func(run incomingmessages.SchedulerRunFinished) { told = append(told, run) })
	job, err := store.CreateJob("backup", "* * * * *", "false")
	if err != nil {
		t.Fatal(err)
	}
	run, err := sched.RunJobNow(job.ID)
	if err != nil {
		t.Fatal(err)
	}
	runs, err := store.ListRuns(job.ID, 1)
	if err != nil || len(runs) != 1 || runs[0].FinishedAt == nil {
		t.Fatalf("runs %+v (%v)", runs, err)
	}
	if len(told) != 1 || told[0].RunID != run.ID || told[0].JobID != job.ID || told[0].JobName != "backup" || told[0].Status != "error" || !told[0].FinishedAt.Equal(*runs[0].FinishedAt) || !told[0].StartedAt.Equal(runs[0].StartedAt) {
		t.Fatalf("told %+v; stored %+v", told, runs[0])
	}
}

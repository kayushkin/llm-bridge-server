package cron

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/automation/backgroundwork"
	"github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/db"
	"github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/runstatus"
)

// scheduledTestTask is a scheduled task whose run is run.
func scheduledTestTask(key string, run func(ctx context.Context) (string, error)) backgroundwork.Task {
	return backgroundwork.Task{Key: key, Title: "Task " + key, Description: "A test task.", Group: backgroundwork.GroupUpkeep,
		Kind: backgroundwork.KindScheduled, DefaultSchedule: "0 4 * * *", DefaultEnabled: true,
		RecognizesCommand: func(command string) bool { return strings.Contains(command, "/"+key) }, Run: run}
}

func schedulerWithTasks(t *testing.T, store *db.Store, tasks ...backgroundwork.Task) *Scheduler {
	t.Helper()
	registry, err := backgroundwork.NewRegistry(tasks...)
	if err != nil {
		t.Fatal(err)
	}
	scheduler := New(store)
	scheduler.SetBuiltinTasks(registry)
	if err := scheduler.EnsureBuiltinJobs(); err != nil {
		t.Fatal(err)
	}
	return scheduler
}

func builtinJob(t *testing.T, store *db.Store, key string) db.Job {
	t.Helper()
	jobs, err := store.ListJobs()
	if err != nil {
		t.Fatal(err)
	}
	for _, job := range jobs {
		if job.BuiltinTask == key {
			return job
		}
	}
	t.Fatalf("no built-in job for %s", key)
	return db.Job{}
}

// finishedRun waits for the job's only run to finish and answers it.
func finishedRun(t *testing.T, store *db.Store, jobID int64) db.Run {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		runs, err := store.ListRuns(jobID, db.MaxRunsListed)
		if err != nil {
			t.Fatal(err)
		}
		if len(runs) == 1 && runs[0].Status != runstatus.Running {
			return runs[0]
		}
		if time.Now().After(deadline) {
			t.Fatalf("job %d's run did not finish: %+v", jobID, runs)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A built-in run records what the task's Run answered: its output on
// success, its error's text on failure, a panic as a failure, and a run that
// outlasts the job's timeout as timeout.
func TestABuiltinRunRecordsWhatItsTaskAnswered(t *testing.T) {
	for _, test := range []struct {
		name           string
		timeoutSeconds int
		run            func(ctx context.Context) (string, error)
		status         string
		output         string
	}{
		{"success", 0, func(context.Context) (string, error) { return `{"moved":3}`, nil }, runstatus.Success, `{"moved":3}`},
		{"error", 0, func(context.Context) (string, error) { return "", errors.New("POST /files/scan answered 500: broken") }, runstatus.Error, "POST /files/scan answered 500: broken"},
		{"panic", 0, func(context.Context) (string, error) { panic("the task fell over") }, runstatus.Error, "panic: the task fell over"},
		{"timeout", 1, func(ctx context.Context) (string, error) {
			<-ctx.Done()
			return "", ctx.Err()
		}, runstatus.Timeout, "timed out after 1s"},
	} {
		t.Run(test.name, func(t *testing.T) {
			store := testStore(t)
			scheduler := schedulerWithTasks(t, store, scheduledTestTask("prompt_file_scan", test.run))
			job := builtinJob(t, store, "prompt_file_scan")
			if test.timeoutSeconds > 0 {
				seconds := test.timeoutSeconds
				if err := store.UpdateJob(job.ID, db.JobPatch{TimeoutSecs: &seconds}); err != nil {
					t.Fatal(err)
				}
			}
			run, err := scheduler.RunJobNow(job.ID)
			if err != nil {
				t.Fatal(err)
			}
			if run == nil || run.Status != runstatus.Running {
				t.Fatalf("run now = %+v; want the run handed back while it runs", run)
			}
			finished := finishedRun(t, store, job.ID)
			if finished.Status != test.status || !strings.Contains(finished.Output, test.output) {
				t.Errorf("run = %s %q; want %s containing %q", finished.Status, finished.Output, test.status, test.output)
			}
		})
	}
}

// A built-in job whose task this server does not have fails its run, naming
// the task.
func TestABuiltinRunOfAnUnknownTaskFails(t *testing.T) {
	store := testStore(t)
	schedulerWithTasks(t, store, scheduledTestTask("prompt_file_scan", func(context.Context) (string, error) { return "", nil }))
	job := builtinJob(t, store, "prompt_file_scan")
	registry, err := backgroundwork.NewRegistry(scheduledTestTask("session_review", func(context.Context) (string, error) { return "", nil }))
	if err != nil {
		t.Fatal(err)
	}
	other := New(store)
	other.SetBuiltinTasks(registry)
	if _, err := other.RunJobNow(job.ID); err != nil {
		t.Fatal(err)
	}
	if finished := finishedRun(t, store, job.ID); finished.Status != runstatus.Error || !strings.Contains(finished.Output, `"prompt_file_scan"`) {
		t.Errorf("run = %s %q; want an error naming the task", finished.Status, finished.Output)
	}
}

// The runs switch is read each time a job would start: run now is refused
// while it answers false and allowed once it answers true, and a job has no
// next run while runs are off.
func TestTheRunsSwitchIsReadAtEveryRun(t *testing.T) {
	store := testStore(t)
	var runs atomic.Int32
	scheduler := schedulerWithTasks(t, store, scheduledTestTask("prompt_file_scan", func(context.Context) (string, error) {
		runs.Add(1)
		return "scanned", nil
	}))
	var on atomic.Bool
	scheduler.SetRunsSwitch(on.Load, "scheduler.runs.enabled is off on this server")
	job := builtinJob(t, store, "prompt_file_scan")

	if _, err := scheduler.RunJobNow(job.ID); !errors.Is(err, ErrRunsSwitchedOff) || !strings.Contains(err.Error(), "scheduler.runs.enabled") {
		t.Fatalf("run now while off = %v; want ErrRunsSwitchedOff naming the setting", err)
	}
	if _, scheduled := scheduler.NextRunAt(job, time.Now()); scheduled {
		t.Error("a job has a next run while runs are off")
	}
	if off, reason := scheduler.RunsSwitchedOff(); !off || reason == "" {
		t.Errorf("RunsSwitchedOff while off = %t, %q", off, reason)
	}

	on.Store(true)
	if _, scheduled := scheduler.NextRunAt(job, time.Now()); !scheduled {
		t.Error("a job has no next run once runs are on")
	}
	if _, err := scheduler.RunJobNow(job.ID); err != nil {
		t.Fatalf("run now once on = %v", err)
	}
	if finished := finishedRun(t, store, job.ID); finished.Status != runstatus.Success || finished.Output != "scanned" || runs.Load() != 1 {
		t.Errorf("run = %s %q after %d calls; want one success", finished.Status, finished.Output, runs.Load())
	}
}

// A cron tick that fires while runs are off starts nothing.
func TestATickWhileRunsAreOffStartsNothing(t *testing.T) {
	store := testStore(t)
	var runs atomic.Int32
	scheduler := schedulerWithTasks(t, store, scheduledTestTask("prompt_file_scan", func(context.Context) (string, error) {
		runs.Add(1)
		return "", nil
	}))
	scheduler.SwitchRunsOff("scheduler.runs.enabled is off on this server")
	job := builtinJob(t, store, "prompt_file_scan")
	entry, err := scheduler.addJob(job)
	if err != nil {
		t.Fatal(err)
	}
	scheduler.cron.Entry(entry).Job.Run()
	time.Sleep(50 * time.Millisecond)
	if listed, err := store.ListRuns(job.ID, 10); err != nil || len(listed) != 0 || runs.Load() != 0 {
		t.Fatalf("after a tick while off: runs %v, %v, %d calls; want none", listed, err, runs.Load())
	}
}

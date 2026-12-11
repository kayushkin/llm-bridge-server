package cron

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/automation/backgroundwork"
	"github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/db"
	"github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/executor"
	"github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/runstatus"
)

// EnsureBuiltinJobs gives every scheduled task of the registry its job, as
// db.Store.EnsureBuiltinJob does for one, and logs what each step did. Run it
// at start, before Start, whether or not runs are on. A task that several
// shell jobs run gets no job and an ERROR line naming them; the other tasks
// still get theirs. Only a failed database call is an error.
func (s *Scheduler) EnsureBuiltinJobs() error {
	if s.builtinTasks == nil {
		return errors.New("scheduler: no background-work registry was given, so no built-in job can be made")
	}
	for _, task := range s.builtinTasks.ScheduledTasks() {
		outcome, err := s.store.EnsureBuiltinJob(db.BuiltinJobDefaults{
			Task:           task.Key,
			Name:           task.Title,
			Description:    task.Description,
			Schedule:       task.DefaultSchedule,
			Enabled:        task.DefaultEnabled,
			TimeoutSeconds: int(task.DefaultTimeout / time.Second),
			FormerTasks:    task.FormerKeys,
		}, db.ShellJobAdoption{
			Recognizes:         task.RecognizesCommand,
			MergesMatchingJobs: task.MergesMatchingJobs,
			Seed:               task.SeedFromAdoptedCommands,
		})
		if err != nil {
			return fmt.Errorf("scheduler: %w", err)
		}
		logBuiltinJobOutcome(task, outcome)
	}
	return nil
}

func logBuiltinJobOutcome(task backgroundwork.Task, outcome db.BuiltinJobOutcome) {
	switch outcome := outcome.(type) {
	case db.BuiltinJobFound:
		return
	case db.BuiltinJobCreated:
		log.Printf("scheduler: built-in task %s has job %d now, %q, enabled %t", task.Key, outcome.Job.ID, outcome.Job.Schedule, outcome.Job.Enabled)
	case db.BuiltinJobAdopted:
		log.Printf("scheduler: built-in task %s took over shell job %d, keeping its schedule %q, enabled %t and its runs; the command it ran, kept in its description, was: %s",
			task.Key, outcome.Job.ID, outcome.Job.Schedule, outcome.Job.Enabled, outcome.FormerCommand)
	case db.BuiltinJobRenamed:
		log.Printf("scheduler: built-in task %s took over job %d of task %s, its key before it was renamed, keeping its schedule %q, enabled %t and its runs",
			task.Key, outcome.Job.ID, outcome.FormerTask, outcome.Job.Schedule, outcome.Job.Enabled)
	case db.BuiltinJobMerged:
		log.Printf("scheduler: built-in task %s took over shell job %d, keeping its schedule %q, enabled %t and its runs, and switched off shell jobs %v, which ran it too; the commands, kept in the descriptions, were: %q",
			task.Key, outcome.Job.ID, outcome.Job.Schedule, outcome.Job.Enabled, outcome.SwitchedOffJobIDs, outcome.FormerCommands)
	case db.BuiltinJobSeedRefused:
		log.Printf("scheduler: ERROR built-in task %s has no job: it could not keep the arguments of shell jobs %v, so none was taken over: %v",
			task.Key, outcome.MatchingJobIDs, outcome.Err)
	case db.BuiltinJobAmbiguous:
		log.Printf("scheduler: ERROR built-in task %s has no job: shell jobs %v all run its command, so none was taken over. Delete or switch off all but one, and the next start takes that one over",
			task.Key, outcome.MatchingJobIDs)
	}
}

// runBuiltinTask runs the task job names, with a context cancelled at the
// job's timeout: its timeout_seconds, else the task's DefaultTimeout, else
// executor.DefaultTimeout. The run's output is what Run returned, or the
// text of its error.
func (s *Scheduler) runBuiltinTask(job db.Job) executor.Result {
	task, known := s.scheduledTask(job.BuiltinTask)
	if !known {
		return executor.Result{Status: runstatus.Error, Output: fmt.Sprintf("this server has no scheduled task %q", job.BuiltinTask)}
	}
	timeout := builtinTaskTimeout(job, task)
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	output, err := runTaskRecoveringPanic(ctx, task)
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		said := output
		if err != nil {
			said = err.Error()
		}
		if said != "" {
			said += "\n"
		}
		return executor.Result{Status: runstatus.Timeout, Output: said + "timed out after " + timeout.String()}
	}
	if err != nil {
		return executor.Result{Status: runstatus.Error, Output: err.Error()}
	}
	return executor.Result{Status: runstatus.Success, Output: output}
}

func (s *Scheduler) scheduledTask(key string) (backgroundwork.Task, bool) {
	if s.builtinTasks == nil {
		return backgroundwork.Task{}, false
	}
	task, known := s.builtinTasks.Task(key)
	if !known || task.Kind != backgroundwork.KindScheduled {
		return backgroundwork.Task{}, false
	}
	return task, true
}

func builtinTaskTimeout(job db.Job, task backgroundwork.Task) time.Duration {
	switch {
	case job.TimeoutSecs > 0:
		return time.Duration(job.TimeoutSecs) * time.Second
	case task.DefaultTimeout > 0:
		return task.DefaultTimeout
	default:
		return executor.DefaultTimeout
	}
}

// runTaskRecoveringPanic runs the task and turns a panic into an error, so
// the run is finished as failed instead of left running until a restart.
func runTaskRecoveringPanic(ctx context.Context, task backgroundwork.Task) (output string, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("panic: %v", recovered)
		}
	}()
	return task.Run(ctx)
}

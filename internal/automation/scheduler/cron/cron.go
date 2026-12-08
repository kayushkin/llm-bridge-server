package cron

import (
	"database/sql"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/automation/backgroundwork"
	"github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/db"
	"github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/executor"
	"github.com/kayushkin/llm-bridge-server/internal/incomingmessages"
	"github.com/robfig/cron/v3"

	"github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/runstatus"
)

type Scheduler struct {
	cron          *cron.Cron
	store         *db.Store
	exec          func(command string, timeout time.Duration) executor.Result
	agentExecutor *executor.AgentExecutor
	logger        Logger
	runFinished   RunFinishedObserver

	// inFlight holds the jobs currently executing, so a tick that arrives while
	// the previous run of the same job is still going is skipped rather than
	// stacked on top of it. Deliberately in-memory: a run cannot survive the
	// process, so a fresh process has nothing in flight by definition.
	inFlightMu sync.Mutex
	inFlight   map[int64]bool

	// runsOn, when set, is the switch read each time a job would start: a
	// cron tick, run now or a triggered run. While it answers false no job
	// runs, and runsOffReason says why; the jobs and their history are still
	// read and written. Nil runs every job.
	runsOn        func() bool
	runsOffReason string

	// builtinTasks holds the tasks builtin jobs run. Nil knows none.
	builtinTasks *backgroundwork.Registry
}

// ErrRunsSwitchedOff refuses a run on a process whose runs are switched off.
var ErrRunsSwitchedOff = errors.New("this server runs no scheduler jobs")

// SetRunsSwitch makes isOn the switch read each time a job would start. While
// it answers false a cron tick starts nothing, and RunJobNow and
// StartTriggeredRun answer ErrRunsSwitchedOff with offReason. Call it before
// Start.
func (s *Scheduler) SetRunsSwitch(isOn func() bool, offReason string) {
	s.runsOn = isOn
	s.runsOffReason = offReason
}

// SwitchRunsOff makes the scheduler run no job, for reason, for good.
func (s *Scheduler) SwitchRunsOff(reason string) {
	s.SetRunsSwitch(func() bool { return false }, reason)
}

// RunsSwitchedOff answers whether runs are off now, and why.
func (s *Scheduler) RunsSwitchedOff() (bool, string) {
	if s.runsOn == nil || s.runsOn() {
		return false, ""
	}
	return true, s.runsOffReason
}

func (s *Scheduler) refuseRunWhenSwitchedOff() error {
	if off, reason := s.RunsSwitchedOff(); off {
		return fmt.Errorf("%w: %s", ErrRunsSwitchedOff, reason)
	}
	return nil
}

// SetBuiltinTasks gives the scheduler the tasks its builtin jobs run. Call it
// before EnsureBuiltinJobs and Start.
func (s *Scheduler) SetBuiltinTasks(registry *backgroundwork.Registry) {
	s.builtinTasks = registry
}

// BuiltinTasks answers the tasks builtin jobs run, nil when none were given.
func (s *Scheduler) BuiltinTasks() *backgroundwork.Registry {
	return s.builtinTasks
}

// Logger interface for logging events
type Logger interface {
	LogJobStart(jobID int64, jobName, schedule string, runID int64)
	LogJobFinish(jobID int64, jobName, schedule string, runID int64, status, output string, duration time.Duration)
	LogSchedulerLifecycle(action string, details ...string)
	LogError(errorType, message string, metadata map[string]interface{})
}

func New(store *db.Store) *Scheduler {
	return &Scheduler{
		cron:     cron.New(),
		store:    store,
		exec:     executor.Run,
		inFlight: make(map[int64]bool),
	}
}

// NewWithExecutor creates a scheduler with a custom executor (for testing).
func NewWithExecutor(store *db.Store, execFn func(string, time.Duration) executor.Result) *Scheduler {
	return &Scheduler{
		cron:     cron.New(),
		store:    store,
		exec:     execFn,
		inFlight: make(map[int64]bool),
	}
}

// tryAcquire marks a job as in flight, reporting false if it already was.
func (s *Scheduler) tryAcquire(jobID int64) bool {
	s.inFlightMu.Lock()
	defer s.inFlightMu.Unlock()
	if s.inFlight[jobID] {
		return false
	}
	s.inFlight[jobID] = true
	return true
}

func (s *Scheduler) release(jobID int64) {
	s.inFlightMu.Lock()
	defer s.inFlightMu.Unlock()
	delete(s.inFlight, jobID)
}

// SetLogger sets the logger for the scheduler
func (s *Scheduler) SetLogger(logger Logger) {
	s.logger = logger
}

// SetAgentExecutor sets the agent executor for the scheduler
func (s *Scheduler) SetAgentExecutor(agentExec *executor.AgentExecutor) {
	s.agentExecutor = agentExec
}

// RunFinishedObserver is told of each run once its finish is recorded,
// however it ended, on the run's own goroutine.
type RunFinishedObserver func(incomingmessages.SchedulerRunFinished)

// SetRunFinishedObserver sets the observer. Call it before Start.
func (s *Scheduler) SetRunFinishedObserver(observer RunFinishedObserver) {
	s.runFinished = observer
}

// finishRun records how a run ended and tells the observer.
func (s *Scheduler) finishRun(job db.Job, run *db.Run, status, output string) error {
	finishedAt, err := s.store.FinishRun(run.ID, status, output)
	if err != nil {
		return err
	}
	if s.runFinished != nil {
		s.runFinished(incomingmessages.SchedulerRunFinished{RunID: run.ID, JobID: job.ID, JobName: job.Name, Status: status, StartedAt: run.StartedAt, FinishedAt: finishedAt})
	}
	return nil
}

// Start loads every enabled job with a schedule into the cron ticker and
// starts it. It starts whether or not runs are on: each tick reads the switch.
func (s *Scheduler) Start() error {
	// Clear any expired holds on startup
	if cleared, err := s.store.ClearExpiredHolds(); err != nil {
		log.Printf("warning: failed to clear expired holds: %v", err)
	} else if cleared > 0 {
		log.Printf("cleared %d expired holds on startup", cleared)
	}

	jobs, err := s.store.ListJobs()
	if err != nil {
		return err
	}
	for _, j := range jobs {
		// A triggered job has no schedule; the event-trigger consumer starts it.
		if !j.Enabled || j.EventTrigger != nil {
			continue
		}
		if _, err := s.addJob(j); err != nil {
			log.Printf("warning: failed to add job %d (%s) with schedule %q: %v", j.ID, j.Name, j.Schedule, err)
		}
	}

	// Add a periodic task to clear expired holds every minute
	s.cron.AddFunc("* * * * *", func() {
		if cleared, err := s.store.ClearExpiredHolds(); err != nil {
			log.Printf("error clearing expired holds: %v", err)
		} else if cleared > 0 {
			log.Printf("auto-cleared %d expired holds", cleared)
			s.Reload()
		}
	})

	s.cron.Start()
	return nil
}

func (s *Scheduler) Stop() {
	s.cron.Stop()
}

func (s *Scheduler) Reload() error {
	s.Stop()
	s.cron = cron.New()
	return s.Start()
}

// RunJobNow runs a job outside its schedule. A shell job's run is returned
// finished, with its output. An agent or builtin job's run is returned as soon
// as it is created, still running: an agent run follows its session until the
// turn ends, and a built-in task such as the Postgres dump takes minutes to
// hours, and the callers — the API, the Background work page, and the
// bridge's run-a-job button with its 30-second limit — would otherwise give
// up on a run that is going fine. Read its outcome from GET
// /api/jobs/{id}/runs.
// It returns nil when the job was not run: on hold, deleted, or still running.
func (s *Scheduler) RunJobNow(jobID int64) (*db.Run, error) {
	if err := s.refuseRunWhenSwitchedOff(); err != nil {
		return nil, err
	}
	job, err := s.store.GetJob(jobID)
	if err != nil {
		return nil, err
	}
	if job.EventTrigger != nil {
		return nil, ErrRunsOnEventTrigger
	}
	if job.Type != "agent" && job.Type != db.JobTypeBuiltin {
		return s.executeJob(*job), nil
	}
	runCreated := make(chan *db.Run, 1)
	go func() {
		defer s.recordJobPanic(*job)
		s.executeJobReportingRun(*job, runCreated)
	}()
	return <-runCreated, nil
}

// NextRunAt is when this process will next start job on its schedule, after
// now, in UTC: the first time its cron line names that falls after any hold,
// read by the parser and in the time zone addJob gives the job to. False when
// nothing will start it on a schedule: runs are switched off here now, the
// job is off, an event trigger starts it instead, its schedule does not parse
// (addJob refuses such a job, so it never runs), or the line names no time to
// come.
func (s *Scheduler) NextRunAt(job db.Job, now time.Time) (time.Time, bool) {
	if off, _ := s.RunsSwitchedOff(); off || !job.Enabled || job.EventTrigger != nil {
		return time.Time{}, false
	}
	// cron.New's parser and location, the ones addJob's AddFunc uses.
	schedule, parseErr := cron.ParseStandard(job.Schedule)
	if parseErr != nil {
		return time.Time{}, false
	}
	// A tick that falls inside a hold is skipped (executeJobReportingRun), so
	// the next run is the first tick after the hold ends.
	after := now
	if job.HoldUntil != nil && job.HoldUntil.After(after) {
		after = *job.HoldUntil
	}
	next := schedule.Next(after.In(time.Local))
	if next.IsZero() {
		return time.Time{}, false
	}
	return next.UTC(), true
}

func (s *Scheduler) addJob(j db.Job) (cron.EntryID, error) {
	job := j
	id, err := s.cron.AddFunc(job.Schedule, func() {
		// A tick while runs are off is dropped, as a tick during a hold is.
		if off, _ := s.RunsSwitchedOff(); off {
			return
		}
		defer s.recordJobPanic(job)
		s.executeJob(job)
	})
	return id, err
}

// recordJobPanic, deferred around a job's execution, logs a panic and records
// it as a failed run.
func (s *Scheduler) recordJobPanic(job db.Job) {
	r := recover()
	if r == nil {
		return
	}
	log.Printf("panic in job %d (%s): %v", job.ID, job.Name, r)

	// Log the panic
	if s.logger != nil {
		s.logger.LogError("job_panic", fmt.Sprintf("Job %s panicked: %v", job.Name, r), map[string]interface{}{
			"job_id":   job.ID,
			"job_name": job.Name,
			"schedule": job.Schedule,
			"panic":    fmt.Sprintf("%v", r),
		})
	}

	// Try to record the panic as a failed run
	run, err := s.store.CreateRun(job.ID)
	if err == nil {
		err = s.finishRun(job, run, "panic", fmt.Sprintf("panic: %v", r))
	}
	if err != nil {
		log.Printf("recording the panic of job %d (%s) as a run: %v", job.ID, job.Name, err)
	}
}

func (s *Scheduler) executeJob(job db.Job) *db.Run {
	return s.executeJobReportingRun(job, nil)
}

// executeJobReportingRun runs the job and returns its finished run. When
// runCreated is not nil it also receives the run as soon as it is created, and
// is closed when the run ends, so a job that is skipped sends nil.
func (s *Scheduler) executeJobReportingRun(job db.Job, runCreated chan<- *db.Run) *db.Run {
	if runCreated != nil {
		defer close(runCreated)
	}
	// The cron entry closes over the job as it looked when the schedule was
	// loaded, and every field of it is editable through the API. Run the row as
	// it stands NOW: reading it only for the hold check, then executing the
	// stale copy, is what made an edited command or prompt take effect no
	// earlier than the next reload.
	current, err := s.store.GetJob(job.ID)
	if err == sql.ErrNoRows {
		// Deleted between the tick and this read. Reload will drop the entry.
		log.Printf("skipping job %d (%s): job no longer exists", job.ID, job.Name)
		return nil
	}
	if err != nil {
		// Refuse rather than fall back to the stale copy — a definition we
		// cannot read is a definition we cannot claim to be running.
		log.Printf("skipping job %d (%s): cannot read current definition: %v", job.ID, job.Name, err)
		if s.logger != nil {
			s.logger.LogError("db_error", fmt.Sprintf("Failed to read job %d before running it: %v", job.ID, err), map[string]interface{}{
				"job_id":   job.ID,
				"job_name": job.Name,
			})
		}
		return nil
	}
	job = *current

	if job.IsOnHold() {
		log.Printf("skipping job %d (%s): on hold until %s", job.ID, job.Name, job.HoldUntil.Format(time.RFC3339))
		return nil
	}

	// A tick that lands while the previous run of this job is still going is
	// dropped, not stacked. Stacking is what let one slow job accumulate dozens
	// of concurrent runs until the scheduler was OOM-killed.
	if !s.tryAcquire(job.ID) {
		log.Printf("skipping job %d (%s): previous run still in flight", job.ID, job.Name)
		if s.logger != nil {
			s.logger.LogError("job_overlap", fmt.Sprintf("Job %s skipped: previous run still in flight", job.Name), map[string]interface{}{
				"job_id":   job.ID,
				"job_name": job.Name,
				"schedule": job.Schedule,
			})
		}
		return nil
	}
	defer s.release(job.ID)

	startTime := time.Now()

	run, err := s.createRun(job)
	if err != nil {
		return nil
	}
	if runCreated != nil {
		started := *run
		runCreated <- &started
	}
	return s.runAcquiredJob(job, run, job.Prompt, startTime)
}

// createRun records a new run of the job, logging a failure.
func (s *Scheduler) createRun(job db.Job) (*db.Run, error) {
	run, err := s.store.CreateRun(job.ID)
	if err != nil {
		log.Printf("create run for job %d: %v", job.ID, err)
		if s.logger != nil {
			s.logger.LogError("db_error", fmt.Sprintf("Failed to create run for job %d: %v", job.ID, err), map[string]interface{}{
				"job_id":   job.ID,
				"job_name": job.Name,
			})
		}
	}
	return run, err
}

// runAcquiredJob executes a job its caller holds in flight, with prompt in
// place of the job's own for an agent job, and finishes the run.
func (s *Scheduler) runAcquiredJob(job db.Job, run *db.Run, prompt string, startTime time.Time) *db.Run {
	// Log job start
	if s.logger != nil {
		s.logger.LogJobStart(job.ID, job.Name, job.Schedule, run.ID)
	}

	var result executor.Result
	switch job.Type {
	case db.JobTypeBuiltin:
		result = s.runBuiltinTask(job)
	case "agent":
		if s.agentExecutor == nil {
			result = executor.Result{Status: runstatus.Error, Output: "agent executor not configured"}
		} else {
			result = s.agentExecutor.Run(executor.AgentRun{
				Agent:        job.Agent,
				Prompt:       prompt,
				Orchestrator: job.Orchestrator,
				SessionID:    job.SessionID,
				WorkspaceID:  job.WorkspaceID,
				ModelRole:    job.ModelRole,
				// The job's own principal, or the server's setting when empty.
				SessionPrincipalID: job.SessionPrincipalID,
				// timeout_seconds caps how long the run follows its session.
				SessionWaitLimit: executor.AgentSessionWaitLimit(job.TimeoutSecs),
			})
		}
	default:
		timeout := executor.DefaultTimeout
		if job.TimeoutSecs > 0 {
			timeout = time.Duration(job.TimeoutSecs) * time.Second
		}
		result = s.exec(job.Command, timeout)
	}
	duration := time.Since(startTime)

	if err := s.finishRun(job, run, result.Status, result.Output); err != nil {
		s.logRunFinishFailure(job, run, err)
	}

	run.Status = result.Status
	run.Output = result.Output
	finishTime := time.Now()
	run.FinishedAt = &finishTime

	// Log job finish
	if s.logger != nil {
		s.logger.LogJobFinish(job.ID, job.Name, job.Schedule, run.ID, result.Status, result.Output, duration)
	}

	return run
}

func (s *Scheduler) logRunFinishFailure(job db.Job, run *db.Run, err error) {
	log.Printf("finish run %d: %v", run.ID, err)
	if s.logger != nil {
		s.logger.LogError("db_error", fmt.Sprintf("Failed to finish run %d: %v", run.ID, err), map[string]interface{}{
			"run_id":   run.ID,
			"job_id":   job.ID,
			"job_name": job.Name,
		})
	}
}

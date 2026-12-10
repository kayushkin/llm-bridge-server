// Package backgroundworkroutes answers GET /background-work: every task of the
// background-work registry with its job, newest run, settings and problem, as
// the contract in internal/automation/backgroundwork/README.md says. It reads
// the scheduler and the settings and writes nothing.
package backgroundworkroutes

import (
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/automation/backgroundwork"
	schedulerdb "github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/db"
	"github.com/kayushkin/llm-bridge-server/internal/httpjson"
	"github.com/kayushkin/llm-bridge/msg"
)

// Jobs is what the view reads from the scheduler's store.
type Jobs interface {
	ListJobs() ([]schedulerdb.Job, error)
	LatestRuns() ([]schedulerdb.RunHeader, error)
}

// Scheduler is what the view reads from the running scheduler.
type Scheduler interface {
	NextRunAt(job schedulerdb.Job, now time.Time) (time.Time, bool)
	RunsSwitchedOff() (bool, string)
}

// Settings is what the view reads from this server's settings registry.
type Settings interface {
	Describe() msg.ServiceSettings
	Boolean(key string) bool
	ModelRole(key string) string
}

// Dependencies is everything the view reads.
type Dependencies struct {
	Registry  *backgroundwork.Registry
	Jobs      Jobs
	Scheduler Scheduler
	Settings  Settings
	// Now is the clock for next run times; nil is time.Now.
	Now func() time.Time
}

// Routes answers the view.
type Routes struct {
	dependencies Dependencies
	// valuesAtStart holds, for each task whose settings apply at restart, the
	// value of each of its settings when the server built these routes at
	// start, so the view can say when one has changed since.
	valuesAtStart map[string]map[string]string
}

// New reads the values the restart-only tasks started with, so build it at
// start, after those tasks have read their settings.
func New(dependencies Dependencies) *Routes {
	if dependencies.Now == nil {
		dependencies.Now = time.Now
	}
	routes := &Routes{dependencies: dependencies, valuesAtStart: map[string]map[string]string{}}
	described := describedSettings(dependencies.Settings)
	for _, task := range dependencies.Registry.Tasks() {
		if !task.AppliesAtRestart {
			continue
		}
		values := map[string]string{}
		for _, key := range task.SettingKeys {
			values[key] = described[key].Value
		}
		routes.valuesAtStart[task.Key] = values
	}
	return routes
}

// describedSettings is every setting as GET /settings describes it, by key.
func describedSettings(settings Settings) map[string]msg.ServiceSetting {
	described := map[string]msg.ServiceSetting{}
	for _, setting := range settings.Describe().Settings {
		described[setting.Key] = setting
	}
	return described
}

// ServeHTTP answers GET /background-work.
func (routes *Routes) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	view, err := routes.View()
	if err != nil {
		log.Printf("[background-work] ERROR: %v", err)
		httpjson.WriteJSONError(w, http.StatusInternalServerError, "background_work_unreadable", err.Error())
		return
	}
	httpjson.WriteJSON(w, view)
}

// View builds the answer: every task in registry order.
func (routes *Routes) View() (backgroundwork.View, error) {
	jobs, err := routes.dependencies.Jobs.ListJobs()
	if err != nil {
		return backgroundwork.View{}, fmt.Errorf("reading the scheduler's jobs: %w", err)
	}
	latestRuns, err := routes.dependencies.Jobs.LatestRuns()
	if err != nil {
		return backgroundwork.View{}, fmt.Errorf("reading the scheduler's newest runs: %w", err)
	}
	jobByTask := map[string]schedulerdb.Job{}
	for _, job := range jobs {
		if job.BuiltinTask != "" {
			jobByTask[job.BuiltinTask] = job
		}
	}
	latestRunByJob := map[int64]schedulerdb.RunHeader{}
	for _, run := range latestRuns {
		latestRunByJob[run.JobID] = run
	}
	described := describedSettings(routes.dependencies.Settings)

	now := routes.dependencies.Now()
	view := backgroundwork.View{Tasks: []backgroundwork.TaskView{}}
	for _, task := range routes.dependencies.Registry.Tasks() {
		taskView := backgroundwork.TaskView{
			Key:               task.Key,
			Title:             task.Title,
			Description:       task.Description,
			Group:             task.Group,
			Kind:              task.Kind,
			SwitchedBy:        task.SwitchedBy,
			EnabledSettingKey: task.EnabledSettingKey,
			AppliesAtRestart:  task.AppliesAtRestart,
			Settings:          []msg.ServiceSetting{},
		}
		for _, key := range task.SettingKeys {
			setting, found := described[key]
			if !found {
				return backgroundwork.View{}, fmt.Errorf("task %q reads setting %q, which this server does not describe", task.Key, key)
			}
			taskView.Settings = append(taskView.Settings, setting)
		}
		var problems []string
		if task.Kind == backgroundwork.KindScheduled {
			taskView.SwitchedBy = backgroundwork.SwitchedBySchedulerJob
			problems = append(problems, routes.scheduledTaskProblems(task, jobByTask, jobs)...)
			if job, found := jobByTask[task.Key]; found {
				taskView.Enabled = job.Enabled
				taskView.Job = jobView(job, routes.dependencies.Scheduler, now)
				if run, ran := latestRunByJob[job.ID]; ran {
					taskView.LastRun = &backgroundwork.RunView{ID: run.ID, Status: run.Status, StartedAt: run.StartedAt, FinishedAt: run.FinishedAt}
				}
			}
		} else {
			taskView.Enabled = routes.continuousTaskEnabled(task)
			if changed := routes.changedSinceStart(task, described); changed != "" {
				problems = append(problems, changed)
			}
		}
		if task.Problem != nil {
			if problem := task.Problem(); problem != "" {
				problems = append(problems, problem)
			}
		}
		taskView.Problem = strings.Join(problems, " ")
		view.Tasks = append(view.Tasks, taskView)
	}
	return view, nil
}

func (routes *Routes) continuousTaskEnabled(task backgroundwork.Task) bool {
	switch task.SwitchedBy {
	case backgroundwork.SwitchedBySetting:
		return routes.dependencies.Settings.Boolean(task.EnabledSettingKey)
	case backgroundwork.SwitchedByModelRole:
		return routes.dependencies.Settings.ModelRole(task.EnabledSettingKey) != ""
	case backgroundwork.SwitchedByNothing:
		return true
	case backgroundwork.SwitchedBySchedulerJob:
		panic(fmt.Sprintf("background work: continuous task %q is switched by a job, which the registry refuses", task.Key))
	default:
		panic(fmt.Sprintf("background work: task %q has switched_by %q, which the registry refuses", task.Key, task.SwitchedBy))
	}
}

// scheduledTaskProblems says why a scheduled task's job will not run as shown:
// runs are off on this server, or the task has no job.
func (routes *Routes) scheduledTaskProblems(task backgroundwork.Task, jobByTask map[string]schedulerdb.Job, jobs []schedulerdb.Job) []string {
	var problems []string
	if off, reason := routes.dependencies.Scheduler.RunsSwitchedOff(); off {
		problems = append(problems, "No job runs here: "+reason+".")
	}
	if _, found := jobByTask[task.Key]; found {
		return problems
	}
	matching := schedulerdb.ShellJobsToAdopt(jobs, task.RecognizesCommand)
	if len(matching) > 1 {
		ids := make([]string, len(matching))
		for index, job := range matching {
			ids[index] = fmt.Sprintf("%d", job.ID)
		}
		return append(problems, fmt.Sprintf("This task has no job: shell jobs %s all do its work, so the server converted none. "+
			"Delete or switch off all but one, then restart the server, which converts the one left.", strings.Join(ids, ", ")))
	}
	return append(problems, "This task has no job yet; the server makes it when it starts.")
}

// changedSinceStart says which settings of a restart-only task were changed
// after the server read them at start, or "".
func (routes *Routes) changedSinceStart(task backgroundwork.Task, described map[string]msg.ServiceSetting) string {
	atStart, readAtStart := routes.valuesAtStart[task.Key]
	if !readAtStart {
		return ""
	}
	var changed []string
	for _, key := range task.SettingKeys {
		if now := described[key].Value; now != atStart[key] {
			changed = append(changed, fmt.Sprintf("%s is %q, and was %q", key, now, atStart[key]))
		}
	}
	if len(changed) == 0 {
		return ""
	}
	return "Changed since this server started, and in force only after a restart: " + strings.Join(changed, "; ") + "."
}

func jobView(job schedulerdb.Job, scheduler Scheduler, now time.Time) *backgroundwork.JobView {
	view := &backgroundwork.JobView{
		ID:             job.ID,
		Schedule:       job.Schedule,
		Enabled:        job.Enabled,
		HoldUntil:      job.HoldUntil,
		TimeoutSeconds: job.TimeoutSecs,
	}
	if next, scheduled := scheduler.NextRunAt(job, now); scheduled {
		view.NextRunAt = &next
	}
	return view
}

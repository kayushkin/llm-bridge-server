// Package backgroundworkroutes answers GET /background-work: every task of the
// background-work registry with its job, newest run, settings, principal and
// problem, the head of each harness's section, and the principals a task may
// act as, as the contract in internal/automation/backgroundwork/README.md
// says. It reads the scheduler, the settings and principal-store and writes
// nothing.
package backgroundworkroutes

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/access/principals"
	"github.com/kayushkin/llm-bridge-server/internal/automation/backgroundwork"
	schedulerdb "github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/db"
	"github.com/kayushkin/llm-bridge-server/internal/httpjson"
	"github.com/kayushkin/llm-bridge-server/internal/repositories/repos"
	"github.com/kayushkin/llm-bridge-server/internal/store"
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

// Harnesses describes the head of each harness's section of the Harnesses
// group (harnesstasks.Harnesses).
type Harnesses interface {
	DescribeHarnesses(ctx context.Context, harnesses []msg.Harness) ([]backgroundwork.HarnessView, error)
}

// Dependencies is everything the view reads.
type Dependencies struct {
	Registry     *backgroundwork.Registry
	Repositories *repos.Store
	Jobs         Jobs
	Scheduler    Scheduler
	Settings     Settings
	// Harnesses describes the harnesses the registry's tasks name.
	Harnesses Harnesses
	// TaskPrincipals answers the principal each task acts as, by task key
	// (store.BackgroundWorkPrincipals).
	TaskPrincipals func() (map[string]store.BackgroundWorkPrincipal, error)
	// ServicePrincipals answers every principal principal-store marks
	// holds_service_principal_tokens, disabled ones included.
	ServicePrincipals func(ctx context.Context) ([]*principals.Principal, error)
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
	switch {
	case dependencies.Registry == nil, dependencies.Jobs == nil, dependencies.Scheduler == nil, dependencies.Settings == nil:
		panic("backgroundworkroutes: the registry, jobs, scheduler and settings are all needed")
	case dependencies.Harnesses == nil, dependencies.TaskPrincipals == nil, dependencies.ServicePrincipals == nil:
		panic("backgroundworkroutes: the harnesses, task principals and service principals are all needed")
	}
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
	view, err := routes.View(r.Context())
	if err != nil {
		log.Printf("[background-work] ERROR: %v", err)
		httpjson.WriteJSONError(w, http.StatusInternalServerError, "background_work_unreadable", err.Error())
		return
	}
	httpjson.WriteJSON(w, view)
}

// View builds the answer: every task in registry order, each harness a task
// names in the order the tasks first name it, and the principals a task may
// act as.
func (routes *Routes) View(ctx context.Context) (backgroundwork.View, error) {
	sources, err := routes.readViewSources(ctx)
	if err != nil {
		return backgroundwork.View{}, err
	}
	view := backgroundwork.View{Tasks: []backgroundwork.TaskView{}, Harnesses: []backgroundwork.HarnessView{}, PrincipalChoices: sources.principalChoices}
	var harnessesNamed []msg.Harness
	for _, task := range routes.dependencies.Registry.Tasks() {
		taskView, err := routes.taskView(task, sources)
		if err != nil {
			return backgroundwork.View{}, err
		}
		view.Tasks = append(view.Tasks, taskView)
		if task.Harness != "" && !slices.Contains(harnessesNamed, task.Harness) {
			harnessesNamed = append(harnessesNamed, task.Harness)
		}
	}
	if len(harnessesNamed) > 0 {
		harnesses, err := routes.dependencies.Harnesses.DescribeHarnesses(ctx, harnessesNamed)
		if err != nil {
			return backgroundwork.View{}, fmt.Errorf("describing the harnesses: %w", err)
		}
		view.Harnesses = harnesses
	}
	return view, nil
}

// viewSources is what View reads once, before it describes any task.
type viewSources struct {
	jobs                       []schedulerdb.Job
	jobByTask                  map[string]schedulerdb.Job
	latestRunByJob             map[int64]schedulerdb.RunHeader
	deployedCommitByRepository map[int64]string
	described                  map[string]msg.ServiceSetting
	taskPrincipals             map[string]store.BackgroundWorkPrincipal
	servicePrincipalByID       map[string]*principals.Principal
	principalChoices           []backgroundwork.PrincipalView
	now                        time.Time
}

// readViewSources reads the scheduler's jobs and newest runs, the settings,
// the principal each task acts as and the principals that hold service
// principal tokens.
func (routes *Routes) readViewSources(ctx context.Context) (viewSources, error) {
	jobs, err := routes.dependencies.Jobs.ListJobs()
	if err != nil {
		return viewSources{}, fmt.Errorf("reading the scheduler's jobs: %w", err)
	}
	latestRuns, err := routes.dependencies.Jobs.LatestRuns()
	if err != nil {
		return viewSources{}, fmt.Errorf("reading the scheduler's newest runs: %w", err)
	}
	taskPrincipals, err := routes.dependencies.TaskPrincipals()
	if err != nil {
		return viewSources{}, fmt.Errorf("reading the principal each task acts as: %w", err)
	}
	servicePrincipals, err := routes.dependencies.ServicePrincipals(ctx)
	if err != nil {
		return viewSources{}, fmt.Errorf("reading the principals that hold service principal tokens: %w", err)
	}
	sources := viewSources{
		jobs:                 jobs,
		jobByTask:            map[string]schedulerdb.Job{},
		latestRunByJob:       map[int64]schedulerdb.RunHeader{},
		described:            describedSettings(routes.dependencies.Settings),
		taskPrincipals:       taskPrincipals,
		servicePrincipalByID: map[string]*principals.Principal{},
		principalChoices:     []backgroundwork.PrincipalView{},
		now:                  routes.dependencies.Now(),
	}
	if routes.dependencies.Repositories != nil {
		latest, err := routes.dependencies.Repositories.LatestDeployments()
		if err != nil {
			return viewSources{}, fmt.Errorf("reading repository deployments: %w", err)
		}
		sources.deployedCommitByRepository = make(map[int64]string, len(latest))
		for _, deployment := range latest {
			sources.deployedCommitByRepository[deployment.RepoID] = deployment.CommitSHA
		}
	}
	for _, job := range jobs {
		if job.BuiltinTask != "" {
			sources.jobByTask[job.BuiltinTask] = job
		}
	}
	for _, run := range latestRuns {
		sources.latestRunByJob[run.JobID] = run
	}
	for _, principal := range servicePrincipals {
		sources.servicePrincipalByID[principal.ID] = principal
		if principal.DisabledAt == 0 {
			sources.principalChoices = append(sources.principalChoices, backgroundwork.PrincipalView{ID: principal.ID, DisplayName: principal.DisplayName})
		}
	}
	return sources, nil
}

// taskView describes one task: its switch, job, newest run, settings,
// principal and what stops it working.
func (routes *Routes) taskView(task backgroundwork.Task, sources viewSources) (backgroundwork.TaskView, error) {
	taskView := backgroundwork.TaskView{
		Key:               task.Key,
		Title:             task.Title,
		Description:       task.Description,
		Group:             task.Group,
		Harness:           task.Harness,
		RepositoryID:      task.RepositoryID,
		DeployedCommit:    sources.deployedCommitByRepository[task.RepositoryID],
		Kind:              task.Kind,
		SwitchedBy:        task.SwitchedBy,
		EnabledSettingKey: task.EnabledSettingKey,
		AppliesAtRestart:  task.AppliesAtRestart,
		ActsAsPrincipal:   task.ActsAsPrincipal,
		Settings:          []msg.ServiceSetting{},
	}
	for _, key := range task.SettingKeys {
		setting, found := sources.described[key]
		if !found {
			return backgroundwork.TaskView{}, fmt.Errorf("task %q reads setting %q, which this server does not describe", task.Key, key)
		}
		taskView.Settings = append(taskView.Settings, setting)
	}
	var problems []string
	if task.Kind == backgroundwork.KindScheduled {
		taskView.SwitchedBy = backgroundwork.SwitchedBySchedulerJob
		problems = append(problems, routes.scheduledTaskProblems(task, sources.jobByTask, sources.jobs)...)
		if job, found := sources.jobByTask[task.Key]; found {
			taskView.Enabled = job.Enabled
			taskView.Job = jobView(job, routes.dependencies.Scheduler, sources.now)
			if run, ran := sources.latestRunByJob[job.ID]; ran {
				taskView.LastRun = &backgroundwork.RunView{ID: run.ID, Status: run.Status, StartedAt: run.StartedAt, FinishedAt: run.FinishedAt}
			}
		}
	} else {
		taskView.Enabled = routes.continuousTaskEnabled(task)
		if changed := routes.changedSinceStart(task, sources.described); changed != "" {
			problems = append(problems, changed)
		}
	}
	if recorded, found := sources.taskPrincipals[task.Key]; found && task.ActsAsPrincipal {
		principalView, problem := principalOfTask(recorded.PrincipalID, sources.servicePrincipalByID)
		taskView.Principal = &principalView
		if problem != "" {
			problems = append(problems, problem)
		}
	}
	if task.Problem != nil {
		if problem := task.Problem(); problem != "" {
			problems = append(problems, problem)
		}
	}
	taskView.Problem = strings.Join(problems, " ")
	return taskView, nil
}

// principalOfTask is the principal a task acts as, named by principal-store
// when it holds service principal tokens, and what stops it acting.
func principalOfTask(principalID string, servicePrincipalByID map[string]*principals.Principal) (backgroundwork.PrincipalView, string) {
	principal, found := servicePrincipalByID[principalID]
	if !found {
		return backgroundwork.PrincipalView{ID: principalID},
			fmt.Sprintf("It acts as %s, which principal-store does not list among the principals that hold service principal tokens, so no token can be issued for its runs.", principalID)
	}
	view := backgroundwork.PrincipalView{ID: principal.ID, DisplayName: principal.DisplayName}
	if principal.DisabledAt != 0 {
		return view, fmt.Sprintf("It acts as %s, which principal-store has disabled, so no token can be issued for its runs.", principal.ID)
	}
	return view, ""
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
	matching, ambiguous := schedulerdb.ShellJobsToAdopt(jobs, schedulerdb.ShellJobAdoption{
		Recognizes: task.RecognizesCommand, MergesMatchingJobs: task.MergesMatchingJobs,
	})
	ids := make([]string, len(matching))
	for index, job := range matching {
		ids[index] = fmt.Sprintf("%d", job.ID)
	}
	if ambiguous {
		return append(problems, fmt.Sprintf("This task has no job: shell jobs %s all do its work, so the server converted none. "+
			"Delete or switch off all but one, then restart the server, which converts the one left.", strings.Join(ids, ", ")))
	}
	if len(matching) > 0 {
		return append(problems, fmt.Sprintf("This task has no job: shell jobs %s do its work, and the server takes them over when it starts, "+
			"unless it cannot keep the arguments they pass, which its log names as an ERROR.", strings.Join(ids, ", ")))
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

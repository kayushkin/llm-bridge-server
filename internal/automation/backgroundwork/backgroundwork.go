// Package backgroundwork is the one list of everything this server does on its
// own: the built-in scheduler jobs and the passes that run inside it. README.md
// in this folder is the contract.
package backgroundwork

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"time"

	"github.com/kayushkin/llm-bridge/msg"
)

// Kind says how a task runs.
type Kind string

const (
	// KindScheduled is a scheduler job of type builtin.
	KindScheduled Kind = "scheduled"
	// KindContinuous runs inside the server: a loop, or a pass at turn end.
	KindContinuous Kind = "continuous"
)

// SwitchedBy says which record turns a task on and off.
type SwitchedBy string

const (
	// SwitchedBySchedulerJob: the built-in job's enabled field.
	SwitchedBySchedulerJob SwitchedBy = "scheduler_job"
	// SwitchedBySetting: a stored boolean setting, EnabledSettingKey.
	SwitchedBySetting SwitchedBy = "setting"
	// SwitchedByModelRole: a stored model-role setting, EnabledSettingKey;
	// an empty role switches the task off.
	SwitchedByModelRole SwitchedBy = "model_role"
	// SwitchedByNothing: the task cannot be switched off here.
	SwitchedByNothing SwitchedBy = "always"
)

// Group is the section of the Background work page a task is shown in.
type Group string

const (
	GroupSessions        Group = "sessions"
	GroupModels          Group = "models"
	GroupProjectsAndWork Group = "projects_and_work"
	GroupUpkeep          Group = "upkeep"
	GroupRecords         Group = "records"
	GroupRepositories    Group = "repositories"
	// GroupHarnesses holds the work the server does for each harness — its
	// updater and the sync of its session files — under a section per
	// harness (Task.Harness), and the work of the whole group, which names no
	// harness, above them.
	GroupHarnesses Group = "harnesses"
)

// Task is one piece of background work. See README.md for each field.
type Task struct {
	Key         string
	Title       string
	Description string
	Group       Group
	Kind        Kind
	// Harness is the harness whose section of GroupHarnesses shows the task,
	// or empty for a task of no one harness.
	Harness msg.Harness
	// RepositoryID identifies the repo whose default branch this job updates.
	RepositoryID int64
	// ActsAsPrincipal says the task's runs act as a service principal of its
	// own (the worker programs), which the view reports and a person can
	// change with PUT /background-work/tasks/{key}/principal.
	ActsAsPrincipal bool

	// Scheduled tasks only.
	DefaultSchedule   string
	DefaultEnabled    bool
	DefaultTimeout    time.Duration
	RecognizesCommand func(command string) bool
	// MergesMatchingJobs: every switched-on shell job RecognizesCommand
	// matches becomes this one task's job at once, the first by id kept and
	// the others switched off. For a task whose settings hold a list (boards,
	// accounts) that older jobs each ran one item of. It needs
	// SeedFromAdoptedCommands, which keeps every job's item.
	MergesMatchingJobs bool
	// SeedFromAdoptedCommands, when set, stores what the task keeps of the
	// shell jobs it takes over (the arguments their commands passed) before
	// the adoption commits. An error leaves every job as it was.
	SeedFromAdoptedCommands func(commands []string) error
	Run                     func(ctx context.Context) (output string, err error)
	// FormerKeys are keys the task had before it was renamed. A built-in job
	// that names one of them, while no job names Key, becomes the task's job
	// at start, keeping its id, schedule, switch and runs.
	FormerKeys []string

	// Continuous tasks only.
	SwitchedBy        SwitchedBy
	EnabledSettingKey string
	AppliesAtRestart  bool

	// Every stored setting the task reads, shown and edited in its row.
	SettingKeys []string

	// Problem, when set, says why the task cannot work as its row shows on
	// this server right now, or "" when it can: a setting its run needs is
	// not set, or something it looked for at start was missing. The view
	// answers it as the row's problem.
	Problem func() string
}

var taskKeyPattern = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// Registry holds every task in the order the page shows them.
type Registry struct {
	tasks []Task
	byKey map[string]int
}

// NewRegistry checks each task and refuses a list a page or the scheduler
// could not use.
func NewRegistry(tasks ...Task) (*Registry, error) {
	registry := &Registry{byKey: make(map[string]int, len(tasks))}
	for _, task := range tasks {
		if err := registry.add(task); err != nil {
			return nil, err
		}
	}
	return registry, nil
}

func (registry *Registry) add(task Task) error {
	if !taskKeyPattern.MatchString(task.Key) {
		return fmt.Errorf("background work: task key %q is not snake_case", task.Key)
	}
	if _, taken := registry.byKey[task.Key]; taken {
		return fmt.Errorf("background work: task key %q is used twice", task.Key)
	}
	if task.Title == "" || task.Description == "" {
		return fmt.Errorf("background work: task %q needs a title and a description", task.Key)
	}
	if task.Harness != "" && task.Group != GroupHarnesses {
		return fmt.Errorf("background work: task %q names harness %s, so it belongs in group %s, not %s", task.Key, task.Harness, GroupHarnesses, task.Group)
	}
	if (task.Group == GroupRepositories) != (task.RepositoryID > 0) {
		return fmt.Errorf("background work: only repository tasks must name a repository ID, check %q", task.Key)
	}
	if err := registry.checkFormerKeys(task); err != nil {
		return err
	}
	switch task.Kind {
	case KindScheduled:
		if task.DefaultSchedule == "" || task.Run == nil || task.RecognizesCommand == nil {
			return fmt.Errorf("background work: scheduled task %q needs a default schedule, Run and RecognizesCommand", task.Key)
		}
		if task.SwitchedBy != "" || task.EnabledSettingKey != "" || task.AppliesAtRestart {
			return fmt.Errorf("background work: scheduled task %q is switched by its job, not a setting", task.Key)
		}
		if task.MergesMatchingJobs && task.SeedFromAdoptedCommands == nil {
			return fmt.Errorf("background work: scheduled task %q merges the jobs it takes over, so it needs SeedFromAdoptedCommands to keep what each ran", task.Key)
		}
	case KindContinuous:
		if task.Run != nil || task.DefaultSchedule != "" || task.RecognizesCommand != nil || len(task.FormerKeys) > 0 || task.MergesMatchingJobs || task.SeedFromAdoptedCommands != nil {
			return fmt.Errorf("background work: continuous task %q has no job, so no schedule, Run, RecognizesCommand, former keys or adoption", task.Key)
		}
		switch task.SwitchedBy {
		case SwitchedBySetting, SwitchedByModelRole:
			if task.EnabledSettingKey == "" {
				return fmt.Errorf("background work: task %q is switched by a setting but names none", task.Key)
			}
		case SwitchedByNothing:
			if task.EnabledSettingKey != "" {
				return fmt.Errorf("background work: task %q cannot be switched off, so it names no setting", task.Key)
			}
		case SwitchedBySchedulerJob:
			return fmt.Errorf("background work: continuous task %q has no job to be switched by", task.Key)
		default:
			return fmt.Errorf("background work: continuous task %q has unknown switched_by %q", task.Key, task.SwitchedBy)
		}
	default:
		return fmt.Errorf("background work: task %q has unknown kind %q", task.Key, task.Kind)
	}
	registry.byKey[task.Key] = len(registry.tasks)
	registry.tasks = append(registry.tasks, task)
	return nil
}

// checkFormerKeys refuses a former key that is not snake_case, or that any
// task holds as its key or former key: a job naming it would have two tasks
// to become.
func (registry *Registry) checkFormerKeys(task Task) error {
	for _, former := range task.FormerKeys {
		if !taskKeyPattern.MatchString(former) {
			return fmt.Errorf("background work: task %q has former key %q, which is not snake_case", task.Key, former)
		}
		if former == task.Key {
			return fmt.Errorf("background work: task %q names its own key as a former key", task.Key)
		}
		for _, other := range registry.tasks {
			if other.Key == former || slices.Contains(other.FormerKeys, former) {
				return fmt.Errorf("background work: tasks %q and %q both claim key %q", task.Key, other.Key, former)
			}
		}
	}
	for _, other := range registry.tasks {
		if slices.Contains(other.FormerKeys, task.Key) {
			return fmt.Errorf("background work: task %q has the key task %q had before", task.Key, other.Key)
		}
	}
	return nil
}

// Tasks answers every task in page order.
func (registry *Registry) Tasks() []Task {
	return append([]Task(nil), registry.tasks...)
}

// Task answers the task with key.
func (registry *Registry) Task(key string) (Task, bool) {
	index, found := registry.byKey[key]
	if !found {
		return Task{}, false
	}
	return registry.tasks[index], true
}

// ScheduledTasks answers the tasks that are built-in scheduler jobs.
func (registry *Registry) ScheduledTasks() []Task {
	var scheduled []Task
	for _, task := range registry.tasks {
		if task.Kind == KindScheduled {
			scheduled = append(scheduled, task)
		}
	}
	return scheduled
}

// View is the answer of GET /background-work.
type View struct {
	Tasks []TaskView `json:"tasks"`
	// Harnesses describes each harness a task names, in the order its first
	// task stands: what the page shows at the head of the harness's section.
	Harnesses []HarnessView `json:"harnesses"`
	// PrincipalChoices are the principals a task that acts as one may be
	// pointed at: every principal principal-store marks
	// holds_service_principal_tokens and is not disabled, in principal-store's
	// order.
	PrincipalChoices []PrincipalView `json:"principal_choices"`
}

// HarnessView is the head of a harness's section: its name, and the version
// of its command-line program installed here and the newest its updater saw.
type HarnessView struct {
	Harness msg.Harness `json:"harness"`
	// Label, Emoji and Tint are the harness catalog's, for display only.
	Label string `json:"label"`
	Emoji string `json:"emoji,omitempty"`
	Tint  string `json:"tint,omitempty"`
	// Program is the command the version is read from, such as claude.
	Program string `json:"program,omitempty"`
	// InstalledVersion is what `<program> --version` says now, read at most a
	// minute ago; InstalledVersionError says why it could not be read.
	InstalledVersion       string     `json:"installed_version,omitempty"`
	InstalledVersionError  string     `json:"installed_version_error,omitempty"`
	InstalledVersionReadAt *time.Time `json:"installed_version_read_at,omitempty"`
	// NewestVersion is the newest release the updater saw at its last run,
	// at NewestVersionCheckedAt; empty when it has not run or could not read
	// one.
	NewestVersion          string     `json:"newest_version,omitempty"`
	NewestVersionCheckedAt *time.Time `json:"newest_version_checked_at,omitempty"`
}

// PrincipalView is a principal-store principal: its id, and its name for
// display only.
type PrincipalView struct {
	ID          string `json:"id"`
	DisplayName string `json:"display_name"`
}

// TaskView is one task as the page draws it.
type TaskView struct {
	Key               string               `json:"key"`
	Title             string               `json:"title"`
	Description       string               `json:"description"`
	Group             Group                `json:"group"`
	Harness           msg.Harness          `json:"harness,omitempty"`
	Kind              Kind                 `json:"kind"`
	Enabled           bool                 `json:"enabled"`
	SwitchedBy        SwitchedBy           `json:"switched_by"`
	EnabledSettingKey string               `json:"enabled_setting_key,omitempty"`
	AppliesAtRestart  bool                 `json:"applies_at_restart,omitempty"`
	Job               *JobView             `json:"job,omitempty"`
	LastRun           *RunView             `json:"last_run,omitempty"`
	Settings          []msg.ServiceSetting `json:"settings"`
	Problem           string               `json:"problem,omitempty"`
	RepositoryID      int64                `json:"repository_id,omitempty"`
	DeployedCommit    string               `json:"deployed_commit,omitempty"`
	// ActsAsPrincipal says the task's runs act as a service principal, which
	// PUT /background-work/tasks/{key}/principal changes. Principal is the one
	// recorded, absent until the task's first run makes one.
	ActsAsPrincipal bool           `json:"acts_as_principal,omitempty"`
	Principal       *PrincipalView `json:"principal,omitempty"`
}

// JobView is a scheduled task's built-in job.
type JobView struct {
	ID             int64      `json:"id"`
	Schedule       string     `json:"schedule"`
	Enabled        bool       `json:"enabled"`
	HoldUntil      *time.Time `json:"hold_until,omitempty"`
	TimeoutSeconds int        `json:"timeout_seconds"`
	NextRunAt      *time.Time `json:"next_run_at,omitempty"`
}

// RunView is the newest run of a scheduled task's job. Its output is read
// from the scheduler's runs route.
type RunView struct {
	ID         int64      `json:"id"`
	Status     string     `json:"status"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
}

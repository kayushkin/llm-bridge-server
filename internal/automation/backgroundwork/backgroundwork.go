// Package backgroundwork is the one list of everything this server does on its
// own: the built-in scheduler jobs and the passes that run inside it. README.md
// in this folder is the contract.
package backgroundwork

import (
	"context"
	"fmt"
	"regexp"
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
)

// Task is one piece of background work. See README.md for each field.
type Task struct {
	Key         string
	Title       string
	Description string
	Group       Group
	Kind        Kind

	// Scheduled tasks only.
	DefaultSchedule   string
	DefaultEnabled    bool
	DefaultTimeout    time.Duration
	RecognizesCommand func(command string) bool
	Run               func(ctx context.Context) (output string, err error)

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
	switch task.Kind {
	case KindScheduled:
		if task.DefaultSchedule == "" || task.Run == nil || task.RecognizesCommand == nil {
			return fmt.Errorf("background work: scheduled task %q needs a default schedule, Run and RecognizesCommand", task.Key)
		}
		if task.SwitchedBy != "" || task.EnabledSettingKey != "" || task.AppliesAtRestart {
			return fmt.Errorf("background work: scheduled task %q is switched by its job, not a setting", task.Key)
		}
	case KindContinuous:
		if task.Run != nil || task.DefaultSchedule != "" || task.RecognizesCommand != nil {
			return fmt.Errorf("background work: continuous task %q has no job, so no schedule, Run or RecognizesCommand", task.Key)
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
}

// TaskView is one task as the page draws it.
type TaskView struct {
	Key               string               `json:"key"`
	Title             string               `json:"title"`
	Description       string               `json:"description"`
	Group             Group                `json:"group"`
	Kind              Kind                 `json:"kind"`
	Enabled           bool                 `json:"enabled"`
	SwitchedBy        SwitchedBy           `json:"switched_by"`
	EnabledSettingKey string               `json:"enabled_setting_key,omitempty"`
	AppliesAtRestart  bool                 `json:"applies_at_restart,omitempty"`
	Job               *JobView             `json:"job,omitempty"`
	LastRun           *RunView             `json:"last_run,omitempty"`
	Settings          []msg.ServiceSetting `json:"settings"`
	Problem           string               `json:"problem,omitempty"`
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

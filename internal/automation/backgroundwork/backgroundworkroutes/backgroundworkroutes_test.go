package backgroundworkroutes

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/automation/backgroundwork"
	schedulerdb "github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/db"
	"github.com/kayushkin/llm-bridge/msg"
	"github.com/kayushkin/llm-bridge/servicesettings"
)

type memoryStoredValues map[string]string

func (stored memoryStoredValues) Load() (map[string]string, error) { return stored, nil }
func (stored memoryStoredValues) Save(key, value string) error {
	stored[key] = value
	return nil
}

type fakeJobs struct {
	jobs []schedulerdb.Job
	runs []schedulerdb.RunHeader
}

func (jobs fakeJobs) ListJobs() ([]schedulerdb.Job, error)          { return jobs.jobs, nil }
func (jobs fakeJobs) LatestRuns() ([]schedulerdb.RunHeader, error) { return jobs.runs, nil }

type fakeScheduler struct {
	runsOff bool
	next    time.Time
}

func (scheduler fakeScheduler) NextRunAt(job schedulerdb.Job, _ time.Time) (time.Time, bool) {
	if scheduler.runsOff || !job.Enabled {
		return time.Time{}, false
	}
	return scheduler.next, true
}

func (scheduler fakeScheduler) RunsSwitchedOff() (bool, string) {
	if scheduler.runsOff {
		return true, "scheduler.runs.enabled is off on this server"
	}
	return false, ""
}

func testSettings(t *testing.T) *servicesettings.Registry {
	t.Helper()
	behavior := msg.ServiceSettingKindBehavior
	settings, err := servicesettings.New("test", []string{"TEST_"}, []servicesettings.Definition{
		{Key: "loop.enabled", EnvironmentVariable: "TEST_LOOP_ENABLED", Kind: behavior, ValueType: msg.ServiceSettingValueTypeBoolean, Editable: true, Default: "true", Description: "Loop."},
		{Key: "pass.model_role", EnvironmentVariable: "TEST_PASS_MODEL_ROLE", Kind: behavior, ValueType: msg.ServiceSettingValueTypeModelRole, Editable: true, Description: "Pass."},
		{Key: "restart.enabled", EnvironmentVariable: "TEST_RESTART_ENABLED", Kind: behavior, ValueType: msg.ServiceSettingValueTypeBoolean, Editable: true, Default: "false", Description: "At start."},
		{Key: "reaper.timeout", EnvironmentVariable: "TEST_REAPER_TIMEOUT", Kind: behavior, ValueType: msg.ServiceSettingValueTypeDuration, Editable: true, Default: "15m", Description: "Reaper."},
	}, servicesettings.MapEnvironment(nil))
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.AttachStoredValues(memoryStoredValues{}, nil); err != nil {
		t.Fatal(err)
	}
	return settings
}

func scheduledTask(key string, problem string) backgroundwork.Task {
	task := backgroundwork.Task{Key: key, Title: "Task " + key, Description: "Runs " + key + ".", Group: backgroundwork.GroupUpkeep, Kind: backgroundwork.KindScheduled,
		DefaultSchedule: "0 4 * * *", RecognizesCommand: func(command string) bool { return strings.Contains(command, "/"+key) },
		Run: func(context.Context) (string, error) { return "", nil }}
	if problem != "" {
		task.Problem = func() string { return problem }
	}
	return task
}

func testRegistry(t *testing.T) *backgroundwork.Registry {
	t.Helper()
	registry, err := backgroundwork.NewRegistry(
		scheduledTask("scan", ""),
		scheduledTask("dump", "database.dumps.directory is not set."),
		backgroundwork.Task{Key: "loop", Title: "Loop", Description: "Loops.", Group: backgroundwork.GroupSessions, Kind: backgroundwork.KindContinuous,
			SwitchedBy: backgroundwork.SwitchedBySetting, EnabledSettingKey: "loop.enabled", SettingKeys: []string{"loop.enabled"}},
		backgroundwork.Task{Key: "pass", Title: "Pass", Description: "Passes.", Group: backgroundwork.GroupModels, Kind: backgroundwork.KindContinuous,
			SwitchedBy: backgroundwork.SwitchedByModelRole, EnabledSettingKey: "pass.model_role", SettingKeys: []string{"pass.model_role"}},
		backgroundwork.Task{Key: "restart", Title: "Restart", Description: "At start.", Group: backgroundwork.GroupRecords, Kind: backgroundwork.KindContinuous,
			SwitchedBy: backgroundwork.SwitchedBySetting, EnabledSettingKey: "restart.enabled", AppliesAtRestart: true, SettingKeys: []string{"restart.enabled"}},
		backgroundwork.Task{Key: "reaper", Title: "Reaper", Description: "Reaps.", Group: backgroundwork.GroupSessions, Kind: backgroundwork.KindContinuous,
			SwitchedBy: backgroundwork.SwitchedByNothing, SettingKeys: []string{"reaper.timeout"}},
	)
	if err != nil {
		t.Fatal(err)
	}
	return registry
}

func taskByKey(t *testing.T, view backgroundwork.View, key string) backgroundwork.TaskView {
	t.Helper()
	for _, task := range view.Tasks {
		if task.Key == key {
			return task
		}
	}
	t.Fatalf("the view has no task %s", key)
	return backgroundwork.TaskView{}
}

func TestTheViewDescribesEveryTaskAsThePageDrawsIt(t *testing.T) {
	settings := testSettings(t)
	hold := time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)
	next := time.Date(2026, 12, 10, 4, 0, 0, 0, time.UTC)
	started := time.Date(2026, 12, 9, 4, 0, 0, 0, time.UTC)
	jobs := fakeJobs{
		jobs: []schedulerdb.Job{
			{ID: 12, Name: "Task scan", Schedule: "*/15 * * * *", Type: schedulerdb.JobTypeBuiltin, BuiltinTask: "scan", Enabled: true, HoldUntil: &hold, TimeoutSecs: 60},
			{ID: 30, Name: "old dump", Schedule: "30 3 * * *", Type: "shell", Command: "llm-bridge postgres /dump", Enabled: true},
			{ID: 31, Name: "older dump", Schedule: "30 3 * * *", Type: "shell", Command: "llm-bridge postgres /dump", Enabled: true},
		},
		runs: []schedulerdb.RunHeader{{ID: 7, JobID: 12, Status: "success", StartedAt: started, FinishedAt: &started}},
	}
	routes := New(Dependencies{Registry: testRegistry(t), Jobs: jobs, Scheduler: fakeScheduler{next: next}, Settings: settings})
	if err := settings.Set("restart.enabled", "true"); err != nil {
		t.Fatal(err)
	}

	recorder := httptest.NewRecorder()
	routes.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/background-work", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("GET /background-work = %d %s", recorder.Code, recorder.Body)
	}
	var view backgroundwork.View
	if err := json.Unmarshal(recorder.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if keys := len(view.Tasks); keys != 6 || view.Tasks[0].Key != "scan" || view.Tasks[5].Key != "reaper" {
		t.Fatalf("tasks = %+v; want all six in registry order", view.Tasks)
	}

	scan := taskByKey(t, view, "scan")
	if !scan.Enabled || scan.SwitchedBy != backgroundwork.SwitchedBySchedulerJob || scan.Problem != "" {
		t.Errorf("scan = %+v; want enabled by its job, no problem", scan)
	}
	if scan.Job == nil || scan.Job.ID != 12 || scan.Job.Schedule != "*/15 * * * *" || scan.Job.TimeoutSeconds != 60 ||
		scan.Job.HoldUntil == nil || !scan.Job.HoldUntil.Equal(hold) || scan.Job.NextRunAt == nil || !scan.Job.NextRunAt.Equal(next) {
		t.Errorf("scan's job = %+v", scan.Job)
	}
	if scan.LastRun == nil || scan.LastRun.ID != 7 || scan.LastRun.Status != "success" {
		t.Errorf("scan's last run = %+v", scan.LastRun)
	}

	dump := taskByKey(t, view, "dump")
	if dump.Job != nil || dump.Enabled || !strings.Contains(dump.Problem, "30, 31") || !strings.Contains(dump.Problem, "database.dumps.directory is not set.") {
		t.Errorf("dump = %+v; want no job, and a problem naming both shell jobs and its own", dump)
	}

	loop := taskByKey(t, view, "loop")
	if !loop.Enabled || loop.SwitchedBy != backgroundwork.SwitchedBySetting || loop.EnabledSettingKey != "loop.enabled" ||
		len(loop.Settings) != 1 || loop.Settings[0].Key != "loop.enabled" || !loop.Settings[0].Editable || loop.Settings[0].Value != "true" {
		t.Errorf("loop = %+v", loop)
	}
	if pass := taskByKey(t, view, "pass"); pass.Enabled || pass.SwitchedBy != backgroundwork.SwitchedByModelRole {
		t.Errorf("pass with an empty role = %+v; want off", pass)
	}
	if reaper := taskByKey(t, view, "reaper"); !reaper.Enabled || reaper.SwitchedBy != backgroundwork.SwitchedByNothing {
		t.Errorf("reaper = %+v; want always on", reaper)
	}
	restart := taskByKey(t, view, "restart")
	if !restart.Enabled || !restart.AppliesAtRestart || !strings.Contains(restart.Problem, "restart.enabled") || !strings.Contains(restart.Problem, "restart") {
		t.Errorf("restart switched on after start = %+v; want a problem saying it applies at the next restart", restart)
	}
}

func TestTheViewSaysWhenRunsAreOff(t *testing.T) {
	jobs := fakeJobs{jobs: []schedulerdb.Job{{ID: 12, Schedule: "*/15 * * * *", Type: schedulerdb.JobTypeBuiltin, BuiltinTask: "scan", Enabled: true}}}
	routes := New(Dependencies{Registry: testRegistry(t), Jobs: jobs, Scheduler: fakeScheduler{runsOff: true}, Settings: testSettings(t)})
	view, err := routes.View()
	if err != nil {
		t.Fatal(err)
	}
	scan := taskByKey(t, view, "scan")
	if !strings.Contains(scan.Problem, "scheduler.runs.enabled is off") || scan.Job == nil || scan.Job.NextRunAt != nil {
		t.Errorf("scan with runs off = %+v; want the problem and no next run", scan)
	}
	if loop := taskByKey(t, view, "loop"); loop.Problem != "" {
		t.Errorf("a continuous task's problem with scheduler runs off = %q; want none", loop.Problem)
	}
}

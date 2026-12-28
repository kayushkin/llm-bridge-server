package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge/servicesettings"

	"github.com/kayushkin/llm-bridge-server/internal/access/principals"
	"github.com/kayushkin/llm-bridge-server/internal/access/requestcaller"
	"github.com/kayushkin/llm-bridge-server/internal/automation/backgroundwork"
	"github.com/kayushkin/llm-bridge-server/internal/automation/backgroundwork/backgroundworkroutes"
	"github.com/kayushkin/llm-bridge-server/internal/automation/backgroundwork/harnesstasks"
	"github.com/kayushkin/llm-bridge-server/internal/automation/backgroundwork/servertasks"
	schedulerconfig "github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/config"
	"github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/db"
	"github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/eventtriggers"
	"github.com/kayushkin/llm-bridge-server/internal/config"
	"github.com/kayushkin/llm-bridge-server/internal/incomingmessages"
	"github.com/kayushkin/llm-bridge-server/internal/repositories/gitactivity"
	"github.com/kayushkin/llm-bridge-server/internal/repositories/repos"
	"github.com/kayushkin/llm-bridge-server/internal/server"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge-server/internal/store/storetest"
	"github.com/kayushkin/llm-bridge-server/postgresstorage/postgrestest"
	"github.com/kayushkin/llm-bridge/msg"
)

// The tests below boot the scheduler the way main does, through
// enableScheduler, on a Postgres database of the test's own. They read what
// the boot did from the scheduler's own tables, through a second pool, and
// from its routes on the server it was enabled on. Each server has the
// incoming_messages module open, as main opens it before the scheduler, so
// the event triggers have their messages to read.

const schedulerBootTestServiceToken = "scheduler-boot-test-service-token-of-32-bytes-or-more"

const schedulerBootTestSigningKey = "scheduler-boot-test-signing-key-of-32-bytes-or-more"

// schedulerBootTestNotesURL is an address no test calls: an agent job writes
// it into its prompt and never reaches it here.
const schedulerBootTestNotesURL = "http://notes.invalid/notes"

type schedulerBoot struct {
	server *server.Server
	// bridgeStore is the server's own store.
	bridgeStore *store.Store
	// cfg is the configuration the server was built from: its settings are
	// the server's own registry, with the stored values attached, so a
	// change through PUT /settings reaches what the boot reads.
	cfg *config.Config
	url string
}

// newSchedulerBoot is a database and a server for one boot, with the
// scheduler settings the test names on top of the defaults.
func newSchedulerBoot(t *testing.T, settings map[string]string) *schedulerBoot {
	t.Helper()
	boot := newSchedulerBootWithoutIncomingMessages(t, settings)
	cfg := schedulerBootConfig(t, settings)
	cfg.PostgresURL = boot.url
	closeIncomingMessages, err := enableIncomingMessages(context.Background(), cfg, boot.server)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(closeIncomingMessages)
	closeSessionSubscriptions, err := enableSessionSubscriptions(context.Background(), cfg, boot.server)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(closeSessionSubscriptions)
	return boot
}

func newSchedulerBootWithoutIncomingMessages(t *testing.T, settings map[string]string) *schedulerBoot {
	t.Helper()
	database := postgrestest.NewDatabase(t)
	cfg := schedulerBootConfig(t, settings)
	cfg.PostgresURL = database.URL()
	bridgeStore := storetest.New(t)
	return &schedulerBoot{
		server:      server.New(bridgeStore, nil, nil, nil, nil, nil, cfg),
		bridgeStore: bridgeStore,
		cfg:         cfg,
		url:         database.URL(),
	}
}

func schedulerBootConfig(t *testing.T, settings map[string]string) *config.Config {
	t.Helper()
	directory := t.TempDir()
	variables := map[string]string{
		"LLMBRIDGE_BRIDGE_PREFS":     filepath.Join(directory, "bridge-prefs.json"),
		"LLMBRIDGE_CONFORMANCE_PATH": filepath.Join(directory, "conformance.json"),
		"LLMBRIDGE_DB_PATH":          filepath.Join(directory, "bridge.db"),
		"LLMBRIDGE_HEALTHCHECK_URL":  "http://localhost:0",
		"LLMBRIDGE_LISTEN_ADDR":      "127.0.0.1:0",
		"LLMBRIDGE_SNAPSHOT_GIT":     filepath.Join(directory, "snapshots.git"),
	}
	for name, value := range settings {
		variables[name] = value
	}
	cfg, err := config.LoadFrom(servicesettings.MapEnvironment(variables))
	if err != nil {
		t.Fatal(err)
	}
	cfg.ServiceToken = schedulerBootTestServiceToken
	cfg.DemoLoginSigningKey = schedulerBootTestSigningKey
	return cfg
}

// boot runs enableScheduler on the boot's database, with the background work
// main builds, and stops what it started when the test ends.
func (boot *schedulerBoot) boot(t *testing.T) error {
	t.Helper()
	closeScheduler, err := enableScheduler(context.Background(), boot.cfg, boot.server, boot.backgroundWork(t))
	if err == nil {
		t.Cleanup(closeScheduler)
	}
	return err
}

// shellThatRunsNothing stands in for the login shell, so a boot never runs
// the harnesses' programs.
type shellThatRunsNothing struct{}

func (shellThatRunsNothing) Run(context.Context, string) (string, error) {
	return "", errors.New("a test runs no program")
}

// backgroundWork is the registry main builds, on the boot's server, and what
// GET /background-work reads beside the scheduler, with no principals.
func (boot *schedulerBoot) backgroundWork(t *testing.T) backgroundworkroutes.Dependencies {
	t.Helper()
	harnessTasks, err := harnesstasks.New(harnesstasks.Dependencies{Store: boot.bridgeStore, Settings: boot.cfg.Settings, Shell: shellThatRunsNothing{},
		ModelLists: boot.bridgeStore, RegisteredModelIDs: func() (map[string]bool, error) { return map[string]bool{}, nil },
		ReadModelList: func(context.Context, msg.Harness) (msg.HarnessModelList, error) {
			return msg.HarnessModelList{}, errors.New("a test runs no wrapper")
		}})
	if err != nil {
		t.Fatal(err)
	}
	repositories := boot.server.RepositoriesForBackgroundWork()
	registry, err := servertasks.NewRegistry(servertasks.Dependencies{Settings: boot.cfg.Settings, Repositories: repositories,
		HTTPClientToThisServer: boot.server.HTTPClientToThisServer, PostgresURL: boot.url, HarnessTasks: harnessTasks.Tasks()})
	if err != nil {
		t.Fatal(err)
	}
	return backgroundworkroutes.Dependencies{Registry: registry, Repositories: repositories, Harnesses: harnessTasks, TaskPrincipals: boot.bridgeStore.BackgroundWorkPrincipals,
		ServicePrincipals: func(context.Context) ([]*principals.Principal, error) { return nil, nil }}
}

// store opens the scheduler's tables on the boot's database, provisioning
// and migrating them as a boot does, so a test can seed rows before the boot
// and read them after it.
func (boot *schedulerBoot) store(t *testing.T) *db.Store {
	t.Helper()
	pool, err := openSchedulerModule(context.Background(), boot.url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pool.Close() })
	return db.New(pool)
}

func (boot *schedulerBoot) request(t *testing.T, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set(requestcaller.ServiceTokenHeader, schedulerBootTestServiceToken)
	recorder := httptest.NewRecorder()
	boot.server.ServeHTTP(recorder, request)
	return recorder
}

// strandRun leaves a run marked running, as a process that stopped in the
// middle of a job leaves it.
func strandRun(t *testing.T, store *db.Store, job *db.Job) *db.Run {
	t.Helper()
	run, err := store.CreateRun(job.ID)
	if err != nil {
		t.Fatal(err)
	}
	return run
}

func runStatus(t *testing.T, store *db.Store, job *db.Job, runID int64) string {
	t.Helper()
	runs, err := store.ListRuns(job.ID, db.MaxRunsListed)
	if err != nil {
		t.Fatal(err)
	}
	for _, run := range runs {
		if run.ID == runID {
			return run.Status
		}
	}
	t.Fatalf("job %d has no run %d", job.ID, runID)
	return ""
}

// runsOn is the boot settings with scheduler jobs running, the default, and
// an agent job's notes address no test reaches.
func runsOn(extra map[string]string) map[string]string {
	settings := map[string]string{
		"LLMBRIDGE_SCHEDULER_NOTES_URL": schedulerBootTestNotesURL,
	}
	for name, value := range extra {
		settings[name] = value
	}
	return settings
}

// runsOff is runsOn with scheduler.runs.enabled off.
func runsOff() map[string]string {
	return runsOn(map[string]string{"LLMBRIDGE_SCHEDULER_RUNS_ENABLED": "false"})
}

// Whether runs are on or off, the boot closes every run the last process left
// going as interrupted before its first tick, and only those: only this
// process runs jobs. With runs off the jobs are still served, and run now is
// refused naming the switch.
func TestTheSchedulerClosesTheRunsTheLastProcessLeftGoing(t *testing.T) {
	for _, settings := range []map[string]string{runsOn(nil), runsOff()} {
		boot := newSchedulerBoot(t, settings)
		store := boot.store(t)
		job, err := store.CreateJob("nightly digest", "0 6 * * *", "true")
		if err != nil {
			t.Fatal(err)
		}
		stranded := strandRun(t, store, job)
		finished := strandRun(t, store, job)
		if _, err := store.FinishRun(finished.ID, "success", "done"); err != nil {
			t.Fatal(err)
		}
		unfollowed, err := store.CreateJob("every minute", "* * * * *", "true")
		if err != nil {
			t.Fatal(err)
		}
		strandRun(t, store, unfollowed)
		// A job that follows the digest's runs, so they go to the feed;
		// nothing follows the every-minute job's.
		if _, err := store.CreateJobFull(db.Job{Name: "after the digest", Type: "shell", Command: "true", Enabled: true,
			EventTrigger: &eventtriggers.Trigger{MessageKind: incomingmessages.SchedulerRunFinishedKind, Conditions: []eventtriggers.Condition{
				{Field: "job_id", Equals: []byte(fmt.Sprint(job.ID))}}}}); err != nil {
			t.Fatal(err)
		}
		if err := boot.boot(t); err != nil {
			t.Fatalf("enableScheduler with %v = %v", settings, err)
		}
		if status := runStatus(t, store, job, stranded.ID); status != "interrupted" {
			t.Errorf("with %v, a run left going is %q after the boot; want interrupted", settings, status)
		}
		if status := runStatus(t, store, job, finished.ID); status != "success" {
			t.Errorf("with %v, a finished run is %q after the boot; want it left success", settings, status)
		}
		// The interrupted run is a finished run like any other, so the feed
		// is told of it; the run that had finished before is not told again,
		// and the every-minute job's run is not told at all.
		messages, err := boot.server.IncomingMessagesFeed().ReadAfter(context.Background(), incomingmessages.SchedulerRunFinishedKind, 0, 10)
		if err != nil || len(messages) != 1 {
			t.Fatalf("with %v, scheduler_run_finished messages %+v (%v); want the interrupted run's", settings, messages, err)
		}
		var told incomingmessages.SchedulerRunFinished
		if err := json.Unmarshal(messages[0].Body, &told); err != nil || told.RunID != stranded.ID || told.JobID != job.ID || told.JobName != "nightly digest" || told.Status != "interrupted" {
			t.Fatalf("with %v, told %+v (%v)", settings, told, err)
		}
		listed := boot.request(t, "GET", "/scheduler/api/jobs", "")
		if listed.Code != http.StatusOK || !strings.Contains(listed.Body.String(), "nightly digest") {
			t.Fatalf("GET /scheduler/api/jobs = %d %s", listed.Code, listed.Body)
		}
	}
}

// scheduler.runs.enabled is read each time a run would start: switched off
// through PUT /settings, run now is refused naming it; switched on again, the
// same job runs, with no restart.
func TestTheRunsSwitchAppliesWithNoRestart(t *testing.T) {
	boot := newSchedulerBoot(t, runsOn(nil))
	store := boot.store(t)
	job, err := store.CreateJob("nightly digest", "0 6 * * *", "true")
	if err != nil {
		t.Fatal(err)
	}
	if err := boot.boot(t); err != nil {
		t.Fatal(err)
	}
	runNowPath := fmt.Sprintf("/scheduler/api/jobs/%d/run", job.ID)

	if switched := boot.request(t, "PUT", "/settings/"+config.SettingSchedulerRunsEnabled, `{"value":"false"}`); switched.Code != http.StatusOK {
		t.Fatalf("PUT %s false = %d %s", config.SettingSchedulerRunsEnabled, switched.Code, switched.Body)
	}
	refused := boot.request(t, "POST", runNowPath, "")
	if refused.Code != http.StatusServiceUnavailable || !strings.Contains(refused.Body.String(), config.SettingSchedulerRunsEnabled) {
		t.Errorf("run now with runs switched off = %d %s; want 503 naming %s", refused.Code, refused.Body, config.SettingSchedulerRunsEnabled)
	}

	if switched := boot.request(t, "PUT", "/settings/"+config.SettingSchedulerRunsEnabled, `{"value":"true"}`); switched.Code != http.StatusOK {
		t.Fatalf("PUT %s true = %d %s", config.SettingSchedulerRunsEnabled, switched.Code, switched.Body)
	}
	if ran := boot.request(t, "POST", runNowPath, ""); ran.Code >= 300 {
		t.Fatalf("run now with runs switched on again = %d %s", ran.Code, ran.Body)
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		runs, err := store.ListRuns(job.ID, 10)
		if err != nil {
			t.Fatal(err)
		}
		if len(runs) == 1 && runs[0].Status == "success" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("runs after run now = %+v; want one success", runs)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// With no scheduler.notes_url, an agent job's prompt names this server's own
// /notes at its listen address.
func TestTheNotesAddressComesFromTheListenAddressWhenUnset(t *testing.T) {
	if got := schedulerNotesURL(schedulerBootConfig(t, nil)); got != "http://127.0.0.1:0/notes" {
		t.Errorf("notes address with none set = %q; want this server's own /notes", got)
	}
	if got := schedulerNotesURL(schedulerBootConfig(t, runsOn(nil))); got != schedulerBootTestNotesURL {
		t.Errorf("notes address with one set = %q; want %q", got, schedulerBootTestNotesURL)
	}
}

// Starting clears every hold whose time has run out, whether runs are on or
// off.
func TestTheSchedulerClearsExpiredHoldsAtStart(t *testing.T) {
	for _, settings := range []map[string]string{runsOn(nil), runsOff()} {
		boot := newSchedulerBoot(t, settings)
		store := boot.store(t)
		job, err := store.CreateJob("nightly digest", "0 6 * * *", "true")
		if err != nil {
			t.Fatal(err)
		}
		if err := store.SetHold(job.ID, time.Now().Add(-time.Hour)); err != nil {
			t.Fatal(err)
		}
		if err := boot.boot(t); err != nil {
			t.Fatalf("enableScheduler with %v: %v", settings, err)
		}
		after, err := store.GetJob(job.ID)
		if err != nil {
			t.Fatal(err)
		}
		if after.HoldUntil != nil {
			t.Errorf("with %v, a hold that ran out an hour ago is still set after the boot", settings)
		}
	}
}

// The boot gives every scheduled task of the registry its built-in job, and
// GET /background-work describes every task.
func TestTheBootCreatesTheBuiltinJobsAndDescribesThem(t *testing.T) {
	boot := newSchedulerBoot(t, runsOn(nil))
	store := boot.store(t)
	if err := boot.boot(t); err != nil {
		t.Fatal(err)
	}
	jobs, err := store.ListJobs()
	if err != nil {
		t.Fatal(err)
	}
	jobByTask := map[string]db.Job{}
	for _, job := range jobs {
		jobByTask[job.BuiltinTask] = job
	}
	registry := boot.backgroundWork(t).Registry
	for _, task := range registry.ScheduledTasks() {
		job, found := jobByTask[task.Key]
		if !found {
			t.Errorf("no built-in job for %s after the boot", task.Key)
			continue
		}
		if job.Type != db.JobTypeBuiltin || job.Schedule != task.DefaultSchedule || job.Enabled != task.DefaultEnabled || job.Name != task.Title {
			t.Errorf("job of %s = %+v; want builtin on %q, enabled %t, named %q", task.Key, job, task.DefaultSchedule, task.DefaultEnabled, task.Title)
		}
	}
	answered := boot.request(t, "GET", "/background-work", "")
	if answered.Code != http.StatusOK {
		t.Fatalf("GET /background-work = %d %s", answered.Code, answered.Body)
	}
	var view backgroundwork.View
	if err := json.Unmarshal(answered.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if len(view.Tasks) != len(registry.Tasks()) {
		t.Fatalf("GET /background-work answered %d tasks; the registry has %d", len(view.Tasks), len(registry.Tasks()))
	}
	for _, task := range view.Tasks {
		if task.Kind == backgroundwork.KindScheduled && (task.Job == nil || task.SwitchedBy != backgroundwork.SwitchedBySchedulerJob) {
			t.Errorf("scheduled task %s = %+v; want its job, switched by it", task.Key, task)
		}
	}
	if sections := harnesstasks.HarnessesWithSections(); len(view.Harnesses) != len(sections) {
		t.Errorf("GET /background-work described %d harnesses; %d have sections", len(view.Harnesses), len(sections))
	}
	for _, harness := range view.Harnesses {
		if harness.Label == "" || harness.InstalledVersionError == "" {
			t.Errorf("harness %+v; want its label, and the version read the test refused", harness)
		}
	}
}

// storedAgentJobModelRole is a role no model-store holds, stored before the
// boot so a run that names it shows the boot attached the stored settings.
const storedAgentJobModelRole = "stored-agent-job-role"

// With runs on, an agent job reaches the agent executor, which reads its
// model role from the scheduler's stored settings.
func TestTheSchedulerWithRunsOnWiresTheAgentExecutor(t *testing.T) {
	boot := newSchedulerBoot(t, runsOn(nil))
	store := boot.store(t)
	if _, err := store.CreateJobFull(db.Job{Name: "agent digest", Schedule: "0 0 1 1 *", Type: "agent", Agent: "claude-code", Prompt: "say nothing", Enabled: false, TimeoutSecs: 5}); err != nil {
		t.Fatal(err)
	}
	if err := store.ServiceSettingValues().Save(schedulerconfig.SettingAgentJobModelRole, storedAgentJobModelRole); err != nil {
		t.Fatal(err)
	}
	if err := boot.boot(t); err != nil {
		t.Fatalf("enableScheduler with runs on = %v", err)
	}

	ran := boot.request(t, "POST", "/scheduler/api/jobs/1/run", "")
	if ran.Code >= 300 {
		t.Fatalf("run now = %d %s", ran.Code, ran.Body)
	}
	job, err := store.GetJob(1)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		runs, err := store.ListRuns(job.ID, db.MaxRunsListed)
		if err != nil {
			t.Fatal(err)
		}
		if len(runs) == 1 && runs[0].Status != "running" {
			// The test server has no model registry, so no session can start,
			// and the run says which role it asked for: the one in the stored
			// settings the boot handed the executor.
			if !strings.Contains(runs[0].Output, schedulerconfig.SettingAgentJobModelRole) {
				t.Fatalf("the agent job's run = %s %q; want the agent executor's failure reading %s", runs[0].Status, runs[0].Output, schedulerconfig.SettingAgentJobModelRole)
			}
			if !strings.Contains(runs[0].Output, "role="+storedAgentJobModelRole) {
				t.Fatalf("the agent job's run = %s %q; want the stored role %q, so the boot attached the stored settings", runs[0].Status, runs[0].Output, storedAgentJobModelRole)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the agent job's run did not finish in 30s: %+v", runs)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// With no incoming_messages module open, the boot stops before it touches a
// run, rather than booting on with event triggers that could never fire.
func TestTheSchedulerStopsTheBootWithoutIncomingMessages(t *testing.T) {
	boot := newSchedulerBootWithoutIncomingMessages(t, runsOn(nil))
	store := boot.store(t)
	job, err := store.CreateJob("nightly digest", "0 6 * * *", "true")
	if err != nil {
		t.Fatal(err)
	}
	err = boot.boot(t)
	if err == nil || !strings.Contains(err.Error(), "incoming_messages") {
		t.Fatalf("enableScheduler with no incoming_messages module = %v; want a refusal naming it", err)
	}
	if runs, err := store.ListRuns(job.ID, 10); err != nil || len(runs) != 0 {
		t.Fatalf("runs after a refused boot = %v, %v; want none", runs, err)
	}
}

// A message accepted into the incoming_messages module starts a run of the
// job whose event trigger it matches, through the boot main does.
func TestAnIncomingMessageStartsATriggeredJobThroughTheBoot(t *testing.T) {
	boot := newSchedulerBoot(t, runsOn(nil))
	store := boot.store(t)
	job, err := store.CreateJobFull(db.Job{Name: "answer on discord", Type: "agent", Agent: "claude-code", Prompt: "{{.body}}", Enabled: true,
		EventTrigger: &eventtriggers.Trigger{MessageKind: incomingmessages.ChatMessageReceivedKind, Conditions: []eventtriggers.Condition{
			{Field: "platform", Equals: []byte(`"discord"`)}}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := boot.boot(t); err != nil {
		t.Fatal(err)
	}
	feed := boot.server.IncomingMessagesFeed()
	for _, body := range []string{
		`{"event_id":"$telegram-1","platform":"telegram","body":"not this one"}`,
		`{"event_id":"$discord-1","platform":"discord","body":"this one"}`,
	} {
		if _, err := feed.Accept(context.Background(), incomingmessages.ChatMessageReceivedKind, []byte(body), ""); err != nil {
			t.Fatal(err)
		}
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		runs, err := store.ListRuns(job.ID, 10)
		if err != nil {
			t.Fatal(err)
		}
		if len(runs) == 1 {
			delivered, err := store.EventTriggerDelivered(job.ID, "$discord-1")
			if err != nil {
				t.Fatal(err)
			}
			if delivered {
				return
			}
			// The run is written just before the delivery it answers.
		}
		if len(runs) > 1 {
			t.Fatalf("runs = %+v; want one, for the discord message only", runs)
		}
		if time.Now().After(deadline) {
			t.Fatal("no run was recorded against $discord-1 in 30s after it was accepted")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// The function the boot hands back stops the ticker and closes the pool, so a
// second boot on the same database starts.
func TestTheSchedulerBootsAgainAfterItsCloseFunctionRuns(t *testing.T) {
	boot := newSchedulerBoot(t, runsOn(nil))
	closeScheduler, err := enableScheduler(context.Background(), boot.cfg, boot.server, boot.backgroundWork(t))
	if err != nil {
		t.Fatalf("first boot = %v", err)
	}
	closeScheduler()
	if err := boot.boot(t); err != nil {
		t.Fatalf("second boot after close = %v", err)
	}
}

func TestBackgroundWorkDescribesAnOptInRepositoryUpdaterAndItsDeployment(t *testing.T) {
	boot := newSchedulerBoot(t, runsOn(nil))
	repoModule, err := repos.Module()
	if err != nil {
		t.Fatal(err)
	}
	graphModule, err := gitactivity.Module()
	if err != nil {
		t.Fatal(err)
	}
	database := postgrestest.NewDatabase(t, repoModule, graphModule)
	repositories := repos.New(database.Open(repoModule))
	if err := boot.server.EnableRepositories(repositories, nil, "no sync", gitactivity.New(database.Open(graphModule))); err != nil {
		t.Fatal(err)
	}
	repository := repos.Repo{Name: "example", Path: t.TempDir(), GitRemote: "https://example.invalid/repo.git"}
	if err := os.WriteFile(filepath.Join(repository.Path, "deploy.sh"), []byte("#!/bin/sh\nexit 1\n"), 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := repositories.UpsertRepo(&repository); err != nil {
		t.Fatal(err)
	}
	if _, err := repositories.SetProvenance(repository.ID, repos.ProvenanceOurs); err != nil {
		t.Fatal(err)
	}
	if err := boot.boot(t); err != nil {
		t.Fatal(err)
	}
	// Read the ledger at request time, even before the updater has run.
	revision := strings.Repeat("a", 40)
	if err := repositories.RecordDeployment(repository.ID, &repos.Deployment{CommitSHA: revision, DefaultBranch: "trunk", SourcePath: repository.Path}); err != nil {
		t.Fatal(err)
	}
	response := boot.request(t, http.MethodGet, "/background-work", "")
	var view backgroundwork.View
	if err := json.Unmarshal(response.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	for _, task := range view.Tasks {
		if task.RepositoryID != repository.ID {
			continue
		}
		if task.Enabled || task.Group != backgroundwork.GroupRepositories || task.Job == nil || task.DeployedCommit != revision || task.LastRun != nil || task.Problem != "" {
			t.Fatalf("wrong repository card: %+v", task)
		}
		return
	}
	t.Fatalf("missing repository update, HTTP %d", response.Code)
}

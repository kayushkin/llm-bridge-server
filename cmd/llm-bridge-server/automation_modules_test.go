package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge/servicesettings"

	"github.com/kayushkin/llm-bridge-server/internal/access/requestcaller"
	schedulerconfig "github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/config"
	"github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/db"
	"github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/eventtriggers"
	"github.com/kayushkin/llm-bridge-server/internal/incomingmessages"
	"github.com/kayushkin/llm-bridge-server/internal/config"
	"github.com/kayushkin/llm-bridge-server/internal/server"
	"github.com/kayushkin/llm-bridge-server/internal/store/storetest"
	"github.com/kayushkin/llm-bridge-server/postgresstorage/postgrestest"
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
	server   *server.Server
	settings map[string]string
	url      string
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
	return boot
}

func newSchedulerBootWithoutIncomingMessages(t *testing.T, settings map[string]string) *schedulerBoot {
	t.Helper()
	database := postgrestest.NewDatabase(t)
	cfg := schedulerBootConfig(t, settings)
	cfg.PostgresURL = database.URL()
	return &schedulerBoot{
		server:   server.New(storetest.New(t), nil, nil, nil, nil, nil, nil, cfg),
		settings: settings,
		url:      database.URL(),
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

// boot runs enableScheduler on the boot's database and stops what it started
// when the test ends.
func (boot *schedulerBoot) boot(t *testing.T) error {
	t.Helper()
	cfg := schedulerBootConfig(t, boot.settings)
	cfg.PostgresURL = boot.url
	closeScheduler, err := enableScheduler(context.Background(), cfg, boot.server)
	if err == nil {
		t.Cleanup(closeScheduler)
	}
	return err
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

func runsOn(extra map[string]string) map[string]string {
	settings := map[string]string{
		"LLMBRIDGE_SCHEDULER_RUNS_ENABLED": "true",
		"LLMBRIDGE_SCHEDULER_NOTES_URL":    schedulerBootTestNotesURL,
	}
	for name, value := range extra {
		settings[name] = value
	}
	return settings
}

// While scheduler.runs.enabled is off, the jobs are served and a run the last
// process left going is not touched: a standalone scheduler may still own it.
func TestTheSchedulerWithRunsOffServesItsJobsAndLeavesALiveRunAlone(t *testing.T) {
	boot := newSchedulerBoot(t, nil)
	store := boot.store(t)
	job, err := store.CreateJob("nightly digest", "0 6 * * *", "true")
	if err != nil {
		t.Fatal(err)
	}
	run := strandRun(t, store, job)
	if err := boot.boot(t); err != nil {
		t.Fatalf("enableScheduler with runs off = %v", err)
	}

	if status := runStatus(t, store, job, run.ID); status != "running" {
		t.Errorf("a run left going, after a boot with runs off, is %q; want it still running", status)
	}
	listed := boot.request(t, "GET", "/scheduler/api/jobs", "")
	if listed.Code != http.StatusOK || !strings.Contains(listed.Body.String(), "nightly digest") {
		t.Fatalf("GET /scheduler/api/jobs = %d %s", listed.Code, listed.Body)
	}
	ran := boot.request(t, "POST", "/scheduler/api/jobs/1/run", "")
	if ran.Code != http.StatusServiceUnavailable || !strings.Contains(ran.Body.String(), config.SettingSchedulerRunsEnabled) {
		t.Errorf("run now with runs off = %d %s; want 503 naming %s", ran.Code, ran.Body, config.SettingSchedulerRunsEnabled)
	}
}

// Runs on with no notes address would start agent jobs whose prompts name no
// workspace, so the boot stops, naming both settings.
func TestTheSchedulerRefusesRunsWithNoNotesAddress(t *testing.T) {
	boot := newSchedulerBoot(t, map[string]string{"LLMBRIDGE_SCHEDULER_RUNS_ENABLED": "true"})
	err := boot.boot(t)
	if err == nil {
		t.Fatal("enableScheduler with runs on and no notes address = nil; want a refusal")
	}
	for _, key := range []string{config.SettingSchedulerRunsEnabled, config.SettingSchedulerNotesURL} {
		if !strings.Contains(err.Error(), key) {
			t.Errorf("the refusal %q does not name %s", err, key)
		}
	}
}

// With runs on, the boot closes every run the last process left going as
// interrupted before its first tick, and only those.
func TestTheSchedulerWithRunsOnClosesTheRunsTheLastProcessLeftGoing(t *testing.T) {
	boot := newSchedulerBoot(t, runsOn(nil))
	store := boot.store(t)
	job, err := store.CreateJob("nightly digest", "0 6 * * *", "true")
	if err != nil {
		t.Fatal(err)
	}
	stranded := strandRun(t, store, job)
	finished := strandRun(t, store, job)
	if err := store.FinishRun(finished.ID, "success", "done"); err != nil {
		t.Fatal(err)
	}
	if err := boot.boot(t); err != nil {
		t.Fatalf("enableScheduler with runs on = %v", err)
	}

	if status := runStatus(t, store, job, stranded.ID); status != "interrupted" {
		t.Errorf("a run left going, after a boot with runs on, is %q; want interrupted", status)
	}
	if status := runStatus(t, store, job, finished.ID); status != "success" {
		t.Errorf("a finished run, after a boot with runs on, is %q; want it left success", status)
	}
}

// With runs on, the ticker starts, and starting clears every hold whose time
// has run out; with runs off it does not.
func TestTheSchedulerStartsItsTickerOnlyWithRunsOn(t *testing.T) {
	for _, runsEnabled := range []bool{true, false} {
		settings := map[string]string{}
		if runsEnabled {
			settings = runsOn(nil)
		}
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
			t.Fatalf("enableScheduler with runs on = %t: %v", runsEnabled, err)
		}
		after, err := store.GetJob(job.ID)
		if err != nil {
			t.Fatal(err)
		}
		if cleared := after.HoldUntil == nil; cleared != runsEnabled {
			t.Errorf("with runs on = %t, a hold that ran out an hour ago is cleared = %t; want %t", runsEnabled, cleared, runsEnabled)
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
			// The test server has no model registry, so the executor stops on
			// the first thing it reads: the job's model role, through the
			// stored settings the boot handed it.
			if !strings.Contains(runs[0].Output, schedulerconfig.SettingAgentJobModelRole) {
				t.Fatalf("the agent job's run = %s %q; want the agent executor's failure reading %s", runs[0].Status, runs[0].Output, schedulerconfig.SettingAgentJobModelRole)
			}
			if !strings.Contains(runs[0].Output, `"`+storedAgentJobModelRole+`"`) {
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

// With runs on and no incoming_messages module open, the boot stops before
// it touches a run, rather than booting on with event triggers that could
// never fire.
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
			if err != nil || !delivered {
				t.Fatalf("the run is not recorded against $discord-1: %v, %v", delivered, err)
			}
			return
		}
		if len(runs) > 1 {
			t.Fatalf("runs = %+v; want one, for the discord message only", runs)
		}
		if time.Now().After(deadline) {
			t.Fatal("no run started in 30s after a matching message was accepted")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// The function the boot hands back stops the ticker and closes the pool, so a
// second boot on the same database starts.
func TestTheSchedulerBootsAgainAfterItsCloseFunctionRuns(t *testing.T) {
	boot := newSchedulerBoot(t, runsOn(nil))
	cfg := schedulerBootConfig(t, boot.settings)
	cfg.PostgresURL = boot.url
	closeScheduler, err := enableScheduler(context.Background(), cfg, boot.server)
	if err != nil {
		t.Fatalf("first boot = %v", err)
	}
	closeScheduler()
	if err := boot.boot(t); err != nil {
		t.Fatalf("second boot after close = %v", err)
	}
}

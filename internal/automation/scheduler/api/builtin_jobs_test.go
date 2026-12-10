package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/automation/backgroundwork"
	"github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/cron"
	"github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/db"
	"github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/db/dbtest"
)

// setupWithBuiltinJob is a scheduler API whose scheduler knows one scheduled
// task, prompt_file_scan, and has made its built-in job.
func setupWithBuiltinJob(t *testing.T) (*Server, *db.Store, db.Job) {
	t.Helper()
	store := dbtest.NewStore(t)
	registry, err := backgroundwork.NewRegistry(backgroundwork.Task{Key: "prompt_file_scan", Title: "Carry prompt-file edits back", Description: "Scans.",
		Group: backgroundwork.GroupUpkeep, Kind: backgroundwork.KindScheduled, DefaultSchedule: "*/15 * * * *", DefaultEnabled: true,
		RecognizesCommand: func(command string) bool { return strings.Contains(command, "/files/scan") },
		Run:               func(context.Context) (string, error) { return "scanned", nil }})
	if err != nil {
		t.Fatal(err)
	}
	scheduler := cron.New(store)
	scheduler.SetBuiltinTasks(registry)
	if err := scheduler.EnsureBuiltinJobs(); err != nil {
		t.Fatal(err)
	}
	jobs, err := store.ListJobs()
	if err != nil || len(jobs) != 1 {
		t.Fatalf("jobs after EnsureBuiltinJobs = %v, %v", jobs, err)
	}
	return New(store, scheduler, "", settingsRegistryForTests(t, ""), checkModelRoleForTests), store, jobs[0]
}

func errorCode(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var body APIError
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("body %s: %v", w.Body, err)
	}
	return body.Code
}

// Only the server makes a built-in job: POST refuses type builtin and a
// builtin_task, whatever else the body says.
func TestCreateRefusesABuiltinJob(t *testing.T) {
	srv, _, _ := setupWithBuiltinJob(t)
	for _, body := range []string{
		`{"name":"scan","schedule":"*/15 * * * *","type":"builtin","builtin_task":"prompt_file_scan"}`,
		`{"name":"scan","schedule":"*/15 * * * *","type":"shell","command":"true","builtin_task":"prompt_file_scan"}`,
	} {
		w := send(t, srv, http.MethodPost, "/api/jobs", body)
		if w.Code != http.StatusConflict || errorCode(t, w) != ErrorCodeBuiltinJob {
			t.Errorf("POST %s = %d %s; want 409 %s", body, w.Code, w.Body, ErrorCodeBuiltinJob)
		}
	}
}

// A built-in job cannot be deleted; switching it off is the way.
func TestDeleteRefusesABuiltinJob(t *testing.T) {
	srv, store, job := setupWithBuiltinJob(t)
	w := send(t, srv, http.MethodDelete, fmt.Sprintf("/api/jobs/%d", job.ID), "")
	if w.Code != http.StatusConflict || errorCode(t, w) != ErrorCodeBuiltinJob {
		t.Fatalf("DELETE = %d %s; want 409 %s", w.Code, w.Body, ErrorCodeBuiltinJob)
	}
	if _, err := store.GetJob(job.ID); err != nil {
		t.Fatalf("the built-in job after a refused delete: %v", err)
	}
}

// On a built-in job, PATCH changes the schedule, the switch and the timeout,
// and refuses its type, task, name and description; and no PATCH makes a job
// built-in.
func TestPatchKeepsWhatMakesAJobBuiltin(t *testing.T) {
	srv, store, job := setupWithBuiltinJob(t)
	for _, test := range []struct {
		body string
		code string
	}{
		{`{"type":"shell","command":"true"}`, ErrorCodeBuiltinJobField},
		{`{"builtin_task":"session_review"}`, ErrorCodeBuiltinJobField},
		{`{"name":"renamed"}`, ErrorCodeBuiltinJobField},
		{`{"description":"mine now"}`, ErrorCodeBuiltinJobField},
	} {
		w := send(t, srv, http.MethodPatch, fmt.Sprintf("/api/jobs/%d", job.ID), test.body)
		if w.Code != http.StatusConflict || errorCode(t, w) != test.code {
			t.Errorf("PATCH %s = %d %s; want 409 %s", test.body, w.Code, w.Body, test.code)
		}
	}
	w := send(t, srv, http.MethodPatch, fmt.Sprintf("/api/jobs/%d", job.ID), `{"schedule":"0 * * * *","enabled":false,"timeout_seconds":60}`)
	if w.Code != http.StatusOK {
		t.Fatalf("PATCH schedule, enabled and timeout = %d %s", w.Code, w.Body)
	}
	after, err := store.GetJob(job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Schedule != "0 * * * *" || after.Enabled || after.TimeoutSecs != 60 || after.Type != db.JobTypeBuiltin || after.BuiltinTask != "prompt_file_scan" {
		t.Errorf("after the PATCH: %+v", after)
	}

	shell := createJob(t, srv, map[string]any{"name": "scan", "schedule": "*/15 * * * *", "command": "true"})
	for _, body := range []string{`{"type":"builtin"}`, `{"builtin_task":"prompt_file_scan"}`} {
		w := send(t, srv, http.MethodPatch, fmt.Sprintf("/api/jobs/%d", shell.ID), body)
		if w.Code != http.StatusConflict || errorCode(t, w) != ErrorCodeBuiltinJob {
			t.Errorf("PATCH shell job %s = %d %s; want 409 %s", body, w.Code, w.Body, ErrorCodeBuiltinJob)
		}
	}
}

// Run now runs a built-in job's task and hands back the run while it runs.
func TestRunNowRunsABuiltinJob(t *testing.T) {
	srv, store, job := setupWithBuiltinJob(t)
	w := send(t, srv, http.MethodPost, fmt.Sprintf("/api/jobs/%d/run", job.ID), "")
	if w.Code >= 300 {
		t.Fatalf("run now = %d %s", w.Code, w.Body)
	}
	waitForRun := func() db.Run {
		for range 500 {
			runs, err := store.ListRuns(job.ID, 10)
			if err != nil {
				t.Fatal(err)
			}
			if len(runs) == 1 && runs[0].Status != "running" {
				return runs[0]
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("the run did not finish")
		return db.Run{}
	}
	if run := waitForRun(); run.Status != "success" || run.Output != "scanned" {
		t.Errorf("run = %s %q; want success scanned", run.Status, run.Output)
	}
}

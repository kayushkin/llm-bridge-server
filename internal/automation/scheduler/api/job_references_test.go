package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestJobReferenceAnswersTheJobAndItsNewestRun(t *testing.T) {
	srv := setup(t, "")
	body, _ := json.Marshal(map[string]string{"name": "j1", "schedule": "* * * * *", "command": "echo hi"})
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, httptest.NewRequest("POST", "/api/jobs", bytes.NewReader(body)))
	if w.Code != http.StatusCreated {
		t.Fatalf("create: %d", w.Code)
	}

	read := func(reference string) (int, map[string]any) {
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, httptest.NewRequest("GET", "/api/job-references/"+reference, nil))
		var answer map[string]any
		json.Unmarshal(w.Body.Bytes(), &answer)
		return w.Code, answer
	}

	code, answer := read("scheduler_job_000001")
	if code != 200 || answer["name"] != "j1" || answer["reference_id"] != "scheduler_job_000001" || answer["last_run"] != nil {
		t.Fatalf("before a run: %d %v", code, answer)
	}
	if runs, _ := answer["recent_runs"].([]any); runs == nil || len(runs) != 0 {
		t.Fatalf("before a run, recent_runs should be an empty list: %v", answer["recent_runs"])
	}
	// Enabled on "* * * * *": the next run is within the coming minute.
	nextRunAt, _ := answer["next_run_at"].(string)
	next, err := time.Parse(time.RFC3339Nano, nextRunAt)
	if err != nil || next.Before(time.Now()) || next.After(time.Now().Add(time.Minute)) {
		t.Fatalf("next_run_at %q: %v", nextRunAt, err)
	}

	run, err := srv.store.CreateRun(1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srv.store.FinishRun(run.ID, "error", "a long output"); err != nil {
		t.Fatal(err)
	}
	second, err := srv.store.CreateRun(1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srv.store.FinishRun(second.ID, "success", "fine"); err != nil {
		t.Fatal(err)
	}
	code, answer = read("scheduler_job_000001")
	lastRun, _ := answer["last_run"].(map[string]any)
	if code != 200 || lastRun["status"] != "success" || lastRun["output"] != nil {
		t.Fatalf("after two runs: %d %v", code, answer)
	}
	recentRuns, _ := answer["recent_runs"].([]any)
	if len(recentRuns) != 2 {
		t.Fatalf("recent_runs: %v", answer["recent_runs"])
	}
	newest, _ := recentRuns[0].(map[string]any)
	oldest, _ := recentRuns[1].(map[string]any)
	if newest["status"] != "success" || oldest["status"] != "error" || oldest["output"] != nil {
		t.Fatalf("recent_runs should be newest first, without output: %v", recentRuns)
	}

	// Switched off, nothing starts it, so it has no next run.
	off, _ := json.Marshal(map[string]any{"enabled": false})
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, httptest.NewRequest("PATCH", "/api/jobs/1", bytes.NewReader(off)))
	if w.Code != http.StatusOK {
		t.Fatalf("switch off: %d %s", w.Code, w.Body.String())
	}
	if _, answer = read("scheduler_job_000001"); answer["next_run_at"] != nil {
		t.Fatalf("a job switched off has a next run: %v", answer["next_run_at"])
	}

	if code, _ := read("scheduler_job_000999"); code != 404 {
		t.Fatalf("unknown job: %d", code)
	}
	for _, malformed := range []string{"1", "scheduler_job_1", "job_000001"} {
		if code, _ := read(malformed); code != 400 {
			t.Fatalf("%s: %d", malformed, code)
		}
	}
}

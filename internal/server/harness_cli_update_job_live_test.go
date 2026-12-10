//go:build harness_live

package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// The live harness tests drive the real `claude` and `codex` CLIs, and an
// out-of-date CLI breaks them in a way that has already cost something: it
// opens on a blocking update screen, and the line a test types answers it (on
// 2026-10-20 that ran Codex's own self-update). The server keeps both CLIs
// current every night with its background work task harness_cli_update, which
// runs scripts/update-harness-clis.sh as deploy.sh installed it. This test
// checks that task's job on the running server: there is exactly one, it is
// switched on, it fires every day, and its last run, if any, passed.
//
// It calls the server at LLM_BRIDGE_GATEWAY_URL with LLM_BRIDGE_PRINCIPAL_TOKEN,
// which a session the server started as an administrator holds; the
// scheduler's routes are operator routes.

// harnessCLIUpdateTask is the task whose built-in job keeps the CLIs current.
// The job is found by it, never by its name or an id one server assigned.
const harnessCLIUpdateTask = "harness_cli_update"

// harnessCLIUpdateScript is the script the task runs, relative to the repo
// root, and the line scripts/job-scripts.txt installs it by.
const harnessCLIUpdateScript = "scripts/update-harness-clis.sh"

type schedulerJob struct {
	ID          int    `json:"id"`
	Name        string `json:"name"`
	Schedule    string `json:"schedule"`
	Type        string `json:"type"`
	BuiltinTask string `json:"builtin_task"`
	Enabled     bool   `json:"enabled"`
}

type schedulerRun struct {
	ID         int       `json:"id"`
	Status     string    `json:"status"`
	StartedAt  time.Time `json:"started_at"`
	FinishedAt time.Time `json:"finished_at"`
	Output     string    `json:"output"`
}

func TestHarnessCLIUpdateJobLive(t *testing.T) {
	bridge := runningServerFromSessionEnvironment(t)

	var jobs []schedulerJob
	bridge.getJSON(t, "/scheduler/api/jobs", &jobs)
	var matching []schedulerJob
	for _, job := range jobs {
		if job.BuiltinTask == harnessCLIUpdateTask {
			matching = append(matching, job)
		}
	}
	if len(matching) != 1 {
		t.Fatalf("%d jobs run background work task %s, want exactly 1: %+v", len(matching), harnessCLIUpdateTask, matching)
	}
	job := matching[0]
	if !job.Enabled {
		t.Errorf("job %d (%s) is switched off, so the harness CLIs are not kept up to date", job.ID, job.Name)
	}
	if job.Type != "builtin" {
		t.Errorf("job %d type = %q, want builtin", job.ID, job.Type)
	}
	if !runsEveryDay(job.Schedule) {
		t.Errorf("job %d schedule = %q, want one that fires every day (day of month, month and day of week all *)", job.ID, job.Schedule)
	}

	// deploy.sh installs the script beside the server only when it is in
	// this repo, executable, and on the list of job scripts.
	info, err := os.Stat(filepath.Join("..", "..", harnessCLIUpdateScript))
	if err != nil {
		t.Fatalf("%s: %v", harnessCLIUpdateScript, err)
	}
	if info.Mode()&0o111 == 0 {
		t.Errorf("%s is not executable (mode %s)", harnessCLIUpdateScript, info.Mode())
	}
	jobScripts, err := os.ReadFile(filepath.Join("..", "..", "scripts", "job-scripts.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(strings.Split(string(jobScripts), "\n"), harnessCLIUpdateScript) {
		t.Errorf("scripts/job-scripts.txt does not list %s, so deploy.sh does not install it", harnessCLIUpdateScript)
	}

	var runs []schedulerRun
	bridge.getJSON(t, fmt.Sprintf("/scheduler/api/jobs/%d/runs", job.ID), &runs)
	if len(runs) == 0 {
		t.Logf("job %d has not run yet", job.ID)
		return
	}
	latest := runs[0]
	for _, run := range runs[1:] {
		if run.StartedAt.After(latest.StartedAt) {
			latest = run
		}
	}
	if latest.Status != "success" {
		t.Errorf("job %d's last run (%d, %s) ended %q:\n%s", job.ID, latest.ID, latest.StartedAt.Format(time.RFC3339), latest.Status, truncateString(latest.Output, 2000))
	} else {
		t.Logf("job %d last ran %s: %s", job.ID, latest.StartedAt.Format(time.RFC3339), strings.TrimSpace(lastLines(latest.Output, 4)))
	}
	if age := time.Since(latest.StartedAt); age > 49*time.Hour {
		t.Errorf("job %d last ran %s ago; a nightly job should have run within two days", job.ID, age.Round(time.Hour))
	}
}

// runningServer is the running server and the credential the test calls it
// with.
type runningServer struct {
	url   string
	token string
}

// runningServerFromSessionEnvironment reads the server's address and an administrator's session
// token from the environment a session of that server has.
func runningServerFromSessionEnvironment(t *testing.T) runningServer {
	t.Helper()
	bridge := runningServer{url: strings.TrimRight(os.Getenv("LLM_BRIDGE_GATEWAY_URL"), "/"), token: os.Getenv("LLM_BRIDGE_PRINCIPAL_TOKEN")}
	if bridge.url == "" || bridge.token == "" {
		t.Fatal("LLM_BRIDGE_GATEWAY_URL and LLM_BRIDGE_PRINCIPAL_TOKEN must both be set: run this from a session the server started as an administrator")
	}
	return bridge
}

func (bridge runningServer) getJSON(t *testing.T, path string, into any) {
	t.Helper()
	request, err := http.NewRequest(http.MethodGet, bridge.url+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+bridge.token)
	resp, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s = %d: %s", path, resp.StatusCode, truncateString(string(body), 400))
	}
	if err := json.Unmarshal(body, into); err != nil {
		t.Fatalf("decode %s: %v: %s", path, err, truncateString(string(body), 400))
	}
}

// runsEveryDay reports whether a 5-field cron schedule fires every day.
func runsEveryDay(schedule string) bool {
	fields := strings.Fields(schedule)
	return len(fields) == 5 && fields[2] == "*" && fields[3] == "*" && fields[4] == "*"
}

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

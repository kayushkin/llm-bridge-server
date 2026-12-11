//go:build harness_live

package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/automation/backgroundwork/harnesstasks"
	"github.com/kayushkin/llm-bridge-server/internal/harness"
	"github.com/kayushkin/llm-bridge/msg"
)

// The live harness tests drive the real `claude` and `codex` CLIs, and an
// out-of-date CLI breaks them in a way that has already cost something: it
// opens on a blocking update screen, and the line a test types answers it (on
// 2026-10-20 that ran Codex's own self-update). The server keeps each
// harness's program current every night with the background work task
// harness_update_<harness> (internal/automation/backgroundwork/harnesstasks).
// This test checks each such task's job on the running server: there is
// exactly one, it fires every day, it is switched on where the harness's
// wrapper is installed, and its last run, if any, passed.
//
// It calls the server at LLM_BRIDGE_GATEWAY_URL with LLM_BRIDGE_PRINCIPAL_TOKEN,
// which a session the server started as an administrator holds; the
// scheduler's routes are operator routes.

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

func TestHarnessUpdaterJobsLive(t *testing.T) {
	bridge := runningServerFromSessionEnvironment(t)

	var jobs []schedulerJob
	bridge.getJSON(t, "/scheduler/api/jobs", &jobs)
	for _, h := range harnesstasks.HarnessesWithSections() {
		t.Run(string(h), func(t *testing.T) {
			// The job is found by its task, never by its name or an id one
			// server assigned.
			task := harnesstasks.UpdaterTaskKey(h)
			var matching []schedulerJob
			for _, job := range jobs {
				if job.BuiltinTask == task {
					matching = append(matching, job)
				}
			}
			if len(matching) != 1 {
				t.Fatalf("%d jobs run background work task %s, want exactly 1: %+v", len(matching), task, matching)
			}
			job := matching[0]
			_, installed := harness.Available(h)
			if installed && !job.Enabled {
				t.Errorf("job %d (%s) is switched off while %s is installed here, so it is not kept up to date", job.ID, job.Name, msg.HarnessBinaryName(h))
			}
			if job.Type != "builtin" {
				t.Errorf("job %d type = %q, want builtin", job.ID, job.Type)
			}
			if !runsEveryDay(job.Schedule) {
				t.Errorf("job %d schedule = %q, want one that fires every day (day of month, month and day of week all *)", job.ID, job.Schedule)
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
			if age := time.Since(latest.StartedAt); job.Enabled && age > 49*time.Hour {
				t.Errorf("job %d last ran %s ago; a nightly job should have run within two days", job.ID, age.Round(time.Hour))
			}
		})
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

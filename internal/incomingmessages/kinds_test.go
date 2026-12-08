package incomingmessages

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// A scheduler run's id is a number, and it is the message's source id as
// written in decimal; zero is no id at all.
func TestARunsNumberIsItsSourceID(t *testing.T) {
	kind, _ := FindKind(SchedulerRunFinishedKind)
	decoded, sourceID, err := kind.DecodeBody([]byte(`{"run_id":1417203,"job_id":95,"job_name":"nightly digest","status":"success","started_at":"2026-12-07T08:00:00Z","finished_at":"2026-12-07T08:01:00Z"}`))
	if err != nil || sourceID != "1417203" {
		t.Fatalf("source id %q (%v)", sourceID, err)
	}
	if run, ok := decoded.(SchedulerRunFinished); !ok || run.JobID != 95 || run.Status != "success" {
		t.Fatalf("decoded %#v", decoded)
	}
	if _, _, err := kind.DecodeBody([]byte(`{"run_id":0,"job_id":95}`)); err == nil || !strings.Contains(err.Error(), "run_id") {
		t.Fatalf("a run with no id was taken: %v", err)
	}
}

func TestASessionStatusIsTakenAndAnUnknownFieldRefused(t *testing.T) {
	kind, _ := FindKind(SessionStoppedWorkingKind)
	body, _ := json.Marshal(SessionStoppedWorking{StatusID: "br_1:42", SessionID: "br_1", State: "idle", Reason: "turn_ended", ChangedAt: time.Now(), Purpose: "chat", Origin: "frontend", Harness: "claude_code"})
	if _, sourceID, err := kind.DecodeBody(body); err != nil || sourceID != "br_1:42" {
		t.Fatalf("source id %q (%v)", sourceID, err)
	}
	if _, _, err := kind.DecodeBody([]byte(`{"status_id":"br_1:43","session_id":"br_1","state":"idle","mood":"tired"}`)); err == nil || !strings.Contains(err.Error(), `unknown field "mood"`) {
		t.Fatalf("an unknown field was taken: %v", err)
	}
}

// The same run handed over twice — the scheduler retrying after a failed
// accept, say — is kept once.
func TestTheSameRunHandedOverTwiceIsKeptOnce(t *testing.T) {
	feed := newTestFeed(t)
	body, _ := json.Marshal(SchedulerRunFinished{RunID: 7, JobID: 3, JobName: "backup", Status: "error", StartedAt: time.Now(), FinishedAt: time.Now()})
	first, err := feed.Accept(context.Background(), SchedulerRunFinishedKind, body, "")
	if err != nil {
		t.Fatal(err)
	}
	second, err := feed.Accept(context.Background(), SchedulerRunFinishedKind, body, "")
	if err != nil || !second.Repeat || second.Position != first.Position {
		t.Fatalf("first %+v, second %+v (%v)", first, second, err)
	}
}

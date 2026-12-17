package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/config"
	"github.com/kayushkin/llm-bridge-server/internal/references"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

// goalRunChecker answers the checker's calls from a list of verdicts, the
// last one repeated, and keeps every request it was sent.
type goalRunChecker struct {
	mu       sync.Mutex
	verdicts []map[string]any
	requests []msg.OneShotRequest
}

func (checker *goalRunChecker) answer(request msg.OneShotRequest) (msg.OneShotResponse, error) {
	checker.mu.Lock()
	defer checker.mu.Unlock()
	checker.requests = append(checker.requests, request)
	verdict := checker.verdicts[min(len(checker.requests), len(checker.verdicts))-1]
	parsed, err := json.Marshal(verdict)
	if err != nil {
		return msg.OneShotResponse{}, err
	}
	return msg.OneShotResponse{Parsed: parsed, Model: "mock-model"}, nil
}

func (checker *goalRunChecker) calls() int {
	checker.mu.Lock()
	defer checker.mu.Unlock()
	return len(checker.requests)
}

var (
	verdictUnfinished = map[string]any{"all_done": false, "work_remaining": true, "needs_person": false, "asks_person": false, "summary": "half the tests pass"}
	verdictDone       = map[string]any{"all_done": true, "work_remaining": false, "needs_person": false, "asks_person": false, "summary": "every test passes"}
	verdictNeedsKey   = map[string]any{"all_done": false, "work_remaining": false, "needs_person": true, "asks_person": true, "summary": "it needs an API key"}
)

// goalRunTestSession is a session on the mock harness, which answers every
// message by itself, so each message the run sends ends in a turn end the run
// checks, as a live session's does.
func goalRunTestSession(t *testing.T, verdicts ...map[string]any) (*Server, *store.Store, string, *goalRunChecker) {
	t.Helper()
	srv, st, instanceID := sendableTestServer(t)
	response := doJSON(t, srv, "POST", "/sessions", msg.CreateSessionRequest{
		Type: msg.SessionTypeAutonomous, Purpose: msg.PurposeDelegate, Origin: "goal-run-test", Harness: msg.HarnessMock, InstanceID: instanceID,
	})
	if response.StatusCode != http.StatusCreated {
		t.Fatalf("create session: status %d", response.StatusCode)
	}
	session := decodeJSON[msg.ManagedSession](t, response)
	if response := doJSON(t, srv, "PUT", "/settings/"+config.SettingGoalRunCheckerModelRole, map[string]string{"value": "efficient"}); response.StatusCode != http.StatusOK {
		t.Fatalf("set the checker role: status %d", response.StatusCode)
	}
	checker := &goalRunChecker{verdicts: verdicts}
	srv.oneShotRouter = routerAnsweringEveryCall(t, srv, instanceID, checker.answer)
	return srv, st, session.SessionID, checker
}

func startGoalRun(t *testing.T, srv *Server, sessionID string, request msg.StartGoalRunRequest) msg.GoalRunView {
	t.Helper()
	response := doJSON(t, srv, "POST", "/sessions/"+sessionID+"/goal-runs", request)
	if response.StatusCode != http.StatusCreated {
		t.Fatalf("start a goal run: status %d: %s", response.StatusCode, readBody(t, response))
	}
	return decodeJSON[msg.GoalRunView](t, response)
}

// waitForGoalRunState polls until the run reaches want.
func waitForGoalRunState(t *testing.T, st *store.Store, goalRunID string, want msg.GoalRunState) msg.GoalRun {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		run, err := st.GoalRun(goalRunID)
		if err != nil {
			t.Fatal(err)
		}
		if run.State == want {
			return run
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s is %s (%s), want %s", goalRunID, run.State, run.StateReason, want)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func goalRunSignals(t *testing.T, st *store.Store, sessionID string) []store.Signal {
	t.Helper()
	all, err := st.ListSignals(store.SignalFilter{SessionID: sessionID})
	if err != nil {
		t.Fatal(err)
	}
	var fromRuns []store.Signal
	for _, signal := range all {
		if signal.Source == msg.SignalSourceGoalRun {
			fromRuns = append(fromRuns, signal)
		}
	}
	return fromRuns
}

// waitForGoalRunSignals polls until the session holds at least want
// notifications from goal runs, and returns them. The server saves a run's new
// state and only then raises its notification, so a test that has seen the
// state must still wait for the signal.
func waitForGoalRunSignals(t *testing.T, st *store.Store, sessionID string, want int) []store.Signal {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		signals := goalRunSignals(t, st, sessionID)
		if len(signals) >= want {
			return signals
		}
		if time.Now().After(deadline) {
			t.Fatalf("session %s holds %d goal-run signals, want %d: %+v", sessionID, len(signals), want, signals)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestAGoalRunSendsTheAgentBackUntilTheCheckReadsItDone(t *testing.T) {
	srv, st, sessionID, checker := goalRunTestSession(t, verdictUnfinished, verdictDone)
	started := startGoalRun(t, srv, sessionID, msg.StartGoalRunRequest{
		Objective: "Make the export tests pass", Persistence: msg.GoalRunSteady, MaximumCostUSD: 5,
	})
	if started.Run.MaximumContinuations != 10 || started.Run.State != msg.GoalRunActive {
		t.Fatalf("started %+v", started.Run)
	}

	run := waitForGoalRunState(t, st, started.Run.ID, msg.GoalRunComplete)
	if run.ContinuationsSent != 1 || run.LastReport != "every test passes" || run.FinishedAt == nil {
		t.Fatalf("finished run %+v", run)
	}
	checks, err := st.GoalRunChecks(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(checks) != 2 || checks[0].Decision != msg.GoalRunDecisionComplete || checks[1].Decision != msg.GoalRunDecisionContinue || checks[0].Model != "mock-model" {
		t.Fatalf("checks %+v", checks)
	}
	if checker.calls() != 2 || !strings.Contains(checker.requests[0].Prompt, "Make the export tests pass") || checker.requests[0].Caller != "goal-run-checker" {
		t.Fatalf("checker calls %d, first %+v", checker.calls(), checker.requests[0])
	}
	signals := waitForGoalRunSignals(t, st, sessionID, 1)
	if len(signals) != 1 || !strings.HasPrefix(signals[0].Title, "Goal reached") || !strings.Contains(signals[0].Body, "mark "+run.ID+" undone") || signals[0].RequestID != run.ID {
		t.Fatalf("signals %+v", signals)
	}
}

func TestAPushRunGoesBeyondOnceBeforeItFinishes(t *testing.T) {
	srv, st, sessionID, checker := goalRunTestSession(t, verdictDone)
	started := startGoalRun(t, srv, sessionID, msg.StartGoalRunRequest{Objective: "Ship it", Persistence: msg.GoalRunPush, MaximumCostUSD: 5})
	run := waitForGoalRunState(t, st, started.Run.ID, msg.GoalRunComplete)
	if !run.WentBeyond || run.ContinuationsSent != 1 || checker.calls() != 2 {
		t.Fatalf("run %+v after %d checks", run, checker.calls())
	}
}

func TestACarefulRunStopsForThePersonAndResumesWithTheirNote(t *testing.T) {
	srv, st, sessionID, checker := goalRunTestSession(t, verdictNeedsKey, verdictDone)
	started := startGoalRun(t, srv, sessionID, msg.StartGoalRunRequest{Objective: "Wire the payments API", Persistence: msg.GoalRunCareful, MaximumCostUSD: 5})
	blocked := waitForGoalRunState(t, st, started.Run.ID, msg.GoalRunBlocked)
	if !strings.Contains(blocked.StateReason, "it needs an API key") || blocked.ContinuationsSent != 0 {
		t.Fatalf("blocked run %+v", blocked)
	}
	if signals := waitForGoalRunSignals(t, st, sessionID, 1); len(signals) != 1 || !strings.HasPrefix(signals[0].Title, "Goal run needs you") {
		t.Fatalf("signals %+v", signals)
	}

	path := "/sessions/" + sessionID + "/goal-runs/" + started.Run.ID
	if response := doJSON(t, srv, "POST", path+"/resume", msg.GoalRunNoteRequest{Note: "the key is in auth-store"}); response.StatusCode != http.StatusOK {
		t.Fatalf("resume: status %d: %s", response.StatusCode, readBody(t, response))
	}
	waitForGoalRunState(t, st, started.Run.ID, msg.GoalRunComplete)
	if checker.calls() != 2 {
		t.Fatalf("checker calls = %d, want 2", checker.calls())
	}
}

func TestMarkingARunUndoneSendsTheAgentBackWithTheNote(t *testing.T) {
	srv, st, sessionID, _ := goalRunTestSession(t, verdictDone)
	started := startGoalRun(t, srv, sessionID, msg.StartGoalRunRequest{Objective: "Fix the report", Persistence: msg.GoalRunSteady, MaximumCostUSD: 5})
	waitForGoalRunState(t, st, started.Run.ID, msg.GoalRunComplete)

	path := "/sessions/" + sessionID + "/goal-runs/" + started.Run.ID
	if response := doJSON(t, srv, "POST", path+"/mark-undone", msg.GoalRunNoteRequest{}); response.StatusCode != http.StatusBadRequest {
		t.Fatalf("mark undone without a note: status %d", response.StatusCode)
	}
	response := doJSON(t, srv, "POST", path+"/mark-undone", msg.GoalRunNoteRequest{Note: "the totals row is missing"})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("mark undone: status %d: %s", response.StatusCode, readBody(t, response))
	}
	if view := decodeJSON[msg.GoalRunView](t, response); view.Run.State != msg.GoalRunActive || view.Run.FinishedAt != nil {
		t.Fatalf("after mark undone %+v", view.Run)
	}
	waitForGoalRunState(t, st, started.Run.ID, msg.GoalRunComplete)
	if signals := waitForGoalRunSignals(t, st, sessionID, 2); len(signals) != 2 {
		t.Fatalf("a second completion tells the person again; signals %+v", signals)
	}
}

func TestARunStopsAtItsContinuationLimitAndRefusesToResumeUntilRaised(t *testing.T) {
	srv, st, sessionID, _ := goalRunTestSession(t, verdictUnfinished)
	started := startGoalRun(t, srv, sessionID, msg.StartGoalRunRequest{
		Objective: "Port the module", Persistence: msg.GoalRunSteady, MaximumCostUSD: 5, MaximumContinuations: 2,
	})
	limited := waitForGoalRunState(t, st, started.Run.ID, msg.GoalRunLimitReached)
	if limited.ContinuationsSent != 2 || !strings.Contains(limited.StateReason, "2 times") {
		t.Fatalf("limited run %+v", limited)
	}
	path := "/sessions/" + sessionID + "/goal-runs/" + started.Run.ID
	if response := doJSON(t, srv, "POST", path+"/resume", msg.GoalRunNoteRequest{}); response.StatusCode != http.StatusConflict {
		t.Fatalf("resume at the limit: status %d", response.StatusCode)
	}
	raised := 3
	if response := doJSON(t, srv, "PATCH", path, msg.UpdateGoalRunRequest{MaximumContinuations: &raised}); response.StatusCode != http.StatusOK {
		t.Fatalf("raise the limit: status %d: %s", response.StatusCode, readBody(t, response))
	}
	if response := doJSON(t, srv, "POST", path+"/resume", msg.GoalRunNoteRequest{}); response.StatusCode != http.StatusOK {
		t.Fatalf("resume after raising: status %d: %s", response.StatusCode, readBody(t, response))
	}
	again := waitForGoalRunState(t, st, started.Run.ID, msg.GoalRunLimitReached)
	if again.ContinuationsSent != 3 {
		t.Fatalf("after raising the limit by one: %+v", again)
	}
}

func TestStartingAGoalRunRefusesBadRequestsAndASecondOpenRun(t *testing.T) {
	srv, _, sessionID, _ := goalRunTestSession(t, verdictNeedsKey)
	refused := map[string]any{
		"no spending limit":     msg.StartGoalRunRequest{Objective: "x", Persistence: msg.GoalRunSteady},
		"unknown persistence":   msg.StartGoalRunRequest{Objective: "x", Persistence: "reckless", MaximumCostUSD: 1},
		"unknown field":         map[string]any{"objective": "x", "persistence": "steady", "maximum_cost_usd": 1, "budget": 3},
		"a project goal absent": msg.StartGoalRunRequest{Objective: "x", Persistence: msg.GoalRunSteady, MaximumCostUSD: 1, ProjectGoalID: "goal_000001"},
	}
	for name, body := range refused {
		if response := doJSON(t, srv, "POST", "/sessions/"+sessionID+"/goal-runs", body); response.StatusCode < 400 {
			t.Errorf("%s: status %d", name, response.StatusCode)
		}
	}
	startGoalRun(t, srv, sessionID, msg.StartGoalRunRequest{Objective: "x", Persistence: msg.GoalRunCareful, MaximumCostUSD: 1})
	if response := doJSON(t, srv, "POST", "/sessions/"+sessionID+"/goal-runs", msg.StartGoalRunRequest{Objective: "y", Persistence: msg.GoalRunCareful, MaximumCostUSD: 1}); response.StatusCode != http.StatusConflict {
		t.Fatalf("a second open run: status %d", response.StatusCode)
	}
}

func readBody(t *testing.T, response *http.Response) string {
	t.Helper()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func TestAGoalRunChipReadsTheRunAndItsChecks(t *testing.T) {
	srv, st, sessionID, _ := goalRunTestSession(t, verdictDone)
	started := startGoalRun(t, srv, sessionID, msg.StartGoalRunRequest{Objective: "Ship it", Persistence: msg.GoalRunSteady, MaximumCostUSD: 5})
	waitForGoalRunState(t, st, started.Run.ID, msg.GoalRunComplete)
	reader := srv.InProcessReferenceReaders().Readers["goal_run"]
	raw, err := reader.Record(context.Background(), started.Run.ID, references.InProcessAsker{})
	if err != nil {
		t.Fatal(err)
	}
	var view msg.GoalRunView
	if err := json.Unmarshal(raw, &view); err != nil {
		t.Fatal(err)
	}
	if view.Run.Objective != "Ship it" || len(view.Checks) != 1 {
		t.Fatalf("view %+v", view)
	}
	if _, err := reader.Record(context.Background(), "goal_run_999999", references.InProcessAsker{}); !errors.Is(err, references.ErrRecordNotFound) {
		t.Fatalf("missing run: %v", err)
	}
}

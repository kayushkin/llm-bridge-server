package store

import (
	"errors"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge/msg"
)

func TestGoalRunsRoundTripOneOpenPerSessionAndChecks(t *testing.T) {
	s := testStore(t)
	run := msg.GoalRun{SessionID: "br_1", ProjectGoalID: "goal_000003", Objective: "make the tests pass", Persistence: msg.GoalRunSteady,
		MaximumCostUSD: 4, MaximumContinuations: 10, State: msg.GoalRunActive, SpendAtStartUSD: 1.5, StartedBy: "principal_000001"}
	created, err := s.CreateGoalRun(run)
	if err != nil {
		t.Fatal(err)
	}
	if created.ID != "goal_run_000001" || created.CreatedAt.IsZero() || created.SpendAtStartUSD != 1.5 || created.ProjectGoalID != "goal_000003" {
		t.Fatalf("created %+v", created)
	}
	if _, err := s.CreateGoalRun(run); !errors.Is(err, ErrGoalRunAlreadyOpen) {
		t.Fatalf("a second open run in one session: %v", err)
	}
	open, found, err := s.OpenGoalRunOfSession("br_1")
	if err != nil || !found || open.ID != created.ID {
		t.Fatalf("open run: %+v %v %v", open, found, err)
	}

	created.ContinuationsSent, created.SpentUSD, created.LastReport = 1, 0.75, "half done"
	check := msg.GoalRunCheck{WorkRemaining: true, AsksPerson: true, Summary: "half done", Decision: msg.GoalRunDecisionContinue, SpentUSD: 0.75, Model: "a-model"}
	saved, err := s.SaveGoalRun(created, &check)
	if err != nil {
		t.Fatal(err)
	}
	if saved.ContinuationsSent != 1 || saved.LastReport != "half done" || check.ID != "goal_run_check_000001" || check.GoalRunID != created.ID {
		t.Fatalf("saved %+v, check %+v", saved, check)
	}
	checks, err := s.GoalRunChecks(created.ID)
	if err != nil || len(checks) != 1 || !checks[0].AsksPerson || checks[0].Decision != msg.GoalRunDecisionContinue {
		t.Fatalf("checks %+v %v", checks, err)
	}

	finished := time.Now().UTC()
	saved.State, saved.FinishedAt = msg.GoalRunComplete, &finished
	if _, err := s.SaveGoalRun(saved, nil); err != nil {
		t.Fatal(err)
	}
	if _, found, err := s.OpenGoalRunOfSession("br_1"); err != nil || found {
		t.Fatalf("a complete run is not open: found=%v err=%v", found, err)
	}
	second, err := s.CreateGoalRun(run)
	if err != nil {
		t.Fatalf("a session whose run ended takes another: %v", err)
	}
	saved.State, saved.FinishedAt = msg.GoalRunActive, nil
	if _, err := s.SaveGoalRun(saved, nil); !errors.Is(err, ErrGoalRunAlreadyOpen) {
		t.Fatalf("reopening a run beside another open one: %v", err)
	}

	runs, err := s.ListGoalRuns(GoalRunFilter{SessionID: "br_1"})
	if err != nil || len(runs) != 2 || runs[0].ID != second.ID {
		t.Fatalf("list newest first: %+v %v", runs, err)
	}
	if runs, err := s.ListGoalRuns(GoalRunFilter{State: msg.GoalRunComplete}); err != nil || len(runs) != 1 {
		t.Fatalf("list by state: %+v %v", runs, err)
	}
	if _, err := s.GoalRun("goal_run_000099"); !errors.Is(err, ErrGoalRunNotFound) {
		t.Fatalf("a missing run: %v", err)
	}
	if _, err := s.GoalRun("not_an_id"); !errors.Is(err, ErrGoalRunNotFound) {
		t.Fatalf("a malformed id: %v", err)
	}
	if _, err := s.CreateGoalRun(msg.GoalRun{SessionID: "br_2", Objective: "x", Persistence: "reckless", MaximumCostUSD: 1, MaximumContinuations: 1, State: msg.GoalRunActive}); err == nil {
		t.Fatal("the table refuses an unknown persistence")
	}
}

func TestGoalRunsListByProjectGoal(t *testing.T) {
	s := testStore(t)
	for index, goalID := range []string{"goal_000001", "goal_000002", ""} {
		run := msg.GoalRun{SessionID: "br_" + string(rune('a'+index)), ProjectGoalID: goalID, Objective: "o", Persistence: msg.GoalRunSteady,
			MaximumCostUSD: 1, MaximumContinuations: 1, State: msg.GoalRunActive}
		if _, err := s.CreateGoalRun(run); err != nil {
			t.Fatal(err)
		}
	}
	runs, err := s.ListGoalRuns(GoalRunFilter{ProjectGoalIDs: []string{"goal_000001", "goal_000002"}})
	if err != nil || len(runs) != 2 {
		t.Fatalf("runs %+v %v", runs, err)
	}
	runs, err = s.ListGoalRuns(GoalRunFilter{ProjectGoalIDs: []string{"goal_000002"}})
	if err != nil || len(runs) != 1 || runs[0].ProjectGoalID != "goal_000002" {
		t.Fatalf("runs %+v %v", runs, err)
	}
}

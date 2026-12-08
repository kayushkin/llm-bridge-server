package goalruns

import (
	"strings"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge/msg"
)

func rulesFor(t *testing.T, persistence msg.GoalRunPersistence) persistenceRules {
	t.Helper()
	rules, err := rulesOf(persistence)
	if err != nil {
		t.Fatal(err)
	}
	return rules
}

func TestDecideByPersistence(t *testing.T) {
	done := checkerVerdict{AllDone: true, Summary: "all done"}
	unfinished := checkerVerdict{WorkRemaining: true, Summary: "tests left"}
	needsPerson := checkerVerdict{NeedsPerson: true, AsksPerson: true, Summary: "needs a key"}
	optionalQuestion := checkerVerdict{WorkRemaining: true, AsksPerson: true, Summary: "asks which name"}
	cases := []struct {
		name        string
		persistence msg.GoalRunPersistence
		run         msg.GoalRun
		verdict     checkerVerdict
		want        msg.GoalRunDecision
		wantStreak  int
		decideAlone bool
	}{
		{"careful stops when done", msg.GoalRunCareful, msg.GoalRun{}, done, msg.GoalRunDecisionComplete, 0, false},
		{"steady stops when done", msg.GoalRunSteady, msg.GoalRun{}, done, msg.GoalRunDecisionComplete, 0, false},
		{"push goes beyond once", msg.GoalRunPush, msg.GoalRun{}, done, msg.GoalRunDecisionGoBeyond, 0, false},
		{"push completes after going beyond", msg.GoalRunPush, msg.GoalRun{WentBeyond: true}, done, msg.GoalRunDecisionComplete, 0, false},
		{"unfinished work continues", msg.GoalRunSteady, msg.GoalRun{}, unfinished, msg.GoalRunDecisionContinue, 0, false},
		{"done but work named continues", msg.GoalRunSteady, msg.GoalRun{}, checkerVerdict{AllDone: true, WorkRemaining: true}, msg.GoalRunDecisionContinue, 0, false},
		{"careful blocks at the first need", msg.GoalRunCareful, msg.GoalRun{}, needsPerson, msg.GoalRunDecisionBlocked, 1, false},
		{"careful blocks on an optional question", msg.GoalRunCareful, msg.GoalRun{}, optionalQuestion, msg.GoalRunDecisionBlocked, 1, false},
		{"steady continues past an optional question", msg.GoalRunSteady, msg.GoalRun{}, optionalQuestion, msg.GoalRunDecisionContinue, 0, false},
		{"steady tells the agent to decide at the first need", msg.GoalRunSteady, msg.GoalRun{}, needsPerson, msg.GoalRunDecisionContinue, 1, true},
		{"steady blocks at the second need in a row", msg.GoalRunSteady, msg.GoalRun{NeedsPersonStreak: 1}, needsPerson, msg.GoalRunDecisionBlocked, 2, false},
		{"push blocks at the third need in a row", msg.GoalRunPush, msg.GoalRun{NeedsPersonStreak: 2}, needsPerson, msg.GoalRunDecisionBlocked, 3, false},
		{"needing the person outweighs done", msg.GoalRunCareful, msg.GoalRun{}, checkerVerdict{AllDone: true, NeedsPerson: true}, msg.GoalRunDecisionBlocked, 1, false},
		{"a check without need resets the streak", msg.GoalRunSteady, msg.GoalRun{NeedsPersonStreak: 1}, unfinished, msg.GoalRunDecisionContinue, 0, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := decide(tc.run, rulesFor(t, tc.persistence), tc.verdict)
			if got.decision != tc.want || got.needsPersonStreak != tc.wantStreak || got.decideAlone != tc.decideAlone {
				t.Fatalf("decide = %+v, want %s with streak %d and decideAlone %v", got, tc.want, tc.wantStreak, tc.decideAlone)
			}
		})
	}
}

func TestLimitReachedReason(t *testing.T) {
	start := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	run := msg.GoalRun{MaximumCostUSD: 5, MaximumContinuations: 10, MaximumDurationMinutes: 60, ContinuationsSent: 3, CreatedAt: start}
	if reason := limitReachedReason(run, 4.99, start.Add(59*time.Minute)); reason != "" {
		t.Fatalf("under every limit, got %q", reason)
	}
	if reason := limitReachedReason(run, 5, start); !strings.Contains(reason, "$5.00 of its $5.00") {
		t.Fatalf("spending limit: %q", reason)
	}
	run.ContinuationsSent = 10
	if reason := limitReachedReason(run, 1, start); !strings.Contains(reason, "10 times") {
		t.Fatalf("continuation limit: %q", reason)
	}
	run.ContinuationsSent = 3
	if reason := limitReachedReason(run, 1, start.Add(time.Hour)); !strings.Contains(reason, "60 minutes") {
		t.Fatalf("time limit: %q", reason)
	}
	run.MaximumDurationMinutes = 0
	if reason := limitReachedReason(run, 1, start.Add(1000*time.Hour)); reason != "" {
		t.Fatalf("no time limit, got %q", reason)
	}
}

func TestRunFromRequest(t *testing.T) {
	run, _, err := runFromRequest("br_1", msg.StartGoalRunRequest{Objective: "  make the tests pass ", Persistence: msg.GoalRunPush, MaximumCostUSD: 3}, "principal_000001")
	if err != nil {
		t.Fatal(err)
	}
	if run.Objective != "make the tests pass" || run.MaximumContinuations != 30 || run.State != msg.GoalRunActive || run.StartedBy != "principal_000001" {
		t.Fatalf("run = %+v", run)
	}
	refused := []msg.StartGoalRunRequest{
		{Objective: "", Persistence: msg.GoalRunSteady, MaximumCostUSD: 1},
		{Objective: "x", Persistence: "reckless", MaximumCostUSD: 1},
		{Objective: "x", Persistence: msg.GoalRunSteady},
		{Objective: "x", Persistence: msg.GoalRunSteady, MaximumCostUSD: 1, MaximumContinuations: -1},
		{Objective: strings.Repeat("x", objectiveMaximumCharacters+1), Persistence: msg.GoalRunSteady, MaximumCostUSD: 1},
	}
	for _, request := range refused {
		if _, _, err := runFromRequest("br_1", request, ""); err == nil {
			t.Errorf("runFromRequest(%+v) took it", request)
		}
	}
}

func TestEveryPersistenceHasRules(t *testing.T) {
	for _, persistence := range msg.GoalRunPersistences {
		rules := rulesFor(t, persistence)
		if rules.continuations < 1 || rules.needsPersonStopsAfter < 1 || rules.mission == "" {
			t.Errorf("%s has incomplete rules: %+v", persistence, rules)
		}
	}
	if len(persistenceRulesByLevel) != len(msg.GoalRunPersistences) {
		t.Errorf("rules for %d levels, msg lists %d", len(persistenceRulesByLevel), len(msg.GoalRunPersistences))
	}
}

func TestMessagesCarryTheObjectiveAndReport(t *testing.T) {
	run := msg.GoalRun{ID: "goal_run_000001", Objective: "ship the export", Persistence: msg.GoalRunSteady}
	rules := rulesFor(t, msg.GoalRunSteady)
	goal := projectGoalContext{id: "goal_000002", statement: "exports work", doneWhen: "a user can export"}
	messages := map[string]string{
		"first":        firstMessage(run, rules, goal),
		"continuation": continuationMessage(run, rules, "half done", true),
		"beyond":       beyondMessage(run, rules),
		"resume":       resumeMessage(run, rules, "use the new key"),
		"undone":       undoneMessage(run, rules, "the CSV has no header", goal),
	}
	for name, text := range messages {
		for _, want := range []string{"ship the export", "goal_run_000001", "Needs from the person"} {
			if !strings.Contains(text, want) {
				t.Errorf("%s message lacks %q", name, want)
			}
		}
	}
	if !strings.Contains(messages["first"], "goal_000002") || !strings.Contains(messages["undone"], "the CSV has no header") {
		t.Error("the first message names the project goal, and the undone message carries the note")
	}
	if !strings.Contains(messages["continuation"], "pick the most sensible default") {
		t.Error("a continuation after a need tells the agent to decide alone")
	}
}

func TestExcerptOfReportKeepsTheEnd(t *testing.T) {
	report := strings.Repeat("a", checkerReportHeadCharacters) + strings.Repeat("m", 50000) + "Remaining: nothing"
	excerpt := excerptOfReport(report)
	if !strings.HasSuffix(excerpt, "Remaining: nothing") || len([]rune(excerpt)) > checkerReportHeadCharacters+checkerReportTailCharacters+10 {
		t.Fatalf("excerpt keeps %d runes, ends %q", len([]rune(excerpt)), excerpt[len(excerpt)-20:])
	}
}

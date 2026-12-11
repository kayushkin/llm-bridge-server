package brief

import (
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/orchestrator/bridgeclient"
	"github.com/kayushkin/llm-bridge-server/internal/orchestrator/todos"
)

func TestActiveCountExcludesTerminal(t *testing.T) {
	sessions := []bridgeclient.Session{
		{SessionID: "a", State: "tool_running"},
		{SessionID: "b", State: "awaiting_user"},
		{SessionID: "c", State: "aborted"},   // terminal, must not count
		{SessionID: "d", State: "idle"},      // terminal
		{SessionID: "e", State: "completed"}, // terminal
	}
	b := Assemble(sessions, nil, nil, time.Now())
	if b.ActiveCount != 2 {
		t.Fatalf("active count = %d, want 2 (tool_running + awaiting_user)", b.ActiveCount)
	}
}

func TestBriefStaysBounded(t *testing.T) {
	var finished []Completion
	for i := 0; i < MaxFinished+10; i++ {
		finished = append(finished, Completion{SessionID: "s"})
	}
	var openTodos []todos.Todo
	for i := 0; i < maxTodos+10; i++ {
		openTodos = append(openTodos, todos.Todo{ID: "t", Status: "open"})
	}
	b := Assemble(nil, finished, openTodos, time.Now())
	if len(b.NewlyFinished) != MaxFinished {
		t.Fatalf("finished = %d, want cap %d", len(b.NewlyFinished), MaxFinished)
	}
	if len(b.OpenTodos) != maxTodos {
		t.Fatalf("todos = %d, want cap %d", len(b.OpenTodos), maxTodos)
	}
	if !b.Truncated {
		t.Fatal("expected Truncated=true when caps hit")
	}
}

// TestTodoPriorityOrder pins the direction of the priority scale. A bigger
// number is a more important todo — the issues store's own "priority" sort is
// priority DESC and the reminder digest marks 3-and-above urgent — and this
// test used to assert the opposite, so the brief led with the least important
// rows while its own comment claimed "highest priority first".
func TestTodoPriorityOrder(t *testing.T) {
	openTodos := []todos.Todo{
		{ID: "low", Priority: 0, Status: "open"},
		{ID: "high", Priority: 5, Status: "open"},
	}
	b := Assemble(nil, nil, openTodos, time.Now())
	if b.OpenTodos[0].ID != "high" {
		t.Fatalf("first todo = %q, want the highest-priority one (%q)", b.OpenTodos[0].ID, "high")
	}
}

// TestCapKeepsTheMostImportantTodos is why the direction matters. The brief is
// capped, and the box generates far more zero-priority machine cards than the
// user files real todos, so a cap applied to the wrong end of the scale hides
// every deliberate todo behind churn.
func TestCapKeepsTheMostImportantTodos(t *testing.T) {
	var openTodos []todos.Todo
	for i := 0; i < maxTodos+10; i++ {
		openTodos = append(openTodos, todos.Todo{ID: "churn", Priority: 0, Status: "open"})
	}
	openTodos = append(openTodos, todos.Todo{ID: "the-one-that-matters", Priority: 4, Status: "open"})

	b := Assemble(nil, nil, openTodos, time.Now())
	if b.OpenTodos[0].ID != "the-one-that-matters" {
		t.Fatalf("first todo = %q, want the priority-4 todo to survive the cap", b.OpenTodos[0].ID)
	}
}

func TestDetectCompletionsCountsSessionsBornAndFinishedBetweenSweeps(t *testing.T) {
	lastSweptAt := time.Date(2026, 9, 28, 4, 0, 0, 0, time.UTC)
	lastState := map[string]string{
		"br_seen_running":       "tool_running",
		"br_seen_idle":          "idle",
		"br_seen_running_still": "model_generating",
	}
	sessions := []bridgeclient.Session{
		{SessionID: "br_seen_running", State: "idle", CreatedAt: "2026-09-28T03:00:00Z"},
		{SessionID: "br_seen_idle", State: "idle", CreatedAt: "2026-09-28T03:00:00Z"},
		{SessionID: "br_seen_running_still", State: "tool_running", CreatedAt: "2026-09-28T03:00:00Z"},
		{SessionID: "br_new_and_done", State: "completed", CreatedAt: "2026-09-28T05:10:00.5Z"},
		{SessionID: "br_new_and_running", State: "tool_running", CreatedAt: "2026-09-28T05:20:00Z"},
		{SessionID: "br_old_never_seen", State: "idle", CreatedAt: "2026-08-01T00:00:00Z"},
	}
	finished, err := DetectCompletions(sessions, func(bridgeclient.Session) bool { return true }, func(id string) (string, bool) {
		state, known := lastState[id]
		return state, known
	}, lastSweptAt)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, completion := range finished {
		got[completion.SessionID] = completion.FromState
	}
	want := map[string]string{"br_seen_running": "tool_running", "br_new_and_done": NewSessionFromState}
	if len(got) != len(want) {
		t.Fatalf("completions = %v, want %v", got, want)
	}
	for id, fromState := range want {
		if got[id] != fromState {
			t.Errorf("%s from %q, want %q (all: %v)", id, got[id], fromState, got)
		}
	}
}

func TestDetectCompletionsRefusesACreatedAtItCannotRead(t *testing.T) {
	_, err := DetectCompletions(
		[]bridgeclient.Session{{SessionID: "br_x", State: "idle", CreatedAt: "yesterday"}},
		func(bridgeclient.Session) bool { return true },
		func(string) (string, bool) { return "", false },
		time.Now(),
	)
	if err == nil {
		t.Fatal("an unreadable created_at was accepted")
	}
}

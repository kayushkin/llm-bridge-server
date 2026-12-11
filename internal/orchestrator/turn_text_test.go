package orchestrator

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/orchestrator/orchestratorstore"
	"github.com/kayushkin/llm-bridge-server/internal/orchestrator/todos"
)

var testNow = time.Date(2026, 12, 7, 20, 0, 0, 0, time.UTC)

const testListCall = `curl -s -H "Authorization: Bearer $LLM_BRIDGE_PRINCIPAL_TOKEN" "http://localhost:8160/orchestrator/leftovers"`

// The tasks part was every open todo, about 66k tokens. Now it is counts and
// ten todos: due soonest first, then the most important.
func TestTheTasksPartIsCountsAndTenTodos(t *testing.T) {
	var openTodos []todos.Todo
	for i := 0; i < 200; i++ {
		openTodos = append(openTodos, todos.Todo{ID: fmt.Sprintf("todo-%03d", i), Title: "routine thing", Priority: 1})
	}
	openTodos = append(openTodos,
		todos.Todo{ID: "urgent", Title: "the most important", Priority: 5},
		todos.Todo{ID: "due-tomorrow", Title: "dentist", Priority: 2, DueAt: "2026-12-08T17:00:00Z"},
		todos.Todo{ID: "overdue", Title: "renew the registration", Priority: 3, DueAt: "2026-12-01"},
	)
	text := renderTodosForTurn(openTodos, 1350, testNow)
	if len(text) > 1350 {
		t.Errorf("part is %d bytes, over its budget", len(text))
	}
	for _, want := range []string{"## TODOS: 203 open (P5 1, P3 1, P2 1, P1 200); 1 overdue, 2 due within 48 h", "[todo:overdue]", "[todo:due-tomorrow]", "[todo:urgent]"} {
		if !strings.Contains(text, want) {
			t.Errorf("tasks part lacks %q:\n%s", want, text)
		}
	}
	if strings.Index(text, "[todo:overdue]") > strings.Index(text, "[todo:urgent]") {
		t.Errorf("due todos should come before the rest:\n%s", text)
	}
	if lines := strings.Count(text, "\n- P"); lines != 10 {
		t.Errorf("%d todos named, want 10:\n%s", lines, text)
	}
}

func TestTheLeftoversPartNamesEachWithItsSessions(t *testing.T) {
	open := []orchestratorstore.Leftover{{ID: "leftover_000001", Text: "repo:dash branch x NOT MERGED into main", LeftBySessionIDs: []string{"br_1", "br_2"}, FirstSeenAt: testNow}}
	text := renderLeftovers(open, 2, 1350, testListCall)
	if !strings.Contains(text, "(1 open, 2 dismissed and not shown)") || !strings.Contains(text, "- [leftover_000001] repo:dash branch x NOT MERGED into main; left by [session:br_1], [session:br_2]; since 12-07") {
		t.Errorf("text = %q", text)
	}
	var many []orchestratorstore.Leftover
	for i := 0; i < 40; i++ {
		many = append(many, orchestratorstore.Leftover{ID: fmt.Sprintf("leftover_%06d", i), Text: "repo:dash main clone DIRTY: 3 path(s)", LeftBySessionIDs: []string{"br_1"}, FirstSeenAt: testNow})
	}
	long := renderLeftovers(many, 0, 1350, testListCall)
	if len(long) > 1350 || !strings.Contains(long, "more not shown, to keep this part short. List them: "+testListCall) {
		t.Errorf("long part (%d bytes) = %q", len(long), long)
	}
}

// The guard never hands a turn more than the limit, and says what it cut.
func TestCapTurnTextCutsAtALineAndSaysSo(t *testing.T) {
	text := strings.Repeat("a line of the changes\n", 1000)
	call := `curl -s -H "Authorization: Bearer $LLM_BRIDGE_PRINCIPAL_TOKEN" "http://localhost:8160/orchestrator/context" | jq -r '.[].latest.content'`
	capped := capTurnText(text, 9000, call)
	if len(capped) > 9000 || !strings.HasSuffix(capped, call+"\n") || !strings.Contains(capped, "were cut here") {
		t.Errorf("capped is %d bytes, ends %q", len(capped), capped[len(capped)-160:])
	}
	if short := capTurnText("short\n", 9000, call); short != "short\n" {
		t.Errorf("short text changed: %q", short)
	}
}

func TestTheLeftoversMessageAsksForAButtonOrADismissal(t *testing.T) {
	dismissCall := `curl -s -H "Authorization: Bearer $LLM_BRIDGE_PRINCIPAL_TOKEN" "http://localhost:8160/orchestrator/leftovers/<id>/dismiss"`
	text := leftoversMessage([]orchestratorstore.Leftover{{ID: "leftover_000007", Text: "repo:dash 3 commit(s) on main NOT LIVE", LeftBySessionIDs: []string{"br_9"}, FirstSeenAt: testNow}}, testNow, dismissCall)
	for _, want := range []string{"Sweep: 1 leftover(s) need a decision", "- [leftover_000007] repo:dash 3 commit(s) on main NOT LIVE; left by [session:br_9]", dismissCall + " -X POST"} {
		if !strings.Contains(text, want) {
			t.Errorf("message lacks %q:\n%s", want, text)
		}
	}
}

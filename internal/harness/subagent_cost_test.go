package harness

import (
	"encoding/json"
	"math"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge/msg"
)

func pricedCall(parentID, toolUseID, model string, usd float64) msg.Event {
	return msg.Event{
		Type: msg.EventAPICall, BridgeSessionID: parentID, Harness: msg.HarnessClaudeCode, HarnessParentID: toolUseID,
		APICall: &msg.APICallEvent{Model: model, InputTokens: 10, OutputTokens: 5, CostUSD: usd, QuerySource: "agent:builtin:Explore"},
	}
}

// latestCostOf returns the newest session_cost and api_spend_total stored on a
// session, nil for one it does not hold.
func latestCostOf(t *testing.T, m *Manager, sessionID string) (cost *msg.SessionCostEvent, spend *msg.APISpendTotalEvent) {
	t.Helper()
	events, err := m.SessionEvents().ListEventsSinceID(sessionID, 0)
	if err != nil {
		t.Fatalf("list events of %s: %v", sessionID, err)
	}
	for _, e := range events {
		var ev msg.Event
		if err := json.Unmarshal([]byte(e.Data), &ev); err != nil {
			t.Fatalf("decode an event of %s: %v", sessionID, err)
		}
		if ev.Type == msg.EventAPICall && ev.HarnessParentID != "" && sessionID != ev.BridgeSessionID {
			t.Errorf("event on %s names session %s", sessionID, ev.BridgeSessionID)
		}
		if ev.SessionCost != nil {
			cost = ev.SessionCost
		}
		if ev.APISpendTotal != nil {
			spend = ev.APISpendTotal
		}
	}
	return cost, spend
}

func sameUSD(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

// subagentIDsByName maps each subagent of parentID by its display name.
func subagentIDsByName(t *testing.T, m *Manager, parentID string) map[string]string {
	t.Helper()
	sessions, err := m.store.ListSessions()
	if err != nil {
		t.Fatalf("list sessions: %v", err)
	}
	out := map[string]string{}
	for _, s := range sessions {
		if s.ManagerSessionID == parentID {
			out[s.DisplayName] = s.SessionID
		}
	}
	return out
}

// The parent pays for its subagents' calls, and each subagent's session says
// how much of that was its own.
func TestManager_SubagentSessionHoldsItsShareOfTheParentsCost(t *testing.T) {
	m := newTestManager(t)
	const parentID = "br-parent-pays"
	seedParent(t, m, parentID)

	proc := &fakeProcess{sid: parentID, ch: make(chan msg.Event, 32)}
	waitForPumpExit := startEventPump(t, m, proc)
	proc.ch <- pricedCall(parentID, "", "model-large", 1.00)
	proc.ch <- taskStarted(parentID, "toolu_outer", "task_outer", "outer")
	proc.ch <- taskStarted(parentID, "toolu_other", "task_other", "other")
	proc.ch <- pricedCall(parentID, "toolu_outer", "model-large", 0.20)
	inner := taskStarted(parentID, "toolu_inner", "task_inner", "inner")
	inner.System.ParentTaskID = "task_outer"
	proc.ch <- inner
	proc.ch <- pricedCall(parentID, "toolu_inner", "model-small", 0.03)
	proc.ch <- pricedCall(parentID, "toolu_other", "model-small", 0.01)
	proc.ch <- pricedCall(parentID, "toolu_nobody_announced", "model-small", 0.50)
	proc.ch <- taskUpdated(parentID, "task_outer", msg.TaskStatusCompleted)
	// Telemetry comes about a second behind the stream, so a call can be
	// priced after its subagent has ended.
	proc.ch <- pricedCall(parentID, "toolu_outer", "model-large", 0.10)
	close(proc.ch)
	waitForPumpExit()

	parentCost, _ := latestCostOf(t, m, parentID)
	if parentCost == nil || !sameUSD(parentCost.TotalUSD, 1.84) || parentCost.IncludedInSessionID != "" {
		t.Fatalf("parent cost = %+v, want 1.84 of its own: its subagents' calls included", parentCost)
	}
	ids := subagentIDsByName(t, m, parentID)
	for _, test := range []struct {
		name  string
		usd   float64
		calls int
	}{
		{"outer", 0.33, 3}, // its own two calls and the one of the agent it started
		{"inner", 0.03, 1},
		{"other", 0.01, 1},
	} {
		cost, spend := latestCostOf(t, m, ids[test.name])
		if cost == nil || spend == nil {
			t.Errorf("%s: no cost on its session", test.name)
			continue
		}
		if !sameUSD(cost.TotalUSD, test.usd) || cost.IncludedInSessionID != parentID {
			t.Errorf("%s: cost = %+v, want %.2f included in %s", test.name, cost, test.usd, parentID)
		}
		if spend.Calls != test.calls || !sameUSD(spend.TotalUSD, test.usd) {
			t.Errorf("%s: spend = %d calls, $%.2f; want %d, $%.2f", test.name, spend.Calls, spend.TotalUSD, test.calls, test.usd)
		}
		row, err := m.store.GetSession(ids[test.name])
		if err != nil {
			t.Fatal(err)
		}
		if row.SpendUSD != 0 {
			t.Errorf("%s: row spend_usd = %v, want 0: a sum over rows would count this money twice", test.name, row.SpendUSD)
		}
	}
	if _, spend := latestCostOf(t, m, ids["outer"]); spend != nil && !sameUSD(spend.ByModel["model-small"], 0.03) {
		t.Errorf("outer by model = %v, want the inner agent's model in it", spend.ByModel)
	}
	if state := mustSessionState(t, m, ids["outer"]); state != string(msg.SessionCompleted) {
		t.Errorf("outer state = %q after a late price, want completed", state)
	}
}

func mustSessionState(t *testing.T, m *Manager, sessionID string) string {
	t.Helper()
	row, err := m.store.GetSession(sessionID)
	if err != nil {
		t.Fatal(err)
	}
	return row.State
}

// A subagent its parent starts again in a later process goes on from what it
// had cost, not from zero.
func TestManager_SubagentCostGoesOnInALaterProcess(t *testing.T) {
	m := newTestManager(t)
	const parentID = "br-parent-later-process"
	seedParent(t, m, parentID)
	for _, call := range []struct{ toolUseID string }{{"toolu_first"}, {"toolu_second"}} {
		proc := &fakeProcess{sid: parentID, ch: make(chan msg.Event, 8)}
		waitForPumpExit := startEventPump(t, m, proc)
		proc.ch <- taskStarted(parentID, call.toolUseID, "task_again", "again")
		proc.ch <- pricedCall(parentID, call.toolUseID, "model-small", 0.05)
		proc.ch <- taskUpdated(parentID, "task_again", msg.TaskStatusCompleted)
		close(proc.ch)
		waitForPumpExit()
	}
	cost, spend := latestCostOf(t, m, findSubagent(t, m, parentID).SessionID)
	if cost == nil || !sameUSD(cost.TotalUSD, 0.10) || spend.Calls != 2 {
		t.Fatalf("cost = %+v over %+v, want 0.10 over 2 calls", cost, spend)
	}
}

// What the process wrote of its subagents came over its stream, so when it
// exits their transcripts count as read up to then.
func TestManager_ExitedProcessMovesItsSubagentsTranscriptMarks(t *testing.T) {
	m := newTestManager(t)
	const parentID = "br-parent-marks"
	seedParent(t, m, parentID)
	started := time.Now()
	proc := &fakeProcess{sid: parentID, ch: make(chan msg.Event, 4)}
	waitForPumpExit := startEventPump(t, m, proc)
	proc.ch <- taskStarted(parentID, "toolu_marked", "task_marked", "marked")
	close(proc.ch)
	waitForPumpExit()
	mark, ok, err := m.store.ExternalActivityMark(findSubagent(t, m, parentID).SessionID)
	if err != nil || !ok || mark.Before(started) {
		t.Fatalf("mark = %s, set %v (%v); want the time the process exited", mark, ok, err)
	}
}

package harness

import (
	"encoding/json"
	"fmt"
	"log"
	"time"

	"github.com/kayushkin/llm-bridge/msg"
)

// What a harness subagent cost.
//
// A subagent runs inside its parent's process, so its model calls are the
// parent's to pay for: the harness's own running total counts them, and the
// parent's spend ceiling has to. A priced call made for a subagent therefore
// stays on the parent's stream and in the parent's total, and the subagent's
// session is told its share. Until 2026-12-26 it was told nothing, and its
// header showed no cost at all.
//
// The share is written as the two events a session's own cost is, so whatever
// reads a session's cost reads a subagent's. session_cost carries
// IncludedInSessionID, which keeps it out of every sum over sessions
// (usage_by_hour), and neither goes through enforceBudget, so the subagent's
// row keeps spend_usd 0 and has no ceiling of its own to reach.

// addCallCost adds a priced call to the subagent the harness named for it, and
// to every subagent above that one: an agent's cost holds the cost of the
// agents it started, as the parent's holds them all. A call that names no
// subagent this router knows is only the parent's.
func (r *subagentRouter) addCallCost(ev *msg.Event) {
	if ev.Type != msg.EventAPICall || ev.APICall == nil || ev.HarnessParentID == "" {
		return
	}
	// A harness that names a task as its own parent would keep this going
	// forever, so a task is charged once.
	charged := map[*subagentTask]bool{}
	for task := r.taskOfCall(ev.HarnessParentID); task != nil && !charged[task]; task = r.byTaskID[task.parentTaskID] {
		charged[task] = true
		if task.bridgeID == "" {
			continue
		}
		if err := r.chargeSubagent(task, ev); err != nil {
			log.Printf("[subagent] ERROR: %s: recording what %s cost: %v", r.parentID, task.bridgeID, err)
		}
	}
}

func (r *subagentRouter) chargeSubagent(task *subagentTask, call *msg.Event) error {
	if task.spend == nil {
		spend, err := r.manager.recordedAPISpend(task.bridgeID)
		if err != nil {
			return err
		}
		task.spend = spend
	}
	task.spend.applyAPICall(call.APICall)
	for _, event := range []msg.Event{
		task.spend.apiSpendTotalDerived(call),
		{
			Type: msg.EventSessionCost,
			SessionCost: &msg.SessionCostEvent{
				TotalUSD:            task.spend.apiSpendUSD,
				APISpendUSD:         task.spend.apiSpendUSD,
				IncludedInSessionID: r.parentID,
			},
		},
	} {
		event.Harness = call.Harness
		event.HarnessSessionID = task.harnessSessionID
		event.Timestamp = time.Now()
		event.DerivedFrom = derivedFromIDs(call)
		// The call's turn and request are the parent's.
		event.TurnID, event.ClientRequestID = "", ""
		if err := r.manager.broadcastDerived(task.bridgeID, &event); err != nil {
			return fmt.Errorf("store its %s: %w", event.Type, err)
		}
	}
	return nil
}

// recordedAPISpend is the API spend a session's stream has recorded so far,
// ready to be added to. A subagent can outlive the router that counted for it,
// when its parent starts it again in a later process or a runner holds it
// through a restart, and a count begun again at zero would lower its cost.
func (m *Manager) recordedAPISpend(sessionID string) (*derivationState, error) {
	spend := newDerivationState()
	events, err := m.sessionEventLog().ListEvents(sessionID, 0, []string{string(msg.EventAPISpendTotal)})
	if err != nil {
		return nil, fmt.Errorf("read what it had cost: %w", err)
	}
	if len(events) == 0 {
		return spend, nil
	}
	var latest msg.Event
	if err := json.Unmarshal(events[len(events)-1], &latest); err != nil {
		return nil, fmt.Errorf("decode what it had cost: %w", err)
	}
	if total := latest.APISpendTotal; total != nil {
		spend.seedAPISpend(total.TotalUSD, total.Calls, total.Usage, total.ByModel, total.ByQuerySource)
	}
	return spend, nil
}

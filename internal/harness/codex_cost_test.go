package harness

import (
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

func TestCodexCostAcrossCallsAndRestarts(t *testing.T) {
	manager := newTestManager(t)
	const sessionID = "br_codex_calls"
	if err := manager.store.CreateSession(&store.Session{SessionID: sessionID, Harness: msg.HarnessCodex, State: string(msg.SessionRunning)}); err != nil {
		t.Fatal(err)
	}
	manager.SetModelListPrice(func(model string) (float64, float64, bool) { return 2, 10, model == "sample" })
	for run := 1; run <= 2; run++ {
		process := &fakeProcess{sid: sessionID, ch: make(chan msg.Event, 2)}
		call := &msg.APICallEvent{Model: "sample", InputTokens: 100000, CacheReadTokens: 500000, OutputTokens: 20000}
		process.ch <- msg.Event{Type: msg.EventAPICall, Harness: msg.HarnessCodex, APICall: call}
		process.ch <- msg.Event{Type: msg.EventResult, Harness: msg.HarnessCodex, Result: &msg.ResultEvent{Model: "sample", Usage: msg.TokenUsage{InputTokens: 100000, CacheReadTokens: 500000, OutputTokens: 20000}}}
		close(process.ch)
		manager.readEvents(process)
		total, detail, err := manager.store.SessionSpend(sessionID)
		if err != nil {
			t.Fatal(err)
		}
		if call.CostUSD != 0.5 || total != float64(run)*0.5 || detail.ByModel["sample"] != total || detail.Calls != run {
			t.Fatalf("run %d: call %v, total %v, detail %+v", run, call.CostUSD, total, detail)
		}
	}
}

func TestCodexPricingPreservesKnownCostsAndLeavesUnknownModelsUnpriced(t *testing.T) {
	manager := &Manager{}
	manager.SetModelListPrice(func(model string) (float64, float64, bool) { return 1, 2, model == "sample" })
	for _, test := range []struct {
		harness msg.Harness
		model   string
		cost    float64
	}{
		{msg.HarnessCodex, "sample", 4},
		{msg.HarnessCodex, "unknown", 0},
		{msg.HarnessClaudeCode, "sample", 0},
	} {
		call := &msg.APICallEvent{Model: test.model, InputTokens: 1000000, CostUSD: test.cost}
		manager.priceCodexCall(&msg.Event{Type: msg.EventAPICall, Harness: test.harness, APICall: call})
		if call.CostUSD != test.cost {
			t.Errorf("%+v became %+v", test, call)
		}
	}
}

func TestCodexCostFollowsTheServiceTier(t *testing.T) {
	manager := &Manager{}
	manager.SetModelListPrice(func(string) (float64, float64, bool) { return 1, 2, true })
	for tier, want := range map[string]float64{"": 3, "priority": 6, "warp": 0} {
		call := &msg.APICallEvent{Model: "sample", InputTokens: 1000000, OutputTokens: 1000000, ServiceTier: tier}
		manager.priceCodexCall(&msg.Event{Type: msg.EventAPICall, Harness: msg.HarnessCodex, APICall: call})
		if call.CostUSD != want {
			t.Errorf("a call at tier %q costs %v, want %v", tier, call.CostUSD, want)
		}
	}
}

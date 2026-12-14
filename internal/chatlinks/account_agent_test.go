package chatlinks

import (
	"errors"
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/agents/models"
	"github.com/kayushkin/llm-bridge-server/internal/harness"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

func TestAccountAgentMeter(t *testing.T) {
	model := &models.Model{InputCost: 10, OutputCost: 50}
	meter := agentMeter{model: model, ceiling: 1}
	if err := meter.observe(msg.Event{APICall: &msg.APICallEvent{InputTokens: 10000, CacheReadTokens: 40000}}); err != nil || meter.spent != 0.5 {
		t.Fatalf("first %g %v", meter.spent, err)
	}
	if err := meter.observe(msg.Event{APICall: &msg.APICallEvent{OutputTokens: 10000}}); !errors.Is(err, store.ErrChatLimit) {
		t.Fatal(err)
	}
	meter = agentMeter{model: model, ceiling: 1}
	codexLimit := msg.Event{Error: &msg.ErrorEvent{Code: "SERVER_ERROR"}, Raw: []byte(`{"error":{"codexErrorInfo":"usageLimitExceeded"}}`)}
	if err := meter.observe(codexLimit); !errors.Is(err, errChatProviderFull) {
		t.Fatal("missed Codex limit", err)
	}
	rejected := msg.Event{System: &msg.SystemEvent{RateLimitStatus: msg.RateLimitRejected}}
	if err := meter.observe(rejected); !errors.Is(err, errChatProviderFull) {
		t.Fatal(err)
	}
	if err := meter.observe(msg.Event{ToolCall: &msg.ToolCallEvent{}}); err != nil {
		t.Fatal(err)
	}
	if err := meter.observe(rejected); err == nil || errors.Is(err, errChatProviderFull) {
		t.Fatal("would repeat actions after tool use")
	}
}

func TestAccountAgentReplyUsesFinalResultOnly(t *testing.T) {
	meter := agentMeter{model: &models.Model{}, ceiling: 1}
	events := make(chan harness.StoredEvent, 3)
	events <- harness.StoredEvent{Event: msg.Event{Type: msg.EventUserMessage, Result: &msg.ResultEvent{Text: "question"}}}
	events <- harness.StoredEvent{Event: msg.Event{Type: msg.EventAPICall, APICall: &msg.APICallEvent{CostUSD: 0.75}}}
	events <- harness.StoredEvent{Event: msg.Event{Type: msg.EventResult, Result: &msg.ResultEvent{Text: "answer", Cost: &msg.Cost{TotalUSD: 0.75}}}}
	close(events)
	reply, err := meter.wait(t.Context(), events)
	if err != nil || reply.Text != "answer" || meter.spent != 0.75 {
		t.Fatalf("reply %+v spend %g %v", reply, meter.spent, err)
	}
}

package harness

import (
	"log"

	"github.com/kayushkin/llm-bridge-server/internal/agents/modelpricing"
	"github.com/kayushkin/llm-bridge/msg"
)

// SetModelListPrice connects the model catalog before any session starts.
func (m *Manager) SetModelListPrice(price func(string) (inputPerMillion, outputPerMillion float64, known bool)) {
	m.modelListPrice = price
}

// Price calls before recording and publishing them. The same amount then
// reaches the chat, the usage report and the spend limit, even mid-turn.
func (m *Manager) priceCodexCall(event *msg.Event) {
	call := event.APICall
	if event.Harness != msg.HarnessCodex || event.Type != msg.EventAPICall || call == nil || call.CostUSD != 0 {
		return
	}
	if m.modelListPrice == nil {
		log.Printf("[harness] cannot price Codex call on %s: no model catalog", event.BridgeSessionID)
		return
	}
	input, output, known := m.modelListPrice(call.Model)
	if !known {
		log.Printf("[harness] cannot price Codex call on %s: no list price for model %q", event.BridgeSessionID, call.Model)
		return
	}
	cost, known := modelpricing.CodexCallUSD(call, input, output)
	if !known {
		log.Printf("[harness] cannot price Codex call on %s: no price for service tier %q", event.BridgeSessionID, call.ServiceTier)
		return
	}
	call.CostUSD = cost
}

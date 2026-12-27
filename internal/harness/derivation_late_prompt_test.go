package harness

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge/msg"
)

var turnLogged = time.Date(2026, 1, 2, 3, 4, 5, 466_000_000, time.UTC)

// telemetryPrompt is Claude Code's own report of a prompt it started, logged at at.
func telemetryPrompt(at time.Time) msg.Event {
	return msg.Event{
		Type:       msg.EventUserMessage,
		Timestamp:  at,
		TurnID:     "turn_late",
		Extensions: map[string]json.RawMessage{"source": json.RawMessage(`"otel"`)},
		Result:     &msg.ResultEvent{Text: "a background agent finished"},
	}
}

func harnessTurnBegan(at time.Time) msg.Event {
	return msg.Event{Type: msg.EventSystem, Timestamp: at, System: &msg.SystemEvent{Subtype: "init"}}
}

func turnAnswered(at time.Time) msg.Event {
	return msg.Event{Type: msg.EventResult, Timestamp: at, Result: &msg.ResultEvent{Text: "ALL FINISHED"}}
}

// The order recorded from a session that read model_generating for an hour: an
// agent finished, Claude Code answered its notice in 0.7 seconds, and the
// telemetry copy of the notice arrived after the answer.
func TestDerivation_AnEndedTurnsLatePromptOpensNoTurn(t *testing.T) {
	d := newDerivationState()
	for _, event := range []msg.Event{
		harnessTurnBegan(turnLogged.Add(12 * time.Millisecond)),
		turnAnswered(turnLogged.Add(719 * time.Millisecond)),
	} {
		d.derive(&event)
	}
	late := telemetryPrompt(turnLogged)
	if derived := d.derive(&late); len(derived) != 0 {
		t.Fatalf("the late prompt derived %d events: %+v", len(derived), derived)
	}
	if d.sessionState != msg.SessionIdle {
		t.Fatalf("state = %s, want idle", d.sessionState)
	}
	if len(d.turnAccums) != 0 {
		t.Fatalf("the late prompt left %d turns open", len(d.turnAccums))
	}
}

// Claude Code starts the next prompt within milliseconds of a result, and the
// result is stamped when it is read, which can be later than that. The next
// prompt opens its turn whether or not its init has arrived.
func TestDerivation_ThePromptAfterAResultOpensATurn(t *testing.T) {
	ended := turnLogged.Add(719 * time.Millisecond)
	for name, events := range map[string][]msg.Event{
		"before its init": {telemetryPrompt(ended.Add(-5 * time.Millisecond))},
		"after its init":  {harnessTurnBegan(ended.Add(7 * time.Millisecond)), telemetryPrompt(ended.Add(-5 * time.Millisecond))},
	} {
		t.Run(name, func(t *testing.T) {
			d := newDerivationState()
			for _, event := range append([]msg.Event{harnessTurnBegan(turnLogged), turnAnswered(ended)}, events...) {
				d.derive(&event)
			}
			if d.sessionState != msg.SessionModelGenerating {
				t.Fatalf("state = %s, want model_generating", d.sessionState)
			}
		})
	}
}

// A prompt sent through the bridge is stored in order, so its time is not read.
func TestDerivation_ABridgePromptAlwaysOpensATurn(t *testing.T) {
	d := newDerivationState()
	sent := telemetryPrompt(turnLogged)
	sent.Extensions = nil
	for _, event := range []msg.Event{harnessTurnBegan(turnLogged.Add(time.Second)), turnAnswered(turnLogged.Add(2 * time.Second)), sent} {
		d.derive(&event)
	}
	if d.sessionState != msg.SessionModelGenerating {
		t.Fatalf("state = %s, want model_generating", d.sessionState)
	}
}

package sessions

import (
	"encoding/json"
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

func TestCreditRetryRequiresARefusalBeforeAnyWork(t *testing.T) {
	message := store.EventWithID{Data: json.RawMessage(`{"type":"user_message","result":{"text":"first"}}`)}
	failure := store.EventWithID{Data: json.RawMessage(`{"type":"error","harness":"claude_code","error":{"code":"EXECUTION_ERROR"},"raw":{"api_error_code":"credits_required"}}`)}
	echo := store.EventWithID{Data: json.RawMessage(`{"type":"user_message","result":{"text":"first"},"extensions":{"source":"otel"},"harness_session_id":"old"}`)}
	telemetry := store.EventWithID{Data: json.RawMessage(`{"type":"error","harness":"claude_code","error":{"message":"Usage credits are required for this model.","status_code":429}}`)}
	prompt, err := creditBlockedPrompt([]store.EventWithID{message, failure, echo, telemetry})
	if err != nil || prompt.Message != "first" {
		t.Fatalf("prompt %+v: %v", prompt, err)
	}
	for _, other := range []string{
		`{"type":"tool_call"}`,
		`{"type":"result"}`,
		`{"type":"block","raw":{"message":{"model":"live"}}}`,
		`{"type":"user_message","result":{"text":"first"}}`,
		`{"type":"error","harness":"claude_code","error":{"status_code":429}}`,
	} {
		if _, err := creditBlockedPrompt([]store.EventWithID{message, {Data: json.RawMessage(other)}, failure}); err == nil {
			t.Errorf("retried after %s", other)
		}
	}
	for _, event := range []msg.Event{
		{Type: msg.EventError, Harness: msg.HarnessClaudeCode, Error: &msg.ErrorEvent{StatusCode: 429}},
		{Type: msg.EventError, Harness: msg.HarnessCodex, Error: &msg.ErrorEvent{Code: "credits_required"}},
		{Type: msg.EventUserMessage, Harness: msg.HarnessClaudeCode, Result: &msg.ResultEvent{Text: "Usage credits are required for this model."}},
	} {
		if refusedForCredits(&event) {
			t.Errorf("accepted %+v", event)
		}
	}
}

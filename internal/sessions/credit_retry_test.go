package sessions

import (
	"encoding/json"
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/store"
)

func TestCreditRetryRequiresARefusalBeforeAnyWork(t *testing.T) {
	message := store.EventWithID{Data: json.RawMessage(`{"type":"user_message","result":{"text":"first"}}`)}
	failure := store.EventWithID{Data: json.RawMessage(`{"type":"error","harness":"claude_code","error":{"code":"EXECUTION_ERROR"},"raw":{"api_error_code":"credits_required"}}`)}
	echo := store.EventWithID{Data: json.RawMessage(`{"type":"user_message","result":{"text":"first"},"extensions":{"source":"otel"},"harness_session_id":"old"}`)}
	telemetry := store.EventWithID{Data: json.RawMessage(`{"type":"error","harness":"claude_code","error":{"message":"Usage credits are required for this model.","status_code":429}}`)}
	if err := checkOnlyACreditRefusalFollowsTheFirstMessage([]store.EventWithID{message, failure, echo, telemetry}); err != nil {
		t.Fatal(err)
	}
	if err := checkOnlyACreditRefusalFollowsTheFirstMessage([]store.EventWithID{message}); err == nil {
		t.Error("retried a message nothing refused")
	}
	for _, other := range []string{
		`{"type":"tool_call"}`,
		`{"type":"result"}`,
		`{"type":"block","raw":{"message":{"model":"live"}}}`,
		`{"type":"user_message","result":{"text":"first"}}`,
		`{"type":"error","harness":"claude_code","error":{"status_code":429}}`,
	} {
		if err := checkOnlyACreditRefusalFollowsTheFirstMessage([]store.EventWithID{message, {Data: json.RawMessage(other)}, failure}); err == nil {
			t.Errorf("retried after %s", other)
		}
	}
}

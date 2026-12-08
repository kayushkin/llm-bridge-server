package eventtriggers

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/incomingmessages"
)

func chatMessageKind(t *testing.T) MessageKind {
	t.Helper()
	kind, known := FindMessageKind(incomingmessages.ChatMessageReceivedKind)
	if !known {
		t.Fatal("chat_message_received is not a known message kind")
	}
	return kind
}

func inboundMessage(t *testing.T, inbound incomingmessages.ChatMessageReceived) Message {
	t.Helper()
	data, err := json.Marshal(inbound)
	if err != nil {
		t.Fatal(err)
	}
	message, err := DecodeMessage(chatMessageKind(t), data)
	if err != nil {
		t.Fatal(err)
	}
	return message
}

func TestValidateRefusesWhatCouldNotRun(t *testing.T) {
	cases := []struct {
		name    string
		trigger Trigger
		prompt  string
		refusal string
	}{
		{"unknown message kind", Trigger{MessageKind: "chat_message_sent"}, "hi", "message_kind must be one of chat_message_received"},
		{"unknown field", Trigger{MessageKind: "chat_message_received", Conditions: []Condition{{Field: "sender", Equals: json.RawMessage(`"x"`)}}}, "hi", `field "sender" is not on chat_message_received messages`},
		{"neither test", Trigger{MessageKind: "chat_message_received", Conditions: []Condition{{Field: "body"}}}, "hi", "set exactly one of equals and regex"},
		{"both tests", Trigger{MessageKind: "chat_message_received", Conditions: []Condition{{Field: "body", Equals: json.RawMessage(`"x"`), Regex: "x"}}}, "hi", "set exactly one of equals and regex"},
		{"wrong type", Trigger{MessageKind: "chat_message_received", Conditions: []Condition{{Field: "is_direct_message", Equals: json.RawMessage(`"yes"`)}}}, "hi", "equals is not a boolean"},
		{"regex on a boolean", Trigger{MessageKind: "chat_message_received", Conditions: []Condition{{Field: "is_direct_message", Regex: "t"}}}, "hi", "regex works only on string fields"},
		{"bad regex", Trigger{MessageKind: "chat_message_received", Conditions: []Condition{{Field: "body", Regex: "("}}}, "hi", "regex:"},
		{"prompt names a missing field", Trigger{MessageKind: "chat_message_received"}, "{{.sender}} wrote", `map has no entry for key "sender"`},
		{"prompt does not parse", Trigger{MessageKind: "chat_message_received"}, "{{.body", "prompt:"},
		{"every run", Trigger{MessageKind: "scheduler_run_finished", Conditions: []Condition{{Field: "status", Equals: json.RawMessage(`"error"`)}}}, "", `event_trigger.conditions must hold {"field":"job_id"`},
	}
	for _, c := range cases {
		got := Validate(c.trigger, c.prompt)
		if !strings.Contains(got, c.refusal) {
			t.Errorf("%s: Validate = %q, want it to contain %q", c.name, got, c.refusal)
		}
	}
}

func TestValidateAcceptsATriggerThatCanRun(t *testing.T) {
	trigger := Trigger{MessageKind: "chat_message_received", Conditions: []Condition{
		{Field: "platform", Equals: json.RawMessage(`"discord"`)},
		{Field: "is_direct_message", Equals: json.RawMessage(`true`)},
		{Field: "body", Regex: `(?i)^@claude`},
	}}
	if problem := Validate(trigger, "{{.sender_display_name}} wrote on {{.platform}}: {{.body}}"); problem != "" {
		t.Fatalf("Validate = %q", problem)
	}
}

func TestMatchesNeedsEveryCondition(t *testing.T) {
	trigger := Trigger{MessageKind: "chat_message_received", Conditions: []Condition{
		{Field: "platform", Equals: json.RawMessage(`"discord"`)},
		{Field: "is_direct_message", Equals: json.RawMessage(`true`)},
		{Field: "body", Regex: `(?i)^@claude`},
	}}
	cases := []struct {
		name    string
		inbound incomingmessages.ChatMessageReceived
		want    bool
	}{
		{"all hold", incomingmessages.ChatMessageReceived{Platform: "discord", IsDirectMessage: true, Body: "@Claude hello"}, true},
		{"other platform", incomingmessages.ChatMessageReceived{Platform: "telegram", IsDirectMessage: true, Body: "@claude hello"}, false},
		{"group room", incomingmessages.ChatMessageReceived{Platform: "discord", IsDirectMessage: false, Body: "@claude hello"}, false},
		{"no mention", incomingmessages.ChatMessageReceived{Platform: "discord", IsDirectMessage: true, Body: "hello"}, false},
	}
	for _, c := range cases {
		got, err := Matches(trigger, inboundMessage(t, c.inbound))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got != c.want {
			t.Errorf("%s: Matches = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestNoConditionsMatchesEveryMessage(t *testing.T) {
	got, err := Matches(Trigger{MessageKind: "chat_message_received"}, inboundMessage(t, incomingmessages.ChatMessageReceived{Body: "anything"}))
	if err != nil || !got {
		t.Fatalf("Matches = %v, %v", got, err)
	}
}

// room_name and sender_display_name are omitempty, so a direct message arrives
// without them. The prompt still renders; the field is empty.
func TestRenderPromptFillsFieldsAMessageLeftOut(t *testing.T) {
	message := inboundMessage(t, incomingmessages.ChatMessageReceived{EventID: "$event", Platform: "signal", Body: "are you free?"})
	got, err := RenderPrompt("[{{.room_name}}] {{.platform}}: {{.body}}", message)
	if err != nil {
		t.Fatal(err)
	}
	if got != "[] signal: are you free?" {
		t.Fatalf("RenderPrompt = %q", got)
	}
	if key := message.IdempotencyKey(); key != "$event" {
		t.Fatalf("IdempotencyKey = %q", key)
	}
}

func TestARunTriggerNamingItsJobIsHeld(t *testing.T) {
	trigger := Trigger{MessageKind: "scheduler_run_finished", Conditions: []Condition{
		{Field: "job_id", Equals: json.RawMessage(`76`)},
		{Field: "status", Regex: `^(error|timeout)$`},
	}}
	if problem := Validate(trigger, "job {{.job_name}} ended {{.status}}"); problem != "" {
		t.Fatalf("Validate = %q", problem)
	}
	if problem := CheckTrigger(Trigger{MessageKind: "session_stopped_working"}); problem != "" {
		t.Fatalf("CheckTrigger = %q", problem)
	}
}

package store

import (
	"slices"
	"testing"
)

func TestNewestUserMessagesOfSessionLeavesOutCopies(t *testing.T) {
	s := newTestStore(t)
	type body = map[string]any
	sent := func(sessionID, text, source string) int64 {
		message := body{"result": body{"text": text}, "sender_principal_id": "principal_000001"}
		if source != "" {
			message = body{"result": body{"text": text}, "extensions": body{"source": source}}
		}
		return addEvent(t, s, sessionID, "user_message", message)
	}
	texts := func(beforeEventID int64, limit int) []string {
		t.Helper()
		messages, err := s.NewestUserMessagesOfSession("br_1", beforeEventID, limit)
		if err != nil {
			t.Fatal(err)
		}
		var found []string
		for _, message := range messages {
			found = append(found, message.Text)
		}
		return found
	}
	sent("br_1", "typed in a terminal", "rollout")
	sent("br_1", "continue", "")
	first := addEvent(t, s, "br_1", "tool_call", body{"tool_call": body{"tool_id": "a", "name": "Bash"}})
	sent("br_1", "continue", "otel")
	sent("br_2", "another chat", "")
	last := sent("br_1", "continue", "")
	addEvent(t, s, "br_1", "tool_call", body{"tool_call": body{"tool_id": "b", "name": "Bash"}})
	addEvent(t, s, "br_1", "user_message", body{"result": body{"blocks": []body{{"type": "text", "text_block": body{"text": "with a picture"}}}}})

	if got := texts(0, 10); !slices.Equal(got, []string{"typed in a terminal", "continue", "continue", ""}) {
		t.Fatalf("all messages: %q", got)
	}
	if got := texts(last, 10); !slices.Equal(got, []string{"typed in a terminal", "continue"}) {
		t.Fatalf("messages before the last one: %q", got)
	}
	if got := texts(0, 2); !slices.Equal(got, []string{"continue", ""}) {
		t.Fatalf("the newest two: %q", got)
	}
	addEvent(t, s, "br_3", "user_message", body{"result": body{"text": "from another chat"}, "sender_session_id": "br_1"})
	if fromASession, err := s.NewestUserMessagesOfSession("br_3", 0, 1); err != nil || len(fromASession) != 1 || fromASession[0].SenderSessionID != "br_1" {
		t.Fatalf("a message another session wrote: %+v %v", fromASession, err)
	}
	messages, err := s.NewestUserMessagesOfSession("br_1", 0, 1)
	if err != nil || len(messages) != 1 || len(messages[0].Blocks) != 1 || messages[0].Blocks[0].Text == nil || messages[0].Blocks[0].Text.Text != "with a picture" {
		t.Fatalf("a message of blocks: %+v %v", messages, err)
	}
	for after, want := range map[int64]int{0: 2, first: 1, last: 1} {
		if count, err := s.CountToolCallsAfter("br_1", after); err != nil || count != want {
			t.Fatalf("tool calls after %d: %d %v, want %d", after, count, err, want)
		}
	}
}

func TestLatestAssistantTextIsTheLastMessageAmongTheNewestEvents(t *testing.T) {
	s := newTestStore(t)
	type body = map[string]any
	latest := func(want string, within int) {
		t.Helper()
		if text, err := s.LatestAssistantText("br_1", within); err != nil || text != want {
			t.Fatalf("the last thing said within %d events: %q %v, want %q", within, text, err, want)
		}
	}
	latest("", 10)
	addEvent(t, s, "br_1", "block", body{"block": body{"block": body{"type": "text", "text_block": body{"text": "I start."}}}})
	addEvent(t, s, "br_1", "block", body{"block": body{"block": body{"type": "text", "text_block": body{"text": "The tiles are painted."}}}})
	addEvent(t, s, "br_1", "tool_call", body{"tool_call": body{"tool_id": "a", "name": "Bash"}})
	addEvent(t, s, "br_2", "block", body{"block": body{"block": body{"type": "text", "text_block": body{"text": "Another chat."}}}})
	latest("The tiles are painted.", 10)
	latest("The tiles are painted.", 1)
}

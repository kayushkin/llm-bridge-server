package store

import (
	"encoding/json"
	"testing"
)

// addEvent writes one event straight into the events table: the read under
// test reads nothing else.
func addEvent(t *testing.T, s *Store, sessionID, eventType string, body any) int64 {
	t.Helper()
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	var id int64
	if err := s.writer.QueryRow(`INSERT INTO events (session_id, type, data) VALUES ($1, $2, $3) RETURNING id`, sessionID, eventType, string(data)).Scan(&id); err != nil {
		t.Fatalf("insert %s: %v", eventType, err)
	}
	return id
}

type textBody struct {
	Text string `json:"text"`
}

type userMessageBody struct {
	TurnID            string   `json:"turn_id"`
	SenderPrincipalID string   `json:"sender_principal_id,omitempty"`
	SenderSessionID   string   `json:"sender_session_id,omitempty"`
	Result            textBody `json:"result"`
}

type resultBody struct {
	TurnID string   `json:"turn_id"`
	Result textBody `json:"result"`
}

func TestLastFinishedTurnFindsThePersonsAnswerToTheReplyBefore(t *testing.T) {
	s := newTestStore(t)
	const operator = "principal_000001"

	if _, found, err := s.LastFinishedTurn("br_empty", operator); err != nil || found {
		t.Fatalf("a session with no result: found %v, %v", found, err)
	}

	addEvent(t, s, "br_chat", "user_message", userMessageBody{TurnID: "turn_a", SenderPrincipalID: operator, Result: textBody{Text: "Deploy the menu change."}})
	addEvent(t, s, "br_chat", "result", resultBody{TurnID: "turn_a", Result: textBody{Text: "The menu change is live."}})
	turn, found, err := s.LastFinishedTurn("br_chat", operator)
	if err != nil || !found || turn.TurnID != "turn_a" || turn.FollowUp != nil {
		t.Fatalf("the chat's first turn answers no reply: %+v, %v, %v", turn, found, err)
	}

	stamped := addEvent(t, s, "br_chat", "user_message", userMessageBody{TurnID: "turn_b", SenderPrincipalID: operator, Result: textBody{Text: "It is not live."}})
	addEvent(t, s, "br_chat", "user_message", userMessageBody{TurnID: "turn_b", Result: textBody{Text: "It is not live."}})
	resultB := addEvent(t, s, "br_chat", "result", resultBody{TurnID: "turn_b", Result: textBody{Text: "You are right; it is live now."}})
	turn, found, err = s.LastFinishedTurn("br_chat", operator)
	if err != nil || !found || turn.TurnID != "turn_b" || turn.ResultEventID != resultB || turn.FollowUp == nil {
		t.Fatalf("turn %+v, %v, %v", turn, found, err)
	}
	if turn.FollowUp.UserMessageEventID != stamped || turn.FollowUp.Text != "It is not live." || turn.FollowUp.PreviousReply != "The menu change is live." {
		t.Fatalf("follow-up %+v: the server's stamped copy, answering turn a's reply", turn.FollowUp)
	}

	if turn, _, err = s.LastFinishedTurn("br_chat", "principal_000002"); err != nil || turn.FollowUp != nil {
		t.Fatalf("someone else's turn: %+v, %v", turn.FollowUp, err)
	}

	addEvent(t, s, "br_chat", "user_message", userMessageBody{TurnID: "turn_c", Result: textBody{Text: `<bridge-report kind="deploy">done</bridge-report>`}})
	addEvent(t, s, "br_chat", "result", resultBody{TurnID: "turn_c", Result: textBody{Text: "The deploy finished."}})
	turn, _, err = s.LastFinishedTurn("br_chat", operator)
	if err != nil || turn.TurnID != "turn_c" || turn.FollowUp != nil {
		t.Fatalf("a turn an automated report began: %+v, %v", turn, err)
	}

	addEvent(t, s, "br_chat", "user_message", userMessageBody{TurnID: "turn_d", SenderPrincipalID: operator, SenderSessionID: "br_lead", Result: textBody{Text: "Now watch the build."}})
	addEvent(t, s, "br_chat", "result", resultBody{TurnID: "turn_d", Result: textBody{Text: "Watching."}})
	turn, _, err = s.LastFinishedTurn("br_chat", operator)
	if err != nil || turn.TurnID != "turn_d" || turn.FollowUp != nil {
		t.Fatalf("a turn another session's agent began in the operator's name: %+v, %v", turn, err)
	}
}

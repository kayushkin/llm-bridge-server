package server

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/access/principals"
	"github.com/kayushkin/llm-bridge-server/internal/sessions/messagesender"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

// A message a person wrote while the server drained is sent after the drain
// with that person recorded as its sender, and their name beside the id.
func TestAHeldMessageIsSentInItsSendersName(t *testing.T) {
	srv, st, session := drainTestServer(t)
	srv.principalLookupCache = &principalLookupCache{
		principalsByID: map[string]cachedPrincipal{}, lifetime: time.Minute, now: time.Now,
		readFromUpstream: func(_ context.Context, principalID string) (principals.Principal, error) {
			return principals.Principal{ID: principalID, Kind: "human", DisplayName: "Priya Raman"}, nil
		},
	}
	srv.sessions.StartRestartDrain(time.Hour, "test deploy")
	lead := &store.Session{SessionID: "br_lead", DisplayName: "Spring fair", Harness: msg.HarnessMock, InstanceID: session.InstanceID, State: string(msg.SessionIdle), Type: msg.SessionTypeInteractive}
	if err := st.CreateSession(lead); err != nil {
		t.Fatal(err)
	}
	heldMessageID, held, err := srv.sessions.HoldMessageIfRestartDraining(session.SessionID, msg.SendMessageRequest{Message: "from priya"}, messagesender.SenderIDs{PrincipalID: "principal_000002", SessionID: "br_lead"}, "send")
	if err != nil || !held {
		t.Fatalf("hold = %q %v %v", heldMessageID, held, err)
	}
	srv.sessions.EndRestartDrain("test")
	waitForHeldMessagesToBeSent(t, st)
	waitForEvent(t, st, session.SessionID, msg.SystemSubtypeHeldMessageDelivered)

	sender := senderOfUserMessage(t, st, session.SessionID, "from priya")
	if sender.SenderPrincipalID != "principal_000002" || sender.SenderDisplayName != "Priya Raman" {
		t.Fatalf("the replayed message's sender = %q / %q, want principal_000002 / Priya Raman", sender.SenderPrincipalID, sender.SenderDisplayName)
	}
	if sender.SenderSessionID != "br_lead" || sender.SenderSessionDisplayName != "Spring fair" {
		t.Fatalf("the replayed message's session = %q / %q, want br_lead / Spring fair", sender.SenderSessionID, sender.SenderSessionDisplayName)
	}
}

// A message from a caller acting as no principal records no sender.
func TestAMessageFromNoPrincipalHasNoSender(t *testing.T) {
	srv, st, session := drainTestServer(t)
	if status, _ := sendThroughRoute(t, srv, session.SessionID, "from a script"); status != http.StatusOK {
		t.Fatalf("send = %d", status)
	}
	sender := senderOfUserMessage(t, st, session.SessionID, "from a script")
	if sender.SenderPrincipalID != "" || sender.SenderDisplayName != "" {
		t.Fatalf("sender = %q / %q, want none", sender.SenderPrincipalID, sender.SenderDisplayName)
	}
}

// A message a session's agent sends to its delegate names the session, and one
// the same session's principal sends names none.
func TestAMessageASessionsAgentSendsNamesTheSession(t *testing.T) {
	srv, st, session := drainTestServer(t)
	lead := &store.Session{SessionID: "br_lead", DisplayName: "Spring fair", Harness: msg.HarnessMock, InstanceID: session.InstanceID, State: string(msg.SessionIdle), Type: msg.SessionTypeInteractive}
	if err := st.CreateSession(lead); err != nil {
		t.Fatal(err)
	}
	created := servedWithPostingToken(t, srv, currentPostingTokenFor(t, srv, "br_lead"), http.MethodPost, "/sessions", delegateRequest(session.InstanceID))
	var delegate store.Session
	if err := json.Unmarshal(created.Body.Bytes(), &delegate); err != nil || delegate.SessionID == "" {
		t.Fatalf("create delegate: %d %s", created.Code, created.Body)
	}
	t.Cleanup(func() { srv.harness.Kill(delegate.SessionID) })
	if sent := servedWithPostingToken(t, srv, currentPostingTokenFor(t, srv, "br_lead"), http.MethodPost, "/sessions/"+delegate.SessionID+"/send",
		msg.SendMessageRequest{Message: "watch the build"}); sent.Code != http.StatusOK {
		t.Fatalf("send = %d %s", sent.Code, sent.Body)
	}
	if sender := senderOfUserMessage(t, st, delegate.SessionID, "watch the build"); sender.SenderSessionID != "br_lead" || sender.SenderSessionDisplayName != "Spring fair" {
		t.Errorf("sending session = %q / %q, want br_lead / Spring fair", sender.SenderSessionID, sender.SenderSessionDisplayName)
	}
	if status, _ := sendThroughRoute(t, srv, session.SessionID, "from a person"); status != http.StatusOK {
		t.Fatalf("send = %d", status)
	}
	if sender := senderOfUserMessage(t, st, session.SessionID, "from a person"); sender.SenderSessionID != "" || sender.SenderSessionDisplayName != "" {
		t.Errorf("a message no session sent names %q / %q", sender.SenderSessionID, sender.SenderSessionDisplayName)
	}
}

// senderOfUserMessage is the server's own user_message event with this text.
func senderOfUserMessage(t *testing.T, st *store.Store, sessionID, text string) msg.Event {
	t.Helper()
	events, err := testSessionEventsOf(t, st).ListEventsSinceID(sessionID, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range events {
		var event msg.Event
		if err := json.Unmarshal(row.Data, &event); err != nil {
			t.Fatal(err)
		}
		if event.Type == msg.EventUserMessage && event.HarnessSessionID == "" && event.Result != nil && event.Result.Text == text {
			return event
		}
	}
	t.Fatalf("no user_message %q", text)
	return msg.Event{}
}

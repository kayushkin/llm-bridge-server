package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/sessionsubscriptions"
	"github.com/kayushkin/llm-bridge-server/postgresstorage"
	"github.com/kayushkin/llm-bridge-server/postgresstorage/postgrestest"
	"github.com/kayushkin/llm-bridge/msg"
)

// A session's agent makes, reads and ends its own subscriptions with its
// posting token, and reaches no other session's.
func TestASessionsAgentSubscribesWithItsPostingToken(t *testing.T) {
	srv, st := testServer(t)
	path := "/sessions/br_agent/subscriptions"
	newSessionForSignals(t, st, "br_agent", msg.SessionTypeInteractive)
	newSessionForSignals(t, st, "br_other", msg.SessionTypeInteractive)
	token := currentPostingTokenFor(t, srv, "br_agent")
	request := map[string]any{"message_kind": "session_stopped_working", "note": "br_other finished",
		"conditions": []map[string]any{{"field": "session_id", "equals": "br_other"}}}

	// Until main opens the module, the routes say so.
	if recorder := servedWithPostingToken(t, srv, token, http.MethodPost, path, request); recorder.Code != http.StatusServiceUnavailable ||
		!strings.Contains(recorder.Body.String(), "session_subscriptions_off") {
		t.Fatalf("before the module is open: %d %s, want 503 session_subscriptions_off", recorder.Code, recorder.Body)
	}
	srv.EnableIncomingMessages(newIncomingMessagesFeed(t))
	module, err := sessionsubscriptions.Module()
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.EnableSessionSubscriptions(postgrestest.NewDatabase(t, module).Open(module, postgresstorage.ScanTimestampsInUTC)); err != nil {
		t.Fatal(err)
	}

	recorder := servedWithPostingToken(t, srv, token, http.MethodPost, path, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("subscribe: %d %s", recorder.Code, recorder.Body)
	}
	var created sessionsubscriptions.Subscription
	if err := json.Unmarshal(recorder.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.SessionID != "br_agent" || created.CreatedBy != "session:br_agent" || created.MaximumDeliveries != 1 || created.EndedAt != nil {
		t.Fatalf("created %+v", created)
	}

	recorder = servedWithPostingToken(t, srv, token, http.MethodGet, path, nil)
	var listed []sessionsubscriptions.Subscription
	if recorder.Code != http.StatusOK || json.Unmarshal(recorder.Body.Bytes(), &listed) != nil || len(listed) != 1 || listed[0].ID != created.ID {
		t.Fatalf("list: %d %s", recorder.Code, recorder.Body)
	}

	// Another session's subscriptions are out of the token's reach.
	if recorder := servedWithPostingToken(t, srv, token, http.MethodPost, "/sessions/br_other/subscriptions", request); recorder.Code != http.StatusNotFound {
		t.Fatalf("subscribe for another session: %d %s, want 404", recorder.Code, recorder.Body)
	}

	recorder = servedWithPostingToken(t, srv, token, http.MethodPost, path+"/"+created.ID+"/end", nil)
	var ended sessionsubscriptions.Subscription
	if recorder.Code != http.StatusOK || json.Unmarshal(recorder.Body.Bytes(), &ended) != nil || ended.EndReason != sessionsubscriptions.EndEndedBySession {
		t.Fatalf("end: %d %s", recorder.Code, recorder.Body)
	}
}

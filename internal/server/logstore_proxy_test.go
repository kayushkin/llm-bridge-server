package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge/msg"
)

// fakeLogStoreMessagesRoute answers GET /api/v1/sessions/{id}/messages for one
// session as log-store's handleMessages does: a request naming neither `limit`
// nor `before` is refused with log-store's own 400, and a bounded request gets
// the `{"model":…}` page. Both answers were read from the live store on
// 2026-11-30; the fake used to answer an unbounded request with a
// `{"messages":[…]}` array, a shape log-store stopped serving, so the test
// only ever reached the handler's branch for an answer it does not recognise.
func fakeLogStoreMessagesRoute(t *testing.T, sessionID, model string) *httptest.Server {
	t.Helper()
	logStore := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/sessions/"+sessionID+"/messages" {
			http.NotFound(w, r)
			return
		}
		query := r.URL.Query()
		if query.Get("limit") == "" && query.Get("before") == "" {
			http.Error(w, "limit or before is required: /messages serves a bounded page of turns", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"model":`+model+`}`)
	}))
	t.Cleanup(logStore.Close)
	return logStore
}

// GET /sessions/{id}/messages and /entries/{eventId} go straight to log-store,
// bypassing the manager, so the handler drains the session's log-store
// write queue itself before proxying. Every archived session — the
// common case — has no queue at all, and that drain must be a no-op
// rather than a hang or an error on the endpoint the chat UI loads a
// conversation from.
func TestSessionHistoryProxyServesSessionsWithNoWriteQueue(t *testing.T) {
	const model = `{"sessionId":"br-archived","turns":[],"entries":{},"validator":{"maxEventId":0,"eventCount":0,"updatedAt":""},"more":false}`
	logStore := fakeLogStoreMessagesRoute(t, "br-archived", model)

	srv, _, _ := testServerWithInstanceAndLogStore(t, msg.HarnessClaudeCode, logStore.URL)
	ts := httptest.NewServer(asInternalService(srv))
	t.Cleanup(ts.Close)

	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get(ts.URL + "/sessions/br-archived/messages?limit=20")
	if err != nil {
		t.Fatalf("GET messages: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d; want 200", resp.StatusCode)
	}
	got, _ := io.ReadAll(resp.Body)
	// The bridge has stored no events for this session, so the resume point is 0.
	want := `{"model":` + model + `,"stream":{"head":0}}` + "\n"
	if string(got) != want {
		t.Fatalf("body = %q; want log-store's model unchanged beside the stream head %q", string(got), want)
	}
}

// log-store refuses an unbounded /messages request. The bridge must hand that
// refusal back as log-store wrote it, status and words, rather than wrap it.
func TestSessionHistoryProxyPassesLogStoresRefusalThrough(t *testing.T) {
	logStore := fakeLogStoreMessagesRoute(t, "br-archived", `{}`)

	srv, _, _ := testServerWithInstanceAndLogStore(t, msg.HarnessClaudeCode, logStore.URL)
	ts := httptest.NewServer(asInternalService(srv))
	t.Cleanup(ts.Close)

	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get(ts.URL + "/sessions/br-archived/messages")
	if err != nil {
		t.Fatalf("GET messages: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d; want log-store's 400", resp.StatusCode)
	}
	got, _ := io.ReadAll(resp.Body)
	if want := "limit or before is required: /messages serves a bounded page of turns\n"; string(got) != want {
		t.Fatalf("body = %q; want log-store's refusal unchanged %q", string(got), want)
	}
}

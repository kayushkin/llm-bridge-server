package sessionsubscriptions

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/access/requestcaller"
	"github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/eventtriggers"
	"github.com/kayushkin/llm-bridge-server/internal/incomingmessages"
	"github.com/kayushkin/llm-bridge-server/internal/sessions/sessionanswer"
	"github.com/kayushkin/llm-bridge-server/postgresstorage"
	"github.com/kayushkin/llm-bridge-server/postgresstorage/postgrestest"
	"github.com/kayushkin/llm-bridge/msg"
)

type sentMessage struct {
	sessionID string
	text      string
}

// testBench is a service on a feed and a module of the test's own, with
// sessions, a clock and a send it controls.
type testBench struct {
	service  *Service
	feed     *incomingmessages.Feed
	mu       sync.Mutex
	sessions map[string]*msg.ManagedSession
	sent     []sentMessage
	// answer is what a send answers; nil sends.
	answer         func(sessionID string) sessionanswer.Answer
	now            time.Time
	administrators map[string]bool
}

func newTestBench(t *testing.T) *testBench {
	t.Helper()
	feedModule, err := incomingmessages.Module()
	if err != nil {
		t.Fatal(err)
	}
	subscriptionsModule, err := Module()
	if err != nil {
		t.Fatal(err)
	}
	database := postgrestest.NewDatabase(t, feedModule, subscriptionsModule)
	bench := &testBench{
		feed:           incomingmessages.New(database.Open(feedModule, postgresstorage.ScanTimestampsInUTC)),
		sessions:       map[string]*msg.ManagedSession{},
		now:            time.Date(2026, 12, 7, 20, 0, 0, 0, time.UTC),
		administrators: map[string]bool{"principal_000001": true},
	}
	bench.service = New(Dependencies{
		DB:   database.Open(subscriptionsModule, postgresstorage.ScanTimestampsInUTC),
		Feed: bench.feed,
		ReadSession: func(sessionID string) (*msg.ManagedSession, error) {
			bench.mu.Lock()
			defer bench.mu.Unlock()
			session, known := bench.sessions[sessionID]
			if !known {
				return nil, fmt.Errorf("read %s: %w", sessionID, sql.ErrNoRows)
			}
			copied := *session
			return &copied, nil
		},
		SendToSession: func(_ context.Context, sessionID, text string) sessionanswer.Answer {
			bench.mu.Lock()
			defer bench.mu.Unlock()
			answer := sessionanswer.JSON(http.StatusOK, msg.SendMessageResponse{Status: msg.SendStatusSent})
			if bench.answer != nil {
				answer = bench.answer(sessionID)
			}
			if answer.Sent() {
				bench.sent = append(bench.sent, sentMessage{sessionID: sessionID, text: text})
			}
			return answer
		},
		PrincipalIsAdministrator: func(_ context.Context, principalID string) (bool, error) {
			return bench.administrators[principalID], nil
		},
		Now: func() time.Time {
			bench.mu.Lock()
			defer bench.mu.Unlock()
			return bench.now
		},
	})
	bench.addSession("br_waiter", "principal_000001")
	return bench
}

func (bench *testBench) addSession(sessionID, principalID string) {
	bench.mu.Lock()
	defer bench.mu.Unlock()
	bench.sessions[sessionID] = &msg.ManagedSession{SessionID: sessionID, PrincipalID: principalID, ControlledBy: msg.ControlledByBridge,
		Status: &msg.SessionStatus{State: msg.SessionIdle, Reason: msg.ReasonTurnComplete}}
}

func (bench *testBench) setStatus(sessionID string, state msg.SessionState, reason msg.SessionStateReason) {
	bench.mu.Lock()
	defer bench.mu.Unlock()
	bench.sessions[sessionID].Status = &msg.SessionStatus{State: state, Reason: reason}
}

func (bench *testBench) sentMessages() []sentMessage {
	bench.mu.Lock()
	defer bench.mu.Unlock()
	return append([]sentMessage(nil), bench.sent...)
}

func (bench *testBench) advanceClock(by time.Duration) {
	bench.mu.Lock()
	defer bench.mu.Unlock()
	bench.now = bench.now.Add(by)
}

func (bench *testBench) subscribe(t *testing.T, request Request) Subscription {
	t.Helper()
	session, _ := bench.service.dependencies.ReadSession("br_waiter")
	subscription, err := bench.service.Create(context.Background(), session, request, "session:br_waiter")
	if err != nil {
		t.Fatal(err)
	}
	return subscription
}

func (bench *testBench) acceptStop(t *testing.T, sessionID string, state msg.SessionState, changedAt time.Time) int64 {
	t.Helper()
	body, _ := json.Marshal(incomingmessages.SessionStoppedWorking{
		StatusID: fmt.Sprintf("%s:%s:%s", sessionID, state, changedAt.Format(time.RFC3339Nano)), SessionID: sessionID, State: string(state),
		Reason: "turn_complete", ChangedAt: changedAt, Purpose: "chat", Origin: "frontend", Harness: "claude_code", Title: "Fix the flaky test",
		RootSessionID: sessionID, RootOrigin: "frontend",
	})
	acceptance, err := bench.feed.Accept(context.Background(), incomingmessages.SessionStoppedWorkingKind, body, "")
	if err != nil {
		t.Fatal(err)
	}
	return acceptance.Position
}

func (bench *testBench) serve(sweeping bool) {
	bench.service.serveOpenSubscriptions(context.Background(), sweeping)
}

func (bench *testBench) subscription(t *testing.T, subscriptionID string) Subscription {
	t.Helper()
	subscription, err := bench.service.store.get(context.Background(), "br_waiter", subscriptionID)
	if err != nil {
		t.Fatal(err)
	}
	return subscription
}

func sessionEquals(sessionID string) []eventtriggers.Condition {
	return []eventtriggers.Condition{{Field: "session_id", Equals: json.RawMessage(`"` + sessionID + `"`)}}
}

// The first matching message after the subscription was made is sent, and
// then it ends: a message before it, one for another session and one after
// it ended are not sent.
func TestASubscriptionSendsTheFirstMatchAndEnds(t *testing.T) {
	bench := newTestBench(t)
	bench.acceptStop(t, "br_worker", msg.SessionIdle, bench.now.Add(-time.Hour))
	subscription := bench.subscribe(t, Request{MessageKind: incomingmessages.SessionStoppedWorkingKind, Conditions: sessionEquals("br_worker"), Note: "the worker to finish the migration"})
	if subscription.ID != "session_subscription_000001" || subscription.MaximumDeliveries != 1 || !subscription.ExpiresAt.Equal(bench.now.Add(24*time.Hour)) {
		t.Fatalf("created %+v", subscription)
	}
	bench.acceptStop(t, "br_other", msg.SessionIdle, bench.now)
	position := bench.acceptStop(t, "br_worker", msg.SessionIdle, bench.now)
	bench.serve(false)
	bench.acceptStop(t, "br_worker", msg.SessionCompleted, bench.now.Add(time.Minute))
	bench.serve(false)

	sent := bench.sentMessages()
	if len(sent) != 1 || sent[0].sessionID != "br_waiter" {
		t.Fatalf("sent %+v; want one message to br_waiter", sent)
	}
	for _, want := range []string{`<bridge-report kind="subscription">`, "[llm-bridge] Your subscription session_subscription_000001 matched: session br_worker", "the worker to finish the migration", fmt.Sprintf("position %d", position), `"state": "idle"`, "so it has ended"} {
		if !strings.Contains(sent[0].text, want) {
			t.Errorf("the report lacks %q:\n%s", want, sent[0].text)
		}
	}
	ended := bench.subscription(t, subscription.ID)
	if ended.EndReason != EndDeliveredAll || ended.Deliveries != 1 || ended.CheckedThrough != position {
		t.Fatalf("after its match %+v", ended)
	}
}

// A subscription to every stop is never sent its own session's.
func TestASessionIsNotSentItsOwnStop(t *testing.T) {
	bench := newTestBench(t)
	bench.subscribe(t, Request{MessageKind: incomingmessages.SessionStoppedWorkingKind, Note: "any session to stop", MaximumDeliveries: 5})
	bench.acceptStop(t, "br_waiter", msg.SessionIdle, bench.now)
	bench.acceptStop(t, "br_worker", msg.SessionIdle, bench.now)
	bench.serve(false)
	if sent := bench.sentMessages(); len(sent) != 1 || !strings.Contains(sent[0].text, "session br_worker") || !strings.Contains(sent[0].text, "It has sent 1 of 5") {
		t.Fatalf("sent %+v", sent)
	}
}

// When its time runs out the subscription ends and its session is told.
func TestAnExpiredSubscriptionEndsAndTellsItsSession(t *testing.T) {
	bench := newTestBench(t)
	subscription := bench.subscribe(t, Request{MessageKind: incomingmessages.SessionStoppedWorkingKind, Conditions: sessionEquals("br_worker"), Note: "the deploy session to finish", ExpiresInSeconds: 3600})
	bench.serve(true)
	bench.advanceClock(time.Hour)
	bench.serve(true)
	sent := bench.sentMessages()
	if len(sent) != 1 || !strings.Contains(sent[0].text, "expired, having sent 0 of 1") || !strings.Contains(sent[0].text, "the deploy session to finish") {
		t.Fatalf("sent %+v", sent)
	}
	if ended := bench.subscription(t, subscription.ID); ended.EndReason != EndExpired {
		t.Fatalf("after its time %+v", ended)
	}
}

// A session that is aborted or marked done loses its subscriptions and is not
// woken to be told; one that is only idle, or reaped for quiet, keeps them.
func TestASessionStoppedForGoodLosesItsSubscriptions(t *testing.T) {
	bench := newTestBench(t)
	subscription := bench.subscribe(t, Request{MessageKind: incomingmessages.SessionStoppedWorkingKind, Conditions: sessionEquals("br_worker"), Note: "the worker"})
	bench.setStatus("br_waiter", msg.SessionCompleted, msg.ReasonIdleReaped)
	bench.serve(true)
	if open := bench.subscription(t, subscription.ID); open.EndedAt != nil {
		t.Fatalf("a reaped session's subscription ended: %+v", open)
	}
	bench.setStatus("br_waiter", msg.SessionCompleted, msg.ReasonMarkDoneUser)
	bench.serve(true)
	if ended := bench.subscription(t, subscription.ID); ended.EndReason != EndSessionEnded || !strings.Contains(ended.EndDetail, "marked done") {
		t.Fatalf("after mark done %+v", ended)
	}
	if sent := bench.sentMessages(); len(sent) != 0 {
		t.Fatalf("sent %+v", sent)
	}
}

// A send the server refuses ends the subscription; one that fails for a
// reason that may pass leaves the message for the next round, five times.
func TestFailedSends(t *testing.T) {
	bench := newTestBench(t)
	refused := bench.subscribe(t, Request{MessageKind: incomingmessages.SessionStoppedWorkingKind, Conditions: sessionEquals("br_one"), Note: "one"})
	retried := bench.subscribe(t, Request{MessageKind: incomingmessages.SessionStoppedWorkingKind, Conditions: sessionEquals("br_two"), Note: "two"})
	bench.mu.Lock()
	bench.answer = func(string) sessionanswer.Answer {
		return sessionanswer.JSONError(http.StatusPaymentRequired, "budget_exceeded", "over its ceiling")
	}
	bench.mu.Unlock()
	bench.acceptStop(t, "br_one", msg.SessionIdle, bench.now)
	bench.serve(false)
	if ended := bench.subscription(t, refused.ID); ended.EndReason != EndDeliveryFailed || !strings.Contains(ended.EndDetail, "402") {
		t.Fatalf("after a refusal %+v", ended)
	}

	bench.mu.Lock()
	bench.answer = func(string) sessionanswer.Answer {
		return sessionanswer.PlainText(http.StatusInternalServerError, "spawn failed")
	}
	bench.mu.Unlock()
	position := bench.acceptStop(t, "br_two", msg.SessionIdle, bench.now)
	for attempt := 1; attempt < maximumFailedAttempts; attempt++ {
		bench.serve(false)
		if open := bench.subscription(t, retried.ID); open.EndedAt != nil || open.FailedAttempts != attempt || open.CheckedThrough >= position {
			t.Fatalf("after %d failures %+v", attempt, open)
		}
	}
	bench.serve(false)
	if ended := bench.subscription(t, retried.ID); ended.EndReason != EndDeliveryFailed || !strings.Contains(ended.EndDetail, "5 sends in a row failed") {
		t.Fatalf("after %d failures %+v", maximumFailedAttempts, ended)
	}
}

// A message the server holds for a restart counts as sent.
func TestAHeldSendCountsAsSent(t *testing.T) {
	bench := newTestBench(t)
	subscription := bench.subscribe(t, Request{MessageKind: incomingmessages.SessionStoppedWorkingKind, Conditions: sessionEquals("br_worker"), Note: "the worker"})
	bench.mu.Lock()
	bench.answer = func(string) sessionanswer.Answer {
		return sessionanswer.JSON(http.StatusAccepted, msg.SendMessageResponse{Status: msg.SendStatusHeld})
	}
	bench.mu.Unlock()
	position := bench.acceptStop(t, "br_worker", msg.SessionIdle, bench.now)
	bench.serve(false)
	var held bool
	err := bench.service.store.db.QueryRow(`SELECT held FROM deliveries WHERE subscription_id = $1 AND position = $2`, subscription.ID, position).Scan(&held)
	if err != nil || !held || bench.subscription(t, subscription.ID).EndReason != EndDeliveredAll {
		t.Fatalf("held %v (%v), subscription %+v", held, err, bench.subscription(t, subscription.ID))
	}
}

func TestWhatASubscriptionMayNotBe(t *testing.T) {
	bench := newTestBench(t)
	bench.addSession("br_guest", "principal_000042")
	bench.addSession("br_subagent", "principal_000001")
	bench.sessions["br_subagent"].ControlledBy = msg.ControlledByHarness
	stops := Request{MessageKind: incomingmessages.SessionStoppedWorkingKind, Note: "a stop"}
	cases := []struct {
		name      string
		sessionID string
		request   Request
		status    int
		code      string
	}{
		{"not an administrator's session", "br_guest", stops, http.StatusForbidden, "subscriptions_need_an_administrator"},
		{"a harness subagent", "br_subagent", stops, http.StatusConflict, "not_bridge_controlled"},
		{"an unknown kind", "br_waiter", Request{MessageKind: "deploy_finished", Note: "x"}, http.StatusBadRequest, "invalid_subscription"},
		{"no note", "br_waiter", Request{MessageKind: incomingmessages.SessionStoppedWorkingKind}, http.StatusBadRequest, "invalid_subscription"},
		{"every run", "br_waiter", Request{MessageKind: incomingmessages.SchedulerRunFinishedKind, Note: "x"}, http.StatusBadRequest, "invalid_subscription"},
		{"too many messages", "br_waiter", Request{MessageKind: incomingmessages.SessionStoppedWorkingKind, Note: "x", MaximumDeliveries: 21}, http.StatusBadRequest, "invalid_subscription"},
		{"too long", "br_waiter", Request{MessageKind: incomingmessages.SessionStoppedWorkingKind, Note: "x", ExpiresInSeconds: 8 * 24 * 3600}, http.StatusBadRequest, "invalid_subscription"},
	}
	for _, c := range cases {
		session, _ := bench.service.dependencies.ReadSession(c.sessionID)
		_, err := bench.service.Create(context.Background(), session, c.request, "test")
		var refused refusal
		if !errors.As(err, &refused) || refused.status != c.status || refused.code != c.code {
			t.Errorf("%s: %v; want %d %s", c.name, err, c.status, c.code)
		}
	}
}

// The scheduler hands over a job's runs only while something follows it.
func TestFollowsJob(t *testing.T) {
	bench := newTestBench(t)
	subscription := bench.subscribe(t, Request{MessageKind: incomingmessages.SchedulerRunFinishedKind, Note: "the nightly backup",
		Conditions: []eventtriggers.Condition{{Field: "job_id", Equals: json.RawMessage(`76`)}, {Field: "status", Equals: json.RawMessage(`"success"`)}}})
	for jobID, want := range map[int64]bool{76: true, 77: false} {
		if follows, err := bench.service.FollowsJob(context.Background(), jobID); err != nil || follows != want {
			t.Fatalf("FollowsJob(%d) = %v, %v; want %v", jobID, follows, err, want)
		}
	}
	if _, err := bench.service.End(context.Background(), "br_waiter", subscription.ID, "test"); err != nil {
		t.Fatal(err)
	}
	if follows, err := bench.service.FollowsJob(context.Background(), 76); err != nil || follows {
		t.Fatalf("FollowsJob after the end = %v, %v", follows, err)
	}
}

// The routes record who made a subscription, list them, and end one once.
func TestTheRoutes(t *testing.T) {
	bench := newTestBench(t)
	asAgent := func(method, path, body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(method, path, strings.NewReader(body))
		request = requestcaller.WithCaller(request, requestcaller.Caller{PostingAgentOfSessionID: "br_waiter"})
		mux := http.NewServeMux()
		mux.HandleFunc("POST /sessions/{id}/subscriptions", bench.service.HandleCreate)
		mux.HandleFunc("GET /sessions/{id}/subscriptions", bench.service.HandleList)
		mux.HandleFunc("POST /sessions/{id}/subscriptions/{subscription_id}/end", bench.service.HandleEnd)
		recorder := httptest.NewRecorder()
		mux.ServeHTTP(recorder, request)
		return recorder
	}
	created := asAgent(http.MethodPost, "/sessions/br_waiter/subscriptions", `{"message_kind":"session_stopped_working","conditions":[{"field":"state","equals":"completed"}],"note":"a worker to finish","maximum_deliveries":3}`)
	var subscription Subscription
	if err := json.Unmarshal(created.Body.Bytes(), &subscription); err != nil || created.Code != http.StatusOK || subscription.CreatedBy != "session:br_waiter" || subscription.MaximumDeliveries != 3 {
		t.Fatalf("create: %d %s", created.Code, created.Body)
	}
	if refused := asAgent(http.MethodPost, "/sessions/br_waiter/subscriptions", `{"message_kind":"session_stopped_working","note":"x","mood":"tired"}`); refused.Code != http.StatusBadRequest {
		t.Fatalf("an unknown field: %d %s", refused.Code, refused.Body)
	}
	if missing := asAgent(http.MethodPost, "/sessions/br_nobody/subscriptions", `{"message_kind":"session_stopped_working","note":"x"}`); missing.Code != http.StatusNotFound {
		t.Fatalf("an unknown session: %d %s", missing.Code, missing.Body)
	}
	if listed := asAgent(http.MethodGet, "/sessions/br_waiter/subscriptions", ""); listed.Code != http.StatusOK || !strings.Contains(listed.Body.String(), subscription.ID) {
		t.Fatalf("list: %d %s", listed.Code, listed.Body)
	}
	ended := asAgent(http.MethodPost, "/sessions/br_waiter/subscriptions/"+subscription.ID+"/end", "")
	if ended.Code != http.StatusOK || !strings.Contains(ended.Body.String(), `"end_reason":"ended_by_session"`) {
		t.Fatalf("end: %d %s", ended.Code, ended.Body)
	}
	if again := asAgent(http.MethodPost, "/sessions/br_waiter/subscriptions/"+subscription.ID+"/end", ""); again.Code != http.StatusConflict {
		t.Fatalf("end again: %d %s", again.Code, again.Body)
	}
	if other := asAgent(http.MethodPost, "/sessions/br_waiter/subscriptions/session_subscription_000099/end", ""); other.Code != http.StatusNotFound {
		t.Fatalf("end an unknown one: %d %s", other.Code, other.Body)
	}
}

// Run wakes on the feed: a message accepted while it runs is sent at once,
// without waiting for the sweep.
func TestRunWakesOnTheFeed(t *testing.T) {
	bench := newTestBench(t)
	listening, stopListening := context.WithCancel(context.Background())
	defer stopListening()
	go bench.feed.Listen(listening)
	bench.subscribe(t, Request{MessageKind: incomingmessages.SessionStoppedWorkingKind, Conditions: sessionEquals("br_worker"), Note: "the worker"})
	running, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { bench.service.Run(running); close(done) }()
	defer func() { stop(); <-done }()
	time.Sleep(200 * time.Millisecond)
	bench.acceptStop(t, "br_worker", msg.SessionIdle, bench.now)
	deadline := time.Now().Add(5 * time.Second)
	for len(bench.sentMessages()) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if sent := bench.sentMessages(); len(sent) != 1 {
		t.Fatalf("sent %+v within 5 s; want the stop", sent)
	}
}

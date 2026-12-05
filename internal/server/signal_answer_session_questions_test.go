package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/sessions/signals"

	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

// POST /sessions/{id}/signals/answer answers several of one session's open
// questions in one reply. POST /signals/{id}/answer answers one group, and
// its message retires every other question on the thread, so before this
// route two groups on one session meant only one could ever be answered.

func answerSessionQuestionsRequest(t *testing.T, srv *Server, sessionID string, body any) *httptest.ResponseRecorder {
	t.Helper()
	encoded, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal body: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/sessions/"+sessionID+"/signals/answer", bytes.NewReader(encoded))
	req.SetPathValue("id", sessionID)
	rec := httptest.NewRecorder()
	srv.signals.HandleAnswerSessionQuestions(rec, req)
	return rec
}

// loneDerivedQuestion writes an open derived question with no request id,
// which is a group of its own.
func loneDerivedQuestion(t *testing.T, st *store.Store, id, sessionID, title string, createdAt time.Time) {
	t.Helper()
	question := &store.Signal{
		ID: id, SessionID: sessionID, Kind: msg.SignalKindQuestion,
		Source: msg.SignalSourceDerived, Surface: msg.SignalSurfaceChat,
		Title: title, State: msg.SignalStateOpen, CreatedAt: createdAt,
	}
	if err := st.CreateSignal(question); err != nil {
		t.Fatalf("create %q: %v", title, err)
	}
}

func signalStateAndAnswer(t *testing.T, st *store.Store, id string) (msg.SignalState, string) {
	t.Helper()
	signal, err := st.GetSignal(id)
	if err != nil {
		t.Fatalf("get signal %s: %v", id, err)
	}
	if signal.Answer == nil {
		return signal.State, ""
	}
	return signal.State, signal.Answer.Text
}

func TestSeparateQuestionsOfOneSessionAreAnsweredInOneReplyEachWithItsOwnAnswer(t *testing.T) {
	srv, st := testServer(t)
	newSessionForSignals(t, st, "br_1", msg.SessionTypeInteractive)
	asked := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	// Three separate groups, written newest first so the order below is the
	// route's own and not the order of the inserts.
	loneDerivedQuestion(t, st, "sig_c", "br_1", "Headless or app-server?", asked.Add(2*time.Second))
	loneDerivedQuestion(t, st, "sig_b", "br_1", "Which priority?", asked.Add(time.Second))
	loneDerivedQuestion(t, st, "sig_a", "br_1", "Which transport?", asked)
	loneDerivedQuestion(t, st, "sig_unanswered", "br_1", "Anything else?", asked.Add(3*time.Second))

	answers := map[string]string{"sig_b": "High", "sig_c": "Headless", "sig_a": "codex"}
	group, refusal, err := srv.signals.QuestionsAnsweredInOneReply("br_1", answers)
	if err != nil || refusal != nil {
		t.Fatalf("QuestionsAnsweredInOneReply: refusal %+v, error %v", refusal, err)
	}
	var order []string
	for _, question := range group {
		order = append(order, question.ID)
	}
	if got, want := strings.Join(order, ","), "sig_a,sig_b,sig_c"; got != want {
		t.Fatalf("questions in the reply = %s, want %s (oldest first)", got, want)
	}

	text := signals.AnswerTextForMessage(group, answers)
	want := "Which transport?\ncodex\n\nWhich priority?\nHigh\n\nHeadless or app-server?\nHeadless"
	if text != want {
		t.Errorf("the one reply =\n%q\nwant\n%q", text, want)
	}

	// The delivery itself needs a live harness to send into, so the test
	// drives what follows a sent message: the records.
	srv.signals.RecordAnswersAndRetireOtherQuestions("br_1", group, answers)

	for id, wantAnswer := range answers {
		state, answer := signalStateAndAnswer(t, st, id)
		if state != msg.SignalStateAnswered || answer != wantAnswer {
			t.Errorf("%s = %s with answer %q, want answered with %q", id, state, answer, wantAnswer)
		}
	}
	if state, _ := signalStateAndAnswer(t, st, "sig_unanswered"); state != msg.SignalStateDismissed {
		t.Errorf("the question nobody answered = %s, want dismissed: the reply moved the thread past it", state)
	}
}

func TestAnsweringSessionQuestionsRefusesBeforeAnythingIsSent(t *testing.T) {
	srv, st := testServer(t)
	sess := newSessionForSignals(t, st, "br_1", msg.SessionTypeInteractive)
	newSessionForSignals(t, st, "br_other", msg.SessionTypeInteractive)
	asked := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	loneDerivedQuestion(t, st, "sig_a", "br_1", "Which transport?", asked)
	loneDerivedQuestion(t, st, "sig_b", "br_1", "Which priority?", asked.Add(time.Second))
	loneDerivedQuestion(t, st, "sig_resolved", "br_1", "Old question?", asked)
	if err := st.ResolveSignal("sig_resolved", msg.SignalStateDismissed, nil); err != nil {
		t.Fatalf("pre-resolve: %v", err)
	}
	loneDerivedQuestion(t, st, "sig_elsewhere", "br_other", "Another session's question?", asked)
	notification := &store.Signal{
		ID: "sig_note", SessionID: "br_1", Kind: msg.SignalKindNotification,
		Source: msg.SignalSourceDerived, Surface: msg.SignalSurfaceChat,
		Title: "Deploy finished", State: msg.SignalStateOpen,
	}
	if err := st.CreateSignal(notification); err != nil {
		t.Fatalf("create notification: %v", err)
	}
	// A tool call's two questions: one group, which resolves once.
	srv.signals.RecordAskUserQuestionSignals("br_1", sess, "hreq_1", json.RawMessage(askUserQuestionToolInput))
	toolQuestionIDs := openQuestionsFor(t, srv, "br_1", "hreq_1")
	if len(toolQuestionIDs) != 2 {
		t.Fatalf("expected 2 tool questions, got %d", len(toolQuestionIDs))
	}

	cases := []struct {
		name       string
		sessionID  string
		answers    map[string]string
		wantStatus int
		wantCode   string
	}{
		{"no answers", "br_1", map[string]string{}, http.StatusBadRequest, "no_answers"},
		{"an empty answer", "br_1", map[string]string{"sig_a": "codex", "sig_b": ""}, http.StatusBadRequest, "incomplete_answer"},
		{"an unknown signal", "br_1", map[string]string{"sig_a": "codex", "sig_nope": "x"}, http.StatusNotFound, "signal_not_found"},
		{"another session's question", "br_1", map[string]string{"sig_a": "codex", "sig_elsewhere": "x"}, http.StatusNotFound, "signal_not_found"},
		{"a notification", "br_1", map[string]string{"sig_a": "codex", "sig_note": "ok"}, http.StatusBadRequest, "not_a_question"},
		{"a resolved question", "br_1", map[string]string{"sig_a": "codex", "sig_resolved": "x"}, http.StatusConflict, "already_resolved"},
		{"half of a group that resolves once", "br_1", map[string]string{"sig_a": "codex", toolQuestionIDs[0]: "Yes"}, http.StatusBadRequest, "incomplete_answer"},
		{"a session that does not exist", "br_nope", map[string]string{"sig_a": "codex"}, http.StatusNotFound, "session_not_found"},
	}
	for _, testCase := range cases {
		rec := answerSessionQuestionsRequest(t, srv, testCase.sessionID, signals.SignalAnswerRequest{Answers: testCase.answers})
		if rec.Code != testCase.wantStatus {
			t.Errorf("%s: status = %d, want %d; body %s", testCase.name, rec.Code, testCase.wantStatus, rec.Body.String())
		}
		// Every refusal is a JSON error with a code: a server built before
		// this route answers a plain-text 404, and a caller tells them apart.
		var refusal struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &refusal); err != nil || refusal.Error.Code != testCase.wantCode {
			t.Errorf("%s: body %q, want a JSON error with code %q", testCase.name, rec.Body.String(), testCase.wantCode)
		}
	}

	for _, id := range append([]string{"sig_a", "sig_b", "sig_note"}, toolQuestionIDs...) {
		if state, _ := signalStateAndAnswer(t, st, id); state != msg.SignalStateOpen {
			t.Errorf("%s = %s after refused answers, want open", id, state)
		}
	}
}

func TestAnsweringSessionQuestionsNeverTakesAQuestionAToolCallIsBlockedOn(t *testing.T) {
	// A live park has a tool call waiting on a channel. Its answer has to
	// reach that call, which POST /signals/{id}/answer does; sending it as a
	// message would leave the call blocked with the answer beside it.
	srv, st := testServer(t)
	sess := newSessionForSignals(t, st, "br_1", msg.SessionTypeInteractive)
	loneDerivedQuestion(t, st, "sig_a", "br_1", "Which transport?", time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC))
	srv.signals.RecordAskUserQuestionSignals("br_1", sess, "hreq_1", json.RawMessage(askUserQuestionToolInput))
	toolQuestionIDs := openQuestionsFor(t, srv, "br_1", "hreq_1")
	srv.signals.ParkedAsks.Park("br_1", "hreq_1")

	answers := map[string]string{"sig_a": "codex", toolQuestionIDs[0]: "Yes", toolQuestionIDs[1]: "main"}
	rec := answerSessionQuestionsRequest(t, srv, "br_1", signals.SignalAnswerRequest{Answers: answers})

	if rec.Code != http.StatusConflict || !bytes.Contains(rec.Body.Bytes(), []byte("question_is_parked")) {
		t.Fatalf("status = %d, body %s; want 409 question_is_parked", rec.Code, rec.Body.String())
	}
	for id := range answers {
		if state, _ := signalStateAndAnswer(t, st, id); state != msg.SignalStateOpen {
			t.Errorf("%s = %s after the refusal, want open", id, state)
		}
	}
}

func TestQuestionsOneTurnAskedJoinOtherGroupsInOneReply(t *testing.T) {
	// The questions one turn asked share a request id that names a group and
	// never a park, so nothing is blocked on them and they go in the reply.
	srv, st := testServer(t)
	newSessionForSignals(t, st, "br_1", msg.SessionTypeInteractive)
	asked := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	loneDerivedQuestion(t, st, "sig_a", "br_1", "Which transport?", asked)
	for index, title := range []string{"Ship it?", "Which branch?"} {
		question := &store.Signal{
			ID: []string{"sig_g1", "sig_g2"}[index], SessionID: "br_1", Kind: msg.SignalKindQuestion,
			Source: msg.SignalSourceDerived, Surface: msg.SignalSurfaceChat, RequestID: "dqgroup_1",
			Title: title, State: msg.SignalStateOpen, CreatedAt: asked.Add(time.Duration(index+1) * time.Second),
		}
		if err := st.CreateSignal(question); err != nil {
			t.Fatalf("create %q: %v", title, err)
		}
	}

	answers := map[string]string{"sig_a": "codex", "sig_g1": "Yes", "sig_g2": "main"}
	group, refusal, err := srv.signals.QuestionsAnsweredInOneReply("br_1", answers)
	if err != nil || refusal != nil {
		t.Fatalf("QuestionsAnsweredInOneReply: refusal %+v, error %v", refusal, err)
	}
	want := "Which transport?\ncodex\n\nShip it?\nYes\n\nWhich branch?\nmain"
	if got := signals.AnswerTextForMessage(group, answers); got != want {
		t.Errorf("the one reply =\n%q\nwant\n%q", got, want)
	}
}

package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge/msg"
)

func withdrawRequest(sessionID, actionID, body string) *http.Request {
	request := httptest.NewRequest(http.MethodPost, "/sessions/"+sessionID+"/actions/"+actionID+"/withdraw", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	return request
}

func TestAnAgentWithdrawsItsOutOfDateButtonAndNobodyCanPressItAfter(t *testing.T) {
	srv, st, fake := testServerForSessionActions(t)
	session := newSessionForSignals(t, st, "br_buttons", msg.SessionTypeInteractive)
	neighbor := newSessionForSignals(t, st, "br_neighbor", msg.SessionTypeInteractive)
	repo := repoWithDeployScript(t, `echo ran > ran.txt`)
	fake.repoPaths[12] = repo
	withTokenOf := func(token string, request *http.Request) *httptest.ResponseRecorder {
		request.Header.Set("Authorization", "Bearer "+token)
		recorder := httptest.NewRecorder()
		srv.ServeHTTP(recorder, request)
		return recorder
	}
	token, neighborToken := postingTokenOf(t, srv, session), postingTokenOf(t, srv, neighbor)

	var offered msg.SessionAction
	recorder := withTokenOf(token, offerRequest("br_buttons", map[string]any{"label": "Deploy demo", "type": "deploy", "repo_id": 12}))
	if recorder.Code != http.StatusCreated {
		t.Fatalf("offer: %d %s", recorder.Code, recorder.Body)
	}
	json.Unmarshal(recorder.Body.Bytes(), &offered)

	for name, body := range map[string]string{
		"no reason":       `{}`,
		"a blank reason":  `{"reason":"  "}`,
		"two lines":       `{"reason":"one\ntwo"}`,
		"too long":        `{"reason":"` + strings.Repeat("x", 301) + `"}`,
		"unknown field":   `{"reason":"done","state":"offered"}`,
		"no body at all":  ``,
		"not JSON at all": `done`,
	} {
		if recorder := withTokenOf(token, withdrawRequest("br_buttons", offered.ActionID, body)); recorder.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s, want 400", name, recorder.Code, recorder.Body)
		}
	}
	const done = `{"reason":"demo was deployed at 21:45"}`
	if code := withTokenOf(neighborToken, withdrawRequest("br_buttons", offered.ActionID, done)).Code; code != http.StatusNotFound {
		t.Errorf("another session's agent withdrawing it: %d, want 404", code)
	}
	if code := withTokenOf(neighborToken, withdrawRequest("br_neighbor", offered.ActionID, done)).Code; code != http.StatusNotFound {
		t.Errorf("another session's agent naming it under its own session: %d, want 404", code)
	}
	if code := withTokenOf(token, withdrawRequest("br_buttons", "session_action_000099", done)).Code; code != http.StatusNotFound {
		t.Errorf("withdrawing a button that does not exist: %d, want 404", code)
	}

	events := srv.harness.Subscribe("br_buttons")
	recorder = withTokenOf(token, withdrawRequest("br_buttons", offered.ActionID, `{"reason":" demo was deployed at 21:45 "}`))
	if recorder.Code != http.StatusOK {
		t.Fatalf("withdraw: %d %s", recorder.Code, recorder.Body)
	}
	var withdrawn msg.SessionAction
	json.Unmarshal(recorder.Body.Bytes(), &withdrawn)
	if withdrawn.State != msg.SessionActionWithdrawn || withdrawn.WithdrawnReason != "demo was deployed at 21:45" || withdrawn.WithdrawnAt == nil || withdrawn.StartedAt != nil {
		t.Fatalf("withdrawn = %+v", withdrawn)
	}
	select {
	case event := <-events:
		if event.Type != msg.EventSessionAction || event.SessionAction == nil || event.SessionAction.State != msg.SessionActionWithdrawn {
			t.Errorf("event = %+v", event)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no session_action event for the withdrawal, so an open chat would still draw the button")
	}

	recorder = httptest.NewRecorder()
	asInternalService(srv).ServeHTTP(recorder, runRequest("br_buttons", offered.ActionID))
	if recorder.Code != http.StatusConflict || !strings.Contains(recorder.Body.String(), "session_action_withdrawn") || !strings.Contains(recorder.Body.String(), "deployed at 21:45") {
		t.Errorf("pressing a withdrawn button: %d %s, want 409 session_action_withdrawn with the reason", recorder.Code, recorder.Body)
	}
	if _, err := os.Stat(filepath.Join(repo, "ran.txt")); err == nil {
		t.Error("a withdrawn button ran")
	}
	if recorder := withTokenOf(token, withdrawRequest("br_buttons", offered.ActionID, done)); recorder.Code != http.StatusConflict || !strings.Contains(recorder.Body.String(), "session_action_not_waiting") {
		t.Errorf("withdrawing it twice: %d %s, want 409", recorder.Code, recorder.Body)
	}

	// The agent reads its own session's buttons, and no other session's.
	recorder = withTokenOf(token, httptest.NewRequest(http.MethodGet, "/sessions/br_buttons/actions", nil))
	var listed []msg.SessionAction
	json.Unmarshal(recorder.Body.Bytes(), &listed)
	if recorder.Code != http.StatusOK || len(listed) != 1 || listed[0].WithdrawnReason != "demo was deployed at 21:45" {
		t.Errorf("listed = %d %+v", recorder.Code, listed)
	}
	if code := withTokenOf(neighborToken, httptest.NewRequest(http.MethodGet, "/sessions/br_buttons/actions", nil)).Code; code != http.StatusNotFound {
		t.Errorf("another session's agent listing them: %d, want 404", code)
	}
}

func TestAButtonThatRanCannotBeWithdrawn(t *testing.T) {
	srv, st, fake := testServerForSessionActions(t)
	newSessionForSignals(t, st, "br_buttons", msg.SessionTypeInteractive)
	fake.repoPaths[12] = repoWithDeployScript(t, `echo deployed`)
	var offered msg.SessionAction
	json.Unmarshal(offerAsInternalService(t, srv, "br_buttons", map[string]any{"label": "Deploy demo", "type": "deploy", "repo_id": 12}).Body.Bytes(), &offered)
	asInternalService(srv).ServeHTTP(httptest.NewRecorder(), runRequest("br_buttons", offered.ActionID))
	waitForSessionActionToEnd(t, st, "br_buttons", offered.ActionID)

	recorder := httptest.NewRecorder()
	asInternalService(srv).ServeHTTP(recorder, withdrawRequest("br_buttons", offered.ActionID, `{"reason":"done"}`))
	if recorder.Code != http.StatusConflict {
		t.Errorf("withdrawing a button that ran: %d %s, want 409", recorder.Code, recorder.Body)
	}
	if after, err := st.GetSessionAction("br_buttons", offered.ActionID); err != nil || after.State != msg.SessionActionSucceeded || strings.TrimSpace(after.Output) != "deployed" {
		t.Errorf("its record changed: %+v, %v", after, err)
	}
}

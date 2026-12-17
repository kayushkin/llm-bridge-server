package server

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/config"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

type changeQueueRequest struct {
	Revision int64  `json:"revision"`
	Action   string `json:"action"`
	Index    int    `json:"index"`
	Message  string `json:"message"`
}

func TestMessageQueueOrdersOneMessagePerTurn(t *testing.T) {
	buildMockHarnessOnPath(t)
	srv, st, instance := testServerWithInstance(t, msg.HarnessMock)
	const id = "br_queue"
	const path = "/sessions/" + id + "/message-queue"
	session := &store.Session{SessionID: id, InstanceID: instance, Harness: msg.HarnessMock, State: "idle"}
	if err := st.CreateSession(session); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.harness.Start(context.Background(), session); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.harness.Kill(id) })
	if _, err := srv.harness.ForceSessionState(id, msg.SessionIdle, msg.ReasonTurnComplete); err != nil {
		t.Fatal(err)
	}
	queue := decodeJSON[store.MessageQueue](t, doJSON(t, srv, "GET", path, nil))
	change := func(action string, index int, text string) {
		t.Helper()
		response := doJSON(t, srv, "POST", path, changeQueueRequest{queue.Revision, action, index, text})
		if response.StatusCode != 200 {
			t.Fatalf("%s returned %d", action, response.StatusCode)
		}
		queue = decodeJSON[store.MessageQueue](t, response)
		if queue.Problem != "" {
			t.Fatal(queue.Problem)
		}
	}
	change("pause", 0, "")
	change("add", 0, "second")
	change("add", 0, "edit me")
	change("edit", 1, "first")
	change("up", 1, "")
	change("down", 0, "")
	change("up", 1, "")
	change("add", 0, "discard")
	change("remove", 2, "")
	change("add", 0, "please hang")
	if queue.Messages[0].Message != "first" || queue.Messages[1].Message != "second" {
		t.Fatalf("wrong order: %+v", queue)
	}
	stale := doJSON(t, srv, "POST", path, changeQueueRequest{0, "remove", 0, ""})
	if stale.StatusCode != 409 {
		t.Fatalf("stale edit: %d", stale.StatusCode)
	}
	stale.Body.Close()
	change("resume", 0, "")
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		queue = decodeJSON[store.MessageQueue](t, doJSON(t, srv, "GET", path, nil))
		if len(queue.Messages) == 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	waitForSessionState(t, st, id, string(msg.SessionToolRunning), 5*time.Second)
	if len(queue.Messages) != 0 || queue.Paused {
		t.Fatalf("not drained: %+v", queue)
	}
	turns, err := srv.harness.RecentTurnTexts(id, 10)
	if err != nil || len(turns) != 3 || turns[0].User != "first" || turns[1].User != "second" || turns[2].User != "please hang" {
		t.Fatalf("got turns %+v, err %v", turns, err)
	}
	change("add", 0, "leave this waiting")
	if len(queue.Messages) != 1 {
		t.Fatal("sent into a running turn")
	}
	stopped := doJSON(t, srv, "POST", "/sessions/"+id+"/interrupt", nil)
	if stopped.StatusCode != 200 {
		t.Fatal(stopped.Status)
	}
	stopped.Body.Close()
	queue = decodeJSON[store.MessageQueue](t, doJSON(t, srv, "GET", path, nil))
	if !queue.Paused || len(queue.Messages) != 1 {
		t.Fatalf("stop lost queue: %+v", queue)
	}
	change("send", 0, "")
	if !queue.Paused || len(queue.Messages) != 0 {
		t.Fatalf("send now: %+v", queue)
	}
	waitForSessionState(t, st, id, string(msg.SessionIdle), 5*time.Second)
}

func TestMessageQueueKeepsFailedSendAndRejectsEmptySideQuestion(t *testing.T) {
	srv, st := testServer(t)
	const id = "br_no_instance"
	if err := st.CreateSession(&store.Session{SessionID: id, Harness: msg.HarnessMock, State: "idle"}); err != nil {
		t.Fatal(err)
	}
	queue := decodeJSON[store.MessageQueue](t, doJSON(t, srv, "POST", "/sessions/"+id+"/message-queue", changeQueueRequest{0, "add", 0, "keep me"}))
	if !queue.Paused || queue.Problem == "" || len(queue.Messages) != 1 || queue.Messages[0].Message != "keep me" {
		t.Fatalf("lost message: %+v", queue)
	}
	refused := doJSON(t, srv, "POST", "/sessions/"+id+"/side-question", struct{}{})
	if refused.StatusCode != 400 {
		t.Fatal(refused.Status)
	}
	refused.Body.Close()
}

func TestSideQuestionUsesRecentContextAndLeavesChatAlone(t *testing.T) {
	srv, st, instance := testServerWithInstance(t, msg.HarnessClaudeCode)
	const id = "br_side"
	if err := st.CreateSession(&store.Session{SessionID: id, Harness: msg.HarnessClaudeCode, State: "idle", InstanceID: instance}); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.harness.BroadcastEvent(&msg.Event{BridgeSessionID: id, Type: msg.EventUserMessage, Result: &msg.ResultEvent{Text: "design a calendar"}}); err != nil {
		t.Fatal(err)
	}
	set := doJSON(t, srv, "PUT", "/settings/"+config.SettingSideQuestionModelRole, struct {
		Value string `json:"value"`
	}{"efficient"})
	if set.StatusCode != 200 {
		t.Fatal(set.Status)
	}
	set.Body.Close()
	srv.oneShotRouter = routerAnsweringEveryCall(t, srv, instance, func(request msg.OneShotRequest) (msg.OneShotResponse, error) {
		if !strings.Contains(request.Prompt, "design a calendar") || !strings.Contains(request.Prompt, "which layout?") {
			t.Fatalf("side context: %s", request.Prompt)
		}
		return msg.OneShotResponse{Text: "Weekly"}, nil
	})
	response := doJSON(t, srv, "POST", "/sessions/"+id+"/side-question", struct {
		Question string `json:"question"`
	}{"which layout?"})
	if response.StatusCode != 200 {
		t.Fatal(response.Status)
	}
	answer := decodeJSON[msg.OneShotResponse](t, response)
	if answer.Text != "Weekly" {
		t.Fatalf("got %+v", answer)
	}
	turns, err := srv.harness.RecentTurnTexts(id, 10)
	if err != nil || len(turns) != 1 || turns[0].User != "design a calendar" || turns[0].Assistant != "" {
		t.Fatalf("side question leaked into main transcript: %+v %v", turns, err)
	}
}

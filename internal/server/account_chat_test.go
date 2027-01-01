package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/access/requestcaller"
	"github.com/kayushkin/llm-bridge-server/internal/agents/models"
	"github.com/kayushkin/llm-bridge-server/internal/agents/models/modelrouting"
	"github.com/kayushkin/llm-bridge-server/internal/chatlinks"
	"github.com/kayushkin/llm-bridge-server/internal/sessions/messagesender"
	"github.com/kayushkin/llm-bridge-server/internal/sessions/sessionanswer"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

type chatModels []*models.Model

func (m chatModels) RoleModels(role string) ([]*models.Model, error) {
	if role != models.RoleAccountChatBest {
		return nil, errors.New("unexpected role")
	}
	return m, nil
}
func (m chatModels) ResolveModel(id string) (*models.Model, error) {
	for _, model := range m {
		if model.ID == id {
			return model, nil
		}
	}
	return nil, errors.New("unknown model")
}

type chatInstances struct{}

func (chatInstances) GetInstance(id string) (*msg.Instance, error) {
	h := msg.HarnessClaudeCode
	if id == "second" {
		h = msg.HarnessCodex
	}
	return &msg.Instance{ID: id, Enabled: true, HarnessType: h}, nil
}

func TestAccountChatDelivery(t *testing.T) {
	c := newChatLinkTest(t)
	ctx := t.Context()
	operator := c.createLink(t)
	c.receiveFrom(t, "discord:1", "private", testOperatorDiscordUserID)
	c.srv.chatLinkService.Sweep(ctx)
	const id = "principal_000002"
	session := &store.Session{SessionID: "br_text", PrincipalID: id, Purpose: store.AccountChatPurpose, Harness: msg.HarnessClaudeCode, State: "idle", Type: msg.SessionTypeInteractive}
	if err := c.st.CreateSession(session); err != nil {
		t.Fatal(err)
	}
	if _, err := c.srv.sessions.StartOnInstance(ctx, session, &msg.Instance{}); err == nil || !strings.Contains(err.Error(), "account chats") {
		t.Fatalf("spawn: %v", err)
	}
	link, err := c.st.CreateChatLink(store.ChatLink{SessionID: session.SessionID, Platform: "discord", AccountID: operator.AccountID, ConversationID: "dm-2", CreatedByPrincipalID: testOperatorPrincipalID, CreatedAt: c.clock})
	if err != nil {
		t.Fatal(err)
	}
	profile := store.AccountChatProfile{Instructions: "Help with quizzes", Role: models.RoleAccountChatBest, Effort: "medium", OperatorLinkID: operator.ID, OperatorSessionID: operator.SessionID, ReplyPercent: 5, WeeklyPercent: 20, WeeklyListPriceUSD: map[string]float64{"first": 100, "second": 100}}

	service := c.srv.chatLinkService
	service.ChatPrincipal = func(_ context.Context, p string, admin bool) (string, error) {
		if p == id && !admin {
			return "Carol", nil
		}
		if p == testOperatorPrincipalID && admin {
			return "Dana", nil
		}
		return "", fmt.Errorf("%w: wrong principal", chatlinks.ErrChatPrincipalDoesNotQualify)
	}
	calls := make(chan msg.OneShotRequest, 4)
	router := &modelrouting.Router{Models: chatModels{
		{ID: "a", Provider: "first", Enabled: true, InputCost: 1, OutputCost: 10, MaxTokens: 100000},
		{ID: "b", Provider: "second", Enabled: true, InputCost: 1, OutputCost: 10, MaxTokens: 100000}},
		Instances: chatInstances{}, InstanceByProvider: func() map[string]string { return map[string]string{"first": "first", "second": "second"} }, Logf: t.Logf,
		Call: func(_ context.Context, _ *msg.Instance, r msg.OneShotRequest) (msg.OneShotResponse, error) {
			calls <- r
			if r.Model == "a" {
				return msg.OneShotResponse{}, errors.New("exhausted")
			}
			return msg.OneShotResponse{Text: "Hello", Usage: msg.TokenUsage{OutputTokens: 12}}, nil
		}}
	service.OneShotRouter = func() *modelrouting.Router { return router }
	if response := doJSON(t, c.srv, "PUT", "/account-chats/"+id, profile); response.StatusCode != 200 {
		t.Fatalf("profile write: %d", response.StatusCode)
	}
	if response := doJSON(t, c.srv, "POST", "/account-chats/"+id+"/preview", nil); response.StatusCode != 200 {
		t.Fatalf("preview: %d", response.StatusCode)
	}
	if len(calls) != 2 || len(c.multichat.sends) != 0 {
		t.Fatal("preview call or send count")
	}
	for range 2 {
		request := <-calls
		if !strings.Contains(request.SystemPrompt, "Carol") || strings.Contains(request.Prompt, "Carol") {
			t.Fatalf("identity misplaced: %+v", request)
		}
	}
	receive := func(sender, text string) {
		t.Helper()
		if _, err := c.st.AddInboundChatLinkMessage(store.InboundChatLinkMessage{LinkID: link.ID, MultichatEventID: "discord:" + text, SenderPlatformUserID: sender, Body: text, At: c.clock}); err != nil {
			t.Fatal(err)
		}
	}
	receive(testUnknownDiscordUserID, "spoof")
	receive(testCarolDiscordUserID, "hello")
	sweep := func(want int) {
		t.Helper()
		select {
		case <-service.ChatLinks.Kick:
		default:
		}
		service.Sweep(ctx)
		// The harness can wake the sweep before the account reply is queued.
		deadline := time.After(5 * time.Second)
		for len(c.multichat.sends) < want {
			select {
			case <-service.ChatLinks.Kick:
				service.Sweep(ctx)
			case <-deadline:
				t.Fatal("no reply")
			}
		}
	}
	sweep(1)
	for _, model := range []string{"a", "b"} {
		select {
		case r := <-calls:
			if r.Model != model || r.Effort != "medium" || !strings.Contains(r.SystemPrompt, "Carol") || !strings.Contains(r.SystemPrompt, profile.Instructions) || r.Prompt != `[{"role":"user","text":"hello"}]` {
				t.Fatalf("request %+v", r)
			}
		default:
			t.Fatal("missing call", model)
		}
	}
	if len(c.sentSoFar()) != 1 {
		t.Fatal("user reached agent harness")
	}
	if len(c.multichat.sends) != 1 || c.multichat.sends[0]["body"] != "Hello" {
		t.Fatal(c.multichat.sends)
	}
	profile.ReplyPercent = 0.5
	if err = c.st.SetAccountChatProfile(id, profile); err != nil {
		t.Fatal(err)
	}
	receive(testCarolDiscordUserID, "more")
	sweep(3)
	if len(calls) != 0 || len(c.multichat.sends) != 3 {
		t.Fatal("cap or notifications", c.multichat.sends)
	}
	for _, send := range c.multichat.sends[1:] {
		if strings.Contains(fmt.Sprint(send), "more") {
			t.Fatal("disclosed message")
		}
	}
	// Lending tools requires the administrator who created this specific link.
	profile.Tools = &store.AccountChatTools{PrincipalID: testOperatorPrincipalID, SessionID: session.SessionID, LinkID: link.ID}
	profile.ReplyPercent = 5
	mux := http.NewServeMux()
	service.Mount(mux)
	put := func(caller string, want int) {
		t.Helper()
		body, err := json.Marshal(profile)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest("PUT", "/account-chats/"+id, bytes.NewReader(body))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, requestcaller.WithCaller(r, requestcaller.Caller{PrincipalID: caller, IsAdministrator: true}))
		if w.Code != want {
			t.Fatalf("delegate as %s got %d %s", caller, w.Code, w.Body)
		}
	}
	put("another-admin", 403)
	profile.Tools.SessionID = operator.SessionID
	put(testOperatorPrincipalID, 400)
	profile.Tools.SessionID = session.SessionID
	put(testOperatorPrincipalID, 200)

	agent := &testChatAgent{SessionMessenger: service.Sessions, service: service}
	service.Sessions = agent
	receive(testUnknownDiscordUserID, "spoof-again")
	receive(testCarolDiscordUserID, "use a tool")
	sweep(4)
	if len(agent.created) != 2 || agent.created[0].Harness != msg.HarnessClaudeCode || agent.created[1].Harness != msg.HarnessCodex {
		t.Fatalf("fallback: %+v", agent.created)
	}
	for _, worker := range agent.created {
		if worker.PrincipalID != testOperatorPrincipalID || worker.ManagerSessionID != session.SessionID || worker.MaxBudget == nil || *worker.MaxBudget != 5 || !strings.Contains(string(worker.HarnessConfig), profile.Instructions) {
			t.Fatalf("worker %+v", worker)
		}
	}
	if agent.sender.PrincipalID != id || strings.Contains(agent.text, "spoof") || !strings.Contains(agent.text, "use a tool") || strings.Contains(agent.text, profile.Instructions) {
		t.Fatalf("message from %s: %s", agent.sender.PrincipalID, agent.text)
	}
	if len(c.multichat.sends) != 4 || c.multichat.sends[3]["body"] != "Done" {
		t.Fatal(c.multichat.sends)
	}
	if answer := agent.SessionMessenger.SendMessageFromThisServer(ctx, "br_worker_2", msg.SendMessageRequest{Message: "repeat"}, messagesender.SenderIDs{PrincipalID: id}); answer.Status != 403 {
		t.Fatal("direct send to worker", answer.Status)
	}
}

type testChatAgent struct {
	chatlinks.SessionMessenger
	service *chatlinks.Service
	created []msg.CreateSessionRequest
	sender  messagesender.SenderIDs
	text    string
}

func (a *testChatAgent) CreateSessionFromThisServer(_ context.Context, r msg.CreateSessionRequest) (*store.Session, sessionanswer.Answer) {
	a.created = append(a.created, r)
	child := &store.Session{SessionID: fmt.Sprintf("br_worker_%d", len(a.created)), PrincipalID: r.PrincipalID, Harness: r.Harness, Purpose: r.Purpose, Type: r.Type, State: "idle"}
	if err := a.service.Store.CreateSession(child); err != nil {
		return nil, sessionanswer.PlainText(500, err.Error())
	}
	return child, sessionanswer.Answer{}
}

func (a *testChatAgent) SendAccountAgentMessage(_ context.Context, id string, r msg.SendMessageRequest, sender messagesender.SenderIDs) sessionanswer.Answer {
	a.sender, a.text = sender, r.Message
	e := msg.Event{BridgeSessionID: id, Timestamp: time.Now(), Type: msg.EventSystem, System: &msg.SystemEvent{RateLimitStatus: msg.RateLimitRejected}}
	if len(a.created) == 2 {
		e.System = nil
		e.Type = msg.EventResult
		e.Result = &msg.ResultEvent{Text: "Done", Usage: msg.TokenUsage{OutputTokens: 23}}
	}
	if _, err := a.service.BroadcastEvent(&e); err != nil {
		return sessionanswer.PlainText(500, err.Error())
	}
	return sessionanswer.Answer{Status: 200}

}

func TestAccountChatProfileIsOperatorOnly(t *testing.T) {
	gated := newGatedTestServer(t, nil)
	for _, principal := range []string{firstTestPrincipalID, secondTestPrincipalID} {
		for method, path := range map[string]string{"GET": "", "PUT": "", "POST": "/preview"} {
			response := gated.requestAsPrincipal(t, principal, method, "/account-chats/"+firstTestPrincipalID+path, nil)
			if response.Code != 403 {
				t.Errorf("principal %s %s returned %d", principal, method, response.Code)
			}
		}
	}
}

package server

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/agents/models"
	"github.com/kayushkin/llm-bridge-server/internal/agents/models/modelrouting"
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
	link, err := c.st.CreateChatLink(store.ChatLink{SessionID: session.SessionID, Platform: "discord", AccountID: operator.AccountID, ConversationID: "dm-2", CreatedAt: c.clock})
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
		return "", errors.New("wrong principal")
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
	sweep := func() {
		t.Helper()
		select {
		case <-service.ChatLinks.Kick:
		default:
		}
		service.Sweep(ctx)
		select {
		case <-service.ChatLinks.Kick:
		case <-time.After(3 * time.Second):
			t.Fatal("no reply")
		}
		service.Sweep(ctx)
	}
	sweep()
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
	sweep()
	if len(calls) != 0 || len(c.multichat.sends) != 3 {
		t.Fatal("cap or notifications", c.multichat.sends)
	}
	for _, send := range c.multichat.sends[1:] {
		if strings.Contains(fmt.Sprint(send), "more") {
			t.Fatal("disclosed message")
		}
	}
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

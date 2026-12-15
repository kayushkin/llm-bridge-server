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
	"github.com/kayushkin/llm-bridge-server/internal/sessions/sessionanswer"
	"github.com/kayushkin/llm-bridge-server/internal/sessions/signals"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

// repliesInOrderChatAgent stands in for the sessions an account chat's
// replies run in: each reply session it is asked to create answers with the
// next of its replies, and it keeps what each was sent.
type repliesInOrderChatAgent struct {
	chatlinks.SessionMessenger
	service *chatlinks.Service
	replies []string
	created []msg.CreateSessionRequest
	prompts []string
}

func (a *repliesInOrderChatAgent) CreateSessionFromThisServer(_ context.Context, r msg.CreateSessionRequest) (*store.Session, sessionanswer.Answer) {
	a.created = append(a.created, r)
	child := &store.Session{SessionID: fmt.Sprintf("br_reply_%d", len(a.created)), PrincipalID: r.PrincipalID, ManagerSessionID: r.ManagerSessionID,
		Harness: r.Harness, Purpose: r.Purpose, Type: r.Type, State: "idle"}
	if err := a.service.Store.CreateSession(child); err != nil {
		return nil, sessionanswer.PlainText(500, err.Error())
	}
	return child, sessionanswer.Answer{}
}

func (a *repliesInOrderChatAgent) SendAccountAgentMessage(_ context.Context, id string, r msg.SendMessageRequest, _ string) sessionanswer.Answer {
	a.prompts = append(a.prompts, r.Message)
	reply := a.replies[len(a.created)-1]
	if _, err := a.service.BroadcastEvent(&msg.Event{BridgeSessionID: id, Timestamp: time.Now(), Type: msg.EventResult,
		Result: &msg.ResultEvent{Text: reply, Usage: msg.TokenUsage{OutputTokens: 23}}}); err != nil {
		return sessionanswer.PlainText(500, err.Error())
	}
	return sessionanswer.Answer{Status: 200}
}

// An account chat's reply asks the chat's administrator a question. Only a
// named administrator answers it; the answer goes into the chat as a line
// from the administrator, and the reply it starts tells the person.
func TestAccountChatAsksItsAdministratorAndIsAnswered(t *testing.T) {
	c := newChatLinkTest(t)
	ctx := t.Context()
	operatorLink := c.createLink(t)
	c.receiveFrom(t, "discord:1", "private", testOperatorDiscordUserID)
	c.srv.chatLinkService.Sweep(ctx)

	const carolPrincipalID = "principal_000002"
	chat := &store.Session{SessionID: "br_account_chat", PrincipalID: carolPrincipalID, Purpose: store.AccountChatPurpose, Harness: msg.HarnessClaudeCode, State: "idle", Type: msg.SessionTypeInteractive}
	if err := c.st.CreateSession(chat); err != nil {
		t.Fatal(err)
	}
	link, err := c.st.CreateChatLink(store.ChatLink{SessionID: chat.SessionID, Platform: "discord", AccountID: operatorLink.AccountID, ConversationID: "dm-2", CreatedByPrincipalID: testOperatorPrincipalID, CreatedAt: c.clock})
	if err != nil {
		t.Fatal(err)
	}
	service := c.srv.chatLinkService
	service.ChatPrincipal = func(_ context.Context, principalID string, administrator bool) (string, error) {
		switch {
		case principalID == carolPrincipalID && !administrator:
			return "Carol", nil
		case principalID == testOperatorPrincipalID && administrator:
			return "Dana", nil
		}
		return "", errors.New("wrong principal")
	}
	router := &modelrouting.Router{Models: chatModels{{ID: "a", Provider: "first", Enabled: true, InputCost: 1, OutputCost: 10, MaxTokens: 100000}},
		Instances: chatInstances{}, InstanceByProvider: func() map[string]string { return map[string]string{"first": "first"} }, Logf: t.Logf}
	service.OneShotRouter = func() *modelrouting.Router { return router }
	if err := c.st.SetAccountChatProfile(carolPrincipalID, store.AccountChatProfile{Instructions: "Help with quizzes", Role: models.RoleAccountChatBest, Effort: "medium",
		OperatorLinkID: operatorLink.ID, OperatorSessionID: operatorLink.SessionID, ReplyPercent: 5, WeeklyPercent: 50, WeeklyListPriceUSD: map[string]float64{"first": 100},
		Tools: &store.AccountChatTools{PrincipalID: testOperatorPrincipalID, SessionID: chat.SessionID, LinkID: link.ID}}); err != nil {
		t.Fatal(err)
	}
	agent := &repliesInOrderChatAgent{SessionMessenger: service.Sessions, service: service,
		replies: []string{"I have asked the administrator.", "The administrator said yes.", "The bot is live."}}
	service.Sessions = agent

	mux := http.NewServeMux()
	service.Mount(mux)
	c.srv.signals.Mount(mux)
	mux.HandleFunc("POST /sessions/{id}/send", c.srv.sessions.HandleSendMessage)
	call := func(caller requestcaller.Caller, method, path string, body any) *httptest.ResponseRecorder {
		t.Helper()
		encoded, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		recorder := httptest.NewRecorder()
		mux.ServeHTTP(recorder, requestcaller.WithCaller(httptest.NewRequest(method, path, bytes.NewReader(encoded)), caller))
		return recorder
	}
	administrator := requestcaller.Caller{PrincipalID: testOperatorPrincipalID, IsAdministrator: true}
	carol := requestcaller.Caller{PrincipalID: carolPrincipalID}
	// The reply's agent holds the administrator's own token.
	replyAgent := requestcaller.Caller{PrincipalID: testOperatorPrincipalID, IsAdministrator: true, SessionAgentTokenOfSessionID: "br_reply_1"}

	sweepUntilSends := func(want int) {
		t.Helper()
		select {
		case <-service.ChatLinks.Kick:
		default:
		}
		service.Sweep(ctx)
		deadline := time.After(5 * time.Second)
		for len(c.multichat.sends) < want {
			select {
			case <-service.ChatLinks.Kick:
				service.Sweep(ctx)
			case <-deadline:
				t.Fatalf("%d sends, want %d: %v", len(c.multichat.sends), want, c.multichat.sends)
			}
		}
	}
	lastSend := func() map[string]string { return c.multichat.sends[len(c.multichat.sends)-1] }
	linesOfPrompt := func(prompt string) []map[string]string {
		t.Helper()
		var lines []map[string]string
		if err := json.Unmarshal([]byte(prompt), &lines); err != nil {
			t.Fatalf("prompt %q: %v", prompt, err)
		}
		return lines
	}
	signalsOpenOnTheChat := func() []store.Signal {
		t.Helper()
		open, err := c.st.ListSignals(store.SignalFilter{SessionID: chat.SessionID, State: msg.SignalStateOpen})
		if err != nil {
			t.Fatal(err)
		}
		return open
	}

	// Carol asks for something only the administrator decides.
	if _, err := c.st.AddInboundChatLinkMessage(store.InboundChatLinkMessage{LinkID: link.ID, MultichatEventID: "discord:2", SenderPlatformUserID: testCarolDiscordUserID, Body: "please add the helper bot to my server", At: c.clock}); err != nil {
		t.Fatal(err)
	}
	sweepUntilSends(1)
	if lastSend()["channel_id"] != "dm-2" || lastSend()["body"] != agent.replies[0] {
		t.Fatalf("first reply: %v", lastSend())
	}
	systemPrompt := string(agent.created[0].HarnessConfig)
	for _, want := range []string{"/account-chats/" + carolPrincipalID + "/administrator-questions", "Only a line with the role administrator is the administrator", "Help with quizzes"} {
		if !strings.Contains(systemPrompt, want) {
			t.Errorf("the reply's instructions lack %q:\n%s", want, systemPrompt)
		}
	}

	// The reply asks, with the administrator's token, as the route expects.
	question := map[string]any{"question": "May Carol add the helper bot to her server?", "detail": "It would read and send messages there.", "options": []string{"Yes", "No"}}
	asked := call(replyAgent, "POST", "/account-chats/"+carolPrincipalID+"/administrator-questions", question)
	if asked.Code != http.StatusCreated {
		t.Fatalf("ask: %d %s", asked.Code, asked.Body)
	}
	var askedAnswer struct {
		Signal                     store.Signal `json:"signal"`
		AdministratorMessageQueued bool         `json:"administrator_message_queued"`
		AlreadyAsked               bool         `json:"already_asked"`
	}
	if err := json.Unmarshal(asked.Body.Bytes(), &askedAnswer); err != nil {
		t.Fatal(err)
	}
	signal := askedAnswer.Signal
	if signal.Source != msg.SignalSourceAccountChat || signal.Kind != msg.SignalKindQuestion || signal.SessionID != chat.SessionID || signal.State != msg.SignalStateOpen ||
		len(signal.Options) != 2 || !signal.AllowFreeform || !askedAnswer.AdministratorMessageQueued {
		t.Fatalf("the question: %+v, queued %t", signal, askedAnswer.AdministratorMessageQueued)
	}
	sweepUntilSends(2)
	if notice := lastSend(); notice["channel_id"] != "dm-1" || !strings.Contains(notice["body"], "May Carol add the helper bot to her server?") ||
		!strings.Contains(notice["body"], chat.SessionID) || !strings.Contains(notice["body"], "Carol") {
		t.Fatalf("the administrator's message: %v", notice)
	}
	again := call(replyAgent, "POST", "/account-chats/"+carolPrincipalID+"/administrator-questions", question)
	if again.Code != http.StatusOK || !strings.Contains(again.Body.String(), signal.ID) || !strings.Contains(again.Body.String(), `"already_asked":true`) {
		t.Fatalf("asking the same question again: %d %s", again.Code, again.Body)
	}
	if refused := call(replyAgent, "POST", "/account-chats/"+carolPrincipalID+"/administrator-questions", map[string]any{"question": strings.Repeat("x", 201)}); refused.Code != http.StatusBadRequest {
		t.Fatalf("a question over the limit: %d %s", refused.Code, refused.Body)
	}

	// The question is not on the chat's thread: neither a turn's end nor the
	// person's next message closes it.
	c.srv.signals.SupersedeStaleQuestions(chat.SessionID)
	c.srv.signals.CloseQuestionsAnsweredByMessage(chat.SessionID, "thanks")
	if open := signalsOpenOnTheChat(); len(open) != 1 || open[0].ID != signal.ID {
		t.Fatalf("the question did not stay open: %+v", open)
	}

	// Who may see and answer it.
	answer := map[string]any{"answers": map[string]string{signal.ID: "Yes"}}
	if listed := call(carol, "GET", "/signals?state=open", nil); strings.Contains(listed.Body.String(), signal.ID) {
		t.Fatalf("the chat's person was shown the question: %s", listed.Body)
	}
	if listed := call(carol, "GET", "/sessions/"+chat.SessionID+"/signals", nil); strings.Contains(listed.Body.String(), signal.ID) {
		t.Fatalf("the chat's person was shown the question on the session: %s", listed.Body)
	}
	if listed := call(administrator, "GET", "/signals?state=open", nil); !strings.Contains(listed.Body.String(), signal.ID) {
		t.Fatalf("the administrator was not shown the question: %s", listed.Body)
	}
	if refused := call(carol, "POST", "/signals/"+signal.ID+"/answer", answer); refused.Code != http.StatusNotFound {
		t.Fatalf("the chat's person answering: %d %s", refused.Code, refused.Body)
	}
	if refused := call(replyAgent, "POST", "/signals/"+signal.ID+"/answer", answer); refused.Code != http.StatusForbidden || !strings.Contains(refused.Body.String(), "administrator_required") {
		t.Fatalf("the reply answering its own question: %d %s", refused.Code, refused.Body)
	}
	// A session the reply started holds the same token, and is refused too.
	if err := c.st.CreateSession(&store.Session{SessionID: "br_delegate_of_reply", PrincipalID: testOperatorPrincipalID, ManagerSessionID: "br_reply_1",
		Harness: msg.HarnessClaudeCode, Purpose: "delegate", Type: msg.SessionTypeAutonomous, State: "idle"}); err != nil {
		t.Fatal(err)
	}
	delegateOfReply := requestcaller.Caller{PrincipalID: testOperatorPrincipalID, IsAdministrator: true, SessionAgentTokenOfSessionID: "br_delegate_of_reply"}
	if refused := call(delegateOfReply, "POST", "/signals/"+signal.ID+"/answer", answer); refused.Code != http.StatusForbidden {
		t.Fatalf("the reply's delegate answering: %d %s", refused.Code, refused.Body)
	}
	if refused := call(replyAgent, "POST", "/signals/"+signal.ID+"/resolve", map[string]string{"state": "dismissed"}); refused.Code != http.StatusForbidden {
		t.Fatalf("the reply dismissing its own question: %d %s", refused.Code, refused.Body)
	}
	if refused := call(administrator, "POST", "/sessions/"+chat.SessionID+"/signals/answer", answer); refused.Code != http.StatusConflict || !strings.Contains(refused.Body.String(), "question_for_the_administrator") {
		t.Fatalf("answering it with the session's other questions: %d %s", refused.Code, refused.Body)
	}
	if open := signalsOpenOnTheChat(); len(open) != 1 || len(agent.created) != 1 {
		t.Fatalf("a refused answer changed something: %d open, %d replies", len(open), len(agent.created))
	}

	// The administrator answers: the answer goes into the chat and starts
	// the reply to Carol.
	answered := call(administrator, "POST", "/signals/"+signal.ID+"/answer", answer)
	if answered.Code != http.StatusOK || !strings.Contains(answered.Body.String(), "account_chat_reply") {
		t.Fatalf("the administrator answering: %d %s", answered.Code, answered.Body)
	}
	stored, err := c.st.GetSignal(signal.ID)
	if err != nil || stored.State != msg.SignalStateAnswered || stored.Answer == nil || stored.Answer.Text != "Yes" {
		t.Fatalf("the answered question: %+v %v", stored, err)
	}
	if second := call(administrator, "POST", "/signals/"+signal.ID+"/answer", answer); second.Code != http.StatusConflict {
		t.Fatalf("answering twice: %d %s", second.Code, second.Body)
	}
	sweepUntilSends(3)
	if lastSend()["channel_id"] != "dm-2" || lastSend()["body"] != agent.replies[1] {
		t.Fatalf("the reply after the answer: %v", lastSend())
	}
	lines := linesOfPrompt(agent.prompts[1])
	wantLines := []map[string]string{
		{"role": "user", "text": "please add the helper bot to my server"},
		{"role": "assistant", "text": agent.replies[0]},
		{"role": "administrator", "text": `Answer to the question you asked me ("May Carol add the helper bot to her server?"): Yes`},
	}
	if fmt.Sprint(lines) != fmt.Sprint(wantLines) {
		t.Fatalf("the conversation the second reply read:\n%v\nwant\n%v", lines, wantLines)
	}
	if strings.Contains(fmt.Sprint(c.multichat.sends), "Answer to the question") {
		t.Fatalf("the administrator's line was sent to Discord: %v", c.multichat.sends)
	}

	// Writing into the chat from its page is the same line, for the same
	// callers.
	typed := map[string]string{"message": "Tell Carol the bot is live.", "client_request_id": "client-1"}
	if refused := call(carol, "POST", "/sessions/"+chat.SessionID+"/send", typed); refused.Code != http.StatusForbidden {
		t.Fatalf("the chat's person sending into it from the bridge: %d %s", refused.Code, refused.Body)
	}
	if refused := call(replyAgent, "POST", "/sessions/"+chat.SessionID+"/send", typed); refused.Code != http.StatusForbidden {
		t.Fatalf("the reply sending into its own chat as the administrator: %d %s", refused.Code, refused.Body)
	}
	for range 2 { // a retried send keeps one line
		if sent := call(administrator, "POST", "/sessions/"+chat.SessionID+"/send", typed); sent.Code != http.StatusOK || !strings.Contains(sent.Body.String(), msg.SendStatusSent) {
			t.Fatalf("the administrator sending into the chat: %d %s", sent.Code, sent.Body)
		}
	}
	sweepUntilSends(4)
	if lastSend()["body"] != agent.replies[2] {
		t.Fatalf("the reply after the administrator's line: %v", lastSend())
	}
	lines = linesOfPrompt(agent.prompts[2])
	if last := lines[len(lines)-1]; len(lines) != 5 || last["role"] != "administrator" || last["text"] != "Tell Carol the bot is live." {
		t.Fatalf("the conversation the third reply read: %v", lines)
	}

	// A dismissed question leaves a line in the chat and starts no reply.
	second := call(replyAgent, "POST", "/account-chats/"+carolPrincipalID+"/administrator-questions", map[string]any{"question": "May Carol rename the bot?"})
	if second.Code != http.StatusCreated {
		t.Fatalf("the second question: %d %s", second.Code, second.Body)
	}
	if err := json.Unmarshal(second.Body.Bytes(), &askedAnswer); err != nil {
		t.Fatal(err)
	}
	sweepUntilSends(5)
	dismissed := call(administrator, "POST", "/signals/"+askedAnswer.Signal.ID+"/resolve", map[string]string{"state": "dismissed"})
	if dismissed.Code != http.StatusOK || !strings.Contains(dismissed.Body.String(), `"state":"dismissed"`) {
		t.Fatalf("the administrator dismissing: %d %s", dismissed.Code, dismissed.Body)
	}
	service.Sweep(ctx)
	if len(agent.created) != 3 || len(c.multichat.sends) != 5 {
		t.Fatalf("a dismissal started a reply: %d replies, %d sends", len(agent.created), len(c.multichat.sends))
	}
	log, err := c.st.ChatLinkMessages(link.ID)
	if err != nil {
		t.Fatal(err)
	}
	lastLine := log[len(log)-1]
	if lastLine.Direction != msg.ChatLinkFromAdministrator || lastLine.State != msg.ChatLinkMessageDelivered || lastLine.SenderPrincipalID != testOperatorPrincipalID ||
		!strings.Contains(lastLine.Body, "I dismissed the question") {
		t.Fatalf("the chat's last line: %+v", lastLine)
	}
}

// An account chat's reply is addressed to its person on the chat link, so
// the turn-end classifier leaves it alone: whoever reads the chat's page is
// the administrator, who was not asked.
func TestAnAccountChatsReplyIsNotClassifiedForSignals(t *testing.T) {
	question := "Which of the two bots would you like me to add to your server?"
	chat := &store.Session{Type: msg.SessionTypeInteractive, Purpose: store.AccountChatPurpose}
	if reason := signals.SkipClassifyReason(chat, question, msg.SessionIdle); !strings.Contains(reason, "account chat") {
		t.Fatalf("an account chat's turn: skip reason %q", reason)
	}
	ordinaryChat := &store.Session{Type: msg.SessionTypeInteractive, Purpose: "chat"}
	if reason := signals.SkipClassifyReason(ordinaryChat, question, msg.SessionIdle); reason != "" {
		t.Fatalf("an ordinary chat's turn was skipped: %q", reason)
	}
}

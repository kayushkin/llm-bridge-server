package server

import (
	"bytes"
	"context"
	"encoding/json"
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

func (a *repliesInOrderChatAgent) SendAccountAgentMessage(_ context.Context, id string, r msg.SendMessageRequest, _ messagesender.SenderIDs) sessionanswer.Answer {
	a.prompts = append(a.prompts, r.Message)
	reply := a.replies[len(a.created)-1]
	if _, err := a.service.BroadcastEvent(&msg.Event{BridgeSessionID: id, Timestamp: time.Now(), Type: msg.EventResult,
		Result: &msg.ResultEvent{Text: reply, Usage: msg.TokenUsage{OutputTokens: 23}}}); err != nil {
		return sessionanswer.PlainText(500, err.Error())
	}
	return sessionanswer.Answer{Status: 200}
}

// testCarolPrincipalID is the principal of Carol, the person the account chat
// in these tests talks with.
const testCarolPrincipalID = "principal_000002"

// accountChatTest is an account chat with delegated tools: Carol's, on the DM
// dm-2. Its administrator is Dana, the operator, whose own DM with the bot
// (dm-1, linked to the session br_linked) is the chat's operator link.
type accountChatTest struct {
	*chatLinkTest
	t            *testing.T
	service      *chatlinks.Service
	agent        *repliesInOrderChatAgent
	mux          *http.ServeMux
	chat         *store.Session
	link         store.ChatLink
	operatorLink store.ChatLink
}

// newAccountChatTest sets the chat up; each reply the chat starts answers
// with the next of replies.
func newAccountChatTest(t *testing.T, replies ...string) *accountChatTest {
	t.Helper()
	c := newChatLinkTest(t)
	operatorLink := c.createLink(t)
	chat := &store.Session{SessionID: "br_account_chat", PrincipalID: testCarolPrincipalID, Purpose: store.AccountChatPurpose, Harness: msg.HarnessClaudeCode, State: "idle", Type: msg.SessionTypeInteractive}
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
		case principalID == testCarolPrincipalID && !administrator:
			return "Carol", nil
		case principalID == testOperatorPrincipalID && administrator:
			return "Dana", nil
		}
		return "", fmt.Errorf("%w: wrong principal", chatlinks.ErrChatPrincipalDoesNotQualify)
	}
	router := &modelrouting.Router{Models: chatModels{{ID: "a", Provider: "first", Enabled: true, InputCost: 1, OutputCost: 10, MaxTokens: 100000}},
		Instances: chatInstances{}, InstanceByProvider: func() map[string]string { return map[string]string{"first": "first"} }, Logf: t.Logf}
	service.OneShotRouter = func() *modelrouting.Router { return router }
	if err := c.st.SetAccountChatProfile(testCarolPrincipalID, store.AccountChatProfile{Instructions: "Help with quizzes", Role: models.RoleAccountChatBest, Effort: "medium",
		OperatorLinkID: operatorLink.ID, OperatorSessionID: operatorLink.SessionID, ReplyPercent: 5, WeeklyPercent: 50, WeeklyListPriceUSD: map[string]float64{"first": 100},
		Tools: &store.AccountChatTools{PrincipalID: testOperatorPrincipalID, SessionID: chat.SessionID, LinkID: link.ID}}); err != nil {
		t.Fatal(err)
	}
	// A chat's replies run only while the newest message in the operator's
	// own DM is the operator's. This one went through their chat an hour ago,
	// so no conversation is under way there.
	if _, err := c.st.AddInboundChatLinkMessage(store.InboundChatLinkMessage{LinkID: operatorLink.ID, MultichatEventID: "discord:0",
		SenderPlatformUserID: testOperatorDiscordUserID, Body: "hello", At: c.clock.Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	earlier, err := c.st.ChatLinkMessages(operatorLink.ID)
	if err != nil || len(earlier) != 1 {
		t.Fatalf("the operator's earlier message: %+v %v", earlier, err)
	}
	if err := c.st.SetChatLinkMessageState(earlier[0].ID, msg.ChatLinkMessageDelivered, "", nil, c.clock.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	agent := &repliesInOrderChatAgent{SessionMessenger: service.Sessions, service: service, replies: replies}
	service.Sessions = agent

	mux := http.NewServeMux()
	service.Mount(mux)
	c.srv.signals.Mount(mux)
	mux.HandleFunc("POST /sessions/{id}/send", c.srv.sessions.HandleSendMessage)
	return &accountChatTest{chatLinkTest: c, t: t, service: service, agent: agent, mux: mux, chat: chat, link: link, operatorLink: operatorLink}
}

// call serves one request on the account chat, signal and send routes as caller.
func (a *accountChatTest) call(caller requestcaller.Caller, method, path string, body any) *httptest.ResponseRecorder {
	a.t.Helper()
	encoded, err := json.Marshal(body)
	if err != nil {
		a.t.Fatal(err)
	}
	recorder := httptest.NewRecorder()
	a.mux.ServeHTTP(recorder, requestcaller.WithCaller(httptest.NewRequest(method, path, bytes.NewReader(encoded)), caller))
	return recorder
}

// sweepUntilSends sweeps until want messages in all have gone to Discord.
func (a *accountChatTest) sweepUntilSends(want int) {
	a.t.Helper()
	select {
	case <-a.service.ChatLinks.Kick:
	default:
	}
	a.service.Sweep(a.t.Context())
	deadline := time.After(5 * time.Second)
	for len(a.sends()) < want {
		select {
		case <-a.service.ChatLinks.Kick:
			a.service.Sweep(a.t.Context())
		case <-deadline:
			a.t.Fatalf("%d sends, want %d: %v", len(a.sends()), want, a.sends())
		}
	}
}

// sends answers every message that went to Discord so far, oldest first.
func (a *accountChatTest) sends() []map[string]string {
	a.multichat.mu.Lock()
	defer a.multichat.mu.Unlock()
	return append([]map[string]string(nil), a.multichat.sends...)
}

func (a *accountChatTest) lastSend() map[string]string {
	sends := a.sends()
	return sends[len(sends)-1]
}

// carolWrites keeps a message Carol sent the chat.
func (a *accountChatTest) carolWrites(eventID, body string) {
	a.t.Helper()
	if _, err := a.st.AddInboundChatLinkMessage(store.InboundChatLinkMessage{LinkID: a.link.ID, MultichatEventID: eventID, SenderPlatformUserID: testCarolDiscordUserID, Body: body, At: a.clock}); err != nil {
		a.t.Fatal(err)
	}
}

// replyAsks has the chat's reply ask its administrator, by the route
// bridge-ask-administrator calls, and answers the question raised.
func (a *accountChatTest) replyAsks(replySessionID string, question map[string]any) store.Signal {
	a.t.Helper()
	asked := a.call(agentOfSession(replySessionID), "POST", "/account-chat-replies/administrator-questions", question)
	if asked.Code != http.StatusCreated {
		a.t.Fatalf("ask: %d %s", asked.Code, asked.Body)
	}
	var answer struct {
		Signal store.Signal `json:"signal"`
	}
	if err := json.Unmarshal(asked.Body.Bytes(), &answer); err != nil {
		a.t.Fatal(err)
	}
	return answer.Signal
}

// messageOfEvent answers the chat link message kept for one of multichat's events.
func (a *accountChatTest) messageOfEvent(linkID, eventID string) store.ChatLinkMessage {
	a.t.Helper()
	log, err := a.st.ChatLinkMessages(linkID)
	if err != nil {
		a.t.Fatal(err)
	}
	for _, message := range log {
		if message.BusEventID == eventID {
			return message
		}
	}
	a.t.Fatalf("%s holds no message of event %s", linkID, eventID)
	return store.ChatLinkMessage{}
}

// agentOfSession is the agent of a session that runs as the administrator,
// calling with that session's own token: what an account chat's reply holds.
func agentOfSession(sessionID string) requestcaller.Caller {
	return requestcaller.Caller{PrincipalID: testOperatorPrincipalID, IsAdministrator: true, SessionAgentTokenOfSessionID: sessionID}
}

// An account chat's reply asks the chat's administrator a question. Only a
// named administrator answers it; the answer goes into the chat as a line
// from the administrator, and the reply it starts tells the person.
func TestAccountChatAsksItsAdministratorAndIsAnswered(t *testing.T) {
	a := newAccountChatTest(t, "I have asked the administrator.", "The administrator said yes.", "The bot is live.")
	c, ctx, service, agent, chat, link := a.chatLinkTest, t.Context(), a.service, a.agent, a.chat, a.link
	const carolPrincipalID = testCarolPrincipalID
	call, sweepUntilSends, lastSend := a.call, a.sweepUntilSends, a.lastSend
	// The operator's own chat holds a delivery, so nothing more goes into it.
	c.receiveFrom(t, "discord:1", "private", testOperatorDiscordUserID)
	service.Sweep(ctx)

	administrator := requestcaller.Caller{PrincipalID: testOperatorPrincipalID, IsAdministrator: true}
	carol := requestcaller.Caller{PrincipalID: carolPrincipalID}
	// The reply's agent holds the administrator's own token.
	replyAgent := agentOfSession("br_reply_1")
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
	a.carolWrites("discord:2", "please add the helper bot to my server")
	sweepUntilSends(1)
	if lastSend()["channel_id"] != "dm-2" || lastSend()["body"] != agent.replies[0] {
		t.Fatalf("first reply: %v", lastSend())
	}
	// The reply is told the command that asks, and no route or id to copy.
	var replyConfig struct {
		AccountInstructions string `json:"account_instructions"`
	}
	if err := json.Unmarshal(agent.created[0].HarnessConfig, &replyConfig); err != nil {
		t.Fatal(err)
	}
	systemPrompt := replyConfig.AccountInstructions
	for _, want := range []string{chatlinks.AskAdministratorCommand + ` "<question>" --detail`, "Only a line with the role administrator is the administrator", "Help with quizzes"} {
		if !strings.Contains(systemPrompt, want) {
			t.Errorf("the reply's instructions lack %q:\n%s", want, systemPrompt)
		}
	}
	for _, unwanted := range []string{"curl", "/administrator-questions", carolPrincipalID} {
		if strings.Contains(systemPrompt, unwanted) {
			t.Errorf("the reply's instructions hold %q, which the command now carries:\n%s", unwanted, systemPrompt)
		}
	}

	// Only the chat's own reply asks by the command's route: the chat is
	// read from the calling session, so no other session has one to ask for.
	question := map[string]any{"question": "May Carol add the helper bot to her server?", "detail": "It would read and send messages there.", "options": []string{"Yes", "No"}}
	if err := c.st.CreateSession(&store.Session{SessionID: "br_delegate_of_reply", PrincipalID: testOperatorPrincipalID, ManagerSessionID: "br_reply_1",
		Harness: msg.HarnessClaudeCode, Purpose: "delegate", Type: msg.SessionTypeAutonomous, State: "idle"}); err != nil {
		t.Fatal(err)
	}
	delegateOfReply := agentOfSession("br_delegate_of_reply")
	for name, caller := range map[string]requestcaller.Caller{
		"the administrator signed in":          administrator,
		"the chat's person":                    carol,
		"the agent of the operator's own chat": agentOfSession("br_linked"),
		"a session the reply started":          delegateOfReply,
	} {
		refused := call(caller, "POST", "/account-chat-replies/administrator-questions", question)
		if refused.Code != http.StatusForbidden || !strings.Contains(refused.Body.String(), "account_chat_reply_required") {
			t.Fatalf("%s asking as the chat's reply: %d %s", name, refused.Code, refused.Body)
		}
	}
	if open := signalsOpenOnTheChat(); len(open) != 0 || len(a.sends()) != 1 {
		t.Fatalf("a refused question was raised: %d open, sends %v", len(open), a.sends())
	}
	asked := call(replyAgent, "POST", "/account-chat-replies/administrator-questions", question)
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
		!strings.Contains(notice["body"], chat.SessionID) || !strings.Contains(notice["body"], "Carol") || !strings.Contains(notice["body"], "To answer here, use Reply on this message: we were just talking here") {
		t.Fatalf("the administrator's message: %v", notice)
	}
	again := call(replyAgent, "POST", "/account-chat-replies/administrator-questions", question)
	if again.Code != http.StatusOK || !strings.Contains(again.Body.String(), signal.ID) || !strings.Contains(again.Body.String(), `"already_asked":true`) {
		t.Fatalf("asking the same question again: %d %s", again.Code, again.Body)
	}
	if refused := call(replyAgent, "POST", "/account-chat-replies/administrator-questions", map[string]any{"question": strings.Repeat("x", 201)}); refused.Code != http.StatusBadRequest {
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
	// This one is raised by the route that names the chat's principal.
	second := call(administrator, "POST", "/account-chats/"+carolPrincipalID+"/administrator-questions", map[string]any{"question": "May Carol rename the bot?"})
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

// The administrator answers a question by replying, in their own DM, to the
// message that carried it. The reply takes the path an answer on the bridge's
// pages takes, and never goes into the session their DM is linked to. What
// makes a message an answer is ids: the message it replies to, and who sent it.
func TestAnAdministratorAnswersAnAccountChatsQuestionByReplyingInTheirOwnDM(t *testing.T) {
	a := newAccountChatTest(t, "I have asked the administrator.", "The administrator said yes.")
	a.carolWrites("discord:2", "please add the helper bot to my server")
	a.sweepUntilSends(1)
	question := a.replyAsks("br_reply_1", map[string]any{"question": "May Carol add the helper bot to her server?", "options": []string{"Yes", "No"}})
	a.sweepUntilSends(2)
	// The fake platform numbers what we send from 900: the reply to Carol is
	// 900, and the message that carries the question is 901.
	const questionMessageID = "901"
	notice, err := a.st.ChatLinkMessagesOfDelivery("administrator-question-" + question.ID)
	if err != nil || len(notice) != 1 || notice[0].LinkID != a.operatorLink.ID || fmt.Sprint(notice[0].PlatformMessageIDs) != "["+questionMessageID+"]" {
		t.Fatalf("the message that carries the question: %+v %v", notice, err)
	}
	stateOfQuestion := func() *store.Signal {
		t.Helper()
		stored, err := a.st.GetSignal(question.ID)
		if err != nil {
			t.Fatal(err)
		}
		return stored
	}
	sentIntoTheOperatorsChat := func() string { return fmt.Sprint(a.sentSoFar()) }

	// Someone the people records do not know replies to it. That is no
	// answer: it is an ordinary message to the DM's own session.
	a.receiveReplyFrom(t, "discord:10", "yes from a stranger", testUnknownDiscordUserID, questionMessageID)
	a.service.Sweep(t.Context())
	if stateOfQuestion().State != msg.SignalStateOpen || !strings.Contains(sentIntoTheOperatorsChat(), "yes from a stranger") ||
		a.messageOfEvent(a.operatorLink.ID, "discord:10").State != msg.ChatLinkMessageInSession {
		t.Fatalf("a stranger's reply: question %s, the operator's chat was sent %s", stateOfQuestion().State, sentIntoTheOperatorsChat())
	}
	// So is a reply from a person who is known and is not an administrator.
	// The operator's chat still holds the delivery above, so this one waits.
	a.receiveReplyFrom(t, "discord:11", "yes from Carol", testCarolDiscordUserID, questionMessageID)
	a.service.Sweep(t.Context())
	if waiting := a.messageOfEvent(a.operatorLink.ID, "discord:11"); stateOfQuestion().State != msg.SignalStateOpen || waiting.State != msg.ChatLinkMessagePending ||
		waiting.SenderPrincipalID != testCarolPrincipalID || len(a.agent.created) != 1 || len(a.sends()) != 2 {
		t.Fatalf("a reply from someone who is not an administrator: question %s, message %+v, %d replies, sends %v",
			stateOfQuestion().State, waiting, len(a.agent.created), a.sends())
	}
	// A message from the administrator that replies to nothing, and does not
	// come right after the question's message, is theirs to their own chat,
	// whatever it says.
	a.receiveFrom(t, "discord:12", "Yes", testOperatorDiscordUserID)
	a.service.Sweep(t.Context())
	if stateOfQuestion().State != msg.SignalStateOpen || a.messageOfEvent(a.operatorLink.ID, "discord:12").State != msg.ChatLinkMessagePending {
		t.Fatalf("a message that replies to nothing answered the question: %s", stateOfQuestion().State)
	}

	// The administrator replies to the question's message. Their own chat is
	// still busy, and the answer does not wait for it.
	a.receiveReplyFrom(t, "discord:13", "  Yes, she can.  ", testOperatorDiscordUserID, questionMessageID)
	a.sweepUntilSends(4)
	if answered := stateOfQuestion(); answered.State != msg.SignalStateAnswered || answered.Answer == nil || answered.Answer.Text != "Yes, she can." {
		t.Fatalf("the question after the reply: %+v", answered)
	}
	taken := a.messageOfEvent(a.operatorLink.ID, "discord:13")
	if taken.State != msg.ChatLinkMessageDelivered || taken.DeliveryID != "administrator-answer-"+question.ID || taken.SenderPrincipalID != testOperatorPrincipalID {
		t.Fatalf("the administrator's reply: %+v", taken)
	}
	if strings.Contains(sentIntoTheOperatorsChat(), "Yes, she can.") || len(a.sentSoFar()) != 1 {
		t.Fatalf("the answer went into the operator's own chat: %s", sentIntoTheOperatorsChat())
	}
	var receipt, replyToCarol map[string]string
	for _, send := range a.sends()[2:] {
		if send["channel_id"] == "dm-1" {
			receipt = send
		} else {
			replyToCarol = send
		}
	}
	if !strings.Contains(receipt["body"], "May Carol add the helper bot to her server?") || !strings.Contains(receipt["body"], "Carol's chat") {
		t.Fatalf("what the administrator was told: %v", receipt)
	}
	if replyToCarol["channel_id"] != "dm-2" || replyToCarol["body"] != a.agent.replies[1] {
		t.Fatalf("the reply to Carol: %v", replyToCarol)
	}
	// The reply that tells Carol read the answer as the administrator's line.
	var lines []map[string]string
	if err := json.Unmarshal([]byte(a.agent.prompts[1]), &lines); err != nil {
		t.Fatal(err)
	}
	if last := lines[len(lines)-1]; len(lines) != 3 || last["role"] != "administrator" ||
		last["text"] != `Answer to the question you asked me ("May Carol add the helper bot to her server?"): Yes, she can.` {
		t.Fatalf("the conversation the second reply read: %v", lines)
	}
	chatLog, err := a.st.ChatLinkMessages(a.link.ID)
	if err != nil {
		t.Fatal(err)
	}
	var administratorLines []store.ChatLinkMessage
	for _, message := range chatLog {
		if message.Direction == msg.ChatLinkFromAdministrator {
			administratorLines = append(administratorLines, message)
		}
	}
	if len(administratorLines) != 1 || administratorLines[0].SenderPrincipalID != testOperatorPrincipalID || administratorLines[0].SenderPersonDisplayName != "Dana" {
		t.Fatalf("the administrator's lines in the chat: %+v", administratorLines)
	}
	for _, send := range a.sends() {
		if strings.Contains(send["body"], "Answer to the question") || (send["channel_id"] == "dm-2" && strings.Contains(send["body"], "Yes, she can.")) {
			t.Fatalf("the administrator's words went to Discord as written: %v", send)
		}
	}

	// A second reply to the same message finds the question closed: nothing
	// is passed on, and the administrator is told so.
	a.receiveReplyFrom(t, "discord:14", "Actually, no.", testOperatorDiscordUserID, questionMessageID)
	a.sweepUntilSends(5)
	if late := a.lastSend(); late["channel_id"] != "dm-1" || !strings.Contains(late["body"], "already closed (answered)") {
		t.Fatalf("what the administrator was told about a late reply: %v", late)
	}
	if answered := stateOfQuestion(); answered.Answer.Text != "Yes, she can." || len(a.agent.created) != 2 ||
		a.messageOfEvent(a.operatorLink.ID, "discord:14").State != msg.ChatLinkMessageDelivered {
		t.Fatalf("a late reply changed the answer or started a reply: %+v, %d replies", answered, len(a.agent.created))
	}
	// A reply to any other message of ours, such as that note, is an
	// ordinary message to the administrator's own chat.
	a.receiveReplyFrom(t, "discord:15", "thanks", testOperatorDiscordUserID, "904")
	a.service.Sweep(t.Context())
	if a.messageOfEvent(a.operatorLink.ID, "discord:15").State != msg.ChatLinkMessagePending || len(a.sends()) != 5 {
		t.Fatalf("a reply to an ordinary message was taken: %+v, sends %v", a.messageOfEvent(a.operatorLink.ID, "discord:15"), a.sends())
	}
}

// A reply to a question's message that cannot be kept as the answer yet waits,
// and holds the link's deliveries while it does: it must never go into the
// administrator's own chat as an ordinary message. It cannot wait for good
// either, so after a few passes it is failed and the administrator is told.
func TestAnAdministratorsReplyThatCannotBeKeptWaitsAndIsNeverHandedToTheirOwnChat(t *testing.T) {
	a := newAccountChatTest(t, "I have asked the administrator.", "The administrator said yes.")
	a.carolWrites("discord:2", "please add the helper bot to my server")
	a.sweepUntilSends(1)
	question := a.replyAsks("br_reply_1", map[string]any{"question": "May Carol add the helper bot to her server?"})
	a.sweepUntilSends(2)
	profile, _, err := a.st.AccountChatProfile(testCarolPrincipalID)
	if err != nil {
		t.Fatal(err)
	}
	// breakTheChat makes the chat unable to take a line: its profile names a
	// link the chat does not hold. mendTheChat puts the profile back.
	breakTheChat := func() {
		t.Helper()
		broken := profile
		broken.Tools = &store.AccountChatTools{PrincipalID: profile.Tools.PrincipalID, SessionID: profile.Tools.SessionID, LinkID: "chat_link_000099"}
		if err := a.st.SetAccountChatProfile(testCarolPrincipalID, broken); err != nil {
			t.Fatal(err)
		}
	}
	mendTheChat := func() {
		t.Helper()
		if err := a.st.SetAccountChatProfile(testCarolPrincipalID, profile); err != nil {
			t.Fatal(err)
		}
	}
	stateOf := func(signalID string) msg.SignalState {
		t.Helper()
		stored, err := a.st.GetSignal(signalID)
		if err != nil {
			t.Fatal(err)
		}
		return stored.State
	}

	// While people-store cannot say who sent the reply, then while
	// principal-store cannot say whether they are an administrator, and then
	// while the chat cannot take the answer, the reply waits and nothing is
	// delivered.
	a.people.setDown(true)
	a.receiveReplyFrom(t, "discord:10", "Yes", testOperatorDiscordUserID, "901")
	a.receiveFrom(t, "discord:11", "and an ordinary message after it", testOperatorDiscordUserID)
	a.service.Sweep(t.Context())
	a.people.setDown(false)
	chatPrincipal := a.service.ChatPrincipal
	a.service.ChatPrincipal = func(context.Context, string, bool) (string, error) {
		return "", fmt.Errorf("principal-store did not answer")
	}
	a.service.Sweep(t.Context())
	if stateOf(question.ID) != msg.SignalStateOpen || len(a.sentSoFar()) != 0 || a.messageOfEvent(a.operatorLink.ID, "discord:10").State != msg.ChatLinkMessagePending {
		t.Fatalf("while principal-store cannot answer: question %s, the operator's chat was sent %v", stateOf(question.ID), a.sentSoFar())
	}
	a.service.ChatPrincipal = chatPrincipal
	breakTheChat()
	a.service.Sweep(t.Context())
	a.service.Sweep(t.Context())
	waiting := a.messageOfEvent(a.operatorLink.ID, "discord:10")
	if stateOf(question.ID) != msg.SignalStateOpen || len(a.sentSoFar()) != 0 || waiting.State != msg.ChatLinkMessagePending ||
		waiting.Attempts != 3 || !strings.Contains(waiting.Error, "could not keep it as the answer to question "+question.ID) {
		t.Fatalf("a reply that cannot be kept yet: question %s, the operator's chat was sent %v, message %+v", stateOf(question.ID), a.sentSoFar(), waiting)
	}
	// Once the chat can take it, the answer goes through, and only then does
	// the ordinary message behind it go into the administrator's own chat.
	mendTheChat()
	a.sweepUntilSends(4)
	if sent := a.sentSoFar(); stateOf(question.ID) != msg.SignalStateAnswered || len(sent) != 1 ||
		!strings.Contains(sent[0].Message, "and an ordinary message after it") || strings.Contains(sent[0].Message, "Yes\n") {
		t.Fatalf("once the chat takes the answer: question %s, the operator's chat was sent %v", stateOf(question.ID), sent)
	}

	// A reply that can never be kept is failed after a few passes, and the
	// administrator is told the question is still open.
	second := a.replyAsks("br_reply_2", map[string]any{"question": "May Carol rename the bot?"})
	a.sweepUntilSends(5)
	breakTheChat()
	a.receiveReplyFrom(t, "discord:12", "No", testOperatorDiscordUserID, "904")
	for range 6 {
		a.service.Sweep(t.Context())
	}
	a.sweepUntilSends(6)
	failed := a.messageOfEvent(a.operatorLink.ID, "discord:12")
	if told := a.lastSend(); stateOf(second.ID) != msg.SignalStateOpen || failed.State != msg.ChatLinkMessageFailed ||
		told["channel_id"] != "dm-1" || !strings.Contains(told["body"], "I could not keep your answer to **May Carol rename the bot?**") ||
		!strings.Contains(told["body"], "still open") || len(a.sentSoFar()) != 1 || len(a.agent.created) != 2 {
		t.Fatalf("a reply that can never be kept: question %s, message %+v, told %v, the operator's chat was sent %v",
			stateOf(second.ID), failed, told, a.sentSoFar())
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

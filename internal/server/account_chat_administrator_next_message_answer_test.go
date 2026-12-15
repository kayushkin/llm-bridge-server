package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/access/requestcaller"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

// askedAccountChatTest is an account chat whose first reply has just asked
// its administrator a question, with the message that carries it delivered
// to the administrator's own DM: the second message we sent.
type askedAccountChatTest struct {
	*accountChatTest
	question store.Signal
}

// newAskedAccountChatTest sets up the chat and has its reply ask. before,
// when set, runs once the chat is set up and before anything is said.
func newAskedAccountChatTest(t *testing.T, before func(a *accountChatTest)) *askedAccountChatTest {
	t.Helper()
	a := newAccountChatTest(t, "I have asked the administrator.", "The administrator said okay.", "The administrator said no.")
	if before != nil {
		before(a)
	}
	a.carolWrites("discord:2", "please add the helper bot to my server")
	a.sweepUntilSends(1)
	question := a.replyAsks("br_reply_1", map[string]any{"question": "May Carol add the helper bot to her server?"})
	a.sweepUntilSends(2)
	return &askedAccountChatTest{accountChatTest: a, question: question}
}

func (a *askedAccountChatTest) stateOf(question store.Signal) *store.Signal {
	a.t.Helper()
	stored, err := a.st.GetSignal(question.ID)
	if err != nil {
		a.t.Fatal(err)
	}
	return stored
}

// messageThatCarries answers the message that carried a question to the
// administrator's own DM.
func (a *askedAccountChatTest) messageThatCarries(question store.Signal) store.ChatLinkMessage {
	a.t.Helper()
	messages, err := a.st.ChatLinkMessagesOfDelivery("administrator-question-" + question.ID)
	if err != nil || len(messages) != 1 || messages[0].LinkID != a.operatorLink.ID {
		a.t.Fatalf("the message that carries %q: %+v %v", question.Title, messages, err)
	}
	return messages[0]
}

// administratorLinesInTheChat counts the lines the administrator has in the
// account chat.
func (a *askedAccountChatTest) administratorLinesInTheChat() int {
	a.t.Helper()
	log, err := a.st.ChatLinkMessages(a.link.ID)
	if err != nil {
		a.t.Fatal(err)
	}
	count := 0
	for _, message := range log {
		if message.Direction == msg.ChatLinkFromAdministrator {
			count++
		}
	}
	return count
}

// sendsToTheAdministrator answers what we sent to the administrator's own DM
// after the first skip messages sent anywhere.
func (a *askedAccountChatTest) sendsToTheAdministrator(skip int) []string {
	var bodies []string
	for _, send := range a.sends()[skip:] {
		if send["channel_id"] == "dm-1" {
			bodies = append(bodies, send["body"])
		}
	}
	return bodies
}

// wantNotTaken checks that the message of eventID was not taken as an answer:
// the question is open, the chat holds no line of the administrator's, and
// the administrator was told once, in words holding why, after the first
// skip sends.
func (a *askedAccountChatTest) wantNotTaken(eventID string, skip int, why string) {
	a.t.Helper()
	message := a.messageOfEvent(a.operatorLink.ID, eventID)
	told := a.sendsToTheAdministrator(skip)
	if a.stateOf(a.question).State != msg.SignalStateOpen || a.administratorLinesInTheChat() != 0 || strings.HasPrefix(message.DeliveryID, "administrator-answer-") ||
		len(told) != 1 || !strings.Contains(told[0], "I did not take that as an answer: "+why) || !strings.Contains(told[0], "use Reply on the message that asked it") ||
		!strings.Contains(told[0], "**"+a.question.Title+"**") {
		a.t.Fatalf("a message that is no answer (%s): question %s, %d administrator lines, message %+v, told %q",
			why, a.stateOf(a.question).State, a.administratorLinesInTheChat(), message, told)
	}
}

// The administrator answers a question by sending their next message in the
// DM it arrived in, with no reply: the answer goes into the chat as their
// line and starts the reply to the person, the message never reaches the
// DM's own session, and the administrator is told what became of it.
func TestAnAdministratorAnswersAnAccountChatsQuestionByTheirNextMessageInTheirOwnDM(t *testing.T) {
	a := newAskedAccountChatTest(t, nil)
	if carried := a.sends()[1]; carried["channel_id"] != "dm-1" ||
		!strings.Contains(carried["body"], "To answer here, send your answer as your next message within a day, or use Reply on this message at any time.") {
		t.Fatalf("the message that carries the question: %v", carried)
	}

	// While people-store cannot say who sent the next message, it waits, and
	// nothing on the link is delivered: it must not reach the DM's own chat.
	a.people.setDown(true)
	a.receiveFrom(t, "discord:10", "  okay  ", testOperatorDiscordUserID)
	a.service.Sweep(t.Context())
	if a.stateOf(a.question).State != msg.SignalStateOpen || len(a.sentSoFar()) != 0 || a.messageOfEvent(a.operatorLink.ID, "discord:10").State != msg.ChatLinkMessagePending {
		t.Fatalf("while people-store cannot answer: question %s, the operator's chat was sent %v", a.stateOf(a.question).State, a.sentSoFar())
	}
	a.people.setDown(false)
	a.sweepUntilSends(4)
	if answered := a.stateOf(a.question); answered.State != msg.SignalStateAnswered || answered.Answer == nil || answered.Answer.Text != "okay" {
		t.Fatalf("the question after the next message: %+v", answered)
	}
	taken := a.messageOfEvent(a.operatorLink.ID, "discord:10")
	if taken.State != msg.ChatLinkMessageDelivered || taken.DeliveryID != "administrator-answer-"+a.question.ID || taken.SenderPrincipalID != testOperatorPrincipalID {
		t.Fatalf("the administrator's message: %+v", taken)
	}
	if len(a.sentSoFar()) != 0 {
		t.Fatalf("the answer went into the operator's own chat: %v", a.sentSoFar())
	}
	told := a.sendsToTheAdministrator(2)
	if len(told) != 1 || !strings.Contains(told[0], "Your answer to **May Carol add the helper bot to her server?** is in Carol's chat") {
		t.Fatalf("what the administrator was told: %q", told)
	}
	var lines []map[string]string
	if err := json.Unmarshal([]byte(a.agent.prompts[1]), &lines); err != nil {
		t.Fatal(err)
	}
	if last := lines[len(lines)-1]; last["role"] != "administrator" ||
		last["text"] != `Answer to the question you asked me ("May Carol add the helper bot to her server?"): okay` || a.administratorLinesInTheChat() != 1 {
		t.Fatalf("the conversation the second reply read: %v", lines)
	}
	for _, send := range a.sends() {
		if send["channel_id"] == "dm-2" && strings.Contains(send["body"], "okay") && send["body"] != a.agent.replies[1] {
			t.Fatalf("the administrator's words went to Carol as written: %v", send)
		}
	}

	// The asking and answering of one question is not a conversation of the
	// DM's own: a second question asked right after it is answered the same way.
	second := a.replyAsks("br_reply_2", map[string]any{"question": "May Carol rename the bot?"})
	a.sweepUntilSends(5)
	if carried := a.lastSend(); carried["channel_id"] != "dm-1" || !strings.Contains(carried["body"], "send your answer as your next message within a day") {
		t.Fatalf("the message that carries the second question: %v", carried)
	}
	a.receiveFrom(t, "discord:11", "no", testOperatorDiscordUserID)
	a.sweepUntilSends(7)
	if answered := a.stateOf(second); answered.State != msg.SignalStateAnswered || answered.Answer == nil || answered.Answer.Text != "no" || len(a.sentSoFar()) != 0 {
		t.Fatalf("the second question: %+v, the operator's chat was sent %v", answered, a.sentSoFar())
	}

	// With no question waiting, the administrator's next message after that
	// note is their own chat's, and nothing is said about it.
	a.receiveFrom(t, "discord:12", "thanks", testOperatorDiscordUserID)
	a.service.Sweep(t.Context())
	if sent := a.sentSoFar(); len(sent) != 1 || !strings.Contains(sent[0].Message, "thanks") || len(a.sends()) != 7 || len(a.agent.created) != 3 {
		t.Fatalf("a message with no question waiting: the operator's chat was sent %v, sends %v", sent, a.sends())
	}
}

// A message that replies to nothing answers a question only from an
// administrator, in words, right after the question's own delivered message,
// within a day of it, with no other question waiting and no conversation
// under way when it arrived. Anything else is the DM's own chat's, and the
// administrator is told once why it was not taken.
func TestWhatIsNotAnAdministratorsAnswerByNextMessage(t *testing.T) {
	t.Run("from someone who is not an administrator", func(t *testing.T) {
		a := newAskedAccountChatTest(t, nil)
		a.receiveFrom(t, "discord:10", "okay", testCarolDiscordUserID)
		a.service.Sweep(t.Context())
		if a.stateOf(a.question).State != msg.SignalStateOpen || len(a.sends()) != 2 || len(a.sentSoFar()) != 1 || !strings.Contains(a.sentSoFar()[0].Message, "okay") {
			t.Fatalf("question %s, sends %v, the operator's chat was sent %v", a.stateOf(a.question).State, a.sends(), a.sentSoFar())
		}
	})

	t.Run("a conversation was under way when the question arrived", func(t *testing.T) {
		a := newAskedAccountChatTest(t, func(a *accountChatTest) {
			// The administrator said something in their own chat five minutes ago.
			if _, err := a.st.AddInboundChatLinkMessage(store.InboundChatLinkMessage{LinkID: a.operatorLink.ID, MultichatEventID: "discord:1",
				SenderPlatformUserID: testOperatorDiscordUserID, Body: "what is on today?", At: a.clock.Add(-5 * time.Minute)}); err != nil {
				t.Fatal(err)
			}
			if err := a.st.SetChatLinkMessageState(a.messageOfEvent(a.operatorLink.ID, "discord:1").ID, msg.ChatLinkMessageDelivered, "", nil, a.clock.Add(-5*time.Minute)); err != nil {
				t.Fatal(err)
			}
		})
		if carried := a.sends()[1]["body"]; !strings.Contains(carried, "To answer here, use Reply on this message: we were just talking here, so a message that replies to nothing is not taken as an answer.") {
			t.Fatalf("the message that carries the question: %q", carried)
		}
		a.receiveFrom(t, "discord:10", "okay", testOperatorDiscordUserID)
		a.sweepUntilSends(3)
		a.wantNotTaken("discord:10", 2, "we were talking here when the question arrived")
		if len(a.sentSoFar()) != 1 || !strings.Contains(a.sentSoFar()[0].Message, "okay") {
			t.Fatalf("the message did not go on into the operator's own chat: %v", a.sentSoFar())
		}
	})

	t.Run("sent before the question reached the administrator, and judged once", func(t *testing.T) {
		a := newAccountChatTest(t, "I have asked the administrator.", "The administrator said okay.")
		a.carolWrites("discord:2", "please add the helper bot to my server")
		a.sweepUntilSends(1)
		asked := &askedAccountChatTest{accountChatTest: a,
			question: a.replyAsks("br_reply_1", map[string]any{"question": "May Carol add the helper bot to her server?"})}
		// The operator's own chat is busy, so their message waits there, and
		// it arrives before the question's message has been sent.
		a.setState(t, msg.SessionToolRunning)
		a.receiveFrom(t, "discord:10", "okay", testOperatorDiscordUserID)
		a.sweepUntilSends(3)
		asked.wantNotTaken("discord:10", 1+1, "you sent it before the question reached you")
		// The question's message is delivered now and the message still
		// waits just after it; it stays what it was called.
		for range 3 {
			a.service.Sweep(t.Context())
		}
		asked.wantNotTaken("discord:10", 1+1, "you sent it before the question reached you")
		if asked.messageThatCarries(asked.question).State != msg.ChatLinkMessageDelivered || a.messageOfEvent(a.operatorLink.ID, "discord:10").State != msg.ChatLinkMessagePending {
			t.Fatalf("the question's message %+v, the message %+v", asked.messageThatCarries(asked.question), a.messageOfEvent(a.operatorLink.ID, "discord:10"))
		}
	})

	t.Run("kept before the question's message was delivered", func(t *testing.T) {
		a := newAskedAccountChatTest(t, nil)
		// The question's message reached the DM a moment after the message
		// behind it in the log was kept.
		carried := a.messageThatCarries(a.question)
		if err := a.st.SetChatLinkMessageState(carried.ID, msg.ChatLinkMessageDelivered, "", carried.PlatformMessageIDs, time.Now().Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		a.receiveFrom(t, "discord:10", "okay", testOperatorDiscordUserID)
		a.sweepUntilSends(3)
		a.wantNotTaken("discord:10", 2, "you sent it before the question reached you")
	})

	t.Run("more than a day after the question", func(t *testing.T) {
		a := newAskedAccountChatTest(t, nil)
		a.clock = a.clock.Add(24*time.Hour + time.Minute)
		a.receiveFrom(t, "discord:10", "okay", testOperatorDiscordUserID)
		a.sweepUntilSends(3)
		a.wantNotTaken("discord:10", 2, "the question reached you more than a day ago")
	})

	t.Run("without words", func(t *testing.T) {
		a := newAskedAccountChatTest(t, nil)
		a.receiveFrom(t, "discord:10", "   ", testOperatorDiscordUserID)
		a.sweepUntilSends(3)
		a.wantNotTaken("discord:10", 2, "it had no words")
	})

	t.Run("with another question waiting, or after something else was said", func(t *testing.T) {
		a := newAskedAccountChatTest(t, nil)
		second := a.replyAsks("br_reply_1", map[string]any{"question": "May Carol rename the bot?"})
		a.sweepUntilSends(3)
		if carried := a.sends()[2]["body"]; !strings.Contains(carried, "To answer here, use Reply on this message: another question is waiting here") {
			t.Fatalf("the message that carries the second question: %q", carried)
		}
		a.setState(t, msg.SessionToolRunning)
		a.receiveFrom(t, "discord:10", "okay", testOperatorDiscordUserID)
		a.sweepUntilSends(4)
		if told := a.lastSend(); a.stateOf(a.question).State != msg.SignalStateOpen || a.stateOf(second).State != msg.SignalStateOpen || a.administratorLinesInTheChat() != 0 ||
			!strings.Contains(told["body"], "I did not take that as an answer: 2 questions are waiting here") ||
			!strings.Contains(told["body"], "**May Carol add the helper bot to her server?** · **May Carol rename the bot?**") {
			t.Fatalf("with two questions waiting: %s and %s, told %v", a.stateOf(a.question).State, a.stateOf(second).State, told)
		}
		// The administrator answers the second by a reply to its message, the
		// third we sent (902), and is told so. Their next message comes just
		// after that note, not after the first question, so it is no answer.
		a.receiveReplyFrom(t, "discord:11", "No", testOperatorDiscordUserID, "902")
		a.sweepUntilSends(6)
		if a.stateOf(second).State != msg.SignalStateAnswered || a.stateOf(a.question).State != msg.SignalStateOpen {
			t.Fatalf("after the reply: %s and %s", a.stateOf(a.question).State, a.stateOf(second).State)
		}
		a.receiveFrom(t, "discord:12", "and yes to the other", testOperatorDiscordUserID)
		a.sweepUntilSends(7)
		if told := a.lastSend(); a.stateOf(a.question).State != msg.SignalStateOpen || a.administratorLinesInTheChat() != 1 ||
			!strings.Contains(told["body"], "I did not take that as an answer: it did not come right after the question") ||
			!strings.Contains(told["body"], "Waiting: **May Carol add the helper bot to her server?**") {
			t.Fatalf("a message after the note: %s, told %v", a.stateOf(a.question).State, told)
		}
		// A message after the line that says one was not taken gets no line
		// of its own.
		a.receiveFrom(t, "discord:13", "fine", testOperatorDiscordUserID)
		for range 2 {
			a.service.Sweep(t.Context())
		}
		if len(a.sends()) != 7 || a.stateOf(a.question).State != msg.SignalStateOpen {
			t.Fatalf("a message after the line that says one was not taken: sends %v", a.sends())
		}
	})
}

// A pass that kept an answer sent as the next message, and stopped before it
// marked that message taken, leaves the question answered with it. The next
// pass marks the message taken and passes nothing on twice; it never goes
// into the DM's own chat.
func TestAnAnswerByNextMessageKeptByAnEarlierPassIsNotPassedOnTwice(t *testing.T) {
	a := newAskedAccountChatTest(t, nil)
	a.receiveFrom(t, "discord:10", "okay", testOperatorDiscordUserID)
	administrator := requestcaller.Caller{PrincipalID: testOperatorPrincipalID, IsAdministrator: true}
	if answered := a.call(administrator, "POST", "/signals/"+a.question.ID+"/answer", map[string]any{"answers": map[string]string{a.question.ID: "okay"}}); answered.Code != http.StatusOK {
		t.Fatalf("answer: %d %s", answered.Code, answered.Body)
	}
	a.sweepUntilSends(4)
	taken := a.messageOfEvent(a.operatorLink.ID, "discord:10")
	if told := a.sendsToTheAdministrator(2); taken.State != msg.ChatLinkMessageDelivered || taken.DeliveryID != "administrator-answer-"+a.question.ID ||
		len(a.sentSoFar()) != 0 || a.administratorLinesInTheChat() != 1 || len(a.agent.created) != 2 ||
		len(told) != 1 || !strings.Contains(told[0], "is in Carol's chat") {
		t.Fatalf("the message %+v, the operator's chat was sent %v, %d administrator lines, %d replies, told %q",
			taken, a.sentSoFar(), a.administratorLinesInTheChat(), len(a.agent.created), told)
	}
}

// A question waits on a link only when its message was sent there. One whose
// message the platform refused, and one carried on another link, are not in
// the administrator's DM, so neither stops the next message from answering
// the question that is.
func TestOnlyAQuestionCarriedIntoTheDMCountsAsWaitingThere(t *testing.T) {
	a := &askedAccountChatTest{accountChatTest: newAccountChatTest(t, "I have asked the administrator.", "The administrator said yes.")}
	a.carolWrites("discord:2", "please set up my server")
	a.sweepUntilSends(1)

	// The platform refuses the message that carries the first question.
	a.multichat.mu.Lock()
	a.multichat.sendStatus = http.StatusBadRequest
	a.multichat.mu.Unlock()
	neverArrived := a.replyAsks("br_reply_1", map[string]any{"question": "May Carol add the helper bot to her server?"})
	a.sweepUntilSends(2)
	a.multichat.mu.Lock()
	a.multichat.sendStatus = 0
	a.multichat.mu.Unlock()
	if a.messageThatCarries(neverArrived).State != msg.ChatLinkMessageFailed {
		t.Fatalf("the message that carries the first question: %+v", a.messageThatCarries(neverArrived))
	}

	// Another question is open whose message went out on another link.
	elsewhere := &msg.Signal{ID: "sig_carried_on_another_link", SessionID: a.chat.SessionID, SessionType: a.chat.Type, Kind: msg.SignalKindQuestion,
		Source: msg.SignalSourceAccountChat, Surface: msg.SignalSurfaceChat, Title: "May Carol invite a friend?", AllowFreeform: true, State: msg.SignalStateOpen}
	if err := a.st.CreateSignal(elsewhere); err != nil {
		t.Fatal(err)
	}
	carriedElsewhere, err := a.st.AddOutboundChatLinkMessage(a.link.ID, "administrator-question-"+elsewhere.ID, "a question for someone else", msg.ChatLinkMessagePending, "", a.clock)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.st.SetChatLinkMessageState(carriedElsewhere.ID, msg.ChatLinkMessageDelivered, "", []string{"8000"}, a.clock); err != nil {
		t.Fatal(err)
	}

	asked := a.replyAsks("br_reply_1", map[string]any{"question": "May Carol rename the bot?"})
	a.sweepUntilSends(3)
	if carried := a.lastSend(); carried["channel_id"] != "dm-1" || !strings.Contains(carried["body"], "send your answer as your next message") {
		t.Fatalf("the message that carries the question into the DM: %v", carried)
	}
	a.receiveFrom(t, "discord:10", "yes", testOperatorDiscordUserID)
	a.sweepUntilSends(5)
	if answered := a.stateOf(asked); answered.State != msg.SignalStateAnswered || answered.Answer == nil || answered.Answer.Text != "yes" {
		t.Fatalf("the question carried into the DM: %+v", answered)
	}
	if a.stateOf(neverArrived).State != msg.SignalStateOpen || a.stateOf(*elsewhere).State != msg.SignalStateOpen {
		t.Fatalf("a question that was not in the DM was closed: %s, %s", a.stateOf(neverArrived).State, a.stateOf(*elsewhere).State)
	}
}

package projects

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge/msg"
)

// memoryBridge is llm-bridge-server's sessions, session log and one-shot
// router, in memory. Only what the recorder, the summarizer and the
// first-message filer read is served.
type memoryBridge struct {
	lock      sync.Mutex
	sessions  map[string]BridgeSession
	messages  []BridgeUserMessage
	assistant []memoryAssistantText
	// teamSessions are what TeamSessions answers, and briefs what SessionBrief
	// does; nil briefs fail every read of one.
	teamSessions []BridgeTeamSession
	briefs       map[string]msg.SessionBriefView
	// oneShot answers a model call; nil fails every call.
	oneShot func(request msg.OneShotRequest) (msg.OneShotResponse, error)
	calls   []msg.OneShotRequest
}

// memoryAssistantText is one text block of an assistant's reply.
type memoryAssistantText struct {
	sessionID string
	eventID   int64
	text      string
}

var errNotServedByMemoryBridge = errors.New("not served by the memory bridge")

func (bridge *memoryBridge) Session(_ context.Context, sessionID string) (BridgeSession, error) {
	bridge.lock.Lock()
	defer bridge.lock.Unlock()
	session, found := bridge.sessions[sessionID]
	if !found {
		return BridgeSession{}, fmt.Errorf("%w: session %s", ErrNotFound, sessionID)
	}
	return session, nil
}

func (bridge *memoryBridge) ChatSessions(context.Context, string, int) ([]BridgeChatSession, string, error) {
	return nil, "", errNotServedByMemoryBridge
}

func (bridge *memoryBridge) SessionBriefsUpdatedSince(context.Context, time.Time) ([]msg.SessionBriefView, error) {
	return nil, errNotServedByMemoryBridge
}

func (bridge *memoryBridge) SessionBrief(_ context.Context, sessionID string) (msg.SessionBriefView, error) {
	if bridge.briefs == nil {
		return msg.SessionBriefView{}, errNotServedByMemoryBridge
	}
	return bridge.briefs[sessionID], nil
}

func (bridge *memoryBridge) OneShot(_ context.Context, request msg.OneShotRequest) (msg.OneShotResponse, error) {
	bridge.lock.Lock()
	bridge.calls = append(bridge.calls, request)
	answer := bridge.oneShot
	bridge.lock.Unlock()
	if answer == nil {
		return msg.OneShotResponse{}, errors.New("the model is down")
	}
	return answer(request)
}

func (bridge *memoryBridge) TeamSessions(context.Context, time.Time) ([]BridgeTeamSession, error) {
	return bridge.teamSessions, nil
}

func (bridge *memoryBridge) LatestAssistantText(_ context.Context, sessionID string) (string, error) {
	last := ""
	for _, text := range bridge.assistant {
		if text.sessionID == sessionID {
			last = text.text
		}
	}
	return last, nil
}

func (bridge *memoryBridge) AnsweredQuestionSignals(context.Context, int) ([]msg.Signal, error) {
	return nil, errNotServedByMemoryBridge
}

func (bridge *memoryBridge) UserMessagesInEventRange(_ context.Context, afterEventID, throughEventID int64) ([]BridgeUserMessage, error) {
	bridge.lock.Lock()
	defer bridge.lock.Unlock()
	var messages []BridgeUserMessage
	for _, message := range bridge.messages {
		if message.EventID > afterEventID && message.EventID <= throughEventID {
			messages = append(messages, message)
		}
	}
	return messages, nil
}

func (bridge *memoryBridge) NewestEventIDRecordedBefore(context.Context, time.Time) (int64, error) {
	bridge.lock.Lock()
	defer bridge.lock.Unlock()
	var newest int64
	for _, message := range bridge.messages {
		newest = max(newest, message.EventID)
	}
	for _, text := range bridge.assistant {
		newest = max(newest, text.eventID)
	}
	return newest, nil
}

func (bridge *memoryBridge) PreviousUserMessageEventID(_ context.Context, sessionID string, beforeEventID int64) (int64, error) {
	bridge.lock.Lock()
	defer bridge.lock.Unlock()
	var previous int64
	for _, message := range bridge.messages {
		if message.SessionID == sessionID && message.EventID < beforeEventID && message.EchoSource == "" {
			previous = max(previous, message.EventID)
		}
	}
	return previous, nil
}

func (bridge *memoryBridge) AssistantTextBetween(_ context.Context, sessionID string, afterEventID, beforeEventID int64) ([]string, error) {
	bridge.lock.Lock()
	defer bridge.lock.Unlock()
	var texts []string
	for _, text := range bridge.assistant {
		if text.sessionID == sessionID && text.eventID > afterEventID && (beforeEventID == 0 || text.eventID < beforeEventID) {
			texts = append(texts, text.text)
		}
	}
	return texts, nil
}

// conversation is a made-up session log: each step is a user message or an
// assistant's text, numbered in order from 1.
type conversationStep struct {
	sessionID string
	// user is a user message's text; assistant an assistant text.
	user, assistant string
	sender          string
	echo            bool
}

func (bridge *memoryBridge) write(steps ...conversationStep) []int64 {
	bridge.lock.Lock()
	defer bridge.lock.Unlock()
	next := int64(len(bridge.messages) + len(bridge.assistant) + 1)
	ids := make([]int64, len(steps))
	for index, step := range steps {
		ids[index] = next
		if step.assistant != "" {
			bridge.assistant = append(bridge.assistant, memoryAssistantText{sessionID: step.sessionID, eventID: next, text: step.assistant})
		} else {
			message := BridgeUserMessage{EventID: next, SessionID: step.sessionID, RecordedAt: time.Date(2026, 12, 26, 12, 0, int(next), 0, time.UTC),
				SenderPrincipalID: step.sender, Text: step.user}
			if step.echo {
				message.EchoSource = "otel"
			}
			bridge.messages = append(bridge.messages, message)
		}
		next++
	}
	return ids
}

func personChat(sessionID, principalID string) BridgeSession {
	return BridgeSession{SessionID: sessionID, DisplayName: "Chat " + sessionID, Type: "interactive", Purpose: msg.PurposeChat, Origin: "frontend", PrincipalID: principalID}
}

func newPersonResponses(t *testing.T, bridge *memoryBridge, owner string) (*Store, *PersonResponses) {
	t.Helper()
	store := newTestStore(t)
	owners := &Owners{Bridge: bridge}
	return store, &PersonResponses{
		Recorder: &PersonResponseRecorder{Store: store, Owners: owners, OwnerOfUnownedHistory: func() string { return owner },
			EventIDsPerRead: 3, ReadsPerPass: 100, SettleTime: time.Second},
		Summarizer:               &PersonResponseSummarizer{Store: store, Owners: owners, ModelRole: func() string { return "efficient" }, ResponsesPerPass: 60},
		ContextEnabled:           func() bool { return true },
		ContextMaximumCharacters: func() int { return 100000 },
	}
}

// Which messages are a person's own: the rules measured on the session log.
func TestJudgePersonMessage(t *testing.T) {
	chat := personChat("br_chat", "principal_000001")
	unowned := personChat("br_unowned", "")
	voice := BridgeSession{SessionID: "br_voice", Type: "interactive", Purpose: msg.PurposeVoice, Origin: "voice-intake", PrincipalID: "principal_000001"}
	botChat := BridgeSession{SessionID: "br_bot", Type: "interactive", Purpose: msg.PurposeChat, Origin: "account-chat", PrincipalID: "principal_000001"}
	delegate := personChat("br_delegate", "principal_000001")
	delegate.ManagerSessionID = "br_chat"
	subagent := personChat("br_subagent", "principal_000001")
	subagent.ControlledBy = msg.ControlledByHarness
	message := func(eventID int64, sender, text string) BridgeUserMessage {
		return BridgeUserMessage{EventID: eventID, SenderPrincipalID: sender, Text: text}
	}
	const stampedFrom = 100
	cases := []struct {
		name        string
		message     BridgeUserMessage
		session     BridgeSession
		owner       string
		wantSender  string
		wantBasis   string
		wantSkipped string
	}{
		{"stamped", message(200, "principal_000002", "please fix it"), chat, "", "principal_000002", PersonResponseSenderRecorded, ""},
		{"stamped, even when it reads like a tag", message(200, "principal_000001", "<div> is broken"), chat, "", "principal_000001", PersonResponseSenderRecorded, ""},
		{"unstamped before the stamps began", message(50, "", "please fix it"), chat, "", "principal_000001", PersonResponseSenderInferred, ""},
		{"unstamped after the stamps began", message(200, "", "Fix the runner race you diagnosed"), chat, "", "", "", "no sender, after the server began stamping senders"},
		{"spoken, after the stamps began", message(200, "", "turn the hallway lights on"), voice, "", "principal_000001", PersonResponseSenderInferred, ""},
		{"a report", message(50, "", `<bridge-report kind="subscription"> done`), chat, "", "", "", "written by a program"},
		{"a bracketed note", message(50, "", "[llm-bridge] the server restarted"), chat, "", "", "", "written by a program"},
		{"a chat link delivery", message(50, "", "Someone wrote to you on Discord, through the bot: hi"), chat, "", "", "", "written by a program"},
		{"a continuation", message(50, "", "This session is being continued from a previous conversation that ran out of context."), chat, "", "", "", "written by a program"},
		{"a goal run", message(50, "", "Goal run goal_run_000001: the person resumed the run."), chat, "", "", "", "written by a program"},
		{"unowned history with an owner set", message(50, "", "please fix it"), unowned, "principal_000001", "principal_000001", PersonResponseSenderInferred, ""},
		{"unowned history with no owner set", message(50, "", "please fix it"), unowned, "", "", "", "no sender, in a chat that runs as no principal"},
		{"a bot account's chat", message(200, "principal_000001", "hi"), botChat, "", "", "", "not a chat a person talks in"},
		{"a delegate", message(200, "principal_000001", "do it"), delegate, "", "", "", "a session another session runs"},
		{"a harness's subagent", message(200, "principal_000001", "do it"), subagent, "", "", "", "a session another session runs"},
		{"empty", message(200, "principal_000001", "  \n"), chat, "", "", "", "empty"},
		{"another session's, in the person's name", BridgeUserMessage{EventID: 200, SenderPrincipalID: "principal_000001", SenderSessionID: "br_lead", Text: "please fix it"},
			chat, "", "", "", "written by another session"},
	}
	for _, c := range cases {
		judgement := judgePersonMessage(c.message, c.session, stampedFrom, c.owner)
		if judgement.Skipped != c.wantSkipped || judgement.SenderPrincipalID != c.wantSender || judgement.SenderBasis != c.wantBasis {
			t.Errorf("%s: %+v; want sender %q (%q), skipped %q", c.name, judgement, c.wantSender, c.wantBasis, c.wantSkipped)
		}
	}
	echo := message(200, "", "please fix it")
	echo.EchoSource = "otel"
	if judgement := judgePersonMessage(echo, chat, stampedFrom, ""); judgement.Skipped != "a harness's echo of a message" {
		t.Errorf("an echo: %+v; want it skipped", judgement)
	}
}

// The recorder reads the whole log in order once, keeps each person's
// message with where the reply it answered began, learns where the stamps
// began from the first stamped message it meets, and then reads only what
// is new.
func TestRecorderReadsTheLogOnceAndKeepsAPersonsWords(t *testing.T) {
	bridge := &memoryBridge{sessions: map[string]BridgeSession{
		"br_old":   personChat("br_old", ""),
		"br_new":   personChat("br_new", "principal_000001"),
		"br_robot": {SessionID: "br_robot", Type: "autonomous", Purpose: msg.PurposeDelegate, Origin: "bridge-agent", PrincipalID: "principal_000001"},
	}}
	ids := bridge.write(
		conversationStep{sessionID: "br_old", user: "the old chat's opening"},
		conversationStep{sessionID: "br_old", assistant: "an old reply"},
		conversationStep{sessionID: "br_old", user: "an old answer"},
		conversationStep{sessionID: "br_robot", user: "a delegate's prompt", sender: "principal_000001"},
		conversationStep{sessionID: "br_new", user: "the new chat's opening", sender: "principal_000001"},
		conversationStep{sessionID: "br_new", user: "the new chat's opening", echo: true},
		conversationStep{sessionID: "br_new", assistant: "a new reply"},
		conversationStep{sessionID: "br_new", user: "a prompt another agent wrote"},
		conversationStep{sessionID: "br_new", assistant: "a reply to the prompt"},
		conversationStep{sessionID: "br_new", user: "a new answer", sender: "principal_000001"},
		conversationStep{sessionID: "br_gone", user: "a message of a session that is gone", sender: "principal_000001"},
	)
	store, responses := newPersonResponses(t, bridge, "principal_000001")
	report, err := responses.Recorder.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !report.CaughtUp || report.ReadThroughEventID != ids[len(ids)-1] || report.Recorded != 4 || report.UserMessages != 8 {
		t.Errorf("first pass: %+v; want every one of 8 user messages read and 4 recorded", report)
	}
	for reason, want := range map[string]int{"a harness's echo of a message": 1, "not a chat a person talks in": 1,
		"no sender, after the server began stamping senders": 1, "the session is gone": 1} {
		if report.Skipped[reason] != want {
			t.Errorf("skipped %q %d times; want %d (all skips: %v)", reason, report.Skipped[reason], want, report.Skipped)
		}
	}
	position, err := store.PersonResponseReaderPositionNow()
	if err != nil || position.FirstSenderStampedEventID != ids[3] || position.ReadThroughEventID != ids[len(ids)-1] {
		t.Errorf("reader position %+v, %v; want the stamps to begin at %d", position, err, ids[3])
	}
	recorded, err := store.PersonResponses(PersonResponseFilter{})
	if err != nil {
		t.Fatal(err)
	}
	type summary struct {
		eventID, answeringFrom int64
		sender, basis, kind    string
	}
	want := []summary{
		{ids[0], 0, "principal_000001", PersonResponseSenderInferred, PersonResponseSummaryOpening},
		{ids[2], ids[0], "principal_000001", PersonResponseSenderInferred, PersonResponseSummaryPending},
		{ids[4], 0, "principal_000001", PersonResponseSenderRecorded, PersonResponseSummaryOpening},
		{ids[9], ids[7], "principal_000001", PersonResponseSenderRecorded, PersonResponseSummaryPending},
	}
	if len(recorded) != len(want) {
		t.Fatalf("recorded %+v; want %d", recorded, len(want))
	}
	for index, response := range recorded {
		got := summary{response.EventID, response.AnsweringFromEventID, response.SenderPrincipalID, response.SenderBasis, response.SummaryKind}
		if got != want[index] {
			t.Errorf("response %d: %+v; want %+v", index, got, want[index])
		}
	}

	again, err := responses.Recorder.Run(context.Background())
	if err != nil || again.Recorded != 0 || again.UserMessages != 0 || !again.CaughtUp {
		t.Errorf("a pass with nothing new: %+v, %v; want nothing read", again, err)
	}
	later := bridge.write(conversationStep{sessionID: "br_new", user: "one more", sender: "principal_000001"})
	if next, err := responses.Recorder.Run(context.Background()); err != nil || next.Recorded != 1 || next.ReadFromEventID != ids[len(ids)-1] {
		t.Errorf("a pass after one more message: %+v, %v; want it alone recorded", next, err)
	}
	if latest, err := store.PersonResponses(PersonResponseFilter{SessionID: "br_new", NewestFirst: true, Limit: 1}); err != nil || len(latest) != 1 ||
		latest[0].EventID != later[0] || latest[0].AnsweringFromEventID != ids[9] {
		t.Errorf("the newest response %+v, %v; want %d answering from %d", latest, err, later[0], ids[9])
	}
}

// The summarizer keeps a short reply whole, marks a message sent before any
// reply, and has a model summarize long replies in batches; a reply the
// model fails on is tried again, and after three failures given up on.
func TestSummarizerKeepsShortRepliesAndSummarizesLongOnes(t *testing.T) {
	bridge := &memoryBridge{sessions: map[string]BridgeSession{"br_chat": personChat("br_chat", "principal_000001")}}
	long := strings.Repeat("The assistant explained the plan at length. ", 40)
	bridge.write(
		conversationStep{sessionID: "br_chat", user: "opening", sender: "principal_000001"},
		conversationStep{sessionID: "br_chat", assistant: "Short reply: shall I go on?"},
		conversationStep{sessionID: "br_chat", user: "yes", sender: "principal_000001"},
		conversationStep{sessionID: "br_chat", user: "and also this", sender: "principal_000001"},
		conversationStep{sessionID: "br_chat", assistant: long},
		conversationStep{sessionID: "br_chat", assistant: "Which of the two do you want?"},
		conversationStep{sessionID: "br_chat", user: "the second", sender: "principal_000001"},
	)
	store, responses := newPersonResponses(t, bridge, "")
	if _, err := responses.Recorder.Run(context.Background()); err != nil {
		t.Fatal(err)
	}

	// The model is down: the long reply is tried and left pending.
	report, err := responses.Summarizer.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if report.Verbatim != 1 || report.NoReply != 1 || report.Failed != 1 || report.GaveUp != 0 || len(report.Errors) != 1 {
		t.Errorf("a pass with the model down: %+v", report)
	}
	byText := func() map[string]PersonResponse {
		all, err := store.PersonResponses(PersonResponseFilter{})
		if err != nil {
			t.Fatal(err)
		}
		texts := map[string]PersonResponse{}
		for _, response := range all {
			texts[response.Text] = response
		}
		return texts
	}
	settled := byText()
	if settled["yes"].SummaryKind != PersonResponseSummaryVerbatim || settled["yes"].AnsweringSummary != "Short reply: shall I go on?" {
		t.Errorf("the answer to a short reply: %+v", settled["yes"])
	}
	if settled["and also this"].SummaryKind != PersonResponseSummaryNoReply {
		t.Errorf("a message sent before any reply: %+v", settled["and also this"])
	}
	if pending := settled["the second"]; pending.SummaryKind != PersonResponseSummaryPending || pending.SummaryAttempts != 1 || pending.SummaryError == "" {
		t.Errorf("the answer to a long reply after a failed call: %+v", pending)
	}

	bridge.oneShot = func(request msg.OneShotRequest) (msg.OneShotResponse, error) {
		if request.Caller != PersonResponseSummarizerCaller || request.ModelRole != "efficient" || len(request.Schema) == 0 {
			return msg.OneShotResponse{}, fmt.Errorf("unexpected call %+v", request)
		}
		if !strings.Contains(request.Prompt, "Which of the two do you want?") {
			return msg.OneShotResponse{}, errors.New("the reply's end is not in the prompt")
		}
		id := settled["the second"].ID
		parsed, _ := json.Marshal(map[string]any{"summaries": []map[string]string{{"reply": id, "summary": "Explained the plan and asked which of two to take."}}})
		return msg.OneShotResponse{Model: "gpt-made-up", Parsed: parsed}, nil
	}
	if report, err := responses.Summarizer.Run(context.Background()); err != nil || report.Summarized != 1 || report.Pending != 1 {
		t.Errorf("a pass with the model up: %+v, %v", report, err)
	}
	summarized := byText()["the second"]
	if summarized.SummaryKind != PersonResponseSummaryWritten || summarized.SummaryModel != "gpt-made-up" ||
		summarized.AnsweringSummary != "Explained the plan and asked which of two to take." || summarized.SummarizedAt == 0 {
		t.Errorf("the answer to a long reply: %+v", summarized)
	}

	// A model that keeps leaving a reply out gives it up after three tries.
	bridge.write(conversationStep{sessionID: "br_chat", assistant: long}, conversationStep{sessionID: "br_chat", user: "ok", sender: "principal_000001"})
	if _, err := responses.Recorder.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	bridge.oneShot = func(msg.OneShotRequest) (msg.OneShotResponse, error) {
		return msg.OneShotResponse{Model: "gpt-made-up", Parsed: json.RawMessage(`{"summaries":[]}`)}, nil
	}
	for try := 1; try <= personResponseMaximumSummaryAttempts; try++ {
		if _, err := responses.Summarizer.Run(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if gaveUp := byText()["ok"]; gaveUp.SummaryKind != PersonResponseSummaryFailed || gaveUp.SummaryAttempts != personResponseMaximumSummaryAttempts {
		t.Errorf("a reply the model left out three times: %+v", gaveUp)
	}
}

// A chat's context is what the person it runs as wrote in the project's
// other chats: not the chat's own messages, not another person's, and not a
// chat of another project; the oldest are left out first when it is long.
func TestProjectContextIsThePersonsOwnWordsFromTheProjectsOtherChats(t *testing.T) {
	bridge := &memoryBridge{sessions: map[string]BridgeSession{
		"br_earlier": personChat("br_earlier", "principal_000001"),
		"br_shared":  personChat("br_shared", "principal_000001"),
		"br_this":    personChat("br_this", "principal_000001"),
		"br_other":   personChat("br_other", "principal_000001"),
	}}
	bridge.write(
		conversationStep{sessionID: "br_earlier", user: "the oldest message", sender: "principal_000001"},
		conversationStep{sessionID: "br_earlier", assistant: "Done: shall I deploy?"},
		conversationStep{sessionID: "br_earlier", user: "yes, deploy it", sender: "principal_000001"},
		conversationStep{sessionID: "br_shared", user: "another person's words", sender: "principal_000002"},
		conversationStep{sessionID: "br_this", user: "this chat's own words", sender: "principal_000001"},
		conversationStep{sessionID: "br_other", user: "another project's words", sender: "principal_000001"},
		conversationStep{sessionID: "br_shared", assistant: "Which colour?"},
		conversationStep{sessionID: "br_shared", user: "blue, the newest message", sender: "principal_000001"},
	)
	store, responses := newPersonResponses(t, bridge, "")
	if _, err := responses.Recorder.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := responses.Summarizer.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	shelves, err := store.CreateProject(ProjectFields{Name: pointerTo("Shelves"), Goal: pointerTo("Everything can be found")}, "test")
	if err != nil {
		t.Fatal(err)
	}
	library, err := store.CreateProject(ProjectFields{Name: pointerTo("Library"), Goal: pointerTo("Every book is lent within a day"), DoneWhen: pointerTo("No request waits overnight"),
		ChatScope: pointerTo("Chats about lending books"), ParentID: pointerTo(shelves.ID)}, "test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddLink(Link{ProjectID: library.ID, EntityType: EntityRepo, EntityRef: "7", Label: "book-lender", CreatedBy: "test"}); err != nil {
		t.Fatal(err)
	}
	other, err := store.CreateProject(ProjectFields{Name: pointerTo("Other")}, "test")
	if err != nil {
		t.Fatal(err)
	}
	for sessionID, projectID := range map[string]string{"br_earlier": library.ID, "br_shared": library.ID, "br_this": library.ID, "br_other": other.ID} {
		if _, err := store.AddLink(Link{ProjectID: projectID, EntityType: EntitySession, EntityRef: sessionID, Label: "Chat " + sessionID, CreatedBy: "test"}); err != nil {
			t.Fatal(err)
		}
	}

	projectContext, err := responses.ContextForSession("br_this", "principal_000001")
	if err != nil {
		t.Fatal(err)
	}
	text := projectContext.Text
	for _, wanted := range []string{"the oldest message", "yes, deploy it", "Replying to: Done: shall I deploy?", "blue, the newest message",
		"Replying to: Which colour?", "## Library (" + library.ID + ")", "### Chat br_earlier (br_earlier)", "principal_000001",
		"- Goal: Every book is lent within a day", "- Done when: No request waits overnight", "- What belongs here: Chats about lending books",
		"- Part of: Shelves (" + shelves.ID + "), whose goal is: Everything can be found", "- Repos: book-lender"} {
		if !strings.Contains(text, wanted) {
			t.Errorf("the context leaves out %q:\n%s", wanted, text)
		}
	}
	for _, unwanted := range []string{"this chat's own words", "another person's words", "another project's words"} {
		if strings.Contains(text, unwanted) {
			t.Errorf("the context holds %q:\n%s", unwanted, text)
		}
	}
	if strings.Contains(text, "This is a guess") {
		t.Errorf("a sure filing is called a guess:\n%s", text)
	}
	if strings.Index(text, "the oldest message") > strings.Index(text, "blue, the newest message") {
		t.Errorf("the context is not oldest first:\n%s", text)
	}
	if len(projectContext.Projects) != 1 || projectContext.Projects[0].Messages != 3 || projectContext.Projects[0].Chats != 2 || projectContext.Projects[0].LeftOut != 0 {
		t.Errorf("what the project gave: %+v", projectContext.Projects)
	}

	if anotherPerson, err := responses.ContextForSession("br_this", "principal_000002"); err != nil || !strings.Contains(anotherPerson.Text, "another person's words") ||
		strings.Contains(anotherPerson.Text, "yes, deploy it") {
		t.Errorf("the context for another person: %+v, %v; want only their own words", anotherPerson, err)
	}
	if nobody, err := responses.ContextForSession("br_this", ""); err != nil || nobody.Text != "" {
		t.Errorf("the context for a chat that runs as no principal: %+v, %v; want none", nobody, err)
	}

	// Room for about one message: the newest is kept, the older left out.
	short, err := store.ProjectContextForSession("br_this", "principal_000001", 520)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(short.Text, "blue, the newest message") || strings.Contains(short.Text, "the oldest message") ||
		short.Projects[0].LeftOut != 2 || !strings.Contains(short.Text, "The 2 older ones are left out") {
		t.Errorf("a short context: %+v\n%s", short.Projects, short.Text)
	}

	// An unsure filing neither gives the person's messages nor receives them:
	// the chat is told only what the project is for, and that it is a guess.
	guess := func(sessionID string, unsure bool) {
		t.Helper()
		if _, err := store.RecordSessionFiling(SessionFiling{SessionID: sessionID, Evidence: SessionFilingEvidenceMessages, ProjectID: library.ID, Confidence: 0.5,
			Unsure: unsure, ChatKind: ChatKindAsk, Status: SessionFilingFiled, CreatedBy: SessionFilerName}); err != nil {
			t.Fatal(err)
		}
	}
	bridge.sessions["br_guess"] = personChat("br_guess", "principal_000001")
	bridge.write(conversationStep{sessionID: "br_guess", user: "words in a chat filed by a guess", sender: "principal_000001"})
	if _, err := responses.Recorder.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	guess("br_guess", true)
	if given, err := responses.ContextForSession("br_this", "principal_000001"); err != nil || strings.Contains(given.Text, "filed by a guess") {
		t.Errorf("a guess gave context: %+v, %v", given, err)
	}
	if received, err := responses.ContextForSession("br_guess", "principal_000001"); err != nil || strings.Contains(received.Text, "yes, deploy it") || len(received.Projects) != 0 ||
		!strings.Contains(received.Text, "- Goal: Every book is lent within a day") || !strings.Contains(received.Text, "This is a guess from the chat's messages, at 50%") {
		t.Errorf("what a guess received: %+v, %v; want the project's goal and the odds, and no messages", received, err)
	}
	guess("br_guess", false)
	if given, err := responses.ContextForSession("br_this", "principal_000001"); err != nil || !strings.Contains(given.Text, "filed by a guess") {
		t.Errorf("a sure filing gave no context: %+v, %v", given, err)
	}
	if received, err := responses.ContextForSession("br_guess", "principal_000001"); err != nil || !strings.Contains(received.Text, "yes, deploy it") {
		t.Errorf("a sure filing received no context: %+v, %v", received, err)
	}
	// An area gives none, whatever is still filed under it.
	if _, err := store.UpdateProject(library.ID, ProjectFields{TakesChats: pointerTo(false)}, nil, "test"); err != nil {
		t.Fatal(err)
	}
	if area, err := responses.ContextForSession("br_this", "principal_000001"); err != nil || area.Text != "" {
		t.Errorf("an area gave context: %+v, %v", area, err)
	}
	if _, err := store.UpdateProject(library.ID, ProjectFields{TakesChats: pointerTo(true)}, nil, "test"); err != nil {
		t.Fatal(err)
	}

	responses.ContextEnabled = func() bool { return false }
	if off, err := responses.ContextForSession("br_this", "principal_000001"); err != nil || off.Text != "" {
		t.Errorf("the context while it is switched off: %+v, %v; want none", off, err)
	}
}

func pointerTo[T any](value T) *T { return &value }

// A chat is filed from its first message with the first-message role; a
// chat filed or judged already is left alone; and when the filer later files
// it under another project its own earlier link goes, while a link a person
// made stands.
func TestFirstMessageFilingAndALaterFilingElsewhere(t *testing.T) {
	bridge := &memoryBridge{sessions: map[string]BridgeSession{
		"br_new":      personChat("br_new", "principal_000001"),
		"br_by_hand":  personChat("br_by_hand", "principal_000001"),
		"br_delegate": {SessionID: "br_delegate", Type: "autonomous", Purpose: msg.PurposeDelegate, Origin: "bridge-agent", ManagerSessionID: "br_new"},
	}}
	store := newTestStore(t)
	owners := &Owners{Bridge: bridge}
	filer := &SessionFiler{Store: store, Owners: owners, ModelRole: "balanced", UnsureBelowConfidence: 0.85, Window: time.Hour, SessionsPerPass: 1,
		FirstMessageModelRole: func() string { return "efficient" }}
	library, err := store.CreateProject(ProjectFields{Name: pointerTo("Library"), Goal: pointerTo("The film library.")}, "test")
	if err != nil {
		t.Fatal(err)
	}
	music, err := store.CreateProject(ProjectFields{Name: pointerTo("Music practice")}, "test")
	if err != nil {
		t.Fatal(err)
	}
	pick := library.ID
	bridge.oneShot = func(request msg.OneShotRequest) (msg.OneShotResponse, error) {
		if request.ModelRole != "efficient" || request.Caller != SessionFilerCaller {
			return msg.OneShotResponse{}, fmt.Errorf("unexpected call %+v", request)
		}
		if !strings.Contains(request.Prompt, "```\nPut the Grinch on in the library\n```") || !strings.Contains(request.Prompt, "has just begun") {
			return msg.OneShotResponse{}, fmt.Errorf("the first message is not in the prompt:\n%s", request.Prompt)
		}
		parsed, _ := json.Marshal(sessionFilerVerdict{ProjectID: pick, Confidence: 0.9, ChatKind: ChatKindErrand, Why: "It asks for a film from the library."})
		return msg.OneShotResponse{Model: "gpt-made-up", Parsed: parsed}, nil
	}

	outcome, err := filer.FileSessionFromFirstMessage(context.Background(), "br_new", "Put the Grinch on in the library", false)
	if err != nil || outcome.Filing == nil || outcome.Filing.Status != SessionFilingFiled || outcome.Filing.Evidence != SessionFilingEvidenceFirstMessage ||
		outcome.Filing.ProjectID != library.ID {
		t.Fatalf("filing from the first message: %+v, %v", outcome, err)
	}
	if again, err := filer.FileSessionFromFirstMessage(context.Background(), "br_new", "Put the Grinch on in the library", false); err != nil || again.Filing != nil ||
		!strings.Contains(again.Skipped, "filed already") {
		t.Errorf("filing a filed chat again: %+v, %v; want it skipped", again, err)
	}
	if delegate, err := filer.FileSessionFromFirstMessage(context.Background(), "br_delegate", "do the work", false); err != nil || delegate.Filing != nil {
		t.Errorf("filing a delegate: %+v, %v; want it skipped", delegate, err)
	}
	filer.FirstMessageModelRole = func() string { return "" }
	if off, err := filer.FileSessionFromFirstMessage(context.Background(), "br_by_hand", "Put the Grinch on in the library", false); err != nil || off.Filing != nil ||
		!strings.Contains(off.Skipped, "no model role") {
		t.Errorf("filing with no role set: %+v, %v; want it skipped", off, err)
	}

	// The filer files br_new again, from its brief, under the other project:
	// its own first link goes.
	if _, err := store.RecordSessionFiling(SessionFiling{SessionID: "br_new", Evidence: SessionFilingEvidenceBrief, ProjectID: music.ID, Confidence: 0.95,
		Status: SessionFilingFiled, CreatedBy: SessionFilerName}); err != nil {
		t.Fatal(err)
	}
	links, err := store.Links(LinkFilter{EntityType: EntitySession, EntityRef: "br_new"})
	if err != nil || len(links) != 1 || links[0].ProjectID != music.ID {
		t.Errorf("links of a chat the filer filed again elsewhere: %+v, %v; want only %s", links, err, music.ID)
	}
	// A link a person made stands when the filer files the chat elsewhere.
	if _, err := store.AddLink(Link{ProjectID: library.ID, EntityType: EntitySession, EntityRef: "br_by_hand", CreatedBy: "principal_000001"}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.RecordSessionFiling(SessionFiling{SessionID: "br_by_hand", Evidence: SessionFilingEvidenceBrief, ProjectID: music.ID, Confidence: 0.95,
		Status: SessionFilingFiled, CreatedBy: SessionFilerName}); err != nil {
		t.Fatal(err)
	}
	if links, err := store.Links(LinkFilter{EntityType: EntitySession, EntityRef: "br_by_hand"}); err != nil || len(links) != 1 || links[0].ProjectID != library.ID {
		t.Errorf("links of a chat a person filed: %+v, %v; want theirs alone", links, err)
	}
}

// A chat another session's agent opened is filed by that message, and the
// model is told that the person did not write it.
func TestAChatAnotherSessionOpenedIsFiledAsThat(t *testing.T) {
	bridge := &memoryBridge{sessions: map[string]BridgeSession{"br_started": personChat("br_started", "principal_000001")}}
	store := newTestStore(t)
	filer := &SessionFiler{Store: store, Owners: &Owners{Bridge: bridge}, ModelRole: "balanced", UnsureBelowConfidence: 0.85, Window: time.Hour, SessionsPerPass: 1,
		FirstMessageModelRole: func() string { return "efficient" }}
	library, err := store.CreateProject(ProjectFields{Name: pointerTo("Library"), Goal: pointerTo("The film library.")}, "test")
	if err != nil {
		t.Fatal(err)
	}
	var prompt string
	bridge.oneShot = func(request msg.OneShotRequest) (msg.OneShotResponse, error) {
		prompt = request.Prompt
		parsed, _ := json.Marshal(sessionFilerVerdict{ProjectID: library.ID, Confidence: 0.9, ChatKind: ChatKindErrand, Why: "It names the library."})
		return msg.OneShotResponse{Model: "gpt-made-up", Parsed: parsed}, nil
	}
	outcome, err := filer.FileSessionFromFirstMessage(context.Background(), "br_started", "Watch the library build", true)
	if err != nil || outcome.Filing == nil || outcome.Filing.ProjectID != library.ID {
		t.Fatalf("filing a chat a session opened: %+v, %v", outcome, err)
	}
	if !strings.Contains(prompt, "which the agent of another chat wrote") || !strings.Contains(prompt, "Watch the library build") || strings.Contains(prompt, "as the person wrote it") {
		t.Errorf("the prompt does not say who wrote the message:\n%s", prompt)
	}
}

// A response found to be another session's is kept and marked, and no reader
// takes it for the person's until the mark is taken back.
func TestAMarkedResponseIsNoLongerThePersons(t *testing.T) {
	bridge := &memoryBridge{sessions: map[string]BridgeSession{"br_worker": personChat("br_worker", "principal_000001"), "br_other": personChat("br_other", "principal_000001")}}
	bridge.write(conversationStep{sessionID: "br_worker", user: "Report to me when the build ends", sender: "principal_000001"},
		conversationStep{sessionID: "br_worker", user: "paint the door green", sender: "principal_000001"})
	store, responses := newPersonResponses(t, bridge, "")
	if _, err := responses.Recorder.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	library, err := store.CreateProject(ProjectFields{Name: pointerTo("Library")}, "test")
	if err != nil {
		t.Fatal(err)
	}
	for _, sessionID := range []string{"br_worker", "br_other"} {
		if _, err := store.RecordSessionFiling(SessionFiling{SessionID: sessionID, Evidence: SessionFilingEvidenceMessages, ProjectID: library.ID, Confidence: 0.95,
			ChatKind: ChatKindAsk, Status: SessionFilingFiled, CreatedBy: SessionFilerName}); err != nil {
			t.Fatal(err)
		}
	}
	read := func() []string {
		t.Helper()
		found, err := store.PersonResponses(PersonResponseFilter{SessionID: "br_worker"})
		if err != nil {
			t.Fatal(err)
		}
		var texts []string
		for _, response := range found {
			texts = append(texts, response.Text)
		}
		return texts
	}
	all, err := store.PersonResponses(PersonResponseFilter{SessionID: "br_worker"})
	if err != nil || len(all) != 2 {
		t.Fatalf("recorded %+v, %v; want two", all, err)
	}
	report := all[0]
	if !strings.HasPrefix(report.Text, "Report") {
		report = all[1]
	}
	mark := SessionWrittenMark{PersonResponseIDs: []string{report.ID}, SessionWritten: true, Reason: "it opens as one agent writes to another", WrittenBySessionID: "br_lead", MarkedBy: "test"}
	for pass, want := range []SessionWrittenMarkAnswer{{Changed: 1, Marked: 1}, {Changed: 0, Marked: 1}} {
		if answer, err := store.MarkPersonResponsesSessionWritten(mark); err != nil || answer != want {
			t.Errorf("mark %d: %+v, %v; want %+v", pass, answer, err, want)
		}
	}
	if texts := read(); len(texts) != 1 || texts[0] != "paint the door green" {
		t.Errorf("responses after the mark: %q, want only the person's", texts)
	}
	if projectContext, err := responses.ContextForSession("br_other", "principal_000001"); err != nil || strings.Contains(projectContext.Text, "Report to me") ||
		!strings.Contains(projectContext.Text, "paint the door green") {
		t.Errorf("the project context after the mark: %v\n%s", err, projectContext.Text)
	}
	if after, err := store.PersonResponsesRecordedAfter(context.Background(), "", 10); err != nil || len(after) != 1 {
		t.Errorf("read in order after the mark: %+v, %v; want one", after, err)
	}
	if eventIDs, err := store.EventIDsOfSessionWrittenResponses(context.Background()); err != nil || len(eventIDs) != 1 || eventIDs[0] != report.EventID {
		t.Errorf("the marked messages: %v, %v; want %d", eventIDs, err, report.EventID)
	}
	// The recorder reads the log again and does not write the message a second time.
	if err := store.MovePersonResponseReaderBack(0); err != nil {
		t.Fatal(err)
	}
	if again, err := responses.Recorder.Run(context.Background()); err != nil || again.Recorded != 0 {
		t.Errorf("a pass read again: %+v, %v; want nothing recorded", again, err)
	}

	for _, refused := range []SessionWrittenMark{
		{SessionWritten: true, Reason: "why", MarkedBy: "test"},
		{PersonResponseIDs: []string{report.ID}, SessionWritten: true, MarkedBy: "test"},
		{PersonResponseIDs: []string{"project_000001"}, SessionWritten: true, Reason: "why", MarkedBy: "test"},
	} {
		if _, err := store.MarkPersonResponsesSessionWritten(refused); !errors.Is(err, ErrInvalid) {
			t.Errorf("mark %+v: %v, want it refused", refused, err)
		}
	}
	unknown := SessionWrittenMark{PersonResponseIDs: []string{report.ID, PersonResponseIDPrefix + "_999999"}, SessionWritten: false}
	if _, err := store.MarkPersonResponsesSessionWritten(unknown); !errors.Is(err, ErrNotFound) {
		t.Errorf("a mark naming a response there is not: %v, want not found", err)
	}
	if answer, err := store.MarkPersonResponsesSessionWritten(SessionWrittenMark{PersonResponseIDs: []string{report.ID}}); err != nil || answer != (SessionWrittenMarkAnswer{Changed: 1}) {
		t.Errorf("taking the mark back: %+v, %v", answer, err)
	}
	if texts := read(); len(texts) != 2 {
		t.Errorf("responses after the mark was taken back: %q, want both", texts)
	}
}

// The recorder can be moved back to read the log again, under a changed
// owner of unowned history, and records only what it had not; it cannot be
// moved on past what it has read.
func TestRecorderReadsAgainFromAnEarlierEvent(t *testing.T) {
	bridge := &memoryBridge{sessions: map[string]BridgeSession{"br_unowned": personChat("br_unowned", "")}}
	bridge.write(conversationStep{sessionID: "br_unowned", user: "an old message"})
	owner := ""
	store, responses := newPersonResponses(t, bridge, "")
	responses.Recorder.OwnerOfUnownedHistory = func() string { return owner }
	if report, err := responses.Recorder.Run(context.Background()); err != nil || report.Recorded != 0 {
		t.Fatalf("a pass with no owner: %+v, %v; want nothing recorded", report, err)
	}
	if err := store.MovePersonResponseReaderBack(5); !errors.Is(err, ErrInvalid) {
		t.Errorf("moving the recorder on past what it read: %v; want it refused", err)
	}
	owner = "principal_000001"
	if err := store.MovePersonResponseReaderBack(0); err != nil {
		t.Fatal(err)
	}
	if report, err := responses.Recorder.Run(context.Background()); err != nil || report.Recorded != 1 {
		t.Errorf("a pass read again with an owner: %+v, %v; want the message recorded", report, err)
	}
	if err := store.MovePersonResponseReaderBack(0); err != nil {
		t.Fatal(err)
	}
	if report, err := responses.Recorder.Run(context.Background()); err != nil || report.Recorded != 0 {
		t.Errorf("a pass read again a second time: %+v, %v; want nothing recorded twice", report, err)
	}
}

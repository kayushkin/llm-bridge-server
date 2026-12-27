package sessions

import (
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	sessionlogstore "github.com/kayushkin/llm-bridge-server/internal/sessionlog/store"
	"github.com/kayushkin/llm-bridge-server/internal/sessions/harnessconfig"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

// What the harness that takes a chat over is told about it. Its own
// conversation starts empty, so the handoff writes down what the chat said
// (the messages both ways, without tool calls and their output), and every
// start of that conversation carries the text in its prompt, beside the host
// prompt. It is kept on the handoff's row (store.SessionHandoffRecord), so
// each start says the same.

const (
	// maximumCarriedConversationBytes bounds the messages in the text, the
	// newest kept. Claude Code takes the text as one command-line argument,
	// which Linux cuts off at 128 KiB, the rest of the added prompt included.
	maximumCarriedConversationBytes = 48 << 10
	// maximumCarriedMessageBytes bounds one message, cut in the middle: its
	// start says what it is about and its end how it came out.
	maximumCarriedMessageBytes = 8 << 10
	// carriedMessagesReadAtOnce is how many messages one read brings.
	carriedMessagesReadAtOnce = 20
)

// harnessesThatReadTheInjectedPromptAgainOnResume can go back to a
// conversation they left: the text about what happened since reaches them
// with the prompt of the resumed one. Codex keeps the prompt a thread was
// started with, so it starts a new thread instead.
var harnessesThatReadTheInjectedPromptAgainOnResume = map[msg.Harness]bool{msg.HarnessClaudeCode: true}

// conversationStretch is a part of a chat's events that ran in one harness
// conversation. A chat has one more than it has handoffs.
type conversationStretch struct {
	sessionID string
	// afterEventID and throughEventID bound it: the first is not in it, the
	// second is, and 0 means it runs to the end.
	afterEventID, throughEventID int64
	harnessSessionID             string
}

// stretchesOfChat lists the chat's stretches, oldest first. A fork begins
// with those of the session it was forked from, up to the fork: the harness
// copied the conversation that session was in then, so that stretch is in the
// fork's own first conversation, and earlier ones are not.
func (s *Service) stretchesOfChat(session *store.Session) ([]conversationStretch, error) {
	stretches, err := s.stretchesOfSession(session)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{session.SessionID: true}
	for fork := session; fork.ForkedFromSessionID != "" && !seen[fork.ForkedFromSessionID]; {
		seen[fork.ForkedFromSessionID] = true
		parent, err := s.Store.GetSession(fork.ForkedFromSessionID)
		if errors.Is(err, sql.ErrNoRows) {
			break // The session it came from was deleted, its events with it.
		}
		if err != nil {
			return nil, fmt.Errorf("read session %s, which %s was forked from: %w", fork.ForkedFromSessionID, fork.SessionID, err)
		}
		forkedAfterEventID, err := s.Harness.SessionEvents().NewestEventIDRecordedBefore(fork.CreatedAt)
		if err != nil {
			return nil, err
		}
		ofParent, err := s.stretchesOfSession(parent)
		if err != nil {
			return nil, err
		}
		ofParent = stretchesThrough(ofParent, forkedAfterEventID)
		if len(ofParent) > 0 {
			ofParent[len(ofParent)-1].harnessSessionID = stretches[0].harnessSessionID
			stretches = append(ofParent, stretches...)
		}
		fork = parent
	}
	return stretches, nil
}

func (s *Service) stretchesOfSession(session *store.Session) ([]conversationStretch, error) {
	handoffs, err := s.Store.SessionHandoffs(session.SessionID)
	if err != nil {
		return nil, err
	}
	var stretches []conversationStretch
	var afterEventID int64
	for _, handoff := range handoffs {
		stretches = append(stretches, conversationStretch{sessionID: session.SessionID, afterEventID: afterEventID,
			throughEventID: handoff.ThroughEventID, harnessSessionID: handoff.FromHarnessSessionID})
		afterEventID = handoff.ThroughEventID
	}
	return append(stretches, conversationStretch{sessionID: session.SessionID, afterEventID: afterEventID, harnessSessionID: session.HarnessSessionID}), nil
}

// stretchesThrough cuts stretches off after an event.
func stretchesThrough(stretches []conversationStretch, throughEventID int64) []conversationStretch {
	var kept []conversationStretch
	for _, stretch := range stretches {
		if stretch.afterEventID >= throughEventID {
			break
		}
		if stretch.throughEventID == 0 || stretch.throughEventID > throughEventID {
			stretch.throughEventID = throughEventID
		}
		kept = append(kept, stretch)
	}
	return kept
}

// carriedMessage is one message of the chat as the text shows it.
type carriedMessage struct {
	// from is who wrote it: person, agent or server.
	from string
	// sentAt is zero for the agent's, whose time is the turn's.
	sentAt time.Time
	text   string
	// messagesLeftOutBefore says that earlier ones were left out for room.
	messagesLeftOutBefore bool
}

// carriedConversation is the chat's messages for the text, oldest first: the
// newest that fit, and the chat's first, which says what it is about.
// Stretches in the harness conversation leaveOutHarnessSessionID are left
// out: whoever reads the text has them. So is the message leaveOutEventID,
// which follows by itself.
func (s *Service) carriedConversation(stretches []conversationStretch, leaveOutHarnessSessionID string, leaveOutEventID int64) ([]carriedMessage, error) {
	var newestFirst []carriedMessage
	room := maximumCarriedConversationBytes
	// takeTurn adds a message and the replies to it, unless they no longer
	// fit; the newest turn always does.
	takeTurn := func(turn []carriedMessage) bool {
		size := 0
		for _, message := range turn {
			size += len(message.text)
		}
		if size > room && len(newestFirst) > 0 {
			return false
		}
		room -= size
		for _, message := range slices.Backward(turn) {
			newestFirst = append(newestFirst, message)
		}
		return true
	}
	leftOutEarlier := false
	for index := len(stretches) - 1; index >= 0 && !leftOutEarlier; index-- {
		stretch := stretches[index]
		if leaveOutHarnessSessionID != "" && stretch.harnessSessionID == leaveOutHarnessSessionID {
			continue
		}
		var err error
		leftOutEarlier, err = s.takeTurnsOfStretch(stretch, leaveOutEventID, takeTurn)
		if err != nil {
			return nil, err
		}
	}
	slices.Reverse(newestFirst)
	messages := newestFirst
	if !leftOutEarlier {
		return messages, nil
	}
	messages[0].messagesLeftOutBefore = true
	if leaveOutHarnessSessionID != "" && stretches[0].harnessSessionID == leaveOutHarnessSessionID {
		return messages, nil
	}
	first, err := s.Harness.SessionEvents().FirstUserMessage(stretches[0].sessionID)
	if err != nil {
		return nil, fmt.Errorf("read the first message of %s: %w", stretches[0].sessionID, err)
	}
	if first == "" {
		return messages, nil
	}
	return append([]carriedMessage{{from: senderOfMessageText(first), text: cutInTheMiddle(first, maximumCarriedMessageBytes)}}, messages...), nil
}

// takeTurnsOfStretch gives takeTurn the stretch's turns, newest first, until
// it refuses one, and says whether it did.
func (s *Service) takeTurnsOfStretch(stretch conversationStretch, leaveOutEventID int64, takeTurn func([]carriedMessage) bool) (refused bool, err error) {
	// beforeEventID is the first event after what is still to be read.
	var beforeEventID int64
	if stretch.throughEventID > 0 {
		beforeEventID = stretch.throughEventID + 1
	}
	for reachedStart := false; !reachedStart; {
		messages, err := s.Harness.SessionEvents().NewestUserMessagesOfSession(stretch.sessionID, beforeEventID, carriedMessagesReadAtOnce)
		if err != nil {
			return false, fmt.Errorf("read the messages of %s: %w", stretch.sessionID, err)
		}
		reachedStart = len(messages) < carriedMessagesReadAtOnce
		for _, message := range slices.Backward(messages) {
			if message.EventID <= stretch.afterEventID {
				reachedStart = true
				break
			}
			turn, err := s.carriedReplies(stretch.sessionID, message.EventID, beforeEventID)
			if err != nil {
				return false, err
			}
			beforeEventID = message.EventID
			if message.EventID == leaveOutEventID {
				continue
			}
			turn = append(carriedUserMessage(message), turn...)
			if len(turn) > 0 && !takeTurn(turn) {
				return true, nil
			}
		}
	}
	if stretch.afterEventID == 0 {
		return false, nil
	}
	// What the agent said after the handoff and before the next message, as
	// when a background task ended.
	turn, err := s.carriedReplies(stretch.sessionID, stretch.afterEventID, beforeEventID)
	if err != nil {
		return false, err
	}
	return len(turn) > 0 && !takeTurn(turn), nil
}

// carriedReplies is what the agent said between two events, as one message,
// or none when it said nothing.
func (s *Service) carriedReplies(sessionID string, afterEventID, beforeEventID int64) ([]carriedMessage, error) {
	texts, err := s.Harness.SessionEvents().AssistantTextBetween(sessionID, afterEventID, beforeEventID)
	if err != nil {
		return nil, fmt.Errorf("read the replies of %s after event %d: %w", sessionID, afterEventID, err)
	}
	reply := strings.TrimSpace(strings.Join(texts, "\n\n"))
	if reply == "" {
		return nil, nil
	}
	return []carriedMessage{{from: "agent", text: cutInTheMiddle(reply, maximumCarriedMessageBytes)}}, nil
}

// carriedUserMessage is a message sent into the chat, or none for the one a
// handoff sent again: that is in the chat already, as the person wrote it.
func carriedUserMessage(message sessionlogstore.SessionUserMessage) []carriedMessage {
	text := textOfUserMessage(message.Text, message.Blocks)
	if isBridgeReportOfKind(text, msg.BridgeReportKindHandoff) {
		return nil
	}
	return []carriedMessage{{from: senderOfMessageText(text), sentAt: message.RecordedAt, text: cutInTheMiddle(text, maximumCarriedMessageBytes)}}
}

func isBridgeReportOfKind(text, kind string) bool {
	return strings.HasPrefix(text, `<bridge-report kind="`+kind+`">`)
}

// senderOfMessageText is who wrote a user message: this server marks its own
// reports, and Claude Code the notices it gives itself.
func senderOfMessageText(text string) string {
	if strings.HasPrefix(text, "<bridge-report ") || strings.HasPrefix(text, "<task-notification>") {
		return "server"
	}
	return "person"
}

// textOfUserMessage is a message as text: what it says, and what kind of
// thing stands where something other than text was.
func textOfUserMessage(text string, blocks []msg.ContentBlock) string {
	if len(blocks) == 0 {
		return text
	}
	var parts []string
	for _, block := range blocks {
		switch {
		case block.Text != nil:
			parts = append(parts, block.Text.Text)
		default:
			parts = append(parts, fmt.Sprintf("[%s]", block.Type))
		}
	}
	return strings.Join(parts, "\n\n")
}

// cutInTheMiddle keeps the start and the end of text within limit bytes, and
// says how much stood between them.
func cutInTheMiddle(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	head, tail := limit/2, len(text)-limit/2
	for head > 0 && !utf8.RuneStart(text[head]) {
		head--
	}
	for tail < len(text) && !utf8.RuneStart(text[tail]) {
		tail++
	}
	return fmt.Sprintf("%s\n\n[… %d characters left out …]\n\n%s", text[:head], utf8.RuneCountInString(text[head:tail]), text[tail:])
}

// contextOfHandoff is what the text is written from.
type contextOfHandoff struct {
	session                      *store.Session
	from, to                     msg.SessionRunsOn
	fromWorkingDir, toWorkingDir string
	// resumedHarnessSessionID is the conversation the chat goes back to.
	resumedHarnessSessionID string
	// leaveOutEventID is a message that is sent again after the handoff.
	leaveOutEventID int64
	handedOffAt     time.Time
}

// carriedContext writes the text, empty when the chat has said nothing yet.
func (s *Service) carriedContext(handoff contextOfHandoff) (string, error) {
	stretches, err := s.stretchesOfChat(handoff.session)
	if err != nil {
		return "", err
	}
	messages, err := s.carriedConversation(stretches, handoff.resumedHarnessSessionID, handoff.leaveOutEventID)
	if err != nil {
		return "", err
	}
	if len(messages) == 0 {
		return "", nil
	}
	brief, err := s.Store.GetSessionBriefView(handoff.session.SessionID)
	if err != nil {
		return "", err
	}
	return writeCarriedContext(handoff, brief.Brief, messages), nil
}

func writeCarriedContext(handoff contextOfHandoff, brief *msg.SessionBrief, messages []carriedMessage) string {
	var text strings.Builder
	fmt.Fprintf(&text, "# This chat before you took it over\n\nThis chat ran on %s", describeRunsOn(handoff.from))
	if handoff.fromWorkingDir != "" {
		fmt.Fprintf(&text, ", in the folder %s,", handoff.fromWorkingDir)
	}
	fmt.Fprintf(&text, " until %s, when it was handed off to you. The person sees one chat and writes as if you had been here all along, so take what follows as your own earlier work and carry on from it.\n\n", handoff.handedOffAt.UTC().Format(timeInCarriedContext))

	switch {
	case handoff.from.MachineID == handoff.to.MachineID:
		text.WriteString("You are on the same machine, and its files are as the chat left them, uncommitted changes included. Commands and background tasks the earlier agent had running have ended.\n\n")
	case handoff.toWorkingDir != "":
		fmt.Fprintf(&text, "You are on another machine now, %s, in the folder %s, which matches the one the chat worked in. Changes that were not committed and pushed from %s are not here, and this copy may be behind or on another branch: run `git fetch` and compare it with `origin` before you change anything.\n\n",
			handoff.to.MachineName, handoff.toWorkingDir, handoff.from.MachineName)
	default:
		fmt.Fprintf(&text, "You are on another machine now, %s. Files the chat worked on at %s are not here unless they were committed and pushed or this machine has its own copy, so look before you rely on one.\n\n",
			handoff.to.MachineName, handoff.from.MachineName)
	}
	if handoff.resumedHarnessSessionID != "" {
		text.WriteString("You ran this chat before, and your own transcript holds that part. What follows is what was said while you did not.\n\n")
	}
	if brief != nil && brief.OverallGoal != "" {
		fmt.Fprintf(&text, "What the chat is for: %s\n\n", brief.OverallGoal)
		if brief.CurrentStep != "" {
			fmt.Fprintf(&text, "Where it stands: %s\n\n", brief.CurrentStep)
		}
	}
	fmt.Fprintf(&text, "What was said, oldest first. Tool calls and what they returned are left out, so check the real state of a file or a service before you rely on it. `bridge-sessions show %s` prints more of the chat.\n", handoff.session.SessionID)
	for _, message := range messages {
		if message.messagesLeftOutBefore {
			text.WriteString("\n[Earlier messages are left out here for length.]\n")
		}
		sentAt := ""
		if !message.sentAt.IsZero() {
			sentAt = fmt.Sprintf(" at=%q", message.sentAt.UTC().Format(timeInCarriedContext))
		}
		fmt.Fprintf(&text, "\n<message from=%q%s>\n%s\n</message>\n", message.from, sentAt, message.text)
	}
	return strings.TrimSpace(text.String())
}

const timeInCarriedContext = "2006-01-02 15:04 MST"

// describeRunsOn names what a session runs on in words: Claude Code on
// laptop, with the model claude-opus-4-6.
func describeRunsOn(runsOn msg.SessionRunsOn) string {
	text := harnessLabel(runsOn.Harness)
	if runsOn.MachineName != "" {
		text += " on " + runsOn.MachineName
	}
	if runsOn.Model != "" {
		text += " with the model " + runsOn.Model
	}
	return text
}

// appendHandoffContext adds to the session's prompt what its chat said before
// its newest handoff. Unlike the host prompt, a text that cannot be read
// stops the start: an agent that knows nothing of the chat it answers in
// would do the wrong work and look right.
func (s *Service) appendHandoffContext(session *store.Session) error {
	text, err := s.handoffContextFor(session)
	if err != nil {
		return fmt.Errorf("read what the chat of session %s said before its handoff: %w", session.SessionID, err)
	}
	if text == "" {
		return nil
	}
	config, err := harnessconfig.Parse(session)
	if err != nil {
		return err
	}
	if err := addToInjectedPrompt(config, session.Harness, text); err != nil {
		return fmt.Errorf("session %s: %w", session.SessionID, err)
	}
	return harnessconfig.Replace(session, config)
}

// handoffContextFor is the text of the session's newest handoff. A fork that
// was never handed off copies its parent's conversation, whose prompt the
// harness does not copy with it, so it takes the text the parent had then.
func (s *Service) handoffContextFor(session *store.Session) (string, error) {
	seen := map[string]bool{}
	var before time.Time
	for !seen[session.SessionID] {
		seen[session.SessionID] = true
		handoffs, err := s.Store.SessionHandoffs(session.SessionID)
		if err != nil {
			return "", err
		}
		for _, handoff := range slices.Backward(handoffs) {
			if before.IsZero() || handoff.CreatedAt.Before(before) {
				return handoff.CarriedContext, nil
			}
		}
		if session.ForkedFromSessionID == "" {
			return "", nil
		}
		parent, err := s.Store.GetSession(session.ForkedFromSessionID)
		if errors.Is(err, sql.ErrNoRows) {
			return "", nil
		}
		if err != nil {
			return "", err
		}
		before, session = session.CreatedAt, parent
	}
	return "", nil
}

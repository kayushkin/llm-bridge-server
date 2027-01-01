package sessions

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/agents/models/oneshot"

	"github.com/kayushkin/llm-bridge-server/internal/config"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/projects"
	"github.com/kayushkin/llm-bridge-server/internal/textutil"
	"github.com/kayushkin/llm-bridge/msg"
)

// The session renamer gives a session whose name nobody chose a sidebar title:
// what the person wants from the chat, from their own messages and the goal
// its brief keeps. One routed one-shot call on the session_renamer.model_role
// role writes it. Until 2027-01-01 it titled the last turns of the
// conversation, so the title of a chat that leads others, whose turns are
// mostly other sessions' messages, followed whatever had been reported last.

const (
	// renameFirstAfter is how many user turns a session needs before its first
	// title. The check runs when a turn ends, so even the first turn hands the
	// namer the assistant's reply as well as the opening message.
	renameFirstAfter = 1
	// RenameEvery is how many user turns pass between looks at the title after
	// the first, each of which keeps it unless the person's aim has changed.
	// Until 2026-10-20 the count was of user_message rows, two per turn, so 10
	// there meant 5 turns.
	RenameEvery = 5
	// messagesReadForATitle is how far back a title call reads to find what
	// the person wrote, among reports and other sessions' messages.
	messagesReadForATitle = 80
	// personMessagesForATitle is how many of the person's messages it is
	// shown, besides the one the chat opened with.
	personMessagesForATitle = 10
	// Each is cut at so many characters.
	titleOpeningMessageMaximumRunes = 2000
	titleLaterMessageMaximumRunes   = 500
	// renamerSlotPrefix starts the id a title call reserves the target's
	// renamer slot under.
	renamerSlotPrefix = "rename-call-"
	// renamerTimeout bounds one title call, fallbacks included.
	renamerTimeout = 2 * time.Minute
	// renamerMaxTokens bounds the title call's answer.
	renamerMaxTokens = 256
	// MaxAutoRenameRunes caps the rune length of an auto-generated title.
	// Sized for the sidebar at 100% zoom (~18 average-width characters fit;
	// allow a few more to accommodate narrow letters before truncating).
	MaxAutoRenameRunes = 24
)

// renamerTitleSchema forces the title call's answer into two fields.
var renamerTitleSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "aim_changed": {"type": "boolean", "description": "whether the current title no longer names what the person wants from this chat"},
    "title": {"type": "string", "description": "the title; the current one again when aim_changed is false"}
  },
  "required": ["aim_changed", "title"],
  "additionalProperties": false
}`)

const renamerSystemPrompt = `You title one chat between a person and an AI agent for a narrow sidebar. The person reads the title to find the chat they started, so it names what they asked for in it, in words they would use: the thing and what is done to it ("auth bug fix", "garden plan"). It does not name the step the agent is on, a report that just came in, or the first words of a message.

Judge from the person's own messages and the chat's goal. A later message often steers the same work and leaves the aim as it was. aim_changed is true only when the person has moved the chat to something the current title no longer covers, or when the chat has no title yet; otherwise keep the title word for word.

Aim for about 18 characters, never more than 24. Prefer a short noun phrase to a sentence. No quotes, no "session" or "chat".`

// applyAutoRename stores the title a call settled on, if slot still holds the
// session's renamer slot, and tells connected clients when it changed. A slot
// the user cleared by renaming the session by hand leaves the name alone.
func (s *Service) applyAutoRename(target *store.Session, slot, title string) error {
	name := textutil.TruncateToRuneLimit(strings.TrimSpace(title), MaxAutoRenameRunes)
	if name == "" {
		return fmt.Errorf("the title is empty")
	}
	turnCount, err := s.Harness.SessionEvents().CountUserTurns(target.SessionID)
	if err != nil {
		return fmt.Errorf("count user turns: %w", err)
	}
	if err := s.Store.ApplyAutoRename(target.SessionID, slot, name, turnCount); err != nil {
		return fmt.Errorf("store the title: %w", err)
	}
	if name != target.DisplayName {
		s.broadcastDisplayNameChanged(target.SessionID, name)
	}
	return nil
}

// broadcastDisplayNameChanged emits a system event on the target session's
// SSE stream so connected clients can refresh their session list without
// waiting for the next turn or page reload. Best-effort; logs and continues
// on failure.
func (s *Service) broadcastDisplayNameChanged(bridgeID, displayName string) {
	ev := msg.Event{
		Type:            msg.EventSystem,
		BridgeSessionID: bridgeID,
		Timestamp:       time.Now(),
		System: &msg.SystemEvent{
			Subtype: "display_name_changed",
			Message: displayName,
		},
	}
	if _, err := s.Harness.BroadcastEvent(&ev); err != nil {
		log.Printf("[rename] %s: broadcast display_name_changed: %v", bridgeID, err)
	}
}

// maybeAutoRename inspects the target session and, when conditions are met,
// asks the renamer role for a sidebar title and stores it. OnTurnEnd calls it
// on its own goroutine after every turn, whatever path opened the turn — a
// send, an answer to a question, the session's first message. Until
// 2026-10-20 only the send handler called it, before the turn had run, so a
// session that got one message, or whose later messages were answers, kept
// its first-message name.
//
// Conditions to fire:
//   - session_renamer.model_role is set
//   - the purpose registry marks the session's purpose TitledFromTranscript
//     (chat and herald; not one-prompt runs like autoworker or delegate)
//   - display_name is autogenerated (user hasn't manually renamed)
//   - no title call is already in flight for this target
//   - first run: user turns >= renameFirstAfter
//   - subsequent runs: user turns - named_at_turn >= RenameEvery
func (s *Service) maybeAutoRename(bridgeID string) {
	modelRole := s.Settings.ModelRole(config.SettingSessionRenamerModelRole)
	if modelRole == "" {
		return
	}
	target, err := s.Store.GetSession(bridgeID)
	if err != nil {
		return
	}
	if !msg.PurposeTitledFromTranscript(target.Purpose) {
		return
	}

	autogen, namedAtTurn, inFlight, err := s.Store.RenamerState(bridgeID)
	if err != nil {
		log.Printf("[renamer] %s: state lookup: %v", bridgeID, err)
		return
	}
	if !autogen {
		return
	}
	if inFlight != "" {
		if s.renamerStillAlive(inFlight) {
			return
		}
		// A slot no call in this process holds was left by a call a restart
		// killed, or by a renamer session from before the one-shot renamer.
		if err := s.Store.ClearRenamerSlot(bridgeID); err != nil {
			log.Printf("[renamer] %s: clear stale slot: %v", bridgeID, err)
			return
		}
	}

	turnCount, err := s.Harness.SessionEvents().CountUserTurns(bridgeID)
	if err != nil {
		log.Printf("[renamer] %s: count user turns: %v", bridgeID, err)
		return
	}
	threshold := RenameEvery
	if namedAtTurn == 0 {
		threshold = renameFirstAfter
	}
	if turnCount-namedAtTurn < threshold {
		return
	}

	evidence, err := s.titleEvidenceOf(target, namedAtTurn > 0)
	if err != nil {
		log.Printf("[renamer] %s: %v", bridgeID, err)
		return
	}
	if evidence.opening == "" && len(evidence.later) == 0 {
		return
	}
	if err := s.TitleSession(target, evidence, modelRole); err != nil {
		log.Printf("[renamer] %s: %v", bridgeID, err)
	}
}

// renamerStillAlive reports whether a title call in this process holds the
// slot.
func (s *Service) renamerStillAlive(slot string) bool {
	_, running := s.RenamesInFlight.Load(slot)
	return running
}

// TitleEvidence is what a title is written from.
type TitleEvidence struct {
	// titled says the chat's name is one a title call wrote, not the first
	// words of its first message.
	titled bool
	// goal is the chat's goal as its brief keeps it, "" before there is one.
	goal string
	// opening is the message the chat began with, and openedByASession says
	// another session's agent wrote it.
	opening          string
	openedByASession bool
	// later is the newest messages the person wrote after it, oldest first.
	later []string
	// reply is the chat's first answer, given only while there is no goal: an
	// opening such as "look at this" says little by itself.
	reply string
}

// titleEvidenceOf reads what a title of the session is written from.
func (s *Service) titleEvidenceOf(target *store.Session, titled bool) (TitleEvidence, error) {
	evidence := TitleEvidence{titled: titled}
	brief, err := s.Store.GetSessionBriefView(target.SessionID)
	if err != nil {
		return evidence, fmt.Errorf("read the brief: %w", err)
	}
	if brief.Brief != nil {
		evidence.goal = brief.Brief.OverallGoal
	}
	events := s.Harness.SessionEvents()
	if evidence.opening, err = events.FirstUserMessage(target.SessionID); err != nil {
		return evidence, fmt.Errorf("read the first message: %w", err)
	}
	messages, err := events.NewestUserMessagesOfSession(target.SessionID, 0, messagesReadForATitle)
	if err != nil {
		return evidence, fmt.Errorf("read the messages: %w", err)
	}
	for _, message := range messages {
		text := firstMessageText(SendMessageRequest{Message: message.Text, Blocks: message.Blocks})
		if text == evidence.opening {
			evidence.openedByASession = message.SenderSessionID != ""
			continue
		}
		if message.SenderSessionID == "" && strings.TrimSpace(text) != "" && !projects.LooksWrittenByAProgram(text) {
			evidence.later = append(evidence.later, text)
		}
	}
	evidence.later = evidence.later[max(0, len(evidence.later)-personMessagesForATitle):]
	if evidence.goal == "" {
		turns, err := s.Harness.RecentTurnTexts(target.SessionID, 1)
		if err != nil {
			return evidence, fmt.Errorf("read the reply: %w", err)
		}
		if len(turns) > 0 {
			evidence.reply = turns[0].Assistant
		}
	}
	return evidence, nil
}

// TitleSession reserves the target's renamer slot, asks modelRole for a
// title, and stores it. Losing the slot to another call is not an error.
func (s *Service) TitleSession(target *store.Session, evidence TitleEvidence, modelRole string) error {
	slot := renamerSlotPrefix + generateBridgeID()
	reserved, err := s.Store.ReserveRenamerSlot(target.SessionID, slot)
	if err != nil {
		return fmt.Errorf("reserve slot: %w", err)
	}
	if !reserved {
		return nil
	}
	s.RenamesInFlight.Store(slot, true)
	defer s.RenamesInFlight.Delete(slot)

	ctx, cancel := context.WithTimeout(context.Background(), renamerTimeout)
	defer cancel()
	reply, err := s.OneShotRouter().RunRole(ctx, msg.OneShotRequest{
		Prompt:       titlePrompt(target.DisplayName, evidence),
		SystemPrompt: renamerSystemPrompt,
		ModelRole:    modelRole,
		Caller:       oneshot.OneShotCallerSessionRenamer,
		Schema:       renamerTitleSchema,
		MaxTokens:    renamerMaxTokens,
	})
	if err == nil && len(reply.Parsed) == 0 {
		err = fmt.Errorf("%s answered with no title (stop reason %q)", reply.Model, reply.StopReason)
	}
	var answer struct {
		AimChanged bool   `json:"aim_changed"`
		Title      string `json:"title"`
	}
	if err == nil {
		err = json.Unmarshal(reply.Parsed, &answer)
	}
	title := answer.Title
	if evidence.titled && !answer.AimChanged {
		title = target.DisplayName
	}
	if err == nil {
		err = s.applyAutoRename(target, slot, title)
	}
	if err != nil {
		if clearErr := s.Store.ClearRenamerSlot(target.SessionID); clearErr != nil {
			log.Printf("[renamer] %s: clear slot after a failed title: %v", target.SessionID, clearErr)
		}
		return fmt.Errorf("title: %w", err)
	}
	log.Printf("[renamer] %s: %s on %s titled it, changed=%t", target.SessionID, reply.Model, reply.InstanceID, title != target.DisplayName)
	return nil
}

// titlePrompt lays out what the title is written from.
func titlePrompt(currentTitle string, evidence TitleEvidence) string {
	var b strings.Builder
	if evidence.titled {
		fmt.Fprintf(&b, "Current title: %q\n", currentTitle)
	} else {
		b.WriteString("The chat has no title yet.\n")
	}
	if evidence.goal != "" {
		fmt.Fprintf(&b, "Goal: %s\n", evidence.goal)
	}
	opener := "The person's first message"
	if evidence.openedByASession {
		opener = "The first message, which another chat's agent wrote to start this one"
	}
	if evidence.opening != "" {
		fmt.Fprintf(&b, "\n%s:\n---\n%s\n---\n", opener, textutil.TruncateToRuneLimit(evidence.opening, titleOpeningMessageMaximumRunes))
	}
	if len(evidence.later) > 0 {
		b.WriteString("\nWhat the person wrote since, oldest first:\n")
		for _, message := range evidence.later {
			fmt.Fprintf(&b, "---\n%s\n", textutil.TruncateToRuneLimit(message, titleLaterMessageMaximumRunes))
		}
		b.WriteString("---\n")
	}
	if evidence.reply != "" {
		fmt.Fprintf(&b, "\nThe agent's reply:\n---\n%s\n---\n", evidence.reply)
	}
	return b.String()
}

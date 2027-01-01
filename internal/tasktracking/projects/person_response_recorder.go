package projects

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/kayushkin/llm-bridge/msg"
)

// The recorder reads the session log's user messages in event order, from
// the first event ever recorded, and keeps each one a person wrote in a chat
// of their own. One cursor serves history and new messages alike: a pass
// reads on from where the last one stopped, so the first passes after this
// store opens read the whole log, and later ones only what is new.

// Which user messages are a person's own words, as measured on the session
// log in December 2026:
//   - The session must be a chat a person talks in: a top-level session (no
//     manager, not a harness's subagent) whose purpose and origin say a
//     person's words reach it (msg.SessionCarriesAPersonsOwnWords). Bot
//     account chats, the orchestrator's home chat and delegates are not.
//   - A harness's echo of a message the bridge recorded is left out; the
//     bridge's own copy is kept.
//   - A message a session's agent wrote, which the server stamped with that
//     session, is nobody's own words, though it names the principal the
//     session acts as. Messages from before 2027-01-01 carry no such stamp;
//     the ones found since are marked (person_response_session_written.go).
//   - Any other message the server stamped with a sender is that person's.
//   - A message with no sender is a program's when its text shows it (a tag
//     the server writes, a chat link's delivery, a goal run); otherwise it is
//     the session's principal's from before the server stamped senders, or
//     in a chat whose purpose receives a person's words unstamped (voice,
//     msg.PurposePersonsWordsArriveUnstamped). After that, in a typed chat, a
//     message with no sender is a program's: of 177 such messages read, all
//     were deliveries, prompts other agents wrote, or reports.

// programWrittenMessageOpenings are the ways a message this server or its
// agents write opens, read off the session log: a tag the server writes
// (<bridge-report …>, [llm-bridge] …), a chat link's delivery of what someone
// wrote on another platform, and the server's own notes. A message a person
// typed never opened with any of them.
var programWrittenMessageOpenings = []*regexp.Regexp{
	regexp.MustCompile(`^\s*<[a-z][a-z0-9_-]*[ >]`),
	regexp.MustCompile(`^\s*\[[a-z][a-z -]*\] `),
	regexp.MustCompile(`^[^\n]{1,160}? wrote to you on [A-Z][A-Za-z]*[,:]`),
	regexp.MustCompile(`^(Autonomous sweep\.|This session was started from a |This session is being continued from a previous conversation|Chat link chat_link_|Goal run goal_run_|This is a goal run \(goal_run_|The operator pressed (this|the) button)`),
}

// LooksWrittenByAProgram says a message's text opens the way a program's does.
func LooksWrittenByAProgram(text string) bool {
	for _, opening := range programWrittenMessageOpenings {
		if opening.MatchString(text) {
			return true
		}
	}
	return false
}

// skippedWrittenByAnotherSession is why a message a session's agent wrote is
// not kept as a person's.
const skippedWrittenByAnotherSession = "written by another session"

// personMessageJudgement is whether one user message is a person's, and whose.
type personMessageJudgement struct {
	// Skipped says why the message is not kept; "" when it is.
	Skipped           string
	SenderPrincipalID string
	SenderBasis       string
}

// judgePersonMessage decides one message. firstSenderStampedEventID is the
// first stamped message the recorder has met, 0 before it meets one;
// ownerOfUnownedHistory is who wrote a person's message in a chat that runs as
// no principal, "" to leave such messages out.
func judgePersonMessage(message BridgeUserMessage, session BridgeSession, firstSenderStampedEventID int64, ownerOfUnownedHistory string) personMessageJudgement {
	switch {
	case session.Type != bridgeSessionTypeInteractive || !msg.SessionCarriesAPersonsOwnWords(session.Purpose, session.Origin):
		return personMessageJudgement{Skipped: "not a chat a person talks in"}
	case session.ManagerSessionID != "" || session.ControlledBy == msg.ControlledByHarness:
		return personMessageJudgement{Skipped: "a session another session runs"}
	case message.EchoSource != "":
		return personMessageJudgement{Skipped: "a harness's echo of a message"}
	case strings.TrimSpace(message.Text) == "":
		return personMessageJudgement{Skipped: "empty"}
	case message.SenderSessionID != "":
		return personMessageJudgement{Skipped: skippedWrittenByAnotherSession}
	case message.SenderPrincipalID != "":
		return personMessageJudgement{SenderPrincipalID: message.SenderPrincipalID, SenderBasis: PersonResponseSenderRecorded}
	case LooksWrittenByAProgram(message.Text):
		return personMessageJudgement{Skipped: "written by a program"}
	case firstSenderStampedEventID > 0 && message.EventID > firstSenderStampedEventID && !msg.PurposePersonsWordsArriveUnstamped(session.Purpose):
		return personMessageJudgement{Skipped: "no sender, after the server began stamping senders"}
	}
	sender := session.PrincipalID
	if sender == "" {
		sender = ownerOfUnownedHistory
	}
	if sender == "" {
		return personMessageJudgement{Skipped: "no sender, in a chat that runs as no principal"}
	}
	return personMessageJudgement{SenderPrincipalID: sender, SenderBasis: PersonResponseSenderInferred}
}

// How far a pass reads, and what it waits for, as main sets them: 20 reads of
// 100,000 event ids, so the first four passes read the whole history (7.8
// million events in December 2026, about 20 a minute) and each later pass
// reads what came since the last; and 30 seconds, far longer than a write of
// the session log takes to commit.
const (
	PersonResponseEventIDsPerRead = 100_000
	PersonResponseReadsPerPass    = 20
	PersonResponseSettleTime      = 30 * time.Second
)

// PersonResponseRecorder runs recording passes.
type PersonResponseRecorder struct {
	Store  *Store
	Owners *Owners
	// OwnerOfUnownedHistory is read before each pass: the principal taken to
	// have written a person's message in a chat that runs as no principal,
	// as every chat here did before sessions carried one. "" leaves those
	// messages out.
	OwnerOfUnownedHistory func() string
	// EventIDsPerRead is how many event ids one read of the session log
	// spans; ReadsPerPass is how many reads one pass makes at most.
	EventIDsPerRead int64
	ReadsPerPass    int
	// SettleTime is how old an event must be before a pass reads it, so a
	// write still in flight cannot land below where the pass has read to.
	SettleTime time.Duration

	running sync.Mutex
}

// PersonResponseRecorderReport is what one pass did.
type PersonResponseRecorderReport struct {
	ReadFromEventID    int64 `json:"read_from_event_id"`
	ReadThroughEventID int64 `json:"read_through_event_id"`
	// NewestEventID is the newest event the pass could read; the pass
	// caught up when it read through it.
	NewestEventID int64          `json:"newest_event_id"`
	CaughtUp      bool           `json:"caught_up"`
	UserMessages  int            `json:"user_messages"`
	Recorded      int            `json:"recorded"`
	Skipped       map[string]int `json:"skipped"`
}

// Run reads on from where the last pass stopped.
func (recorder *PersonResponseRecorder) Run(ctx context.Context) (PersonResponseRecorderReport, error) {
	if !recorder.running.TryLock() {
		return PersonResponseRecorderReport{}, fmt.Errorf("%w: a recording pass is already running", ErrConflict)
	}
	defer recorder.running.Unlock()
	bridge, err := recorder.Owners.bridge("the session log")
	if err != nil {
		return PersonResponseRecorderReport{}, err
	}
	position, err := recorder.Store.PersonResponseReaderPositionNow()
	if err != nil {
		return PersonResponseRecorderReport{}, err
	}
	report := PersonResponseRecorderReport{ReadFromEventID: position.ReadThroughEventID, ReadThroughEventID: position.ReadThroughEventID, Skipped: map[string]int{}}
	newest, err := bridge.NewestEventIDRecordedBefore(ctx, recorder.Owners.now().Add(-recorder.SettleTime))
	if err := askOwner("llm-bridge-server, the session log", err); err != nil {
		return report, err
	}
	report.NewestEventID = newest
	owner := recorder.OwnerOfUnownedHistory()
	sessions := map[string]sessionOfAPass{}
	for reads := 0; reads < recorder.ReadsPerPass && position.ReadThroughEventID < newest; reads++ {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		through := min(position.ReadThroughEventID+recorder.EventIDsPerRead, newest)
		messages, err := bridge.UserMessagesInEventRange(ctx, position.ReadThroughEventID, through)
		if err := askOwner("llm-bridge-server, the session log", err); err != nil {
			return report, err
		}
		report.UserMessages += len(messages)
		responses, fromSessions, err := recorder.personResponsesAmong(ctx, bridge, messages, &position, sessions, owner, report.Skipped)
		if err != nil {
			return report, err
		}
		position.ReadThroughEventID = through
		written, err := recorder.Store.RecordPersonResponses(responses, fromSessions, position)
		if err != nil {
			return report, err
		}
		report.Recorded += written
		report.ReadThroughEventID = through
	}
	report.CaughtUp = report.ReadThroughEventID >= newest
	return report, nil
}

// personResponsesAmong keeps the messages among these that a person wrote in
// a chat of their own, counting each one it leaves out in skipped by why, and
// those one session's agent wrote into another's chat, which say who runs whom
// (session_teams.go). It moves position's first stamped event on when it meets
// the first stamped message.
func (recorder *PersonResponseRecorder) personResponsesAmong(ctx context.Context, bridge Bridge, messages []BridgeUserMessage, position *PersonResponseReaderPosition,
	sessions map[string]sessionOfAPass, owner string, skipped map[string]int,
) ([]PersonResponse, []sessionToSessionMessage, error) {
	var responses []PersonResponse
	var fromSessions []sessionToSessionMessage
	for _, message := range messages {
		if message.SenderPrincipalID != "" && position.FirstSenderStampedEventID == 0 {
			position.FirstSenderStampedEventID = message.EventID
		}
		session, err := recorder.session(ctx, bridge, sessions, message.SessionID)
		if err != nil {
			return nil, nil, err
		}
		if !session.found {
			skipped["the session is gone"]++
			continue
		}
		judgement := judgePersonMessage(message, session.record, position.FirstSenderStampedEventID, owner)
		if judgement.Skipped != "" {
			skipped[judgement.Skipped]++
			if judgement.Skipped != skippedWrittenByAnotherSession || message.SenderSessionID == message.SessionID {
				continue
			}
		}
		answeringFrom, err := bridge.PreviousUserMessageEventID(ctx, message.SessionID, message.EventID)
		if err := askOwner("llm-bridge-server, the session log", err); err != nil {
			return nil, nil, err
		}
		if judgement.Skipped != "" {
			fromSessions = append(fromSessions, newSessionToSessionMessage(message.SessionID, message.SenderSessionID, message.Text,
				message.EventID, message.RecordedAt.Unix(), answeringFrom == 0))
			continue
		}
		kind := PersonResponseSummaryPending
		if answeringFrom == 0 {
			kind = PersonResponseSummaryOpening
		}
		responses = append(responses, PersonResponse{SessionID: message.SessionID, EventID: message.EventID, SenderPrincipalID: judgement.SenderPrincipalID,
			SenderBasis: judgement.SenderBasis, SentAt: message.RecordedAt.Unix(), Text: message.Text, AnsweringFromEventID: answeringFrom, SummaryKind: kind})
	}
	return responses, fromSessions, nil
}

// sessionOfAPass is a session's record as one pass read it; found is false for
// a session the bridge no longer has.
type sessionOfAPass struct {
	record BridgeSession
	found  bool
}

// session is a session's record, read once a pass.
func (recorder *PersonResponseRecorder) session(ctx context.Context, bridge Bridge, sessions map[string]sessionOfAPass, sessionID string) (sessionOfAPass, error) {
	if session, read := sessions[sessionID]; read {
		return session, nil
	}
	record, err := bridge.Session(ctx, sessionID)
	if errors.Is(err, ErrNotFound) {
		sessions[sessionID] = sessionOfAPass{}
		return sessionOfAPass{}, nil
	}
	if err := askOwner("llm-bridge-server, session "+sessionID, err); err != nil {
		return sessionOfAPass{}, err
	}
	session := sessionOfAPass{record: record, found: true}
	sessions[sessionID] = session
	return session, nil
}

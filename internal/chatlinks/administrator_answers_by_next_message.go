package chatlinks

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"math"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

// An administrator may also answer a question by sending their next message
// in the DM it arrived in, without the platform's reply. No model reads that
// message, and no wording decides it: an answer can grant access, and the
// words of the question were written by a model the chat's person talks to.
// A message that replies to nothing is the answer to a question only when
// every one of these holds:
//
//   - its sender is an administrator, read by id as for a reply
//     (administratorWhoSent);
//   - it has words;
//   - the message just before it in the DM is the one that asked, so nothing
//     either side said stands between them;
//   - that question is the only one waiting on the link;
//   - the question's message had reached the DM before this one was sent,
//     and no more than nextMessageAnswersWithin before;
//   - no conversation was under way in the DM when the question arrived
//     (conversationUnderWayOnLink).
//
// The question's message says which way to answer, by the same reads
// (howToAnswerInTheAdministratorsOwnChat), so it promises a plain message
// only when one would be taken. A message that fails a rule goes into the
// DM's own session like any other; when it came just after a message of ours
// that invites an answer, the administrator is told once why it was not
// taken and how to answer.

const (
	// nextMessageAnswersWithin is how long after a question's message reached
	// the DM a message that replies to nothing still answers it. Past it, the
	// administrator's next message there is as likely about something else.
	nextMessageAnswersWithin = 24 * time.Hour
	// nextMessageAnswersWithinInWords is nextMessageAnswersWithin as the
	// question's message says it.
	nextMessageAnswersWithinInWords = "a day"
	// conversationQuietBeforeANextMessageAnswers is how long a link's own
	// conversation must have been still before a question arrived for a
	// message that replies to nothing to count as its answer. Inside it, the
	// administrator's next message is as likely the next line of that
	// conversation, sent before they read the question.
	conversationQuietBeforeANextMessageAnswers = 10 * time.Minute
	// administratorMessageNotTakenDeliveryIDPrefix opens the delivery id of
	// the line that tells the administrator a message was not taken as an
	// answer. The id of the message's own chat link message follows it, so a
	// message is judged and told about once.
	administratorMessageNotTakenDeliveryIDPrefix = "administrator-message-not-taken-"
)

// partOfAskingAndAnswering reports whether a link's message belongs to the
// asking and answering of questions, and so is not part of the link's own
// conversation with its session.
func partOfAskingAndAnswering(message store.ChatLinkMessage) bool {
	for _, prefix := range []string{administratorQuestionDeliveryIDPrefix, administratorAnswerDeliveryIDPrefix,
		administratorAnswerReceiptDeliveryIDPrefix, administratorMessageNotTakenDeliveryIDPrefix} {
		if strings.HasPrefix(message.DeliveryID, prefix) {
			return true
		}
	}
	return false
}

// invitesAnAnswer reports whether a link's message is one of ours after which
// the administrator's next message may be meant as an answer: it asked a
// question, or said what became of an answer. The line that says a message
// was not taken is not one: whoever reads it has just been told to use the
// platform's reply.
func invitesAnAnswer(message store.ChatLinkMessage) bool {
	return message.Direction == msg.ChatLinkOutbound &&
		(strings.HasPrefix(message.DeliveryID, administratorQuestionDeliveryIDPrefix) ||
			strings.HasPrefix(message.DeliveryID, administratorAnswerReceiptDeliveryIDPrefix))
}

// questionWaitingOnLink is an open question and the message that carried it
// to the administrator on one link.
type questionWaitingOnLink struct {
	question store.Signal
	message  store.ChatLinkMessage
}

// questionsWaitingOnLink answers the open questions account chats asked whose
// message to the administrator is on this link, sent or about to be, oldest
// first.
func (s *Service) questionsWaitingOnLink(linkID string) ([]questionWaitingOnLink, error) {
	open, err := s.Store.ListSignals(store.SignalFilter{State: msg.SignalStateOpen, Kind: msg.SignalKindQuestion, Source: msg.SignalSourceAccountChat})
	if err != nil {
		return nil, err
	}
	var waiting []questionWaitingOnLink
	// ListSignals answers newest first.
	for index := len(open) - 1; index >= 0; index-- {
		messages, err := s.Store.ChatLinkMessagesOfDelivery(administratorQuestionDeliveryID(open[index].ID))
		if err != nil {
			return nil, err
		}
		for _, message := range messages {
			if message.LinkID == linkID && message.Direction == msg.ChatLinkOutbound && message.State != msg.ChatLinkMessageFailed {
				waiting = append(waiting, questionWaitingOnLink{question: open[index], message: message})
			}
		}
	}
	return waiting, nil
}

// conversationUnderWayOnLink reports whether a link's own conversation was
// under way at a moment: a message either way in the
// conversationQuietBeforeANextMessageAnswers before it, or a message still
// waiting for the link's session or inside it. The messages that ask and
// answer questions are not conversation. olderThanMessageID, when set, keeps
// the read to the messages before that one.
func (s *Service) conversationUnderWayOnLink(linkID string, at time.Time, olderThanMessageID string) (bool, error) {
	newestRowID := int64(math.MaxInt64)
	if olderThanMessageID != "" {
		rowID, ok := store.ChatLinkMessageRowID(olderThanMessageID)
		if !ok {
			return false, fmt.Errorf("%q is not a chat link message id", olderThanMessageID)
		}
		newestRowID = rowID
	}
	conversation := func(messages []store.ChatLinkMessage) bool {
		for _, message := range messages {
			if rowID, ok := store.ChatLinkMessageRowID(message.ID); ok && rowID < newestRowID && !partOfAskingAndAnswering(message) {
				return true
			}
		}
		return false
	}
	recent, err := s.Store.ChatLinkMessagesCreatedSince(linkID, at.Add(-conversationQuietBeforeANextMessageAnswers))
	if err != nil {
		return false, err
	}
	if conversation(recent) {
		return true, nil
	}
	for _, state := range []msg.ChatLinkMessageState{msg.ChatLinkMessagePending, msg.ChatLinkMessageInSession} {
		unsettled, err := s.Store.ChatLinkMessagesGoingIntoSessionInState(linkID, state)
		if err != nil {
			return false, err
		}
		if conversation(unsettled) {
			return true, nil
		}
	}
	return false, nil
}

// howToAnswerInTheAdministratorsOwnChat is the sentences of a question's
// message that say how to answer it, written for the state of the
// administrator's link as the question is asked. They promise a plain message
// only when one would be taken; when the link cannot be read they name the
// platform's reply, which is read by ids alone.
func (s *Service) howToAnswerInTheAdministratorsOwnChat(profile store.AccountChatProfile) string {
	const pagesOnly = "Answer on that chat's page or on the signals page."
	const pagesToo = "That chat's page and the signals page take an answer too."
	link, err := s.Store.GetChatLink(profile.OperatorSessionID, profile.OperatorLinkID)
	if err != nil {
		log.Printf("[account-chat] ERROR: read the administrator's link %s to say how to answer on it: %v", profile.OperatorLinkID, err)
		return pagesOnly
	}
	if chatLinkIdentityKinds[link.Platform] == "" {
		// Nobody's account on this platform can be read as an administrator's.
		return pagesOnly
	}
	byReplyOnly := func(why string) string {
		return fmt.Sprintf("To answer here, use Reply on this message: %s, so a message that replies to nothing is not taken as an answer. %s", why, pagesToo)
	}
	waiting, err := s.questionsWaitingOnLink(link.ID)
	if err != nil {
		log.Printf("[account-chat] ERROR: %s: read the questions waiting on it: %v", link.ID, err)
		return "To answer here, use Reply on this message. " + pagesToo
	}
	switch len(waiting) {
	case 0:
	case 1:
		return byReplyOnly("another question is waiting here")
	default:
		return byReplyOnly(fmt.Sprintf("%d other questions are waiting here", len(waiting)))
	}
	underWay, err := s.conversationUnderWayOnLink(link.ID, s.ChatLinks.Now(), "")
	if err != nil {
		log.Printf("[account-chat] ERROR: %s: read whether a conversation is under way on it: %v", link.ID, err)
		return "To answer here, use Reply on this message. " + pagesToo
	}
	if underWay {
		return byReplyOnly("we were just talking here")
	}
	return fmt.Sprintf("To answer here, send your answer as your next message within %s, or use Reply on this message at any time. %s", nextMessageAnswersWithinInWords, pagesToo)
}

// takeAdministratorAnswerByNextMessage judges a pending message that replies
// to nothing: it is the answer to a question when the rules at the head of
// this file all hold, and is then given to the account chat that asked
// (passOnAdministratorAnswer). Otherwise it is left pending for the link's
// own session; when an administrator sent it just after a message of ours
// that invites an answer and a question waits, they are told once why it was
// not taken. An error means it could not be judged yet, and the sweep then
// delivers nothing on the link.
func (s *Service) takeAdministratorAnswerByNextMessage(ctx context.Context, link store.ChatLink, message store.ChatLinkMessage) error {
	before, found, err := s.Store.ChatLinkMessageBefore(link.ID, message.ID)
	if err != nil {
		return fmt.Errorf("read the message before it: %w", err)
	}
	if !found || !invitesAnAnswer(before) {
		// Most messages on most links stop here, before anyone's sender is read.
		return nil
	}
	// A message already told about was judged: it stays what it was called
	// then, however the questions have changed while it waited.
	told, err := s.Store.ChatLinkMessagesOfDelivery(administratorMessageNotTakenDeliveryIDPrefix + message.ID)
	if err != nil {
		return fmt.Errorf("read what was said about it: %w", err)
	}
	if len(told) > 0 {
		return nil
	}
	administratorID, administratorName, isAdministrator, err := s.administratorWhoSent(ctx, link, message)
	if err != nil {
		return err
	}
	if !isAdministrator {
		return nil
	}
	answer := strings.TrimSpace(message.Body)
	askedSignalID, beforeAsked := questionOfAdministratorQuestionDelivery(before.DeliveryID)
	if beforeAsked && answer != "" {
		// An earlier pass that kept this very answer and stopped before it
		// marked the message taken finds the question closed with it.
		asked, err := s.Store.GetSignal(askedSignalID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("read question %s: %w", askedSignalID, err)
		}
		if err == nil && asked.State == msg.SignalStateAnswered && asked.Answer != nil && asked.Answer.Text == answer {
			return s.passOnAdministratorAnswer(ctx, link, message, administratorID, administratorName, askedSignalID)
		}
	}
	waiting, err := s.questionsWaitingOnLink(link.ID)
	if err != nil {
		return fmt.Errorf("read the questions waiting on the link: %w", err)
	}
	if len(waiting) == 0 {
		return nil
	}
	whyNot, err := s.whyTheNextMessageIsNoAnswer(link, message, before, waiting)
	if err != nil {
		return err
	}
	if whyNot == "" {
		return s.passOnAdministratorAnswer(ctx, link, message, administratorID, administratorName, waiting[0].question.ID)
	}
	titles := make([]string, len(waiting))
	for index := range waiting {
		titles[index] = "**" + waiting[index].question.Title + "**"
	}
	if _, err := s.Store.AddOutboundChatLinkMessage(link.ID, administratorMessageNotTakenDeliveryIDPrefix+message.ID, fmt.Sprintf(
		"I did not take that as an answer: %s. It went to this chat as an ordinary message. To answer a question, use Reply on the message that asked it. Waiting: %s",
		whyNot, strings.Join(titles, " · ")), msg.ChatLinkMessagePending, "", s.ChatLinks.Now()); err != nil {
		// Unsaid, the message would be judged again on every sweep, and
		// could be taken later by rules that did not hold when it arrived.
		return fmt.Errorf("queue the line that says it was not taken: %w", err)
	}
	log.Printf("[account-chat] %s: %s from %s replies to nothing and was not taken as an answer (%s); %d questions wait on the link",
		link.ID, message.ID, administratorID, whyNot, len(waiting))
	s.ChatLinks.wake()
	return nil
}

// whyTheNextMessageIsNoAnswer answers why an administrator's message that
// replies to nothing, kept just after before, does not answer a question
// waiting on its link, in words the administrator is told; empty when it
// answers the one that waits.
func (s *Service) whyTheNextMessageIsNoAnswer(link store.ChatLink, message, before store.ChatLinkMessage, waiting []questionWaitingOnLink) (string, error) {
	switch {
	case len(waiting) > 1:
		return fmt.Sprintf("%d questions are waiting here, and a message that replies to nothing names none of them", len(waiting)), nil
	case waiting[0].message.ID != before.ID:
		return "it did not come right after the question", nil
	case strings.TrimSpace(message.Body) == "":
		return "it had no words", nil
	case before.State != msg.ChatLinkMessageDelivered || message.CreatedAt.Before(before.UpdatedAt):
		return "you sent it before the question reached you", nil
	case s.ChatLinks.Now().Sub(before.UpdatedAt) > nextMessageAnswersWithin:
		return fmt.Sprintf("the question reached you more than %s ago", nextMessageAnswersWithinInWords), nil
	}
	underWay, err := s.conversationUnderWayOnLink(link.ID, before.CreatedAt, before.ID)
	if err != nil {
		return "", fmt.Errorf("read whether a conversation was under way before %s: %w", before.ID, err)
	}
	if underWay {
		return "we were talking here when the question arrived", nil
	}
	return "", nil
}

package chatlinks

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"strings"

	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

// A question an account chat asks its administrator reaches them as a message
// in their own DM with the bot (queueAdministratorQuestionMessage). The
// administrator answers it there by replying to that message, with the
// platform's reply, and that reply is read here: it never goes into the
// session the DM is linked to, whose agent did not ask and could not pass it
// on. It takes the same path as an answer given on the bridge's pages
// (answerQuestionAsAdministrator).
//
// What makes a message an answer is three ids, and no wording:
//
//   - it was sent as a reply to a message we sent on the same link;
//   - that message's delivery id names a question (administratorQuestionDeliveryID);
//   - people-store says the platform account that sent it belongs to a
//     principal, and principal-store marks that principal an administrator.
//
// A reply that fails any of these is an ordinary message to the DM's own
// session and is delivered there like any other.
//
// A message that replies to nothing may be an answer too, by stricter rules
// of its own: administrator_answers_by_next_message.go. This file holds the
// sweep's step that judges both (takeAdministratorAnswers), and what happens
// to a message once it is known to be an answer (passOnAdministratorAnswer).

// administratorQuestionDeliveryIDPrefix opens the delivery id of the message
// that carries a question to the administrator; the question's signal id
// follows it.
const administratorQuestionDeliveryIDPrefix = "administrator-question-"

// administratorAnswerDeliveryIDPrefix opens the delivery id of a message of
// the administrator's that was taken as an answer; the question's signal id
// follows it.
const administratorAnswerDeliveryIDPrefix = "administrator-answer-"

// administratorAnswerReceiptDeliveryIDPrefix opens the delivery id of the
// message that tells the administrator what became of a message taken as an
// answer; the id of that message's own chat link message follows it, so each
// is told once. Its value says "reply" from when only a reply could answer.
const administratorAnswerReceiptDeliveryIDPrefix = "administrator-reply-receipt-"

// administratorAnswerAttemptsMaximum is how many sweeps try to keep an answer
// that cannot be kept before its message is failed and the administrator is
// told. A message that waits holds every later message on its link, so it
// cannot wait for good.
const administratorAnswerAttemptsMaximum = 6

// administratorQuestionDeliveryID answers the delivery id of the message that
// carries a question to the administrator.
func administratorQuestionDeliveryID(signalID string) string {
	return administratorQuestionDeliveryIDPrefix + signalID
}

// questionOfAdministratorQuestionDelivery answers the signal id of the
// question a delivery id names, and false for any other delivery.
func questionOfAdministratorQuestionDelivery(deliveryID string) (string, bool) {
	signalID, isQuestion := strings.CutPrefix(deliveryID, administratorQuestionDeliveryIDPrefix)
	return signalID, isQuestion && signalID != ""
}

// takeAdministratorAnswers takes each pending message on a link that an
// administrator sent in answer to a question an account chat asked, gives it
// to that chat, and tells the administrator what became of it. Messages are
// judged in the order they arrived: one sent as a reply by
// takeAdministratorAnswerByReply, one that replies to nothing by
// takeAdministratorAnswerByNextMessage. An error means a message could not be
// judged yet: the sweep delivers nothing on the link until the next pass, so
// an answer is never handed to the DM's own session by a failed read.
func (s *Service) takeAdministratorAnswers(ctx context.Context, link store.ChatLink) error {
	pending, err := s.Store.PendingInboundChatLinkMessages(link.ID)
	if err != nil {
		return fmt.Errorf("read the pending messages: %w", err)
	}
	for _, message := range pending {
		if message.RepliesToPlatformMessageID != "" {
			err = s.takeAdministratorAnswerByReply(ctx, link, message)
		} else {
			err = s.takeAdministratorAnswerByNextMessage(ctx, link, message.Message)
		}
		if err != nil {
			return fmt.Errorf("%s: %w", message.Message.ID, err)
		}
	}
	return nil
}

// takeAdministratorAnswerByReply judges a pending message sent as a reply: it
// is an answer when the three ids at the head of this file say so, and is
// then given to the account chat that asked.
func (s *Service) takeAdministratorAnswerByReply(ctx context.Context, link store.ChatLink, reply store.PendingInboundChatLinkMessage) error {
	repliedTo, found, err := s.Store.OutboundChatLinkMessageSentAs(link.ID, reply.RepliesToPlatformMessageID)
	if err != nil {
		return fmt.Errorf("read the message it replies to: %w", err)
	}
	if !found {
		return nil
	}
	signalID, isQuestion := questionOfAdministratorQuestionDelivery(repliedTo.DeliveryID)
	if !isQuestion {
		return nil
	}
	administratorID, administratorName, isAdministrator, err := s.administratorWhoSent(ctx, link, reply.Message)
	if err != nil {
		return err
	}
	if !isAdministrator {
		// Left pending, as an ordinary message. Nothing is logged: every
		// sweep reads it again until the link's session is free to take it,
		// and the sender on its row says why it was no answer.
		return nil
	}
	return s.passOnAdministratorAnswer(ctx, link, reply.Message, administratorID, administratorName, signalID)
}

// passOnAdministratorAnswer gives a pending message, known to be an
// administrator's answer to the question signalID names, to the account chat
// that asked, marks it taken so it never goes into the link's own session,
// and tells the administrator what became of it. An answer that cannot be
// kept yet is an error, a few sweeps over; past that the message is failed
// and the administrator told.
func (s *Service) passOnAdministratorAnswer(ctx context.Context, link store.ChatLink, message store.ChatLinkMessage, administratorID, administratorName, signalID string) error {
	question, err := s.Store.GetSignal(signalID)
	if errors.Is(err, sql.ErrNoRows) {
		return s.settleAdministratorAnswer(link, message, signalID, "I no longer hold the question that message asked, so I passed nothing on.")
	}
	if err != nil {
		return fmt.Errorf("read question %s: %w", signalID, err)
	}
	answer := strings.TrimSpace(message.Body)
	personName := question.SessionID
	if chat, chatErr := s.Store.GetSession(question.SessionID); chatErr == nil {
		personName = s.personNameOfAccountChat(ctx, chat)
	}
	passedOn := fmt.Sprintf("Your answer to **%s** is in %s's chat and starts my reply to them.", question.Title, personName)
	if question.State != msg.SignalStateOpen {
		// An earlier pass that kept this very answer and stopped before it
		// marked the message taken finds the question closed with it.
		if question.State == msg.SignalStateAnswered && question.Answer != nil && question.Answer.Text == answer && answer != "" {
			return s.settleAdministratorAnswer(link, message, signalID, passedOn)
		}
		return s.settleAdministratorAnswer(link, message, signalID,
			fmt.Sprintf("That question (**%s**) is already closed (%s), so I passed nothing on.", question.Title, question.State))
	}
	if answer == "" {
		return s.settleAdministratorAnswer(link, message, signalID,
			fmt.Sprintf("Your reply to **%s** had no text, so there is no answer to pass on. Reply to the question again in words.", question.Title))
	}

	err = s.answerQuestionAsAdministrator(administratorID, administratorName, question, answer)
	switch {
	case err == nil:
		return s.settleAdministratorAnswer(link, message, signalID, passedOn)
	case errors.Is(err, ErrAdministratorAnswerNotRecorded):
		log.Printf("[account-chat] ERROR: %s: %s: %v", link.ID, message.ID, err)
		return s.settleAdministratorAnswer(link, message, signalID,
			passedOn+" The question still shows as open on the signals page, though: answer it there again to close it, and nothing is sent twice.")
	case errors.Is(err, ErrNoActiveChatLink):
		return s.settleAdministratorAnswer(link, message, signalID,
			fmt.Sprintf("I could not pass on your answer to **%s**: %s's chat has no active chat link, so no reply could reach them. The question is still open.", question.Title, personName))
	}
	// Anything else may pass, so the message waits for the next sweep, a few
	// times over; past that it is failed, so the link is not held for good.
	now := s.ChatLinks.Now()
	reason := fmt.Sprintf("could not keep it as the answer to question %s: %v", signalID, err)
	if message.Attempts+1 < administratorAnswerAttemptsMaximum {
		if recordErr := s.Store.RecordChatLinkDeliveryAttemptFailed([]string{message.ID}, reason, now); recordErr != nil {
			log.Printf("[account-chat] ERROR: %s: record the failed attempt on %s: %v", link.ID, message.ID, recordErr)
		}
		return errors.New(reason)
	}
	log.Printf("[account-chat] ERROR: %s: %s %s, after %d attempts; failed", link.ID, message.ID, reason, administratorAnswerAttemptsMaximum)
	if err := s.Store.SetChatLinkMessageState(message.ID, msg.ChatLinkMessageFailed, reason, nil, now); err != nil {
		return fmt.Errorf("mark it failed: %w", err)
	}
	s.queueAdministratorAnswerReceipt(link, message,
		fmt.Sprintf("I could not keep your answer to **%s**: %v. The question is still open; answer it on that chat's page or the signals page.", question.Title, err))
	return nil
}

// administratorWhoSent answers the administrator a message on a link came
// from, by ids alone: people-store's owner of the platform account that sent
// it, in the records of the principal the link's session runs as, and
// principal-store's word that the owner's principal is an administrator. A
// sender nobody owns, or one who is not an administrator, is false and no
// error; people-store or principal-store failing to answer is an error.
func (s *Service) administratorWhoSent(ctx context.Context, link store.ChatLink, message store.ChatLinkMessage) (principalID, displayName string, isAdministrator bool, err error) {
	session, err := s.Store.GetSession(link.SessionID)
	if err != nil {
		return "", "", false, fmt.Errorf("read the link's session %s: %w", link.SessionID, err)
	}
	resolved, err := s.resolveChatLinkSenders(ctx, link, session.PrincipalID, []store.ChatLinkMessage{message})
	if err != nil {
		return "", "", false, fmt.Errorf("read who sent it: %w", err)
	}
	principalID = resolved[0].SenderPrincipalID
	if principalID == "" {
		return "", "", false, nil
	}
	displayName, err = s.ChatPrincipal(ctx, principalID, true)
	if errors.Is(err, ErrChatPrincipalDoesNotQualify) {
		return "", "", false, nil
	}
	if err != nil {
		return "", "", false, fmt.Errorf("read whether its sender %s is an administrator: %w", principalID, err)
	}
	return principalID, displayName, true, nil
}

// settleAdministratorAnswer marks an administrator's answering message
// taken, so it is not delivered into the link's own session, and queues the
// message that tells the administrator what became of it.
func (s *Service) settleAdministratorAnswer(link store.ChatLink, answering store.ChatLinkMessage, signalID, receipt string) error {
	taken, err := s.Store.MarkChatLinkMessageTakenOutsideItsSession(answering.ID, administratorAnswerDeliveryIDPrefix+signalID, s.ChatLinks.Now())
	if err != nil {
		return fmt.Errorf("mark it taken: %w", err)
	}
	if !taken {
		return errors.New("it is no longer pending, so another pass took it")
	}
	log.Printf("[account-chat] %s: %s was taken as the administrator's answer to question %s", link.ID, answering.ID, signalID)
	s.queueAdministratorAnswerReceipt(link, answering, receipt)
	return nil
}

// queueAdministratorAnswerReceipt queues a message on the administrator's own
// link saying what became of a message taken as an answer. A failure is
// logged: what the answer did stands without it.
func (s *Service) queueAdministratorAnswerReceipt(link store.ChatLink, answering store.ChatLinkMessage, receipt string) {
	if _, err := s.Store.AddOutboundChatLinkMessage(link.ID, administratorAnswerReceiptDeliveryIDPrefix+answering.ID, receipt,
		msg.ChatLinkMessagePending, "", s.ChatLinks.Now()); err != nil {
		log.Printf("[account-chat] ERROR: %s: queue the receipt for %s: %v", link.ID, answering.ID, err)
		return
	}
	s.ChatLinks.wake()
}

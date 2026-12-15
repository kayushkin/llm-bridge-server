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
// A message that fails any of these is an ordinary message to the DM's own
// session and is delivered there like any other.

// administratorQuestionDeliveryIDPrefix opens the delivery id of the message
// that carries a question to the administrator; the question's signal id
// follows it.
const administratorQuestionDeliveryIDPrefix = "administrator-question-"

// administratorAnswerDeliveryIDPrefix opens the delivery id of a message the
// administrator sent in reply to such a message, once it has been taken; the
// question's signal id follows it.
const administratorAnswerDeliveryIDPrefix = "administrator-answer-"

// administratorAnswerReceiptDeliveryIDPrefix opens the delivery id of the
// message that tells the administrator what became of a reply; the id of the
// reply's own chat link message follows it, so each reply is told once.
const administratorAnswerReceiptDeliveryIDPrefix = "administrator-reply-receipt-"

// administratorAnswerAttemptsMaximum is how many sweeps try to keep an answer
// that cannot be kept before the reply is failed and the administrator is
// told. A reply that waits holds every later message on its link, so it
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

// takeAdministratorAnswersByReply takes each pending message on a link that
// an administrator sent as a reply to a question's message, gives it to the
// account chat that asked, and tells the administrator what became of it. An
// error means a reply could not be read yet: the sweep delivers nothing on
// the link until the next pass, so an answer is never handed to the DM's own
// session by a failed read.
func (s *Service) takeAdministratorAnswersByReply(ctx context.Context, link store.ChatLink) error {
	replies, err := s.Store.PendingChatLinkReplies(link.ID)
	if err != nil {
		return fmt.Errorf("read the pending replies: %w", err)
	}
	for _, reply := range replies {
		if err := s.takeAdministratorAnswerByReply(ctx, link, reply); err != nil {
			return fmt.Errorf("%s: %w", reply.Message.ID, err)
		}
	}
	return nil
}

func (s *Service) takeAdministratorAnswerByReply(ctx context.Context, link store.ChatLink, reply store.PendingChatLinkReply) error {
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

	question, err := s.Store.GetSignal(signalID)
	if errors.Is(err, sql.ErrNoRows) {
		return s.settleAdministratorReply(link, reply.Message, signalID, "I no longer hold the question that message asked, so I passed nothing on.")
	}
	if err != nil {
		return fmt.Errorf("read question %s: %w", signalID, err)
	}
	answer := strings.TrimSpace(reply.Message.Body)
	personName := question.SessionID
	if chat, chatErr := s.Store.GetSession(question.SessionID); chatErr == nil {
		personName = s.personNameOfAccountChat(ctx, chat)
	}
	passedOn := fmt.Sprintf("Your answer to **%s** is in %s's chat and starts my reply to them.", question.Title, personName)
	if question.State != msg.SignalStateOpen {
		// An earlier pass that kept this very answer and stopped before it
		// marked the reply taken finds the question closed with it.
		if question.State == msg.SignalStateAnswered && question.Answer != nil && question.Answer.Text == answer && answer != "" {
			return s.settleAdministratorReply(link, reply.Message, signalID, passedOn)
		}
		return s.settleAdministratorReply(link, reply.Message, signalID,
			fmt.Sprintf("That question (**%s**) is already closed (%s), so I passed nothing on.", question.Title, question.State))
	}
	if answer == "" {
		return s.settleAdministratorReply(link, reply.Message, signalID,
			fmt.Sprintf("Your reply to **%s** had no text, so there is no answer to pass on. Reply to the question again in words.", question.Title))
	}

	err = s.answerQuestionAsAdministrator(administratorID, administratorName, question, answer)
	switch {
	case err == nil:
		return s.settleAdministratorReply(link, reply.Message, signalID, passedOn)
	case errors.Is(err, ErrAdministratorAnswerNotRecorded):
		log.Printf("[account-chat] ERROR: %s: %s: %v", link.ID, reply.Message.ID, err)
		return s.settleAdministratorReply(link, reply.Message, signalID,
			passedOn+" The question still shows as open on the signals page, though: answer it there again to close it, and nothing is sent twice.")
	case errors.Is(err, ErrNoActiveChatLink):
		return s.settleAdministratorReply(link, reply.Message, signalID,
			fmt.Sprintf("I could not pass on your answer to **%s**: %s's chat has no active chat link, so no reply could reach them. The question is still open.", question.Title, personName))
	}
	// Anything else may pass, so the reply waits for the next sweep, a few
	// times over; past that it is failed, so the link is not held for good.
	now := s.ChatLinks.Now()
	reason := fmt.Sprintf("could not keep it as the answer to question %s: %v", signalID, err)
	if reply.Message.Attempts+1 < administratorAnswerAttemptsMaximum {
		if recordErr := s.Store.RecordChatLinkDeliveryAttemptFailed([]string{reply.Message.ID}, reason, now); recordErr != nil {
			log.Printf("[account-chat] ERROR: %s: record the failed attempt on %s: %v", link.ID, reply.Message.ID, recordErr)
		}
		return errors.New(reason)
	}
	log.Printf("[account-chat] ERROR: %s: %s %s, after %d attempts; failed", link.ID, reply.Message.ID, reason, administratorAnswerAttemptsMaximum)
	if err := s.Store.SetChatLinkMessageState(reply.Message.ID, msg.ChatLinkMessageFailed, reason, nil, now); err != nil {
		return fmt.Errorf("mark it failed: %w", err)
	}
	s.queueAdministratorAnswerReceipt(link, reply.Message,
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

// settleAdministratorReply marks a reply taken, so it is not delivered into
// the link's own session, and queues the message that tells the administrator
// what became of it.
func (s *Service) settleAdministratorReply(link store.ChatLink, reply store.ChatLinkMessage, signalID, receipt string) error {
	taken, err := s.Store.MarkChatLinkMessageTakenOutsideItsSession(reply.ID, administratorAnswerDeliveryIDPrefix+signalID, s.ChatLinks.Now())
	if err != nil {
		return fmt.Errorf("mark it taken: %w", err)
	}
	if !taken {
		return errors.New("it is no longer pending, so another pass took it")
	}
	log.Printf("[account-chat] %s: %s was taken as the administrator's reply to question %s", link.ID, reply.ID, signalID)
	s.queueAdministratorAnswerReceipt(link, reply, receipt)
	return nil
}

// queueAdministratorAnswerReceipt queues a message on the administrator's own
// link saying what became of a reply. A failure is logged: what the reply did
// stands without it.
func (s *Service) queueAdministratorAnswerReceipt(link store.ChatLink, reply store.ChatLinkMessage, receipt string) {
	if _, err := s.Store.AddOutboundChatLinkMessage(link.ID, administratorAnswerReceiptDeliveryIDPrefix+reply.ID, receipt,
		msg.ChatLinkMessagePending, "", s.ChatLinks.Now()); err != nil {
		log.Printf("[account-chat] ERROR: %s: queue the receipt for %s: %v", link.ID, reply.ID, err)
		return
	}
	s.ChatLinks.wake()
}

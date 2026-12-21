package mail

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/mail/localmail"
	"github.com/kayushkin/llm-bridge-server/internal/mail/ticketmail"
)

// ─── Ticket intake ──────────────────────────────────────────────────────
//
// The mailbox announces every stored message in its outbox. A pass of intake
// takes those events into a ledger, one row per message, and then decides
// each row it has not looked at: which card, if any, the message's thread
// already belongs to. It decides only by ids —
//
//  1. a card already links the message;
//  2. the message is the sent copy of a reply this module sent, or answers
//     one, by its Message-ID;
//  3. its In-Reply-To names a stored message a card links;
//  4. one of its References does;
//  5. another message of the same account with the same provider thread id
//     is linked to a card.
//
// The first of these that names any card decides. One card: the message is
// linked to it, through issues' own command. Several: the row waits as
// ambiguous_thread, and nobody guesses. None: it waits as no_thread_match for
// a person to link it or to say it is not a ticket. Opening a new card for a
// new conversation is issues' work, done by a person or a program with
// issues' own commands, and followed by a link here.
//
// Nothing runs on a timer. A pass is one call of POST
// /api/ticket-intake/process, and the first one must say where in the outbox
// to start.

// ticketOwnerError marks an error as issues' failure to answer, so a pass
// records it on the row and carries on with the next.
type ticketOwnerError struct{ err error }

func (owner *ticketOwnerError) Error() string { return owner.err.Error() }
func (owner *ticketOwnerError) Unwrap() error { return owner.err }

// maxThreadMessagesChecked bounds how many stored messages of one thread a
// decision asks issues about.
const maxThreadMessagesChecked = 200

// intakeSettleDelayDefault is how long a row stays in linking before a pass
// takes it for a link whose request died, and asks issues again.
const intakeSettleDelayDefault = time.Minute

func (s *Server) ticketsLinkingMessage(ctx context.Context, locator string) ([]string, error) {
	cards, err := s.tickets.TicketsLinkingMessage(ctx, locator)
	if err != nil {
		return nil, &ticketOwnerError{err: err}
	}
	return cards, nil
}

// candidatesThroughMessages is every card that links one of the stored
// messages, skipping the message being decided.
func (s *Server) candidatesThroughMessages(ctx context.Context, self string, messages []ticketmail.MessageIdentity, matchedBy string) ([]ticketmail.ThreadCandidate, error) {
	if len(messages) > maxThreadMessagesChecked {
		messages = messages[len(messages)-maxThreadMessagesChecked:]
	}
	var candidates []ticketmail.ThreadCandidate
	for _, message := range messages {
		if message.Locator == self {
			continue
		}
		cards, err := s.ticketsLinkingMessage(ctx, message.Locator)
		if err != nil {
			return nil, err
		}
		for _, cardID := range cards {
			candidates = append(candidates, ticketmail.ThreadCandidate{CardID: cardID, MatchedBy: matchedBy, MatchedRef: message.Locator})
		}
	}
	return candidates, nil
}

// threadCandidatesOf reads, strongest evidence first, the cards each id of
// the message points at. ownOutbound is the reply of this module's that the
// message is the stored copy of, when it is one.
func (s *Server) threadCandidatesOf(ctx context.Context, identity ticketmail.MessageIdentity) (ownOutbound *ticketmail.OutboundMessage, tiers [][]ticketmail.ThreadCandidate, err error) {
	var messageIDs []string
	seen := map[string]bool{}
	for _, id := range append([]string{identity.RFCMessageID, identity.InReplyTo}, identity.References...) {
		if id != "" && !seen[id] {
			seen[id] = true
			messageIDs = append(messageIDs, id)
		}
	}
	var throughOutbound []ticketmail.ThreadCandidate
	if len(messageIDs) > 0 {
		outbound, err := s.ticketMail.ListOutbound(ctx, ticketmail.OutboundFilter{RFCMessageIDs: messageIDs}, 0)
		if err != nil {
			return nil, nil, err
		}
		for index := range outbound {
			if outbound[index].RFCMessageID == identity.RFCMessageID && outbound[index].AccountID == identity.AccountID {
				ownOutbound = &outbound[index]
			}
			throughOutbound = append(throughOutbound, ticketmail.ThreadCandidate{CardID: outbound[index].CardID,
				MatchedBy: ticketmail.MatchedByOutboundMessage, MatchedRef: outbound[index].ID})
		}
	}
	tiers = append(tiers, throughOutbound)

	var inReplyTo []ticketmail.ThreadCandidate
	if identity.InReplyTo != "" {
		messages, err := s.ticketMail.MessagesWithRFCMessageIDs(ctx, []string{identity.InReplyTo})
		if err != nil {
			return nil, nil, err
		}
		if inReplyTo, err = s.candidatesThroughMessages(ctx, identity.Locator, messages, ticketmail.MatchedByInReplyTo); err != nil {
			return nil, nil, err
		}
	}
	tiers = append(tiers, inReplyTo)

	var references []string
	for _, reference := range identity.References {
		if reference != "" && reference != identity.InReplyTo {
			references = append(references, reference)
		}
	}
	messages, err := s.ticketMail.MessagesWithRFCMessageIDs(ctx, references)
	if err != nil {
		return nil, nil, err
	}
	throughReferences, err := s.candidatesThroughMessages(ctx, identity.Locator, messages, ticketmail.MatchedByReferences)
	if err != nil {
		return nil, nil, err
	}
	tiers = append(tiers, throughReferences)

	messages, err = s.ticketMail.MessagesOfProviderThread(ctx, identity.AccountID, identity.ThreadID, identity.ID)
	if err != nil {
		return nil, nil, err
	}
	throughThread, err := s.candidatesThroughMessages(ctx, identity.Locator, messages, ticketmail.MatchedByProviderThread)
	if err != nil {
		return nil, nil, err
	}
	tiers = append(tiers, throughThread)
	return ownOutbound, tiers, nil
}

// decidingTier is the strongest tier that names any card, and the distinct
// cards it names in order of first appearance.
func decidingTier(tiers [][]ticketmail.ThreadCandidate) (tier []ticketmail.ThreadCandidate, cardIDs []string) {
	for _, candidates := range tiers {
		if len(candidates) == 0 {
			continue
		}
		seen := map[string]bool{}
		for _, candidate := range candidates {
			if !seen[candidate.CardID] {
				seen[candidate.CardID] = true
				cardIDs = append(cardIDs, candidate.CardID)
			}
		}
		return candidates, cardIDs
	}
	return nil, nil
}

// Outcomes of deciding one row, counted in a pass's answer.
const (
	intakeOutcomeLinked          = "linked"
	intakeOutcomeAlreadyLinked   = "already_linked"
	intakeOutcomeChangedMeantime = "changed_meanwhile"
)

// recordSentCopyOf tells the outbox that the mailbox holds the stored copy of
// one of its replies, and, when the copy is linked to the reply's own card,
// which link that is.
func (s *Server) recordSentCopyOf(ctx context.Context, outbound ticketmail.OutboundMessage, identity ticketmail.MessageIdentity, linkedCardID, cardLinkID string) error {
	if _, _, err := s.ticketMail.RecordSentCopy(ctx, outbound.ID, identity.ID, identity.FolderID == sentFolderID); err != nil {
		return err
	}
	if linkedCardID == outbound.CardID && cardLinkID != "" {
		if _, err := s.ticketMail.RecordCardLink(ctx, outbound.ID, ticketmail.LinkLinked, cardLinkID, ""); err != nil {
			return err
		}
	}
	return nil
}

// finishIntakeLink asks issues for the link a row in linking recorded, and
// records the answer. An answer issues could not give puts the row back to
// pending and is returned as a *ticketOwnerError or a *TicketRefusal.
func (s *Server) finishIntakeLink(ctx context.Context, linking ticketmail.IntakeMessage, identity ticketmail.MessageIdentity, ownOutbound *ticketmail.OutboundMessage) (ticketmail.IntakeMessage, error) {
	link := TicketMessageLink{CardID: linking.CardID, Locator: linking.Locator, Sent: identity.FolderID == sentFolderID,
		OccurredAt: identity.Date, Actor: "mail-intake"}
	if linking.DecidedByKind == ticketmail.DecidedByPerson {
		link.ByPrincipalID = linking.DecidedByPrincipalID
	}
	receipt, linkErr := s.tickets.LinkMessageToTicket(ctx, link)
	if linkErr != nil {
		abandoned, err := s.ticketMail.AbandonLinking(ctx, linking, ticketmail.PendingOwnerUnavailable, linkErr.Error())
		if err != nil {
			return ticketmail.IntakeMessage{}, fmt.Errorf("issues did not make the link (%v), and the row could not be put back: %w", linkErr, err)
		}
		var refused *TicketRefusal
		if errors.As(linkErr, &refused) {
			return abandoned, linkErr
		}
		return abandoned, &ticketOwnerError{err: linkErr}
	}
	linked, err := s.ticketMail.FinishLinking(ctx, linking, receipt.LinkID)
	if err != nil {
		return ticketmail.IntakeMessage{}, err
	}
	if ownOutbound != nil {
		if err := s.recordSentCopyOf(ctx, *ownOutbound, identity, linked.CardID, receipt.LinkID); err != nil {
			return ticketmail.IntakeMessage{}, err
		}
	}
	return linked, nil
}

// decidePendingMessage looks at one pending row and links it, or records why
// it waits. The outcome is a state or a pending reason, for counting. An
// error is this module's own failure; issues not answering is an outcome.
func (s *Server) decidePendingMessage(ctx context.Context, pending ticketmail.IntakeMessage) (ticketmail.IntakeMessage, string, error) {
	stillPending := func(reason, detail string) (ticketmail.IntakeMessage, string, error) {
		updated, err := s.ticketMail.StillPending(ctx, pending, reason, detail)
		if errors.Is(err, ticketmail.ErrStateChanged) {
			return pending, intakeOutcomeChangedMeantime, nil
		}
		return updated, reason, err
	}
	ownerDown := func(err error) (ticketmail.IntakeMessage, string, error) {
		var owner *ticketOwnerError
		if errors.As(err, &owner) {
			return stillPending(ticketmail.PendingOwnerUnavailable, err.Error())
		}
		return ticketmail.IntakeMessage{}, "", err
	}

	identity, err := s.ticketMail.MessageIdentity(ctx, pending.AccountID, pending.MessageID)
	if errors.Is(err, ticketmail.ErrMessageGone) {
		return stillPending(ticketmail.PendingMessageUnreadable, "the mailbox no longer holds this message")
	}
	if errors.Is(err, ticketmail.ErrMessageMalformed) {
		// One unreadable message must not stop the pass at itself forever.
		return stillPending(ticketmail.PendingMessageUnreadable, err.Error())
	}
	if err != nil {
		return ticketmail.IntakeMessage{}, "", err
	}
	existing, err := s.ticketsLinkingMessage(ctx, pending.Locator)
	if err != nil {
		return ownerDown(err)
	}
	ownOutbound, tiers, err := s.threadCandidatesOf(ctx, identity)
	if err != nil {
		return ownerDown(err)
	}
	if len(existing) > 0 {
		linked, err := s.ticketMail.AlreadyLinked(ctx, pending, existing[0])
		if errors.Is(err, ticketmail.ErrStateChanged) {
			return pending, intakeOutcomeChangedMeantime, nil
		}
		if err != nil {
			return ticketmail.IntakeMessage{}, "", err
		}
		if ownOutbound != nil {
			// The link is there already; asking again answers its id and
			// records nothing twice.
			cardLinkID := ""
			for _, cardID := range existing {
				if cardID != ownOutbound.CardID {
					continue
				}
				receipt, err := s.tickets.LinkMessageToTicket(ctx, TicketMessageLink{CardID: cardID, Locator: pending.Locator,
					Sent: identity.FolderID == sentFolderID, OccurredAt: identity.Date, Actor: "mail-intake"})
				if err != nil {
					return ownerDown(&ticketOwnerError{err: err})
				}
				cardLinkID = receipt.LinkID
			}
			if err := s.recordSentCopyOf(ctx, *ownOutbound, identity, ownOutbound.CardID, cardLinkID); err != nil {
				return ticketmail.IntakeMessage{}, "", err
			}
		}
		return linked, intakeOutcomeAlreadyLinked, nil
	}

	tier, cardIDs := decidingTier(tiers)
	switch len(cardIDs) {
	case 0:
		if ownOutbound != nil {
			if err := s.recordSentCopyOf(ctx, *ownOutbound, identity, "", ""); err != nil {
				return ticketmail.IntakeMessage{}, "", err
			}
		}
		return stillPending(ticketmail.PendingNoThreadMatch, "")
	case 1:
	default:
		return stillPending(ticketmail.PendingAmbiguousThread,
			fmt.Sprintf("its %s ids point at %d cards: %s", tier[0].MatchedBy, len(cardIDs), strings.Join(cardIDs, ", ")))
	}
	linking, err := s.ticketMail.BeginLinking(ctx, pending, ticketmail.LinkDecision{CardID: cardIDs[0], MatchedBy: tier[0].MatchedBy,
		MatchedRef: tier[0].MatchedRef, DecidedBy: ticketmail.DecidedByThreadMatch})
	if errors.Is(err, ticketmail.ErrStateChanged) {
		return pending, intakeOutcomeChangedMeantime, nil
	}
	if err != nil {
		return ticketmail.IntakeMessage{}, "", err
	}
	linked, err := s.finishIntakeLink(ctx, linking, identity, ownOutbound)
	var owner *ticketOwnerError
	var refused *TicketRefusal
	switch {
	case errors.As(err, &owner), errors.As(err, &refused):
		return linked, ticketmail.PendingOwnerUnavailable, nil
	case errors.Is(err, ticketmail.ErrStateChanged):
		return pending, intakeOutcomeChangedMeantime, nil
	case err != nil:
		return ticketmail.IntakeMessage{}, "", err
	}
	return linked, intakeOutcomeLinked, nil
}

// settleLinkingMessage finishes a link whose request never recorded its end:
// it asks issues for the same link again, which makes it or answers the one
// already made.
func (s *Server) settleLinkingMessage(ctx context.Context, linking ticketmail.IntakeMessage) (string, error) {
	identity, err := s.ticketMail.MessageIdentity(ctx, linking.AccountID, linking.MessageID)
	if errors.Is(err, ticketmail.ErrMessageGone) || errors.Is(err, ticketmail.ErrMessageMalformed) {
		_, err := s.ticketMail.AbandonLinking(ctx, linking, ticketmail.PendingMessageUnreadable, "the mailbox no longer holds this message, or its ids cannot be read")
		if errors.Is(err, ticketmail.ErrStateChanged) {
			return intakeOutcomeChangedMeantime, nil
		}
		return ticketmail.PendingMessageUnreadable, err
	}
	if err != nil {
		return "", err
	}
	var ownOutbound *ticketmail.OutboundMessage
	if identity.RFCMessageID != "" {
		outbound, err := s.ticketMail.ListOutbound(ctx, ticketmail.OutboundFilter{RFCMessageIDs: []string{identity.RFCMessageID}, AccountID: identity.AccountID}, 0)
		if err != nil {
			return "", err
		}
		if len(outbound) == 1 {
			ownOutbound = &outbound[0]
		}
	}
	_, err = s.finishIntakeLink(ctx, linking, identity, ownOutbound)
	var owner *ticketOwnerError
	var refused *TicketRefusal
	switch {
	case errors.As(err, &owner), errors.As(err, &refused):
		return ticketmail.PendingOwnerUnavailable, nil
	case errors.Is(err, ticketmail.ErrStateChanged):
		return intakeOutcomeChangedMeantime, nil
	case err != nil:
		return "", err
	}
	return intakeOutcomeLinked, nil
}

// ─── Routes ─────────────────────────────────────────────────────────────

// handleTicketIntakeStatus answers GET /api/ticket-intake.
func (s *Server) handleTicketIntakeStatus(w http.ResponseWriter, r *http.Request) {
	if !s.requireTicketMail(w) {
		return
	}
	status := ticketmail.IntakeStatusResponse{Enabled: settingOn(s.ticketIntakeEnabled), Reader: ticketmail.IntakeReader}
	position, err := s.ticketMail.Position(r.Context())
	switch {
	case errors.Is(err, ticketmail.ErrPositionNotSet):
	case err != nil:
		writeError(w, http.StatusInternalServerError, err)
		return
	default:
		status.Position = &position
	}
	newest, err := s.ticketMail.NewestEventSequence(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	counts, err := s.ticketMail.IntakeCounts(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	status.NewestEventSeq, status.Counts = newest, counts
	writeJSON(w, http.StatusOK, status)
}

// handleTicketIntakeProcess answers POST /api/ticket-intake/process: one
// pass. Run twice, the second pass reads no event the first read and decides
// no row the first decided.
func (s *Server) handleTicketIntakeProcess(w http.ResponseWriter, r *http.Request) {
	if !s.requireTicketMail(w) || !s.requireTicketIntakeOn(w) {
		return
	}
	var request ticketmail.IntakeProcessRequest
	if !decodeStrictJSON(w, r, &request) {
		return
	}
	if request.EventLimit == 0 {
		request.EventLimit = 500
	}
	if request.DecideLimit == 0 {
		request.DecideLimit = 200
	}
	if request.EventLimit < 1 || request.EventLimit > localmail.MaxEventPage || request.DecideLimit < 1 || request.DecideLimit > ticketmail.MaxIntakePage {
		writeCodedError(w, http.StatusBadRequest, errorCodeInvalidBody, fmt.Errorf("event_limit is 1 to %d and decide_limit 1 to %d",
			localmail.MaxEventPage, ticketmail.MaxIntakePage))
		return
	}
	ctx := r.Context()
	newest, err := s.ticketMail.NewestEventSequence(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	startGiven := request.StartAfterSeq != nil || request.StartAtNewest
	_, err = s.ticketMail.Position(ctx)
	switch {
	case errors.Is(err, ticketmail.ErrPositionNotSet):
		if !startGiven || (request.StartAfterSeq != nil && request.StartAtNewest) {
			writeCodedError(w, http.StatusConflict, errorCodeIntakePositionNotSet, fmt.Errorf(
				"intake has never run, and where it starts is a decision: send start_after_seq (0 files every message the mailbox ever announced) or start_at_newest (only what arrives from now; the newest event is %d)", newest))
			return
		}
		startAfter := newest
		if request.StartAfterSeq != nil {
			startAfter = *request.StartAfterSeq
		}
		if startAfter < 0 || startAfter > newest {
			writeCodedError(w, http.StatusBadRequest, errorCodeInvalidBody, fmt.Errorf("start_after_seq is 0 to %d, the newest event", newest))
			return
		}
		if err := s.ticketMail.StartAfter(ctx, startAfter); err != nil && !errors.Is(err, ticketmail.ErrPositionAlreadySet) {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
	case err != nil:
		writeError(w, http.StatusInternalServerError, err)
		return
	case startGiven:
		writeCodedError(w, http.StatusConflict, errorCodeIntakePositionSet,
			errors.New("intake already has a position in the outbox; a start position is given once, on the first pass"))
		return
	}

	takenIn, err := s.ticketMail.TakeInEvents(ctx, request.EventLimit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	outcomes := map[string]int{}
	settled := 0
	linking, err := s.ticketMail.ListIntake(ctx, ticketmail.IntakeFilter{State: ticketmail.IntakeLinking}, request.DecideLimit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	for _, row := range linking {
		if row.EffectStartedAt != nil && time.Since(*row.EffectStartedAt) < s.intakeSettleDelay {
			continue
		}
		outcome, err := s.settleLinkingMessage(ctx, row)
		if err != nil {
			writeError(w, http.StatusInternalServerError, fmt.Errorf("settle %s: %w", row.ID, err))
			return
		}
		settled++
		outcomes[outcome]++
	}
	reasons := []string{ticketmail.PendingNotLookedAt, ticketmail.PendingOwnerUnavailable}
	if request.RetryUnmatched {
		reasons = append(reasons, ticketmail.PendingNoThreadMatch, ticketmail.PendingAmbiguousThread, ticketmail.PendingMessageUnreadable)
	}
	pending, err := s.ticketMail.ListIntake(ctx, ticketmail.IntakeFilter{State: ticketmail.IntakePending, PendingReasons: reasons,
		After: request.DecideAfter}, request.DecideLimit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	for _, row := range pending {
		_, outcome, err := s.decidePendingMessage(ctx, row)
		if err != nil {
			writeError(w, http.StatusInternalServerError, fmt.Errorf("decide %s: %w", row.ID, err))
			return
		}
		outcomes[outcome]++
	}
	answer := ticketmail.IntakeProcessResponse{
		TakenIn:            takenIn,
		EventsRemaining:    newest - takenIn.Position,
		Settled:            settled,
		Decided:            len(pending),
		Outcomes:           outcomes,
		MoreRowsToDecide:   len(pending) == request.DecideLimit,
		MoreEventsToRead:   takenIn.EventsRead == request.EventLimit,
		RetryUnmatchedUsed: request.RetryUnmatched,
	}
	if answer.MoreRowsToDecide {
		answer.DecideNextAfter = pending[len(pending)-1].Sequence()
	}
	if newest < takenIn.Position {
		answer.EventsRemaining = 0
	}
	writeJSON(w, http.StatusOK, answer)
}

// handleListTicketIntake answers GET /api/ticket-intake/messages. A person
// who is not an administrator names an account whose mailbox they may read.
func (s *Server) handleListTicketIntake(w http.ResponseWriter, r *http.Request) {
	if !s.requireTicketMail(w) {
		return
	}
	actor := actorOf(r)
	query := r.URL.Query()
	filter := ticketmail.IntakeFilter{State: query.Get("state"), AccountID: query.Get("account"), CardID: query.Get("card_id")}
	if !actor.isService() && !actor.access.administrator {
		if filter.AccountID == "" || !actor.mayReadAccount(filter.AccountID) {
			writeCodedError(w, http.StatusForbidden, errorCodeMailAccountNotGranted,
				fmt.Errorf("name an account whose mailbox you may read (%s) in ?account=", relationCanReadMail))
			return
		}
	}
	if query.Has("pending_reason") {
		filter.PendingReasons = []string{query.Get("pending_reason")}
	}
	after, ok := cursorOf(w, r, "after")
	if !ok {
		return
	}
	filter.After = after
	limit, ok := limitParam(w, r, ticketmail.MaxIntakePage)
	if !ok {
		return
	}
	messages, err := s.ticketMail.ListIntake(r.Context(), filter, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	next := after
	if len(messages) > 0 {
		next = messages[len(messages)-1].Sequence()
	}
	writeJSON(w, http.StatusOK, ticketmail.IntakeMessagesResponse{Messages: messages, NextAfter: next})
}

// intakeMessageOfRequest reads the row a route names, for a caller who may
// read its account's mailbox; anyone else gets the answer of a row that does
// not exist.
func (s *Server) intakeMessageOfRequest(w http.ResponseWriter, r *http.Request, actor ticketMailActor) (ticketmail.IntakeMessage, bool) {
	message, err := s.ticketMail.Intake(r.Context(), r.PathValue("id"))
	if err == nil && !actor.mayReadAccount(message.AccountID) {
		err = ticketmail.ErrNotFound
	}
	if errors.Is(err, ticketmail.ErrNotFound) {
		writeCodedError(w, http.StatusNotFound, errorCodeIntakeNotFound, fmt.Errorf("no intake message %s that the caller may read", r.PathValue("id")))
		return ticketmail.IntakeMessage{}, false
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return ticketmail.IntakeMessage{}, false
	}
	return message, true
}

// UnmatchedInbound is the precondition for opening a ticket, not a way to
// read a different mailbox or file a reply as a new conversation.
func (s *Server) UnmatchedInbound(ctx context.Context, caller Caller, id string) (ticketmail.IntakeMessage, error) {
	if !settingOn(s.ticketIntakeEnabled) || s.ticketMail == nil || caller.PrincipalID == "" || caller.SessionAgentOfSessionID != "" {
		return ticketmail.IntakeMessage{}, errors.New("opening a ticket requires enabled intake and a person")
	}
	row, err := s.ticketMail.Intake(ctx, id)
	if err != nil {
		return row, err
	}
	if refused := s.admitCaller(ctx, caller, ruleReadAccount, row.AccountID, "", "GET /api/ticket-intake/messages/{id}"); refused != nil {
		return row, asMailRefusal(refused)
	}
	if row.ID != id || row.State != ticketmail.IntakePending || row.PendingReason != ticketmail.PendingNoThreadMatch {
		return row, errors.New("intake message is not pending without a thread match")
	}
	identity, err := s.ticketMail.MessageIdentity(ctx, row.AccountID, row.MessageID)
	if err != nil {
		return row, err
	}
	existing, err := s.ticketsLinkingMessage(ctx, row.Locator)
	if err != nil {
		return row, err
	}
	outbound, tiers, err := s.threadCandidatesOf(ctx, identity)
	if err != nil {
		return row, err
	}
	if _, cards := decidingTier(tiers); len(existing) != 0 || len(cards) != 0 || outbound != nil || identity.FolderID == sentFolderID {
		return row, errors.New("message is outbound or matches an existing ticket")
	}
	return row, nil
}

// handleGetTicketIntake answers GET /api/ticket-intake/messages/{id}: the
// row, the message's own ids, and the cards those ids point at that the
// caller may view.
func (s *Server) handleGetTicketIntake(w http.ResponseWriter, r *http.Request) {
	if !s.requireTicketMail(w) {
		return
	}
	actor := actorOf(r)
	message, ok := s.intakeMessageOfRequest(w, r, actor)
	if !ok {
		return
	}
	answer := ticketmail.IntakeMessageDetailResponse{Message: message, Candidates: []ticketmail.ThreadCandidate{}}
	identity, err := s.ticketMail.MessageIdentity(r.Context(), message.AccountID, message.MessageID)
	switch {
	case errors.Is(err, ticketmail.ErrMessageGone):
		writeJSON(w, http.StatusOK, answer)
		return
	case err != nil:
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	answer.Identity = &identity
	_, tiers, err := s.threadCandidatesOf(r.Context(), identity)
	var owner *ticketOwnerError
	switch {
	case errors.As(err, &owner):
		writeCodedError(w, http.StatusBadGateway, errorCodeTicketOwnerUnavailable, fmt.Errorf("issues: %w", err))
		return
	case err != nil:
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	candidates := []ticketmail.ThreadCandidate{}
	mayView := map[string]bool{}
	for _, tier := range tiers {
		for _, candidate := range tier {
			visible, asked := mayView[candidate.CardID]
			if !asked {
				access, refused := s.ticketAccessOf(r.Context(), actor, candidate.CardID)
				if refused != nil {
					writeRefusal(w, refused)
					return
				}
				visible = access.MayView
				mayView[candidate.CardID] = visible
			}
			if visible {
				candidates = append(candidates, candidate)
			}
		}
	}
	answer.Candidates = candidates
	writeJSON(w, http.StatusOK, answer)
}

func writeIntakeStateChanged(w http.ResponseWriter, s *Server, r *http.Request, id, needed string) {
	current, err := s.ticketMail.Intake(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusConflict, ticketmail.IntakeStateChangedResponse{Code: errorCodeIntakeStateChanged,
		Error: fmt.Sprintf("%s is %s, and this needs it %s", id, current.State, needed), Message: current})
}

// handleLinkTicketIntake answers POST /api/ticket-intake/messages/{id}/link:
// a person files a waiting message under a card they may change.
func (s *Server) handleLinkTicketIntake(w http.ResponseWriter, r *http.Request) {
	if !s.requireTicketMail(w) || !s.requireTicketIntakeOn(w) {
		return
	}
	actor := actorOf(r)
	if !requirePerson(w, actor, "file a message under a card") {
		return
	}
	message, ok := s.intakeMessageOfRequest(w, r, actor)
	if !ok {
		return
	}
	var request ticketmail.IntakeLinkRequest
	if !decodeStrictJSON(w, r, &request) {
		return
	}
	if !s.requireTicketEdit(w, r, actor, request.CardID) {
		return
	}
	identity, err := s.ticketMail.MessageIdentity(r.Context(), message.AccountID, message.MessageID)
	if errors.Is(err, ticketmail.ErrMessageGone) {
		writeCodedError(w, http.StatusConflict, errorCodeMessageGone, fmt.Errorf("the mailbox no longer holds %s", message.Locator))
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	var ownOutbound *ticketmail.OutboundMessage
	if identity.RFCMessageID != "" {
		outbound, err := s.ticketMail.ListOutbound(r.Context(), ticketmail.OutboundFilter{RFCMessageIDs: []string{identity.RFCMessageID}, AccountID: identity.AccountID}, 0)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		if len(outbound) == 1 {
			ownOutbound = &outbound[0]
		}
	}
	linking, err := s.ticketMail.BeginLinking(r.Context(), message, ticketmail.LinkDecision{CardID: request.CardID,
		MatchedBy: ticketmail.MatchedByPerson, DecidedBy: ticketmail.DecidedByPerson, PrincipalID: actor.principalID, Reason: request.Reason})
	if errors.Is(err, ticketmail.ErrStateChanged) {
		writeIntakeStateChanged(w, s, r, message.ID, ticketmail.IntakePending)
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	linked, err := s.finishIntakeLink(r.Context(), linking, identity, ownOutbound)
	var owner *ticketOwnerError
	var refused *TicketRefusal
	switch {
	case errors.As(err, &refused):
		writeTicketOwnerError(w, err)
		return
	case errors.As(err, &owner):
		writeTicketOwnerError(w, owner.err)
		return
	case err != nil:
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, ticketmail.IntakeMessageResponse{Message: linked})
}

// handleDismissTicketIntake answers POST
// /api/ticket-intake/messages/{id}/dismiss: a person says a waiting message
// belongs to no ticket.
func (s *Server) handleDismissTicketIntake(w http.ResponseWriter, r *http.Request) {
	if !s.requireTicketMail(w) || !s.requireTicketIntakeOn(w) {
		return
	}
	actor := actorOf(r)
	if !requirePerson(w, actor, "say a message is not a ticket") {
		return
	}
	message, ok := s.intakeMessageOfRequest(w, r, actor)
	if !ok {
		return
	}
	var request ticketmail.ReasonRequest
	if !decodeStrictJSON(w, r, &request) {
		return
	}
	if strings.TrimSpace(request.Reason) == "" {
		writeCodedError(w, http.StatusBadRequest, errorCodeInvalidBody, errors.New("reason is required"))
		return
	}
	dismissed, err := s.ticketMail.NotATicket(r.Context(), message, ticketmail.DecidedByPerson, actor.principalID, request.Reason)
	if errors.Is(err, ticketmail.ErrStateChanged) {
		writeIntakeStateChanged(w, s, r, message.ID, ticketmail.IntakePending)
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, ticketmail.IntakeMessageResponse{Message: dismissed})
}

// handleReopenTicketIntake answers POST
// /api/ticket-intake/messages/{id}/reopen: a dismissed message waits again.
func (s *Server) handleReopenTicketIntake(w http.ResponseWriter, r *http.Request) {
	if !s.requireTicketMail(w) || !s.requireTicketIntakeOn(w) {
		return
	}
	actor := actorOf(r)
	if !requirePerson(w, actor, "reopen a dismissed message") {
		return
	}
	message, ok := s.intakeMessageOfRequest(w, r, actor)
	if !ok {
		return
	}
	reopened, err := s.ticketMail.BackToPending(r.Context(), message)
	if errors.Is(err, ticketmail.ErrStateChanged) {
		writeIntakeStateChanged(w, s, r, message.ID, ticketmail.IntakeNotATicket)
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, ticketmail.IntakeMessageResponse{Message: reopened})
}

// handleTicketIntakeDrift answers GET /api/ticket-intake/drift: a page of
// linked rows compared with issues. It reads and changes nothing.
func (s *Server) handleTicketIntakeDrift(w http.ResponseWriter, r *http.Request) {
	if !s.requireTicketMail(w) {
		return
	}
	after, ok := cursorOf(w, r, "after")
	if !ok {
		return
	}
	limit, ok := limitParam(w, r, ticketmail.MaxIntakePage)
	if !ok {
		return
	}
	linked, err := s.ticketMail.ListIntake(r.Context(), ticketmail.IntakeFilter{State: ticketmail.IntakeLinked, After: after}, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	drift := []ticketmail.IntakeDrift{}
	for _, row := range linked {
		cards, err := s.tickets.TicketsLinkingMessage(r.Context(), row.Locator)
		if err != nil {
			writeTicketOwnerError(w, err)
			return
		}
		sort.Strings(cards)
		index := sort.SearchStrings(cards, row.CardID)
		if index == len(cards) || cards[index] != row.CardID {
			drift = append(drift, ticketmail.IntakeDrift{Message: row, CardsLinkingNow: cards})
		}
	}
	next := after
	if len(linked) > 0 {
		next = linked[len(linked)-1].Sequence()
	}
	writeJSON(w, http.StatusOK, ticketmail.IntakeDriftResponse{Checked: len(linked), Drift: drift, NextAfter: next})
}

// ─── What a source may check ────────────────────────────────────────────

// handleIngressReconciliation answers POST /api/ingress/reconciliations. A
// source that pushes or polls mail sends the exact ids of what it holds, and
// is told for each whether the mailbox holds it, so it can send again what
// was lost. It takes the ingress credential a delivery takes, bound to the
// same accounts, and changes nothing.
func (s *Server) handleIngressReconciliation(w http.ResponseWriter, r *http.Request) {
	store, credential, ok := s.ingressCredentialOfRequest(w, r)
	if !ok {
		return
	}
	var request ticketmail.SourceReconciliationRequest
	if !decodeStrictJSON(w, r, &request) {
		return
	}
	if len(request.Messages) == 0 || len(request.Messages) > localmail.MaxSourceStateBatch {
		writeCodedError(w, http.StatusBadRequest, errorCodeInvalidBody, fmt.Errorf("send 1 to %d messages at once, not %d", localmail.MaxSourceStateBatch, len(request.Messages)))
		return
	}
	for index, ref := range request.Messages {
		if ref.ProviderMessageID == "" {
			writeCodedError(w, http.StatusBadRequest, errorCodeInvalidBody, fmt.Errorf("messages[%d].provider_message_id is required", index))
			return
		}
	}
	if !credential.MayDeliverTo(request.AccountID) {
		writeError(w, http.StatusForbidden, fmt.Errorf("credential %s is not bound to account %q", credential.ID, request.AccountID))
		return
	}
	states, err := store.StatesOfSourceRefs(r.Context(), request.AccountID, request.Messages)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	counts := map[string]int{}
	for _, state := range states {
		counts[state.State]++
	}
	writeJSON(w, http.StatusOK, ticketmail.SourceReconciliationResponse{CredentialID: credential.ID, AccountID: request.AccountID, Results: states, Counts: counts})
}

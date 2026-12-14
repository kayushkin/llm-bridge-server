package mail

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/kayushkin/llm-bridge-server/internal/mail/backend"
	"github.com/kayushkin/llm-bridge-server/internal/mail/ticketmail"
)

// ─── The outbox ─────────────────────────────────────────────────────────
//
// An outbound message is one authorized reply. It is handed to the transport
// only inside a request of a person who may send from its account: the
// authorization itself, or a retry. Nothing sends on a timer, and no pass of
// a service sends.
//
// Before the transport is called, the attempt is written down with a lease.
// How it ends is written after. So a send cut off between the two — a crash,
// a restart, a transport that never answers — is found by its expired lease
// and called uncertain: it may have left. An uncertain message is never
// handed over again. It is settled by asking the provider for the exact
// Message-ID the reply carries, by the reply's own copy arriving in the
// account's Sent folder, or by a person saying what they found. Only then,
// and only when it settled as not sent, may a person retry it.

// writeOutboundError answers a refused change to an outbound message.
func writeOutboundError(w http.ResponseWriter, err error) {
	var state *ticketmail.OutboundStateError
	switch {
	case errors.Is(err, ticketmail.ErrNotFound):
		writeCodedError(w, http.StatusNotFound, errorCodeOutboundNotFound, errors.New("no such outbound message"))
	case errors.As(err, &state):
		code := errorCodeOutboundState
		if state.State == ticketmail.OutboundUncertain {
			code = errorCodeOutboundUncertain
		}
		writeJSON(w, http.StatusConflict, ticketmail.OutboundStateRefusedResponse{Code: code, State: state.State,
			Error: fmt.Sprintf("%s is %s, and this needs it %s", state.ID, state.State, strings.Join(state.Needed, " or "))})
	default:
		writeError(w, http.StatusInternalServerError, err)
	}
}

// attemptDelivery hands a queued message to the transport once and records
// how that ended. The error is this module's own failure before anything was
// handed over; a transport's failure is the message's state.
func (s *Server) attemptDelivery(ctx context.Context, outbound ticketmail.OutboundMessage, startedByPrincipalID string) (ticketmail.OutboundMessage, error) {
	account, err := s.accounts.Get(outbound.AccountID)
	if err != nil {
		return ticketmail.OutboundMessage{}, fmt.Errorf("the account %s of %s: %w", outbound.AccountID, outbound.ID, err)
	}
	revision, err := s.ticketMail.ReplyDraftRevision(ctx, outbound.DraftID, outbound.DraftRevision)
	if err != nil {
		return ticketmail.OutboundMessage{}, fmt.Errorf("revision %d of %s: %w", outbound.DraftRevision, outbound.DraftID, err)
	}
	if hash := ticketmail.PayloadSHA256(outbound.AccountID, outbound.InReplyToMessageID, revision.Content); hash != outbound.PayloadSHA256 {
		return ticketmail.OutboundMessage{}, fmt.Errorf("revision %d of %s hashes to %s, not the %s that was authorized; nothing was sent",
			outbound.DraftRevision, outbound.DraftID, hash, outbound.PayloadSHA256)
	}
	sending, attempt, err := s.ticketMail.BeginAttempt(ctx, outbound.ID, startedByPrincipalID, s.outboundAttemptLease)
	if err != nil {
		return ticketmail.OutboundMessage{}, err
	}
	// The send outlives a caller that hangs up, and ends before its lease.
	sendContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.outboundAttemptLease*3/4)
	defer cancel()
	receipt, sendErr := s.outboundTransport.Send(sendContext, OutboundDelivery{
		OutboundID: sending.ID, AccountID: sending.AccountID,
		From: backend.Address{Name: account.Label, Email: account.Address},
		To:   revision.Content.To, Cc: revision.Content.Cc, Bcc: revision.Content.Bcc,
		Subject: revision.Content.Subject, BodyText: revision.Content.BodyText, BodyHTML: revision.Content.BodyHTML,
		RFCMessageID: sending.RFCMessageID, InReplyTo: sending.InReplyToRFCMessageID, References: sending.References,
	})
	outcome, detail := ticketmail.AttemptAccepted, ""
	var refused *OutboundRefusedError
	switch {
	case errors.As(sendErr, &refused):
		outcome, detail = ticketmail.AttemptRefused, refused.Detail
	case sendErr != nil:
		outcome, detail = ticketmail.AttemptUncertain, sendErr.Error()
	}
	finished, err := s.ticketMail.FinishAttempt(context.WithoutCancel(ctx), sending.ID, attempt, outcome, ticketmail.ProviderReceipt{
		ProviderMessageID: receipt.ProviderMessageID, ProviderThreadID: receipt.ProviderThreadID, SentMessageID: receipt.SentMessageID}, detail)
	var state *ticketmail.OutboundStateError
	if errors.As(err, &state) {
		// The lease ran out first and the message is uncertain. What the
		// transport said late is not written over that: reconciliation is
		// where it is settled.
		return s.ticketMail.Outbound(context.WithoutCancel(ctx), sending.ID)
	}
	if err != nil {
		return ticketmail.OutboundMessage{}, err
	}
	if finished.State == ticketmail.OutboundSent {
		return s.linkSentCopy(context.WithoutCancel(ctx), finished)
	}
	return finished, nil
}

// linkSentCopy links the stored copy of a sent reply to its card, when the
// mailbox holds one, and records whether issues made the link.
func (s *Server) linkSentCopy(ctx context.Context, outbound ticketmail.OutboundMessage) (ticketmail.OutboundMessage, error) {
	if outbound.SentMessageID == "" || outbound.LinkState == ticketmail.LinkLinked {
		return outbound, nil
	}
	link := TicketMessageLink{CardID: outbound.CardID, Locator: outbound.SentLocator, Sent: true, Actor: outbound.AuthorizedByPrincipalID}
	if outbound.SentAt != nil {
		link.OccurredAt = *outbound.SentAt
	}
	receipt, err := s.tickets.LinkMessageToTicket(ctx, link)
	if err != nil {
		return s.ticketMail.RecordCardLink(ctx, outbound.ID, ticketmail.LinkFailed, "", "the reply was sent, and issues did not link its copy to the card: "+err.Error())
	}
	return s.ticketMail.RecordCardLink(ctx, outbound.ID, ticketmail.LinkLinked, receipt.LinkID, "")
}

// lookUpOutbound asks the provider whether it holds an uncertain message and
// records the answer.
func (s *Server) lookUpOutbound(ctx context.Context, outbound ticketmail.OutboundMessage, byPrincipalID string) (ticketmail.OutboundMessage, error) {
	lookup, err := s.outboundTransport.Lookup(ctx, outbound.AccountID, outbound.RFCMessageID)
	if err != nil {
		lookup = OutboundLookup{Result: ticketmail.ResultUnknown, Detail: "the provider could not be asked: " + err.Error()}
	}
	switch lookup.Result {
	case ticketmail.ResultFound, ticketmail.ResultAbsent, ticketmail.ResultUnknown:
	default:
		return ticketmail.OutboundMessage{}, fmt.Errorf("the transport answered a lookup with %q, which is not found, absent or unknown", lookup.Result)
	}
	return s.ticketMail.Reconcile(ctx, outbound.ID, ticketmail.Reconciliation{Kind: ticketmail.ReconciledByProviderLookup, Result: lookup.Result,
		ByPrincipalID: byPrincipalID, Detail: lookup.Detail},
		ticketmail.ProviderReceipt{ProviderMessageID: lookup.ProviderMessageID, ProviderThreadID: lookup.ProviderThreadID})
}

// outboundOfRequest reads the message a route names, for a caller who may
// view its card, or also change it when edit is true.
func (s *Server) outboundOfRequest(w http.ResponseWriter, r *http.Request, actor ticketMailActor, edit bool) (ticketmail.OutboundMessage, bool) {
	outbound, err := s.ticketMail.Outbound(r.Context(), r.PathValue("id"))
	if err != nil {
		writeOutboundError(w, err)
		return ticketmail.OutboundMessage{}, false
	}
	access, refused := s.ticketAccessOf(r.Context(), actor, outbound.CardID)
	if refused != nil {
		writeRefusal(w, refused)
		return ticketmail.OutboundMessage{}, false
	}
	switch {
	case !access.MayView:
		writeCodedError(w, http.StatusNotFound, errorCodeOutboundNotFound, errors.New("no such outbound message"))
		return ticketmail.OutboundMessage{}, false
	case edit && !access.MayEdit:
		writeCodedError(w, http.StatusForbidden, errorCodeTicketCardNotEditable, fmt.Errorf("the caller may view card %s and not change it", outbound.CardID))
		return ticketmail.OutboundMessage{}, false
	}
	return outbound, true
}

// requireMaySend refuses a person who holds no send grant on the account.
func requireMaySend(w http.ResponseWriter, actor ticketMailActor, accountID string) bool {
	if actor.access.maySendFromAccount(accountID) {
		return true
	}
	writeCodedError(w, http.StatusForbidden, errorCodeMailSendNotGranted,
		fmt.Errorf("%s holds no %s on mail account %q", actor.principalID, relationCanSendMail, accountID))
	return false
}

// handleListOutbound answers GET /api/outbound. A person who is not an
// administrator names a card they may view.
func (s *Server) handleListOutbound(w http.ResponseWriter, r *http.Request) {
	if !s.requireTicketMail(w) {
		return
	}
	actor := actorOf(r)
	query := r.URL.Query()
	filter := ticketmail.OutboundFilter{State: query.Get("state"), CardID: query.Get("card_id"), AccountID: query.Get("account"), DraftID: query.Get("draft_id")}
	if !actor.isService() && !actor.access.administrator || filter.CardID != "" {
		if !s.requireTicketView(w, r, actor, filter.CardID) {
			return
		}
	}
	after, ok := cursorOf(w, r, "after")
	if !ok {
		return
	}
	filter.After = after
	limit, ok := limitParam(w, r, ticketmail.MaxOutboundPage)
	if !ok {
		return
	}
	messages, err := s.ticketMail.ListOutbound(r.Context(), filter, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	next := after
	if len(messages) > 0 {
		next = messages[len(messages)-1].Sequence()
	}
	writeJSON(w, http.StatusOK, ticketmail.OutboundMessagesResponse{Outbound: messages, NextAfter: next})
}

// handleGetOutbound answers GET /api/outbound/{id}.
func (s *Server) handleGetOutbound(w http.ResponseWriter, r *http.Request) {
	if !s.requireTicketMail(w) {
		return
	}
	outbound, ok := s.outboundOfRequest(w, r, actorOf(r), false)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, ticketmail.OutboundMessageResponse{Outbound: outbound})
}

// handleRetryOutbound answers POST /api/outbound/{id}/retry: a person hands
// a message that did not leave to the transport again. An uncertain message
// is refused: it is reconciled first.
func (s *Server) handleRetryOutbound(w http.ResponseWriter, r *http.Request) {
	if !s.requireTicketMail(w) || !s.requireOutboundOn(w) {
		return
	}
	actor := actorOf(r)
	if !requirePerson(w, actor, "send a reply again") {
		return
	}
	outbound, ok := s.outboundOfRequest(w, r, actor, true)
	if !ok || !requireMaySend(w, actor, outbound.AccountID) {
		return
	}
	if !s.requireCardLinksMessage(w, r, outbound.CardID, outbound.InReplyToLocator) {
		return
	}
	var err error
	if outbound.State != ticketmail.OutboundQueued {
		if outbound, err = s.ticketMail.Requeue(r.Context(), outbound.ID); err != nil {
			writeOutboundError(w, err)
			return
		}
	}
	if outbound, err = s.attemptDelivery(r.Context(), outbound, actor.principalID); err != nil {
		writeOutboundError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ticketmail.OutboundMessageResponse{Outbound: outbound})
}

// handleCancelOutbound answers POST /api/outbound/{id}/cancel: a person
// withdraws a message that has not left, and its draft opens again.
func (s *Server) handleCancelOutbound(w http.ResponseWriter, r *http.Request) {
	if !s.requireTicketMail(w) {
		return
	}
	actor := actorOf(r)
	if !requirePerson(w, actor, "withdraw a reply") {
		return
	}
	outbound, ok := s.outboundOfRequest(w, r, actor, true)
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
	cancelled, err := s.ticketMail.Cancel(r.Context(), outbound.ID, request.Reason)
	if err != nil {
		writeOutboundError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ticketmail.OutboundMessageResponse{Outbound: cancelled})
}

// handleReconcileOutbound answers POST /api/outbound/{id}/reconcile: a
// person who may send from the account says whether an uncertain message
// left, having looked.
func (s *Server) handleReconcileOutbound(w http.ResponseWriter, r *http.Request) {
	if !s.requireTicketMail(w) {
		return
	}
	actor := actorOf(r)
	if !requirePerson(w, actor, "say whether an uncertain reply was sent") {
		return
	}
	outbound, ok := s.outboundOfRequest(w, r, actor, true)
	if !ok || !requireMaySend(w, actor, outbound.AccountID) {
		return
	}
	var request ticketmail.OutboundReconcileRequest
	if !decodeStrictJSON(w, r, &request) {
		return
	}
	if request.Result != ticketmail.ResultConfirmedSent && request.Result != ticketmail.ResultConfirmedNotSent {
		writeCodedError(w, http.StatusBadRequest, errorCodeInvalidBody,
			fmt.Errorf("result is %s or %s", ticketmail.ResultConfirmedSent, ticketmail.ResultConfirmedNotSent))
		return
	}
	if strings.TrimSpace(request.Detail) == "" {
		writeCodedError(w, http.StatusBadRequest, errorCodeInvalidBody, errors.New("detail is required: say where you looked"))
		return
	}
	settled, err := s.ticketMail.Reconcile(r.Context(), outbound.ID, ticketmail.Reconciliation{Kind: ticketmail.ReconciledByPerson,
		Result: request.Result, ByPrincipalID: actor.principalID, Detail: request.Detail},
		ticketmail.ProviderReceipt{ProviderMessageID: request.ProviderMessageID})
	if err != nil {
		writeOutboundError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ticketmail.OutboundMessageResponse{Outbound: settled})
}

// handleLookUpOutbound answers POST /api/outbound/{id}/lookup: the provider
// is asked, by the reply's Message-ID, whether it holds an uncertain
// message.
func (s *Server) handleLookUpOutbound(w http.ResponseWriter, r *http.Request) {
	if !s.requireTicketMail(w) || !s.requireOutboundOn(w) {
		return
	}
	actor := actorOf(r)
	outbound, ok := s.outboundOfRequest(w, r, actor, true)
	if !ok {
		return
	}
	if outbound.State != ticketmail.OutboundUncertain {
		writeOutboundError(w, &ticketmail.OutboundStateError{ID: outbound.ID, State: outbound.State, Needed: []string{ticketmail.OutboundUncertain}})
		return
	}
	settled, err := s.lookUpOutbound(r.Context(), outbound, actor.principalID)
	if err != nil {
		writeOutboundError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ticketmail.OutboundMessageResponse{Outbound: settled})
}

// maxOutboundProcessed bounds what one pass of the outbox looks at.
const maxOutboundProcessed = 100

// handleProcessOutbound answers POST /api/outbound/process: one pass of
// bookkeeping. It calls uncertain every attempt whose lease ran out, asks the
// provider about uncertain messages when sending is on, and links sent
// copies issues did not link before. It never hands a message to the
// transport.
func (s *Server) handleProcessOutbound(w http.ResponseWriter, r *http.Request) {
	if !s.requireTicketMail(w) {
		return
	}
	ctx := r.Context()
	expired, err := s.ticketMail.ExpireLeases(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	lookups := map[string]int{}
	if settingOn(s.outboundEnabled) && s.outboundTransport != nil {
		uncertain, err := s.ticketMail.ListOutbound(ctx, ticketmail.OutboundFilter{State: ticketmail.OutboundUncertain}, maxOutboundProcessed)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		for _, outbound := range uncertain {
			settled, err := s.lookUpOutbound(ctx, outbound, "")
			var state *ticketmail.OutboundStateError
			if errors.As(err, &state) {
				continue
			}
			if err != nil {
				writeError(w, http.StatusInternalServerError, fmt.Errorf("look up %s: %w", outbound.ID, err))
				return
			}
			lookups[settled.Reconciliations[len(settled.Reconciliations)-1].Result]++
		}
	}
	unlinked, err := s.ticketMail.ListOutbound(ctx, ticketmail.OutboundFilter{NeedsCardLink: true}, maxOutboundProcessed)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	linked, linkFailures := 0, 0
	for _, outbound := range unlinked {
		after, err := s.linkSentCopy(ctx, outbound)
		if err != nil {
			writeError(w, http.StatusInternalServerError, fmt.Errorf("link the copy of %s: %w", outbound.ID, err))
			return
		}
		if after.LinkState == ticketmail.LinkLinked {
			linked++
		} else {
			linkFailures++
		}
	}
	if expired == nil {
		expired = []string{}
	}
	writeJSON(w, http.StatusOK, ticketmail.OutboundProcessResponse{LeasesExpired: expired, Lookups: lookups,
		SentCopiesLinked: linked, SentCopyLinkFailures: linkFailures})
}

package mail

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/kayushkin/llm-bridge-server/internal/mail/accounts"
	"github.com/kayushkin/llm-bridge-server/internal/mail/ticketmail"
)

// ─── Reply drafts ───────────────────────────────────────────────────────
//
// A reply draft answers one stored message that a card links, from that
// message's own account. A person or an agent writes it; every edit is a new
// revision, and the old ones are kept. Once a person edits it or takes it
// over, only people change it.
//
// A draft leaves in one of two ways, both a person's act:
//
//   - authorize: the person names the revision and the hash of exactly what
//     it would send, and the outbox sends that, once;
//   - hand off: the person takes the text into their own mail client. This
//     module then sends nothing and knows nothing more: whether it was sent,
//     and with what changes, is that client's. The sent copy is linked to
//     the card only if it later arrives in the account's Sent folder through
//     intake, by its In-Reply-To, and it is never matched to this draft.

// nativeHandoffLimits is told to every client that hands a draft off.
const nativeHandoffLimits = "This server sends nothing for a handed-off draft and cannot say whether it was sent, when, or with what changes: " +
	"the mail client assigns its own Message-ID, so the sent message is never matched to this draft. " +
	"If the account's Sent folder is delivered here, intake links the sent copy to the card by its In-Reply-To or its provider thread id, as it would any message of the thread."

// writeDraftError answers a refused change to a draft.
func writeDraftError(w http.ResponseWriter, err error) {
	var stale *ticketmail.StaleRevisionError
	var closed *ticketmail.DraftClosedError
	switch {
	case errors.Is(err, ticketmail.ErrNotFound):
		writeCodedError(w, http.StatusNotFound, errorCodeReplyDraftNotFound, errors.New("no such reply draft"))
	case errors.As(err, &stale):
		writeJSON(w, http.StatusPreconditionFailed, ticketmail.ReplyDraftRefusedResponse{Code: errorCodeStaleRevision,
			Error: fmt.Sprintf("the draft is at revision %d; read it again and repeat the change against that", stale.Current.Revision), Draft: stale.Current})
	case errors.As(err, &closed):
		writeJSON(w, http.StatusConflict, ticketmail.ReplyDraftRefusedResponse{Code: errorCodeDraftClosed,
			Error: fmt.Sprintf("the draft is %s, and only an open draft changes", closed.Current.State), Draft: closed.Current})
	case errors.Is(err, ticketmail.ErrTakenOver):
		writeCodedError(w, http.StatusConflict, errorCodeDraftTakenOver, errors.New("a person controls this draft, and only people revise it now"))
	case errors.Is(err, ticketmail.ErrPayloadMismatch):
		writeCodedError(w, http.StatusConflict, errorCodePayloadMismatch,
			errors.New("payload_sha256 is not the hash of the revision named: what would be sent is not what was shown; read the draft again"))
	case errors.Is(err, ticketmail.ErrRevisionAlreadyQueued):
		writeCodedError(w, http.StatusConflict, errorCodeRevisionAlreadyQueued,
			errors.New("this revision was authorized before and its send was withdrawn; revise the draft to send again"))
	default:
		writeError(w, http.StatusInternalServerError, err)
	}
}

// replyDraftOfRequest reads the draft a route names, for a caller who may
// view its card, or also change it when edit is true.
func (s *Server) replyDraftOfRequest(w http.ResponseWriter, r *http.Request, actor ticketMailActor, edit bool) (ticketmail.ReplyDraft, bool) {
	draft, err := s.ticketMail.ReplyDraft(r.Context(), r.PathValue("id"))
	if err != nil {
		writeDraftError(w, err)
		return ticketmail.ReplyDraft{}, false
	}
	access, refused := s.ticketAccessOf(r.Context(), actor, draft.CardID)
	if refused != nil {
		writeRefusal(w, refused)
		return ticketmail.ReplyDraft{}, false
	}
	switch {
	case !access.MayView:
		// The same answer as a draft that does not exist.
		writeCodedError(w, http.StatusNotFound, errorCodeReplyDraftNotFound, errors.New("no such reply draft"))
		return ticketmail.ReplyDraft{}, false
	case edit && !access.MayEdit:
		writeCodedError(w, http.StatusForbidden, errorCodeTicketCardNotEditable, fmt.Errorf("the caller may view card %s and not change it", draft.CardID))
		return ticketmail.ReplyDraft{}, false
	}
	return draft, true
}

// localAccountOf answers the local account a draft or a reply leaves from.
func (s *Server) localAccountOf(w http.ResponseWriter, accountID string) (*accounts.Account, bool) {
	account, err := s.accounts.Get(accountID)
	switch {
	case errors.Is(err, accounts.ErrNotFound):
		writeError(w, http.StatusNotFound, fmt.Errorf("no mail account %q", accountID))
		return nil, false
	case err != nil:
		writeError(w, http.StatusInternalServerError, err)
		return nil, false
	case account.Provider != accounts.ProviderLocal:
		writeCodedError(w, http.StatusBadRequest, errorCodeAccountNotLocal, fmt.Errorf(
			"account %s is a %s account; replies are drafted for local accounts, whose stored messages carry the ids a reply threads by", accountID, account.Provider))
		return nil, false
	}
	return account, true
}

// requireCardLinksMessage refuses unless the card links the message now, as
// issues says.
func (s *Server) requireCardLinksMessage(w http.ResponseWriter, r *http.Request, cardID, locator string) bool {
	cards, err := s.tickets.TicketsLinkingMessage(r.Context(), locator)
	if err != nil {
		writeTicketOwnerError(w, err)
		return false
	}
	for _, linked := range cards {
		if linked == cardID {
			return true
		}
	}
	writeCodedError(w, http.StatusConflict, errorCodeMessageNotLinked,
		fmt.Errorf("card %s does not link message %s; a reply answers a message its card links", cardID, locator))
	return false
}

// handleCreateReplyDraft answers POST /api/reply-drafts.
func (s *Server) handleCreateReplyDraft(w http.ResponseWriter, r *http.Request) {
	if !s.requireTicketMail(w) || !s.requireReplyDraftsOn(w) {
		return
	}
	actor := actorOf(r)
	var request ticketmail.CreateReplyDraftRequest
	if !decodeStrictJSON(w, r, &request) {
		return
	}
	switch {
	case request.AccountID == "" || request.InReplyToMessageID == "":
		writeCodedError(w, http.StatusBadRequest, errorCodeInvalidBody, errors.New("account_id and in_reply_to_message_id are required"))
		return
	case (request.ProvenanceKind == "") != (request.ProvenanceRef == ""):
		writeCodedError(w, http.StatusBadRequest, errorCodeInvalidBody, errors.New("provenance_kind and provenance_ref are given together or not at all"))
		return
	case len(request.ProvenanceKind) > 100 || len(request.ProvenanceRef) > 200:
		writeCodedError(w, http.StatusBadRequest, errorCodeInvalidBody, errors.New("provenance_kind is at most 100 bytes and provenance_ref 200"))
		return
	}
	if !s.requireTicketEdit(w, r, actor, request.CardID) {
		return
	}
	if _, ok := s.localAccountOf(w, request.AccountID); !ok {
		return
	}
	identity, err := s.ticketMail.MessageIdentity(r.Context(), request.AccountID, request.InReplyToMessageID)
	if errors.Is(err, ticketmail.ErrMessageGone) {
		writeCodedError(w, http.StatusNotFound, errorCodeMessageNotFound, fmt.Errorf("no message %s:%s", request.AccountID, request.InReplyToMessageID))
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if !s.requireCardLinksMessage(w, r, request.CardID, identity.Locator) {
		return
	}
	if err := request.Content.Validate(); err != nil {
		writeCodedError(w, http.StatusBadRequest, errorCodeInvalidReply, err)
		return
	}
	draft, err := s.ticketMail.CreateReplyDraft(r.Context(), ticketmail.NewReplyDraft{AccountID: request.AccountID, CardID: request.CardID,
		InReplyToMessageID: request.InReplyToMessageID, Content: request.Content, Author: actor.author(),
		ProvenanceKind: request.ProvenanceKind, ProvenanceRef: request.ProvenanceRef})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusCreated, ticketmail.ReplyDraftResponse{Draft: draft})
}

// handleListReplyDrafts answers GET /api/reply-drafts?card_id=.
func (s *Server) handleListReplyDrafts(w http.ResponseWriter, r *http.Request) {
	if !s.requireTicketMail(w) {
		return
	}
	actor := actorOf(r)
	cardID := r.URL.Query().Get("card_id")
	if !s.requireTicketView(w, r, actor, cardID) {
		return
	}
	drafts, err := s.ticketMail.ReplyDraftsOfCard(r.Context(), cardID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, ticketmail.ReplyDraftsResponse{Drafts: drafts})
}

// handleGetReplyDraft answers GET /api/reply-drafts/{id}.
func (s *Server) handleGetReplyDraft(w http.ResponseWriter, r *http.Request) {
	if !s.requireTicketMail(w) {
		return
	}
	draft, ok := s.replyDraftOfRequest(w, r, actorOf(r), false)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, ticketmail.ReplyDraftResponse{Draft: draft})
}

// handleListReplyDraftRevisions answers GET /api/reply-drafts/{id}/revisions.
func (s *Server) handleListReplyDraftRevisions(w http.ResponseWriter, r *http.Request) {
	if !s.requireTicketMail(w) {
		return
	}
	draft, ok := s.replyDraftOfRequest(w, r, actorOf(r), false)
	if !ok {
		return
	}
	revisions, err := s.ticketMail.ReplyDraftRevisions(r.Context(), draft.ID)
	if err != nil {
		writeDraftError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ticketmail.ReplyDraftRevisionsResponse{Revisions: revisions})
}

// handleReviseReplyDraft answers POST /api/reply-drafts/{id}/revisions.
func (s *Server) handleReviseReplyDraft(w http.ResponseWriter, r *http.Request) {
	if !s.requireTicketMail(w) || !s.requireReplyDraftsOn(w) {
		return
	}
	actor := actorOf(r)
	draft, ok := s.replyDraftOfRequest(w, r, actor, true)
	if !ok {
		return
	}
	var request ticketmail.ReviseReplyDraftRequest
	if !decodeStrictJSON(w, r, &request) {
		return
	}
	if request.ExpectedRevision < 1 {
		writeCodedError(w, http.StatusBadRequest, errorCodeInvalidBody, errors.New("expected_revision is required: the revision this edit was made from"))
		return
	}
	if err := request.Content.Validate(); err != nil {
		writeCodedError(w, http.StatusBadRequest, errorCodeInvalidReply, err)
		return
	}
	revised, err := s.ticketMail.ReviseReplyDraft(r.Context(), draft.ID, request.ExpectedRevision, request.Content, actor.author())
	if err != nil {
		writeDraftError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ticketmail.ReplyDraftResponse{Draft: revised})
}

// handleTakeOverReplyDraft answers POST /api/reply-drafts/{id}/take-over.
func (s *Server) handleTakeOverReplyDraft(w http.ResponseWriter, r *http.Request) {
	if !s.requireTicketMail(w) || !s.requireReplyDraftsOn(w) {
		return
	}
	actor := actorOf(r)
	if !requirePerson(w, actor, "take a draft over") {
		return
	}
	draft, ok := s.replyDraftOfRequest(w, r, actor, true)
	if !ok {
		return
	}
	taken, err := s.ticketMail.TakeOverReplyDraft(r.Context(), draft.ID, actor.principalID)
	if err != nil {
		writeDraftError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ticketmail.ReplyDraftResponse{Draft: taken})
}

// handleDiscardReplyDraft answers POST /api/reply-drafts/{id}/discard.
func (s *Server) handleDiscardReplyDraft(w http.ResponseWriter, r *http.Request) {
	if !s.requireTicketMail(w) || !s.requireReplyDraftsOn(w) {
		return
	}
	actor := actorOf(r)
	if !requirePerson(w, actor, "discard a draft") {
		return
	}
	draft, ok := s.replyDraftOfRequest(w, r, actor, true)
	if !ok {
		return
	}
	var request ticketmail.ReasonRequest
	if !decodeStrictJSON(w, r, &request) {
		return
	}
	discarded, err := s.ticketMail.CloseReplyDraft(r.Context(), draft.ID, ticketmail.DraftDiscarded, actor.principalID, request.Reason, "")
	if err != nil {
		writeDraftError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ticketmail.ReplyDraftResponse{Draft: discarded})
}

// handleHandOffReplyDraft answers POST /api/reply-drafts/{id}/hand-off.
func (s *Server) handleHandOffReplyDraft(w http.ResponseWriter, r *http.Request) {
	if !s.requireTicketMail(w) || !s.requireReplyDraftsOn(w) {
		return
	}
	actor := actorOf(r)
	if !requirePerson(w, actor, "hand a draft off to a mail client") {
		return
	}
	draft, ok := s.replyDraftOfRequest(w, r, actor, true)
	if !ok {
		return
	}
	var request ticketmail.HandOffReplyDraftRequest
	if !decodeStrictJSON(w, r, &request) {
		return
	}
	known := false
	for _, method := range ticketmail.HandoffMethods {
		known = known || method == request.Method
	}
	if !known {
		writeCodedError(w, http.StatusBadRequest, errorCodeInvalidBody, fmt.Errorf("method is one of: %s", strings.Join(ticketmail.HandoffMethods, ", ")))
		return
	}
	if draft.State == ticketmail.DraftOpen && draft.Revision != request.ExpectedRevision {
		writeDraftError(w, &ticketmail.StaleRevisionError{Current: draft})
		return
	}
	handed, err := s.ticketMail.CloseReplyDraft(r.Context(), draft.ID, ticketmail.DraftHandedOff, actor.principalID, request.Reason, request.Method)
	if err != nil {
		writeDraftError(w, err)
		return
	}
	handoff := ticketmail.ReplyDraftHandoff{Method: request.Method, Content: handed.Content, References: []string{}, Limits: nativeHandoffLimits}
	identity, err := s.ticketMail.MessageIdentity(r.Context(), handed.AccountID, handed.InReplyToMessageID)
	switch {
	case errors.Is(err, ticketmail.ErrMessageGone):
	case err != nil:
		writeError(w, http.StatusInternalServerError, err)
		return
	default:
		handoff.InReplyToRFCMessageID, handoff.References = identity.RFCMessageID, referencesOfReplyTo(identity)
	}
	writeJSON(w, http.StatusOK, ticketmail.ReplyDraftHandoffResponse{Draft: handed, Handoff: handoff})
}

// referencesOfReplyTo is the References a reply to the message carries: the
// message's own, then its Message-ID.
func referencesOfReplyTo(identity ticketmail.MessageIdentity) []string {
	references := []string{}
	for _, reference := range identity.References {
		if reference != "" && reference != identity.RFCMessageID {
			references = append(references, reference)
		}
	}
	if identity.RFCMessageID != "" {
		references = append(references, identity.RFCMessageID)
	}
	return references
}

// mintRFCMessageID makes the Message-ID a reply will carry, in the domain of
// the address it leaves from.
func mintRFCMessageID(address string) (string, error) {
	at := strings.LastIndex(address, "@")
	if at < 1 || at == len(address)-1 || strings.ContainsAny(address, " \t\r\n<>") {
		return "", fmt.Errorf("%q is not an address a reply can leave from", address)
	}
	random := make([]byte, 16)
	if _, err := rand.Read(random); err != nil {
		return "", fmt.Errorf("draw a Message-ID: %w", err)
	}
	return "reply." + hex.EncodeToString(random) + "@" + address[at+1:], nil
}

// handleAuthorizeReplyDraft answers POST /api/reply-drafts/{id}/authorize: a
// person permits exactly one revision to be sent, and it is handed to the
// transport once, in this request. Sending the same authorization again
// answers what the first did and hands nothing over.
func (s *Server) handleAuthorizeReplyDraft(w http.ResponseWriter, r *http.Request) {
	if !s.requireTicketMail(w) || !s.requireReplyDraftsOn(w) || !s.requireOutboundOn(w) {
		return
	}
	actor := actorOf(r)
	if !requirePerson(w, actor, "authorize a reply to be sent") {
		return
	}
	draft, ok := s.replyDraftOfRequest(w, r, actor, true)
	if !ok {
		return
	}
	var request ticketmail.AuthorizeReplyDraftRequest
	if !decodeStrictJSON(w, r, &request) {
		return
	}
	if request.Revision < 1 || request.PayloadSHA256 == "" {
		writeCodedError(w, http.StatusBadRequest, errorCodeInvalidBody, errors.New("revision and payload_sha256 are required: they name exactly what was reviewed"))
		return
	}
	if !actor.access.maySendFromAccount(draft.AccountID) {
		writeCodedError(w, http.StatusForbidden, errorCodeMailSendNotGranted,
			fmt.Errorf("%s holds no %s on mail account %q", actor.principalID, relationCanSendMail, draft.AccountID))
		return
	}
	account, ok := s.localAccountOf(w, draft.AccountID)
	if !ok {
		return
	}
	rfcMessageID, err := mintRFCMessageID(account.Address)
	if err != nil {
		writeCodedError(w, http.StatusConflict, errorCodeAccountHasNoAddress, fmt.Errorf("account %s: %w", account.ID, err))
		return
	}
	identity, err := s.ticketMail.MessageIdentity(r.Context(), draft.AccountID, draft.InReplyToMessageID)
	if errors.Is(err, ticketmail.ErrMessageGone) {
		writeCodedError(w, http.StatusConflict, errorCodeMessageGone, fmt.Errorf("the mailbox no longer holds %s, the message this draft answers", draft.InReplyToLocator))
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if !s.requireCardLinksMessage(w, r, draft.CardID, identity.Locator) {
		return
	}
	authorized, outbound, replayed, err := s.ticketMail.AuthorizeReplyDraft(r.Context(), draft.ID, ticketmail.Authorization{
		PrincipalID: actor.principalID, Revision: request.Revision, PayloadSHA256: request.PayloadSHA256,
		RFCMessageID: rfcMessageID, InReplyToRFCMessageID: identity.RFCMessageID, References: referencesOfReplyTo(identity)})
	if err != nil {
		writeDraftError(w, err)
		return
	}
	if !replayed {
		if outbound, err = s.attemptDelivery(r.Context(), outbound, actor.principalID); err != nil {
			writeOutboundError(w, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, ticketmail.ReplyDraftAuthorizationResponse{Draft: authorized, Outbound: outbound, Replayed: replayed})
}

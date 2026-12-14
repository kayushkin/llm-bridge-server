package mail

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/mail/backend"
	"github.com/kayushkin/llm-bridge-server/internal/mail/ticketmail"
)

// ─── Mail that belongs to tickets ───────────────────────────────────────
//
// Three things live here, each off until its own stored setting is on:
//
//   - Ticket intake reads the outbox of stored messages and links each one
//     to the card its thread already belongs to, by the exact ids the sender
//     and the provider assigned. It never matches on a subject or an address,
//     and a message it cannot place by an id waits for a person.
//   - Reply drafts are replies a person or an agent writes to a message a
//     card links. They send nothing.
//   - The outbox sends one revision of a draft, once, when a person
//     authorizes exactly that text, and keeps what became of it.
//
// A card, its content, who may see it and who may change it are issues'.
// This module asks issues through Tickets and keeps only the receipt of what
// it asked for: which message it linked to which card, and why.

// Tickets is what the mail module asks of issues, the owner of cards.
// Every method answers an error when issues could not answer; an error is
// never "no card" or "may not".
type Tickets interface {
	// TicketAccess says whether the principal may view and may edit the ticket.
	// A card that does not exist is neither. ErrPrincipalUnknown for a
	// principal the owner does not know.
	TicketAccess(ctx context.Context, principalID, cardID string) (TicketCardAccess, error)
	// TicketExists reports whether the id names a ticket on a board.
	TicketExists(ctx context.Context, cardID string) (bool, error)
	// TicketsLinkingMessage is the id of every ticket that links the message
	// with this locator as an email, oldest link first.
	TicketsLinkingMessage(ctx context.Context, locator string) ([]string, error)
	// LinkMessageToTicket links the message to the card as an email, once: a
	// card that already links it answers that link with Created false and
	// records nothing again. An answer of the owner's that refuses the link
	// is a *TicketRefusal.
	LinkMessageToTicket(ctx context.Context, link TicketMessageLink) (TicketLinkReceipt, error)
}

// TicketCardAccess is what one principal may do with one card.
type TicketCardAccess struct {
	MayView bool
	MayEdit bool
}

// TicketMessageLink is one message to link to one card.
type TicketMessageLink struct {
	CardID  string
	Locator string
	// Sent says the message is one of ours going out.
	Sent bool
	// OccurredAt is when the message was received or sent.
	OccurredAt time.Time
	// ByPrincipalID is the person making the link, whose right to edit the
	// card the owner checks. Empty is the mail module itself, linking by an
	// exact id match, with Actor named on the card's timeline.
	ByPrincipalID string
	Actor         string
}

// TicketLinkReceipt is the owner's answer to a link.
type TicketLinkReceipt struct {
	LinkID  string
	Created bool
}

// TicketRefusal is the owner's own refusal, passed on with its status and
// its words unchanged.
type TicketRefusal struct {
	Status  int
	Message string
}

func (refused *TicketRefusal) Error() string { return refused.Message }

// ─── Sending ────────────────────────────────────────────────────────────

// OutboundTransport hands an authorized reply to whatever sends an account's
// mail. A server has at most one; with none, nothing can be authorized.
type OutboundTransport interface {
	// Send hands one message over. A nil error means the provider took it. A
	// *OutboundRefusedError means the provider refused it before taking it,
	// so nothing left. Any other error means nobody knows: the message is
	// then uncertain and is never handed over again until a lookup or a
	// person settles it.
	Send(ctx context.Context, delivery OutboundDelivery) (OutboundReceipt, error)
	// Lookup asks the provider, by the exact Message-ID, whether it holds a
	// message the account sent.
	Lookup(ctx context.Context, accountID, rfcMessageID string) (OutboundLookup, error)
}

// OutboundDelivery is one message as a transport sends it.
type OutboundDelivery struct {
	OutboundID string
	AccountID  string
	From       backend.Address
	To, Cc     []backend.Address
	Bcc        []backend.Address
	Subject    string
	BodyText   string
	BodyHTML   *string
	// RFCMessageID is the Message-ID header to send, brackets stripped. The
	// transport must send exactly this one: it is how the message is found
	// again.
	RFCMessageID string
	InReplyTo    string
	References   []string
}

// OutboundReceipt is what a provider said identifies a message it took.
type OutboundReceipt struct {
	ProviderMessageID string
	ProviderThreadID  string
	// SentMessageID is the id of the sent copy in the account's own mailbox
	// here, when the transport stored one; empty otherwise.
	SentMessageID string
}

// OutboundRefusedError is a provider's refusal before it took the message.
type OutboundRefusedError struct{ Detail string }

func (refused *OutboundRefusedError) Error() string {
	return "the provider refused the message: " + refused.Detail
}

// OutboundLookup is a provider's answer about one Message-ID.
type OutboundLookup struct {
	// Result is ticketmail.ResultFound, ResultAbsent or ResultUnknown.
	Result            string
	ProviderMessageID string
	ProviderThreadID  string
	Detail            string
}

// outboundAttemptLeaseDefault is how long a transport has to answer before
// the attempt is called uncertain.
const outboundAttemptLeaseDefault = 2 * time.Minute

// ─── Error codes ────────────────────────────────────────────────────────

const (
	errorCodeTicketIntakeOff        = "mail_ticket_intake_off"
	errorCodeReplyDraftsOff         = "mail_reply_drafts_off"
	errorCodeOutboundOff            = "mail_outbound_off"
	errorCodeOutboundNoTransport    = "mail_outbound_no_transport"
	errorCodeTicketMailUnavailable  = "ticket_mail_unavailable"
	errorCodePersonRequired         = "person_required"
	errorCodeTicketCardNotFound     = "ticket_card_not_found"
	errorCodeTicketCardNotEditable  = "ticket_card_not_editable"
	errorCodeTicketOwnerUnavailable = "ticket_owner_unavailable"
	errorCodeTicketOwnerRefused     = "ticket_owner_refused"
	errorCodeMailSendNotGranted     = "mail_send_not_granted"
	errorCodeInvalidBody            = "invalid_body"
	errorCodeInvalidReply           = "invalid_reply"
	errorCodeStaleRevision          = "stale_revision"
	errorCodePayloadMismatch        = "payload_mismatch"
	errorCodeDraftClosed            = "reply_draft_closed"
	errorCodeDraftTakenOver         = "reply_draft_taken_over"
	errorCodeRevisionAlreadyQueued  = "revision_already_queued"
	errorCodeReplyDraftNotFound     = "reply_draft_not_found"
	errorCodeOutboundNotFound       = "outbound_message_not_found"
	errorCodeOutboundState          = "outbound_state"
	errorCodeOutboundUncertain      = "outbound_uncertain"
	errorCodeMessageNotLinked       = "message_not_linked_to_card"
	errorCodeMessageGone            = "message_gone"
	errorCodeAccountNotLocal        = "account_not_local"
	errorCodeAccountHasNoAddress    = "account_has_no_address"
	errorCodeIntakeNotFound         = "intake_message_not_found"
	errorCodeIntakeStateChanged     = "intake_state_changed"
	errorCodeIntakePositionNotSet   = "ticket_intake_position_not_set"
	errorCodeIntakePositionSet      = "ticket_intake_position_already_set"
)

// maxTicketMailRequestBytes bounds one request body: a reply's two bodies at
// their limit, with room for its addresses.
const maxTicketMailRequestBytes = ticketmail.MaxReplyBodyBytes + (1 << 20)

// decodeStrictJSON reads a request body that may name only known fields.
func decodeStrictJSON(w http.ResponseWriter, r *http.Request, into any) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxTicketMailRequestBytes))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(into); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeCodedError(w, http.StatusRequestEntityTooLarge, errorCodeInvalidBody, fmt.Errorf("the request is over %d bytes", maxTicketMailRequestBytes))
			return false
		}
		writeCodedError(w, http.StatusBadRequest, errorCodeInvalidBody, fmt.Errorf("decode the request: %w", err))
		return false
	}
	return true
}

// ─── Who is asking ──────────────────────────────────────────────────────

// ticketMailActor is the caller of a ticket mail route.
type ticketMailActor struct {
	// kind is ticketmail.AuthorPerson, AuthorSessionAgent or AuthorService.
	kind        string
	principalID string
	sessionID   string
	// access is the principal's mail access; nil for the internal service.
	access *principalAccess
}

// actorOf reads the caller routeFor admitted.
func actorOf(r *http.Request) ticketMailActor {
	caller, _ := callerOf(r)
	access := principalAccessOfRequest(r)
	switch {
	case caller.InternalService || access == nil:
		return ticketMailActor{kind: ticketmail.AuthorService}
	case caller.SessionAgentOfSessionID != "":
		return ticketMailActor{kind: ticketmail.AuthorSessionAgent, principalID: caller.PrincipalID, sessionID: caller.SessionAgentOfSessionID, access: access}
	default:
		return ticketMailActor{kind: ticketmail.AuthorPerson, principalID: caller.PrincipalID, access: access}
	}
}

func (actor ticketMailActor) isService() bool { return actor.kind == ticketmail.AuthorService }
func (actor ticketMailActor) isPerson() bool  { return actor.kind == ticketmail.AuthorPerson }

func (actor ticketMailActor) author() ticketmail.Author {
	return ticketmail.Author{Kind: actor.kind, PrincipalID: actor.principalID, SessionID: actor.sessionID}
}

// mayReadAccount is whether the caller may read the account's mailbox as a
// whole, not one message of it through a ticket.
func (actor ticketMailActor) mayReadAccount(accountID string) bool {
	return actor.isService() || actor.access.mayReadAccount(accountID)
}

// requirePerson refuses anything but a person: an agent in a person's
// session and the internal service decide nothing here.
func requirePerson(w http.ResponseWriter, actor ticketMailActor, what string) bool {
	if actor.isPerson() {
		return true
	}
	writeCodedError(w, http.StatusForbidden, errorCodePersonRequired,
		fmt.Errorf("only a person may %s; an agent's session token and the service token may not", what))
	return false
}

// ─── Feature switches ───────────────────────────────────────────────────

func settingOn(setting func() bool) bool { return setting != nil && setting() }

func (s *Server) requireTicketIntakeOn(w http.ResponseWriter) bool {
	if settingOn(s.ticketIntakeEnabled) {
		return true
	}
	writeCodedError(w, http.StatusServiceUnavailable, errorCodeTicketIntakeOff,
		errors.New("ticket intake is off: nothing is linked to a card and no decision is recorded until the stored setting mail.ticket_intake.enabled is on"))
	return false
}

func (s *Server) requireReplyDraftsOn(w http.ResponseWriter) bool {
	if settingOn(s.replyDraftsEnabled) {
		return true
	}
	writeCodedError(w, http.StatusServiceUnavailable, errorCodeReplyDraftsOff,
		errors.New("reply drafts are off: none is written or changed until the stored setting mail.reply_drafts.enabled is on"))
	return false
}

// requireOutboundOn refuses while sending is off or there is nothing to send
// with.
func (s *Server) requireOutboundOn(w http.ResponseWriter) bool {
	if !settingOn(s.outboundEnabled) {
		writeCodedError(w, http.StatusServiceUnavailable, errorCodeOutboundOff,
			errors.New("outbound mail is off: nothing is authorized, sent or looked up at a provider until the stored setting mail.outbound.enabled is on"))
		return false
	}
	if s.outboundTransport == nil {
		writeCodedError(w, http.StatusServiceUnavailable, errorCodeOutboundNoTransport,
			errors.New("this server has no outbound mail transport, so nothing can be sent from it"))
		return false
	}
	return true
}

// requireTicketMail refuses when the module was built without the two parts
// every ticket mail route needs.
func (s *Server) requireTicketMail(w http.ResponseWriter) bool {
	if s.ticketMail != nil && s.tickets != nil {
		return true
	}
	writeCodedError(w, http.StatusServiceUnavailable, errorCodeTicketMailUnavailable,
		errors.New("this mailstack was built without issues, the owner of cards, so it links no mail to tickets"))
	return false
}

// ─── Cards ──────────────────────────────────────────────────────────────

// ticketAccessOf asks issues what the caller may do with the card. The
// internal service may do everything with a card that exists.
func (s *Server) ticketAccessOf(ctx context.Context, actor ticketMailActor, cardID string) (TicketCardAccess, *accessRefusal) {
	if cardID == "" {
		return TicketCardAccess{}, refusal(http.StatusBadRequest, errorCodeInvalidBody, "card_id is required")
	}
	if actor.isService() {
		exists, err := s.tickets.TicketExists(ctx, cardID)
		if err != nil {
			return TicketCardAccess{}, refusal(http.StatusBadGateway, errorCodeTicketOwnerUnavailable, "issues: %v", err)
		}
		return TicketCardAccess{MayView: exists, MayEdit: exists}, nil
	}
	access, err := s.tickets.TicketAccess(ctx, actor.principalID, cardID)
	switch {
	case errors.Is(err, ErrPrincipalUnknown):
		return TicketCardAccess{}, refusal(http.StatusForbidden, errorCodePrincipalRefused, "issues does not know principal %s", actor.principalID)
	case err != nil:
		// Never read a failure as "may not".
		return TicketCardAccess{}, refusal(http.StatusBadGateway, errorCodeTicketOwnerUnavailable, "issues: %v", err)
	}
	return access, nil
}

// requireTicketView answers 404 for a card the caller may not view, the same
// as for one that does not exist.
func (s *Server) requireTicketView(w http.ResponseWriter, r *http.Request, actor ticketMailActor, cardID string) bool {
	access, refused := s.ticketAccessOf(r.Context(), actor, cardID)
	if refused != nil {
		writeRefusal(w, refused)
		return false
	}
	if !access.MayView {
		writeCodedError(w, http.StatusNotFound, errorCodeTicketCardNotFound, fmt.Errorf("no card %s that the caller may view", cardID))
		return false
	}
	return true
}

// requireTicketEdit is requireTicketView, and 403 for a card the caller may view
// and not change.
func (s *Server) requireTicketEdit(w http.ResponseWriter, r *http.Request, actor ticketMailActor, cardID string) bool {
	access, refused := s.ticketAccessOf(r.Context(), actor, cardID)
	if refused != nil {
		writeRefusal(w, refused)
		return false
	}
	switch {
	case !access.MayView:
		writeCodedError(w, http.StatusNotFound, errorCodeTicketCardNotFound, fmt.Errorf("no card %s that the caller may view", cardID))
		return false
	case !access.MayEdit:
		writeCodedError(w, http.StatusForbidden, errorCodeTicketCardNotEditable, fmt.Errorf("the caller may view card %s and not change it", cardID))
		return false
	}
	return true
}

// writeTicketOwnerError answers a failed call to issues: its own refusal
// with its status and words unchanged, anything else as 502.
func writeTicketOwnerError(w http.ResponseWriter, err error) {
	var refused *TicketRefusal
	if errors.As(err, &refused) {
		writeCodedError(w, refused.Status, errorCodeTicketOwnerRefused, errors.New(refused.Message))
		return
	}
	writeCodedError(w, http.StatusBadGateway, errorCodeTicketOwnerUnavailable, fmt.Errorf("issues: %w", err))
}

// sentFolderID is the folder of a local account that holds what it sent.
const sentFolderID = "SENT"

package ticketmail

import "github.com/kayushkin/llm-bridge-server/internal/mail/localmail"

// The requests and answers of ticket mail's routes, as JSON. The handlers in
// package mail decode and write exactly these types, and ts/ticket-mail.ts
// is a render of this package, so a client's types cannot drift from what
// the routes answer.

// ErrorResponse is every refusal that carries nothing else: a code a client
// may branch on, and a sentence for a person.
type ErrorResponse struct {
	Code  string `json:"code"`
	Error string `json:"error"`
}

// ─── Intake ─────────────────────────────────────────────────────────────

// IntakeStatusResponse answers GET /api/ticket-intake.
type IntakeStatusResponse struct {
	// Enabled is the mail.ticket_intake.enabled setting as it is now.
	Enabled bool   `json:"enabled"`
	Reader  string `json:"reader"`
	// Position is the last outbox event intake took in; null until a first
	// pass said where to start.
	Position       *int64 `json:"position" tstype:"number | null,required"`
	NewestEventSeq int64  `json:"newest_event_seq"`
	// Counts is how many ledger rows are in each state.
	Counts map[string]int `json:"counts"`
}

// IntakeProcessRequest is the body of POST /api/ticket-intake/process.
type IntakeProcessRequest struct {
	// StartAfterSeq and StartAtNewest say where the first pass starts, and
	// are refused once intake has a position. StartAfterSeq 0 takes in every
	// message the mailbox ever announced; StartAtNewest only what comes
	// after now.
	StartAfterSeq *int64 `json:"start_after_seq,omitempty"`
	StartAtNewest bool   `json:"start_at_newest,omitempty"`
	// EventLimit bounds the outbox events read; 0 is 500.
	EventLimit int `json:"event_limit,omitempty"`
	// DecideLimit bounds the rows decided; 0 is 200.
	DecideLimit int `json:"decide_limit,omitempty"`
	// RetryUnmatched also looks again at rows waiting as no_thread_match,
	// ambiguous_thread or message_unreadable, after DecideAfter.
	RetryUnmatched bool  `json:"retry_unmatched,omitempty"`
	DecideAfter    int64 `json:"decide_after,omitempty"`
}

// IntakeProcessResponse says what one pass did.
type IntakeProcessResponse struct {
	TakenIn TakeInResult `json:"taken_in"`
	// EventsRemaining is how many outbox events are still unread.
	EventsRemaining int64 `json:"events_remaining"`
	// Settled is how many rows a dead request left in linking and this pass
	// finished.
	Settled int `json:"settled"`
	// Decided is how many pending rows this pass looked at.
	Decided int `json:"decided"`
	// Outcomes counts what became of the rows settled and decided: linked,
	// already_linked, changed_meanwhile, or a pending reason.
	Outcomes map[string]int `json:"outcomes"`
	// DecideNextAfter is the decide_after of the next pass when
	// MoreRowsToDecide; 0 otherwise.
	DecideNextAfter    int64 `json:"decide_next_after"`
	MoreRowsToDecide   bool  `json:"more_rows_to_decide"`
	MoreEventsToRead   bool  `json:"more_events_to_read"`
	RetryUnmatchedUsed bool  `json:"retry_unmatched_used"`
}

// IntakeMessagesResponse answers GET /api/ticket-intake/messages.
type IntakeMessagesResponse struct {
	Messages []IntakeMessage `json:"messages"`
	// NextAfter is the ?after= of the next page.
	NextAfter int64 `json:"next_after"`
}

// ThreadCandidate is one card an id of the message points at.
type ThreadCandidate struct {
	CardID string `json:"card_id"`
	// MatchedBy is one of ThreadMatchKinds; MatchedRef is the record the id
	// led to: an outbound message's id, or the locator of a stored message
	// the card links.
	MatchedBy  string `json:"matched_by"`
	MatchedRef string `json:"matched_ref"`
}

// IntakeMessageDetailResponse answers GET /api/ticket-intake/messages/{id}.
type IntakeMessageDetailResponse struct {
	Message IntakeMessage `json:"message"`
	// Identity is the message's own ids; null when the mailbox no longer
	// holds the message.
	Identity *MessageIdentity `json:"identity" tstype:"MessageIdentity | null,required"`
	// Candidates is the cards those ids point at that the caller may view.
	Candidates []ThreadCandidate `json:"candidates"`
}

// IntakeMessageResponse answers a person's link, dismiss or reopen.
type IntakeMessageResponse struct {
	Message IntakeMessage `json:"message"`
}

// IntakeStateChangedResponse is the 409 of a decision about a row that moved
// meanwhile, with the row as it is.
type IntakeStateChangedResponse struct {
	Code    string        `json:"code"`
	Error   string        `json:"error"`
	Message IntakeMessage `json:"message"`
}

// IntakeLinkRequest is the body of POST /api/ticket-intake/messages/{id}/link.
type IntakeLinkRequest struct {
	CardID string `json:"card_id"`
	Reason string `json:"reason"`
}

// ReasonRequest is the body of a decision that needs only its reason.
type ReasonRequest struct {
	Reason string `json:"reason"`
}

// IntakeDrift is one linked row whose card no longer links its message in
// issues, which is the truth about where a message sits.
type IntakeDrift struct {
	Message IntakeMessage `json:"message"`
	// CardsLinkingNow is every card that links the message now.
	CardsLinkingNow []string `json:"cards_linking_now"`
}

// IntakeDriftResponse answers GET /api/ticket-intake/drift.
type IntakeDriftResponse struct {
	// Checked is how many linked rows this page compared with issues.
	Checked   int           `json:"checked"`
	Drift     []IntakeDrift `json:"drift"`
	NextAfter int64         `json:"next_after"`
}

// SourceReconciliationRequest is the body of POST
// /api/ingress/reconciliations: what a source believes it delivered to one
// account.
type SourceReconciliationRequest struct {
	AccountID string                `json:"account_id"`
	Messages  []localmail.SourceRef `json:"messages"`
}

// SourceReconciliationResponse says what the mailbox holds for each.
type SourceReconciliationResponse struct {
	CredentialID string                  `json:"credential_id"`
	AccountID    string                  `json:"account_id"`
	Results      []localmail.SourceState `json:"results"`
	// Counts is how many results are in each state.
	Counts map[string]int `json:"counts"`
}

// ─── Reply drafts ───────────────────────────────────────────────────────

// CreateReplyDraftRequest is the body of POST /api/reply-drafts.
type CreateReplyDraftRequest struct {
	AccountID          string       `json:"account_id"`
	CardID             string       `json:"card_id"`
	InReplyToMessageID string       `json:"in_reply_to_message_id"`
	Content            ReplyContent `json:"content"`
	// ProvenanceKind and ProvenanceRef say what wrote the draft; they are
	// stored and never interpreted.
	ProvenanceKind string `json:"provenance_kind"`
	ProvenanceRef  string `json:"provenance_ref"`
}

// ReviseReplyDraftRequest is the body of POST /api/reply-drafts/{id}/revisions.
type ReviseReplyDraftRequest struct {
	// ExpectedRevision is the revision this edit was made from.
	ExpectedRevision int          `json:"expected_revision"`
	Content          ReplyContent `json:"content"`
}

// HandOffReplyDraftRequest is the body of POST /api/reply-drafts/{id}/hand-off.
type HandOffReplyDraftRequest struct {
	// Method is one of HandoffMethods.
	Method           string `json:"method"`
	ExpectedRevision int    `json:"expected_revision"`
	Reason           string `json:"reason"`
}

// AuthorizeReplyDraftRequest is the body of POST
// /api/reply-drafts/{id}/authorize: exactly what the person reviewed.
type AuthorizeReplyDraftRequest struct {
	Revision      int    `json:"revision"`
	PayloadSHA256 string `json:"payload_sha256"`
}

// ReplyDraftResponse answers a read or a change of one draft.
type ReplyDraftResponse struct {
	Draft ReplyDraft `json:"draft"`
}

// ReplyDraftsResponse answers GET /api/reply-drafts?card_id=.
type ReplyDraftsResponse struct {
	Drafts []ReplyDraft `json:"drafts"`
}

// ReplyDraftRevisionsResponse answers GET /api/reply-drafts/{id}/revisions.
type ReplyDraftRevisionsResponse struct {
	Revisions []ReplyDraftRevision `json:"revisions"`
}

// ReplyDraftRefusedResponse is the 412 stale_revision and the 409
// reply_draft_closed, each with the draft as it is.
type ReplyDraftRefusedResponse struct {
	Code  string     `json:"code"`
	Error string     `json:"error"`
	Draft ReplyDraft `json:"draft"`
}

// ReplyDraftHandoff is what a person's mail client needs to open a
// handed-off draft as a reply, and what this server cannot know about it
// afterwards.
type ReplyDraftHandoff struct {
	Method  string       `json:"method"`
	Content ReplyContent `json:"content"`
	// InReplyToRFCMessageID and References thread the reply under the
	// message it answers; empty when that message carries no Message-ID or
	// the mailbox no longer holds it.
	InReplyToRFCMessageID string   `json:"in_reply_to_rfc_message_id,omitempty"`
	References            []string `json:"references"`
	// Limits says, for a person, what handing off gives up.
	Limits string `json:"limits"`
}

// ReplyDraftHandoffResponse answers POST /api/reply-drafts/{id}/hand-off.
type ReplyDraftHandoffResponse struct {
	Draft   ReplyDraft        `json:"draft"`
	Handoff ReplyDraftHandoff `json:"handoff"`
}

// ReplyDraftAuthorizationResponse answers POST /api/reply-drafts/{id}/authorize.
type ReplyDraftAuthorizationResponse struct {
	Draft    ReplyDraft      `json:"draft"`
	Outbound OutboundMessage `json:"outbound"`
	// Replayed is true when this authorization was made before: the answer
	// is the stored outbound message and nothing was handed over again.
	Replayed bool `json:"replayed"`
}

// ─── Outbound ───────────────────────────────────────────────────────────

// OutboundMessageResponse answers a read or a change of one outbound message.
type OutboundMessageResponse struct {
	Outbound OutboundMessage `json:"outbound"`
}

// OutboundMessagesResponse answers GET /api/outbound.
type OutboundMessagesResponse struct {
	Outbound  []OutboundMessage `json:"outbound"`
	NextAfter int64             `json:"next_after"`
}

// OutboundReconcileRequest is the body of POST /api/outbound/{id}/reconcile:
// a person's statement of what became of an uncertain message.
type OutboundReconcileRequest struct {
	// Result is confirmed_sent or confirmed_not_sent.
	Result            string `json:"result"`
	Detail            string `json:"detail"`
	ProviderMessageID string `json:"provider_message_id"`
}

// OutboundStateRefusedResponse is the 409 of a change the message's state
// does not allow: outbound_state, or outbound_uncertain for a message nobody
// knows the fate of.
type OutboundStateRefusedResponse struct {
	Code  string `json:"code"`
	State string `json:"state"`
	Error string `json:"error"`
}

// OutboundProcessResponse says what one pass of the outbox did. A pass never
// hands a message to a transport.
type OutboundProcessResponse struct {
	// LeasesExpired is the outbound messages whose attempt ran out of time
	// with no answer, now uncertain.
	LeasesExpired []string `json:"leases_expired"`
	// Lookups counts the provider's answers about uncertain messages.
	Lookups              map[string]int `json:"lookups"`
	SentCopiesLinked     int            `json:"sent_copies_linked"`
	SentCopyLinkFailures int            `json:"sent_copy_link_failures"`
}

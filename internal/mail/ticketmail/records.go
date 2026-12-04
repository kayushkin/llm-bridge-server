package ticketmail

import (
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/mail/backend"
)

// The records of ticket mail and their vocabularies, as the routes answer
// them. generate-ts.sh renders this file and wire.go to ts/ticket-mail.ts;
// the store that reads and writes them is in intake.go and outbox.go.

// ─── The intake ledger ──────────────────────────────────────────────────

// Intake states.
const (
	// IntakePending: nothing links the message to a card yet.
	IntakePending = "pending"
	// IntakeLinking: this module recorded that it is about to ask issues for
	// the link. A row left here by a crash is settled by asking issues
	// whether the card links the message.
	IntakeLinking = "linking"
	// IntakeLinked: a card links the message.
	IntakeLinked = "linked"
	// IntakeNotATicket: a person said this message belongs to no ticket.
	IntakeNotATicket = "not_a_ticket"
	// IntakePurged: the message was purged from the mailbox.
	IntakePurged = "purged"
)

// IntakeStates is the whole vocabulary, in the order a row usually travels.
var IntakeStates = []string{IntakePending, IntakeLinking, IntakeLinked, IntakeNotATicket, IntakePurged}

// Why a pending message is still pending.
const (
	// PendingNotLookedAt: no pass has resolved its thread yet.
	PendingNotLookedAt = ""
	// PendingNoThreadMatch: no card links any message of its thread. It needs
	// a new ticket, or a person's decision.
	PendingNoThreadMatch = "no_thread_match"
	// PendingAmbiguousThread: messages of its thread sit on more than one
	// card, and this module does not choose between them.
	PendingAmbiguousThread = "ambiguous_thread"
	// PendingOwnerUnavailable: issues could not answer, or refused the link.
	PendingOwnerUnavailable = "owner_unavailable"
	// PendingMessageUnreadable: the message's own row could not be read.
	PendingMessageUnreadable = "message_unreadable"
)

// PendingReasons is the whole vocabulary.
var PendingReasons = []string{PendingNoThreadMatch, PendingAmbiguousThread, PendingOwnerUnavailable, PendingMessageUnreadable}

// How a message was matched to its card.
const (
	// MatchedByExistingLink: a card already linked this very message when
	// intake looked; someone else filed it.
	MatchedByExistingLink = "existing_link"
	// MatchedByOutboundMessage: the message is the sent copy of a reply this
	// module sent, or answers one, by Message-ID.
	MatchedByOutboundMessage = "outbound_message"
	// MatchedByInReplyTo and MatchedByReferences: a message named in its
	// In-Reply-To or References header is linked to the card.
	MatchedByInReplyTo  = "in_reply_to"
	MatchedByReferences = "references"
	// MatchedByProviderThread: a message of the same account with the same
	// provider thread id is linked to the card.
	MatchedByProviderThread = "provider_thread"
	// MatchedByPerson: a person named the card.
	MatchedByPerson = "person"
)

// ThreadMatchKinds is the whole vocabulary, strongest evidence first.
var ThreadMatchKinds = []string{MatchedByExistingLink, MatchedByOutboundMessage, MatchedByInReplyTo, MatchedByReferences, MatchedByProviderThread, MatchedByPerson}

// Who decided.
const (
	DecidedByThreadMatch = "thread_match"
	DecidedByPerson      = "person"
	DecidedByService     = "service"
)

// IntakeMessage is one row of the intake ledger.
type IntakeMessage struct {
	ID                string `json:"id"`
	AccountID         string `json:"account_id"`
	MessageID         string `json:"message_id"`
	Locator           string `json:"locator"`
	ProviderMessageID string `json:"provider_message_id,omitempty"`
	FirstEventSeq     int64  `json:"first_event_seq"`
	LastEventSeq      int64  `json:"last_event_seq"`
	LastRevision      int64  `json:"last_revision"`
	State             string `json:"state"`
	PendingReason     string `json:"pending_reason,omitempty"`
	// CardID is the card this module asked issues to link the message to.
	// Where the message sits now is issues' card link.
	CardID               string     `json:"card_id,omitempty"`
	MatchedBy            string     `json:"matched_by,omitempty"`
	MatchedRef           string     `json:"matched_ref,omitempty"`
	DecidedByKind        string     `json:"decided_by_kind,omitempty"`
	DecidedByPrincipalID string     `json:"decided_by_principal_id,omitempty"`
	DecidedReason        string     `json:"decided_reason,omitempty"`
	EffectStartedAt      *time.Time `json:"effect_started_at,omitempty"`
	CardLinkID           string     `json:"card_link_id,omitempty"`
	LastError            string     `json:"last_error,omitempty"`
	CreatedAt            time.Time  `json:"created_at"`
	UpdatedAt            time.Time  `json:"updated_at"`

	seq int64
}

// IntakeReader is the name of the one reader of the outbox this package runs.
const IntakeReader = "ticket-intake"

// TakeInResult says what one read of the outbox did.
type TakeInResult struct {
	// EventsRead is how many outbox events the pass read.
	EventsRead int `json:"events_read"`
	// MessagesAdded is how many messages the ledger saw for the first time.
	MessagesAdded int `json:"messages_added"`
	// MessagesPurged is how many ledger rows a purge event closed.
	MessagesPurged int `json:"messages_purged"`
	// Position is the last outbox event intake has taken in.
	Position int64 `json:"position"`
}

// MaxIntakePage bounds one list of the ledger.
const MaxIntakePage = 500

// MessageIdentity is what the mailbox says identifies a message and its
// thread. Every field is an id the sender or the provider assigned; none is
// derived from a subject or an address.
type MessageIdentity struct {
	AccountID string `json:"account_id"`
	ID        string `json:"id"`
	Locator   string `json:"locator"`
	// RFCMessageID is the Message-ID header, brackets stripped; empty when
	// the message carries none.
	RFCMessageID string `json:"rfc_message_id,omitempty"`
	// ThreadID is the provider's conversation id as the source gave it.
	ThreadID   string    `json:"thread_id,omitempty"`
	InReplyTo  string    `json:"in_reply_to,omitempty"`
	References []string  `json:"references,omitempty"`
	FolderID   string    `json:"folder_id,omitempty"`
	Date       time.Time `json:"date"`
}

// ─── Reply drafts and the outbox ────────────────────────────────────────

// Reply draft states.
const (
	// DraftOpen: being written and reviewed; nothing is queued.
	DraftOpen = "draft"
	// DraftAuthorized: a person authorized exactly one revision's text to be
	// sent; its outbound message says what became of it.
	DraftAuthorized = "authorized"
	// DraftHandedOff: a person took the text into their own mail client. This
	// module sends nothing and cannot say whether it was sent.
	DraftHandedOff = "handed_off"
	// DraftDiscarded: a person threw it away.
	DraftDiscarded = "discarded"
)

// ReplyDraftStates is the whole vocabulary.
var ReplyDraftStates = []string{DraftOpen, DraftAuthorized, DraftHandedOff, DraftDiscarded}

// Who controls a draft's text.
const (
	// ControlledByAgent: an agent or a service wrote it and may still revise
	// it.
	ControlledByAgent = "agent"
	// ControlledByPerson: a person wrote it, revised it or took it over.
	// From then on only people revise it.
	ControlledByPerson = "person"
)

// Author kinds.
const (
	AuthorPerson       = "person"
	AuthorSessionAgent = "session_agent"
	AuthorService      = "service"
)

// AuthorKinds is the whole vocabulary.
var AuthorKinds = []string{AuthorPerson, AuthorSessionAgent, AuthorService}

// Author is who wrote a draft or a revision of one.
type Author struct {
	Kind string `json:"kind"`
	// PrincipalID is the person, or the principal an agent's session runs
	// as; empty for the internal service.
	PrincipalID string `json:"principal_id,omitempty"`
	// SessionID is the agent's session, for a session agent.
	SessionID string `json:"session_id,omitempty"`
}

// Handoff methods: how a person took a draft out of this module.
const (
	// HandoffNativeMailClient: the person opened the text as a draft in their
	// own mail client (Outlook's native draft). Sending, and whether it was
	// sent, are that client's.
	HandoffNativeMailClient = "native_mail_client"
)

// HandoffMethods is the whole vocabulary.
var HandoffMethods = []string{HandoffNativeMailClient}

// Limits on a reply's text.
const (
	MaxReplyRecipients   = 100
	MaxReplySubjectBytes = 998
	MaxReplyBodyBytes    = 2 << 20
)

// ReplyContent is exactly what a reply would send: who to, and what it says.
type ReplyContent struct {
	To       []backend.Address `json:"to"`
	Cc       []backend.Address `json:"cc"`
	Bcc      []backend.Address `json:"bcc"`
	Subject  string            `json:"subject"`
	BodyText string            `json:"body_text"`
	// BodyHTML is optional; absent sends plain text only.
	BodyHTML *string `json:"body_html,omitempty"`
}

// ReplyDraft is a reply with its current revision's content.
type ReplyDraft struct {
	ID                 string `json:"id"`
	AccountID          string `json:"account_id"`
	CardID             string `json:"card_id"`
	InReplyToMessageID string `json:"in_reply_to_message_id"`
	InReplyToLocator   string `json:"in_reply_to_locator"`
	State              string `json:"state"`
	Revision           int    `json:"revision"`
	ControlledBy       string `json:"controlled_by"`
	// ProvenanceKind and ProvenanceRef say what the draft was made from,
	// such as an accepted suggestion and its id. Both empty for a reply a
	// person started.
	ProvenanceKind         string     `json:"provenance_kind,omitempty"`
	ProvenanceRef          string     `json:"provenance_ref,omitempty"`
	CreatedBy              Author     `json:"created_by"`
	TakenOverByPrincipalID string     `json:"taken_over_by_principal_id,omitempty"`
	TakenOverAt            *time.Time `json:"taken_over_at,omitempty"`
	ClosedByPrincipalID    string     `json:"closed_by_principal_id,omitempty"`
	ClosedReason           string     `json:"closed_reason,omitempty"`
	ClosedAt               *time.Time `json:"closed_at,omitempty"`
	HandoffMethod          string     `json:"handoff_method,omitempty"`
	CreatedAt              time.Time  `json:"created_at"`
	UpdatedAt              time.Time  `json:"updated_at"`

	// The current revision.
	Content           ReplyContent `json:"content"`
	PayloadSHA256     string       `json:"payload_sha256"`
	RevisionAuthor    Author       `json:"revision_author"`
	RevisionCreatedAt time.Time    `json:"revision_created_at"`

	seq int64
}

// ReplyDraftRevision is one text a draft has had.
type ReplyDraftRevision struct {
	DraftID       string       `json:"draft_id"`
	Revision      int          `json:"revision"`
	Content       ReplyContent `json:"content"`
	PayloadSHA256 string       `json:"payload_sha256"`
	Author        Author       `json:"author"`
	CreatedAt     time.Time    `json:"created_at"`
}

// Outbound states.
const (
	OutboundQueued    = "queued"
	OutboundSending   = "sending"
	OutboundSent      = "sent"
	OutboundFailed    = "failed"
	OutboundUncertain = "uncertain"
	OutboundNotSent   = "not_sent"
	OutboundCancelled = "cancelled"
)

// OutboundStates is the whole vocabulary.
var OutboundStates = []string{OutboundQueued, OutboundSending, OutboundSent, OutboundFailed, OutboundUncertain, OutboundNotSent, OutboundCancelled}

// Attempt outcomes.
const (
	// AttemptAccepted: the provider took the message.
	AttemptAccepted = "accepted"
	// AttemptRefused: the provider refused it before taking it, so nothing
	// left.
	AttemptRefused = "refused"
	// AttemptUncertain: the attempt began and nobody saw how it ended.
	AttemptUncertain = "uncertain"
)

// AttemptOutcomes is the whole vocabulary.
var AttemptOutcomes = []string{AttemptAccepted, AttemptRefused, AttemptUncertain}

// Reconciliation kinds and results.
const (
	// ReconciledByProviderLookup: a transport was asked by the Message-ID.
	ReconciledByProviderLookup = "provider_lookup"
	// ReconciledByPerson: a person said what they found.
	ReconciledByPerson = "person"
	// ReconciledBySentCopy: intake stored the reply's own copy from the
	// account's Sent folder, by its Message-ID.
	ReconciledBySentCopy = "sent_copy"

	ResultFound            = "found"
	ResultAbsent           = "absent"
	ResultUnknown          = "unknown"
	ResultConfirmedSent    = "confirmed_sent"
	ResultConfirmedNotSent = "confirmed_not_sent"
)

// ReconciliationKinds and ReconciliationResults are the whole vocabularies.
var (
	ReconciliationKinds   = []string{ReconciledByProviderLookup, ReconciledByPerson, ReconciledBySentCopy}
	ReconciliationResults = []string{ResultFound, ResultAbsent, ResultUnknown, ResultConfirmedSent, ResultConfirmedNotSent}
)

// Link states: whether the sent message is linked to its card in issues.
const (
	LinkNone   = "none"
	LinkLinked = "linked"
	LinkFailed = "failed"
)

// DeliveryAttempt is one time a transport was asked to send.
type DeliveryAttempt struct {
	Attempt              int        `json:"attempt"`
	StartedByPrincipalID string     `json:"started_by_principal_id"`
	StartedAt            time.Time  `json:"started_at"`
	LeaseExpiresAt       time.Time  `json:"lease_expires_at"`
	FinishedAt           *time.Time `json:"finished_at,omitempty"`
	// Outcome is empty while the attempt is in flight.
	Outcome           string `json:"outcome"`
	ProviderMessageID string `json:"provider_message_id,omitempty"`
	Detail            string `json:"detail,omitempty"`
}

// Reconciliation is one look at whether an uncertain send left.
type Reconciliation struct {
	Kind              string    `json:"kind"`
	Result            string    `json:"result"`
	ByPrincipalID     string    `json:"by_principal_id,omitempty"`
	ProviderMessageID string    `json:"provider_message_id,omitempty"`
	Detail            string    `json:"detail,omitempty"`
	CreatedAt         time.Time `json:"created_at"`
}

// OutboundMessage is one authorized reply and what became of it.
type OutboundMessage struct {
	ID                    string   `json:"id"`
	DraftID               string   `json:"draft_id"`
	DraftRevision         int      `json:"draft_revision"`
	AccountID             string   `json:"account_id"`
	CardID                string   `json:"card_id"`
	InReplyToMessageID    string   `json:"in_reply_to_message_id"`
	InReplyToLocator      string   `json:"in_reply_to_locator"`
	InReplyToRFCMessageID string   `json:"in_reply_to_rfc_message_id,omitempty"`
	References            []string `json:"references"`
	PayloadSHA256         string   `json:"payload_sha256"`
	// RFCMessageID is the Message-ID the reply carries, brackets stripped.
	RFCMessageID            string    `json:"rfc_message_id"`
	AuthorizedByPrincipalID string    `json:"authorized_by_principal_id"`
	AuthorizedAt            time.Time `json:"authorized_at"`
	State                   string    `json:"state"`
	ProviderMessageID       string    `json:"provider_message_id,omitempty"`
	ProviderThreadID        string    `json:"provider_thread_id,omitempty"`
	// SentMessageID is the id, in the account's own mailbox, of the stored
	// copy of what was sent; SentLocator is its locator. Empty until the
	// transport stores one or intake takes one in.
	SentMessageID string     `json:"sent_message_id,omitempty"`
	SentLocator   string     `json:"sent_locator,omitempty"`
	SentAt        *time.Time `json:"sent_at,omitempty"`
	// LinkState says whether the sent copy is linked to the card in issues.
	LinkState  string    `json:"link_state"`
	CardLinkID string    `json:"card_link_id,omitempty"`
	LastError  string    `json:"last_error,omitempty"`
	UpdatedAt  time.Time `json:"updated_at"`

	Attempts        []DeliveryAttempt `json:"attempts"`
	Reconciliations []Reconciliation  `json:"reconciliations"`

	seq      int64
	draftSeq int64
}

// MaxOutboundPage bounds one list of outbound messages.
const MaxOutboundPage = 200

package ticketmail

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/mail/backend"
	"github.com/kayushkin/llm-bridge-server/internal/mail/mailmodule"
)

// ============================ reply drafts ============================

// IsPerson reports whether a person, not an agent in their session, wrote it.
func (a Author) IsPerson() bool { return a.Kind == AuthorPerson }

// Validate refuses a reply nobody could send.
func (c ReplyContent) Validate() error {
	var problems []string
	if len(c.To) == 0 {
		problems = append(problems, "to needs at least one address")
	}
	if total := len(c.To) + len(c.Cc) + len(c.Bcc); total > MaxReplyRecipients {
		problems = append(problems, fmt.Sprintf("%d recipients is over the limit of %d", total, MaxReplyRecipients))
	}
	for _, list := range []struct {
		name      string
		addresses []backend.Address
	}{{"to", c.To}, {"cc", c.Cc}, {"bcc", c.Bcc}} {
		for index, address := range list.addresses {
			email := address.Email
			at := strings.LastIndex(email, "@")
			if at < 1 || at == len(email)-1 || strings.ContainsAny(email, " \t\r\n<>,;") {
				problems = append(problems, fmt.Sprintf("%s[%d].email %q is not an address", list.name, index, email))
			}
			if strings.ContainsAny(address.Name, "\r\n") {
				problems = append(problems, fmt.Sprintf("%s[%d].name holds a line break", list.name, index))
			}
		}
	}
	if strings.TrimSpace(c.Subject) == "" {
		problems = append(problems, "subject is required")
	}
	if len(c.Subject) > MaxReplySubjectBytes || strings.ContainsAny(c.Subject, "\r\n") {
		problems = append(problems, fmt.Sprintf("subject is one line of at most %d bytes", MaxReplySubjectBytes))
	}
	if strings.TrimSpace(c.BodyText) == "" {
		problems = append(problems, "body_text is required: every reply carries a plain text body")
	}
	htmlBytes := 0
	if c.BodyHTML != nil {
		htmlBytes = len(*c.BodyHTML)
	}
	if len(c.BodyText)+htmlBytes > MaxReplyBodyBytes {
		problems = append(problems, fmt.Sprintf("the bodies together are over %d bytes", MaxReplyBodyBytes))
	}
	if len(problems) > 0 {
		return errors.New(strings.Join(problems, "; "))
	}
	return nil
}

// normalized is the content with nil lists as empty ones, so the same reply
// always hashes and stores the same.
func (c ReplyContent) normalized() ReplyContent {
	for _, list := range []*[]backend.Address{&c.To, &c.Cc, &c.Bcc} {
		if *list == nil {
			*list = []backend.Address{}
		}
	}
	return c
}

// PayloadSHA256 is the hash of exactly what a reply would send: the account
// it leaves from, the message it answers and its content. An authorization
// names this hash, so what a person authorized is what they were shown.
func PayloadSHA256(accountID, inReplyToMessageID string, content ReplyContent) string {
	payload := struct {
		AccountID          string       `json:"account_id"`
		InReplyToMessageID string       `json:"in_reply_to_message_id"`
		Content            ReplyContent `json:"content"`
	}{accountID, inReplyToMessageID, content.normalized()}
	encoded, err := json.Marshal(payload)
	if err != nil {
		// Strings and lists of strings always encode.
		panic("ticketmail: encode a reply payload: " + err.Error())
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

// NewReplyDraft is what a draft is made from. The caller has checked the
// account, the card, the message and the author's right to write it.
type NewReplyDraft struct {
	AccountID          string
	CardID             string
	InReplyToMessageID string
	Content            ReplyContent
	Author             Author
	ProvenanceKind     string
	ProvenanceRef      string
}

func encodeAddresses(addresses []backend.Address) (string, error) {
	if addresses == nil {
		addresses = []backend.Address{}
	}
	encoded, err := json.Marshal(addresses)
	return string(encoded), err
}

type statementRunner interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func insertRevision(ctx context.Context, tx statementRunner, draftSeq int64, revision int, accountID, inReplyToMessageID string, content ReplyContent, author Author, now int64) error {
	to, errTo := encodeAddresses(content.To)
	cc, errCc := encodeAddresses(content.Cc)
	bcc, errBcc := encodeAddresses(content.Bcc)
	if err := errors.Join(errTo, errCc, errBcc); err != nil {
		return fmt.Errorf("ticketmail: encode the recipients: %w", err)
	}
	var html any
	if content.BodyHTML != nil {
		html = *content.BodyHTML
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO reply_draft_revisions (draft_seq, revision, to_addrs, cc_addrs, bcc_addrs,
		subject, body_text, body_html, payload_sha256, author_kind, author_principal_id, author_session_id, created_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`, draftSeq, revision, to, cc, bcc, content.Subject, content.BodyText, html,
		PayloadSHA256(accountID, inReplyToMessageID, content), author.Kind, author.PrincipalID, author.SessionID, now); err != nil {
		return fmt.Errorf("ticketmail: store revision %d of draft %d: %w", revision, draftSeq, err)
	}
	return nil
}

func controlOf(author Author) string {
	if author.IsPerson() {
		return ControlledByPerson
	}
	return ControlledByAgent
}

// CreateReplyDraft stores a new draft with its first revision.
func (s *Store) CreateReplyDraft(ctx context.Context, draft NewReplyDraft) (ReplyDraft, error) {
	now := nowMilliseconds()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ReplyDraft{}, fmt.Errorf("ticketmail: begin a draft: %w", err)
	}
	defer tx.Rollback()
	var seq int64
	if err := tx.QueryRowContext(ctx, `INSERT INTO reply_drafts (account_id, card_id, in_reply_to_message_id, state, revision,
		controlled_by, provenance_kind, provenance_ref, created_by_kind, created_by_principal_id, created_by_session_id, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?) RETURNING seq`, draft.AccountID, draft.CardID, draft.InReplyToMessageID, DraftOpen, 1,
		controlOf(draft.Author), draft.ProvenanceKind, draft.ProvenanceRef, draft.Author.Kind, draft.Author.PrincipalID,
		draft.Author.SessionID, now, now).Scan(&seq); err != nil {
		return ReplyDraft{}, fmt.Errorf("ticketmail: store a draft: %w", err)
	}
	if err := insertRevision(ctx, tx, seq, 1, draft.AccountID, draft.InReplyToMessageID, draft.Content, draft.Author, now); err != nil {
		return ReplyDraft{}, err
	}
	stored, err := readDraft(ctx, tx, seq, false)
	if err != nil {
		return ReplyDraft{}, err
	}
	if err := tx.Commit(); err != nil {
		return ReplyDraft{}, fmt.Errorf("ticketmail: commit a draft: %w", err)
	}
	return stored, nil
}

const draftColumns = `d.seq, d.account_id, d.card_id, d.in_reply_to_message_id, d.state, d.revision, d.controlled_by,
	d.provenance_kind, d.provenance_ref, d.created_by_kind, d.created_by_principal_id, d.created_by_session_id,
	d.taken_over_by_principal_id, d.taken_over_at, d.closed_by_principal_id, d.closed_reason, d.closed_at,
	d.handoff_method, d.created_at, d.updated_at,
	r.to_addrs, r.cc_addrs, r.bcc_addrs, r.subject, r.body_text, r.body_html, r.payload_sha256,
	r.author_kind, r.author_principal_id, r.author_session_id, r.created_at`

const draftJoin = ` FROM reply_drafts d JOIN reply_draft_revisions r ON r.draft_seq = d.seq AND r.revision = d.revision `

func decodeContent(to, cc, bcc, subject, bodyText string, bodyHTML sql.NullString) (ReplyContent, error) {
	content := ReplyContent{Subject: subject, BodyText: bodyText}
	for _, list := range []struct {
		raw string
		out *[]backend.Address
	}{{to, &content.To}, {cc, &content.Cc}, {bcc, &content.Bcc}} {
		if err := json.Unmarshal([]byte(list.raw), list.out); err != nil {
			return ReplyContent{}, fmt.Errorf("ticketmail: stored recipients are not a list: %w", err)
		}
	}
	if bodyHTML.Valid {
		html := bodyHTML.String
		content.BodyHTML = &html
	}
	return content.normalized(), nil
}

func scanDraft(scan func(...any) error) (ReplyDraft, error) {
	var draft ReplyDraft
	var takenOverAt, closedAt, createdAt, updatedAt, revisionCreatedAt int64
	var to, cc, bcc, subject, bodyText string
	var bodyHTML sql.NullString
	if err := scan(&draft.seq, &draft.AccountID, &draft.CardID, &draft.InReplyToMessageID, &draft.State, &draft.Revision,
		&draft.ControlledBy, &draft.ProvenanceKind, &draft.ProvenanceRef, &draft.CreatedBy.Kind, &draft.CreatedBy.PrincipalID,
		&draft.CreatedBy.SessionID, &draft.TakenOverByPrincipalID, &takenOverAt, &draft.ClosedByPrincipalID, &draft.ClosedReason,
		&closedAt, &draft.HandoffMethod, &createdAt, &updatedAt,
		&to, &cc, &bcc, &subject, &bodyText, &bodyHTML, &draft.PayloadSHA256,
		&draft.RevisionAuthor.Kind, &draft.RevisionAuthor.PrincipalID, &draft.RevisionAuthor.SessionID, &revisionCreatedAt); err != nil {
		return ReplyDraft{}, err
	}
	content, err := decodeContent(to, cc, bcc, subject, bodyText, bodyHTML)
	if err != nil {
		return ReplyDraft{}, err
	}
	draft.Content = content
	draft.ID = recordID(replyDraftIDPrefix, draft.seq)
	draft.InReplyToLocator = draft.AccountID + ":" + draft.InReplyToMessageID
	draft.TakenOverAt, draft.ClosedAt = optionalTimeOf(takenOverAt), optionalTimeOf(closedAt)
	draft.CreatedAt, draft.UpdatedAt, draft.RevisionCreatedAt = timeOf(createdAt), timeOf(updatedAt), timeOf(revisionCreatedAt)
	return draft, nil
}

// readDraft reads one draft; forUpdate locks its row to the end of tx.
func readDraft(ctx context.Context, tx statementRunner, seq int64, forUpdate bool) (ReplyDraft, error) {
	query := `SELECT ` + draftColumns + draftJoin + `WHERE d.seq = ?`
	if forUpdate {
		query += ` FOR UPDATE OF d`
	}
	draft, err := scanDraft(tx.QueryRowContext(ctx, query, seq).Scan)
	if err == sql.ErrNoRows {
		return ReplyDraft{}, ErrNotFound
	}
	if err != nil {
		return ReplyDraft{}, fmt.Errorf("ticketmail: read draft %d: %w", seq, err)
	}
	return draft, nil
}

// ReplyDraft reads one draft by id.
func (s *Store) ReplyDraft(ctx context.Context, id string) (ReplyDraft, error) {
	seq, ok := sequenceOfID(replyDraftIDPrefix, id)
	if !ok {
		return ReplyDraft{}, ErrNotFound
	}
	return readDraft(ctx, s.db, seq, false)
}

// ReplyDraftsOfCard is every draft written for a card, oldest first.
func (s *Store) ReplyDraftsOfCard(ctx context.Context, cardID string) ([]ReplyDraft, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+draftColumns+draftJoin+`WHERE d.card_id = ? ORDER BY d.seq`, cardID)
	if err != nil {
		return nil, fmt.Errorf("ticketmail: list the drafts of card %s: %w", cardID, err)
	}
	defer rows.Close()
	out := []ReplyDraft{}
	for rows.Next() {
		draft, err := scanDraft(rows.Scan)
		if err != nil {
			return nil, fmt.Errorf("ticketmail: scan a draft: %w", err)
		}
		out = append(out, draft)
	}
	return out, rows.Err()
}

// ReplyDraftRevisions is every text a draft has had, oldest first.
func (s *Store) ReplyDraftRevisions(ctx context.Context, id string) ([]ReplyDraftRevision, error) {
	seq, ok := sequenceOfID(replyDraftIDPrefix, id)
	if !ok {
		return nil, ErrNotFound
	}
	rows, err := s.db.QueryContext(ctx, `SELECT revision, to_addrs, cc_addrs, bcc_addrs, subject, body_text, body_html,
		payload_sha256, author_kind, author_principal_id, author_session_id, created_at
		FROM reply_draft_revisions WHERE draft_seq = ? ORDER BY revision`, seq)
	if err != nil {
		return nil, fmt.Errorf("ticketmail: list the revisions of %s: %w", id, err)
	}
	defer rows.Close()
	out := []ReplyDraftRevision{}
	for rows.Next() {
		revision := ReplyDraftRevision{DraftID: id}
		var to, cc, bcc, subject, bodyText string
		var bodyHTML sql.NullString
		var createdAt int64
		if err := rows.Scan(&revision.Revision, &to, &cc, &bcc, &subject, &bodyText, &bodyHTML, &revision.PayloadSHA256,
			&revision.Author.Kind, &revision.Author.PrincipalID, &revision.Author.SessionID, &createdAt); err != nil {
			return nil, fmt.Errorf("ticketmail: scan a revision: %w", err)
		}
		content, err := decodeContent(to, cc, bcc, subject, bodyText, bodyHTML)
		if err != nil {
			return nil, err
		}
		revision.Content, revision.CreatedAt = content, timeOf(createdAt)
		out = append(out, revision)
	}
	return out, rows.Err()
}

// ReplyDraftRevision reads one revision of a draft.
func (s *Store) ReplyDraftRevision(ctx context.Context, id string, revision int) (ReplyDraftRevision, error) {
	revisions, err := s.ReplyDraftRevisions(ctx, id)
	if err != nil {
		return ReplyDraftRevision{}, err
	}
	for _, stored := range revisions {
		if stored.Revision == revision {
			return stored, nil
		}
	}
	return ReplyDraftRevision{}, ErrNotFound
}

// Sequence is the message's number, the cursor of a list.
func (m OutboundMessage) Sequence() int64 { return m.seq }

// StaleRevisionError is a change planned against a revision that is no
// longer the draft's current one. It carries the draft as it is now.
type StaleRevisionError struct{ Current ReplyDraft }

func (e *StaleRevisionError) Error() string {
	return fmt.Sprintf("ticketmail: draft %s is at revision %d", e.Current.ID, e.Current.Revision)
}

// DraftClosedError is a change to a draft that is not open. It carries the
// draft as it is now.
type DraftClosedError struct{ Current ReplyDraft }

func (e *DraftClosedError) Error() string {
	return fmt.Sprintf("ticketmail: draft %s is %s", e.Current.ID, e.Current.State)
}

// ErrTakenOver is an agent's or a service's revision of a draft a person
// controls.
var ErrTakenOver = errors.New("ticketmail: a person controls this draft, and only people revise it now")

// ErrPayloadMismatch is an authorization that names a hash other than the
// current revision's: the person was shown something else.
var ErrPayloadMismatch = errors.New("ticketmail: the payload hash is not the current revision's")

// ErrRevisionAlreadyQueued is an authorization of a revision that was
// authorized before and whose send was cancelled or settled; a new send needs
// a new revision.
var ErrRevisionAlreadyQueued = errors.New("ticketmail: this revision was authorized before; revise the draft to send again")

// withDraft runs change on the draft's locked row in one transaction and
// answers the draft as it stands after it.
func (s *Store) withDraft(ctx context.Context, id string, change func(tx *mailmodule.Tx, draft ReplyDraft, now int64) error) (ReplyDraft, error) {
	seq, ok := sequenceOfID(replyDraftIDPrefix, id)
	if !ok {
		return ReplyDraft{}, ErrNotFound
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ReplyDraft{}, fmt.Errorf("ticketmail: begin a change to %s: %w", id, err)
	}
	defer tx.Rollback()
	draft, err := readDraft(ctx, tx, seq, true)
	if err != nil {
		return ReplyDraft{}, err
	}
	if err := change(tx, draft, nowMilliseconds()); err != nil {
		return ReplyDraft{}, err
	}
	changed, err := readDraft(ctx, tx, seq, false)
	if err != nil {
		return ReplyDraft{}, err
	}
	if err := tx.Commit(); err != nil {
		return ReplyDraft{}, fmt.Errorf("ticketmail: commit a change to %s: %w", id, err)
	}
	return changed, nil
}

// ReviseReplyDraft stores a new revision. expectedRevision is the revision
// the author read; a draft that moved on answers StaleRevisionError. A
// person's revision takes the draft over from an agent.
func (s *Store) ReviseReplyDraft(ctx context.Context, id string, expectedRevision int, content ReplyContent, author Author) (ReplyDraft, error) {
	return s.withDraft(ctx, id, func(tx *mailmodule.Tx, draft ReplyDraft, now int64) error {
		switch {
		case draft.State != DraftOpen:
			return &DraftClosedError{Current: draft}
		case draft.Revision != expectedRevision:
			return &StaleRevisionError{Current: draft}
		case !author.IsPerson() && draft.ControlledBy == ControlledByPerson:
			return ErrTakenOver
		}
		revision := draft.Revision + 1
		if err := insertRevision(ctx, tx, draft.seq, revision, draft.AccountID, draft.InReplyToMessageID, content, author, now); err != nil {
			return err
		}
		takenOverBy, takenOverAt := draft.TakenOverByPrincipalID, int64(0)
		if draft.TakenOverAt != nil {
			takenOverAt = draft.TakenOverAt.UnixMilli()
		}
		controlledBy := draft.ControlledBy
		if author.IsPerson() && draft.ControlledBy == ControlledByAgent {
			controlledBy, takenOverBy, takenOverAt = ControlledByPerson, author.PrincipalID, now
		}
		if _, err := tx.ExecContext(ctx, `UPDATE reply_drafts SET revision = ?, controlled_by = ?, taken_over_by_principal_id = ?,
			taken_over_at = ?, updated_at = ? WHERE seq = ?`, revision, controlledBy, takenOverBy, takenOverAt, now, draft.seq); err != nil {
			return fmt.Errorf("ticketmail: move draft %s to revision %d: %w", id, revision, err)
		}
		return nil
	})
}

// TakeOverReplyDraft puts a draft an agent controls under a person, without
// changing its text. A draft a person already controls is left as it is.
func (s *Store) TakeOverReplyDraft(ctx context.Context, id, principalID string) (ReplyDraft, error) {
	return s.withDraft(ctx, id, func(tx *mailmodule.Tx, draft ReplyDraft, now int64) error {
		if draft.State != DraftOpen {
			return &DraftClosedError{Current: draft}
		}
		if draft.ControlledBy == ControlledByPerson {
			return nil
		}
		if _, err := tx.ExecContext(ctx, `UPDATE reply_drafts SET controlled_by = ?, taken_over_by_principal_id = ?, taken_over_at = ?,
			updated_at = ? WHERE seq = ?`, ControlledByPerson, principalID, now, now, draft.seq); err != nil {
			return fmt.Errorf("ticketmail: take over draft %s: %w", id, err)
		}
		return nil
	})
}

// CloseReplyDraft ends an open draft as discarded or handed off.
func (s *Store) CloseReplyDraft(ctx context.Context, id, toState, principalID, reason, handoffMethod string) (ReplyDraft, error) {
	if toState != DraftDiscarded && toState != DraftHandedOff {
		return ReplyDraft{}, fmt.Errorf("ticketmail: a draft closes as %s or %s, not %q", DraftDiscarded, DraftHandedOff, toState)
	}
	return s.withDraft(ctx, id, func(tx *mailmodule.Tx, draft ReplyDraft, now int64) error {
		if draft.State != DraftOpen {
			return &DraftClosedError{Current: draft}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE reply_drafts SET state = ?, closed_by_principal_id = ?, closed_reason = ?, closed_at = ?,
			handoff_method = ?, updated_at = ? WHERE seq = ?`, toState, principalID, reason, now, handoffMethod, now, draft.seq); err != nil {
			return fmt.Errorf("ticketmail: close draft %s: %w", id, err)
		}
		return nil
	})
}

// Authorization is a person's permission to send one revision, exactly.
type Authorization struct {
	PrincipalID string
	// Revision and PayloadSHA256 name what the person was shown.
	Revision      int
	PayloadSHA256 string
	// RFCMessageID is the Message-ID the reply will carry, minted by the
	// caller. InReplyToRFCMessageID and References thread it under the
	// message it answers, read from that message now.
	RFCMessageID          string
	InReplyToRFCMessageID string
	References            []string
}

// AuthorizeReplyDraft queues one revision of an open draft to be sent, in
// one transaction on the draft's locked row: of two authorizations at once,
// one queues the reply and the other is answered with what the first did.
// The same person naming the same revision and hash again is a replay and
// answers the stored message with replayed true. Anything else on a draft
// that is no longer open is DraftClosedError.
func (s *Store) AuthorizeReplyDraft(ctx context.Context, id string, authorization Authorization) (draft ReplyDraft, outbound OutboundMessage, replayed bool, err error) {
	var outboundSeq int64
	draft, err = s.withDraft(ctx, id, func(tx *mailmodule.Tx, current ReplyDraft, now int64) error {
		if current.State == DraftAuthorized {
			var authorizedBy, hash string
			var revision int
			lookupErr := tx.QueryRowContext(ctx, `SELECT seq, authorized_by_principal_id, payload_sha256, draft_revision FROM outbound_messages
				WHERE draft_seq = ? AND draft_revision = ?`, current.seq, current.Revision).Scan(&outboundSeq, &authorizedBy, &hash, &revision)
			if lookupErr != nil {
				return fmt.Errorf("ticketmail: read the outbound message of authorized draft %s: %w", id, lookupErr)
			}
			if authorizedBy == authorization.PrincipalID && hash == authorization.PayloadSHA256 && revision == authorization.Revision {
				replayed = true
				return nil
			}
			return &DraftClosedError{Current: current}
		}
		switch {
		case current.State != DraftOpen:
			return &DraftClosedError{Current: current}
		case current.Revision != authorization.Revision:
			return &StaleRevisionError{Current: current}
		case current.PayloadSHA256 != authorization.PayloadSHA256:
			return ErrPayloadMismatch
		}
		references, encodeErr := json.Marshal(nonNilStrings(authorization.References))
		if encodeErr != nil {
			return fmt.Errorf("ticketmail: encode the references: %w", encodeErr)
		}
		insertErr := tx.QueryRowContext(ctx, `INSERT INTO outbound_messages (draft_seq, draft_revision, account_id, card_id,
			in_reply_to_message_id, in_reply_to_rfc_message_id, references_ids, payload_sha256, rfc_message_id,
			authorized_by_principal_id, authorized_at, state, updated_at)
			VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?) RETURNING seq`, current.seq, current.Revision, current.AccountID, current.CardID,
			current.InReplyToMessageID, authorization.InReplyToRFCMessageID, string(references), current.PayloadSHA256,
			authorization.RFCMessageID, authorization.PrincipalID, now, OutboundQueued, now).Scan(&outboundSeq)
		if mailmodule.IsUniqueViolation(insertErr) {
			return ErrRevisionAlreadyQueued
		}
		if insertErr != nil {
			return fmt.Errorf("ticketmail: queue draft %s: %w", id, insertErr)
		}
		if _, updateErr := tx.ExecContext(ctx, `UPDATE reply_drafts SET state = ?, updated_at = ? WHERE seq = ?`, DraftAuthorized, now, current.seq); updateErr != nil {
			return fmt.Errorf("ticketmail: mark draft %s authorized: %w", id, updateErr)
		}
		return nil
	})
	if err != nil {
		return ReplyDraft{}, OutboundMessage{}, false, err
	}
	outbound, err = s.outboundBySequence(ctx, outboundSeq)
	if err != nil {
		return ReplyDraft{}, OutboundMessage{}, false, err
	}
	return draft, outbound, replayed, nil
}

func nonNilStrings(values []string) []string {
	if values == nil {
		return []string{}
	}
	return values
}

// ============================ outbound messages ============================

const outboundColumns = `seq, draft_seq, draft_revision, account_id, card_id, in_reply_to_message_id, in_reply_to_rfc_message_id,
	references_ids, payload_sha256, rfc_message_id, authorized_by_principal_id, authorized_at, state, provider_message_id,
	provider_thread_id, sent_message_id, sent_at, link_state, card_link_id, last_error, updated_at`

func scanOutbound(scan func(...any) error) (OutboundMessage, error) {
	var message OutboundMessage
	var references string
	var authorizedAt, sentAt, updatedAt int64
	if err := scan(&message.seq, &message.draftSeq, &message.DraftRevision, &message.AccountID, &message.CardID,
		&message.InReplyToMessageID, &message.InReplyToRFCMessageID, &references, &message.PayloadSHA256, &message.RFCMessageID,
		&message.AuthorizedByPrincipalID, &authorizedAt, &message.State, &message.ProviderMessageID, &message.ProviderThreadID,
		&message.SentMessageID, &sentAt, &message.LinkState, &message.CardLinkID, &message.LastError, &updatedAt); err != nil {
		return OutboundMessage{}, err
	}
	if err := json.Unmarshal([]byte(references), &message.References); err != nil {
		return OutboundMessage{}, fmt.Errorf("ticketmail: stored references are not a list: %w", err)
	}
	message.References = nonNilStrings(message.References)
	message.ID = recordID(outboundIDPrefix, message.seq)
	message.DraftID = recordID(replyDraftIDPrefix, message.draftSeq)
	message.InReplyToLocator = message.AccountID + ":" + message.InReplyToMessageID
	if message.SentMessageID != "" {
		message.SentLocator = message.AccountID + ":" + message.SentMessageID
	}
	message.AuthorizedAt, message.SentAt, message.UpdatedAt = timeOf(authorizedAt), optionalTimeOf(sentAt), timeOf(updatedAt)
	message.Attempts, message.Reconciliations = []DeliveryAttempt{}, []Reconciliation{}
	return message, nil
}

// fillHistory reads a message's attempts and reconciliations.
func (s *Store) fillHistory(ctx context.Context, message *OutboundMessage) error {
	attempts, err := s.db.QueryContext(ctx, `SELECT attempt, started_by_principal_id, started_at, lease_expires_at, finished_at,
		outcome, provider_message_id, detail FROM outbound_delivery_attempts WHERE outbound_seq = ? ORDER BY attempt`, message.seq)
	if err != nil {
		return fmt.Errorf("ticketmail: read the attempts of %s: %w", message.ID, err)
	}
	for attempts.Next() {
		var attempt DeliveryAttempt
		var startedAt, leaseExpiresAt, finishedAt int64
		if err := attempts.Scan(&attempt.Attempt, &attempt.StartedByPrincipalID, &startedAt, &leaseExpiresAt, &finishedAt,
			&attempt.Outcome, &attempt.ProviderMessageID, &attempt.Detail); err != nil {
			attempts.Close()
			return fmt.Errorf("ticketmail: scan an attempt: %w", err)
		}
		attempt.StartedAt, attempt.LeaseExpiresAt, attempt.FinishedAt = timeOf(startedAt), timeOf(leaseExpiresAt), optionalTimeOf(finishedAt)
		message.Attempts = append(message.Attempts, attempt)
	}
	attempts.Close()
	if err := attempts.Err(); err != nil {
		return fmt.Errorf("ticketmail: read the attempts of %s: %w", message.ID, err)
	}
	reconciliations, err := s.db.QueryContext(ctx, `SELECT kind, result, by_principal_id, provider_message_id, detail, created_at
		FROM outbound_reconciliations WHERE outbound_seq = ? ORDER BY seq`, message.seq)
	if err != nil {
		return fmt.Errorf("ticketmail: read the reconciliations of %s: %w", message.ID, err)
	}
	defer reconciliations.Close()
	for reconciliations.Next() {
		var reconciliation Reconciliation
		var createdAt int64
		if err := reconciliations.Scan(&reconciliation.Kind, &reconciliation.Result, &reconciliation.ByPrincipalID,
			&reconciliation.ProviderMessageID, &reconciliation.Detail, &createdAt); err != nil {
			return fmt.Errorf("ticketmail: scan a reconciliation: %w", err)
		}
		reconciliation.CreatedAt = timeOf(createdAt)
		message.Reconciliations = append(message.Reconciliations, reconciliation)
	}
	return reconciliations.Err()
}

func (s *Store) outboundBySequence(ctx context.Context, seq int64) (OutboundMessage, error) {
	message, err := scanOutbound(s.db.QueryRowContext(ctx, `SELECT `+outboundColumns+` FROM outbound_messages WHERE seq = ?`, seq).Scan)
	if err == sql.ErrNoRows {
		return OutboundMessage{}, ErrNotFound
	}
	if err != nil {
		return OutboundMessage{}, fmt.Errorf("ticketmail: read outbound message %d: %w", seq, err)
	}
	if err := s.fillHistory(ctx, &message); err != nil {
		return OutboundMessage{}, err
	}
	return message, nil
}

// Outbound reads one outbound message with its history.
func (s *Store) Outbound(ctx context.Context, id string) (OutboundMessage, error) {
	seq, ok := sequenceOfID(outboundIDPrefix, id)
	if !ok {
		return OutboundMessage{}, ErrNotFound
	}
	return s.outboundBySequence(ctx, seq)
}

// OutboundFilter narrows a list of outbound messages. Empty fields do not
// filter.
type OutboundFilter struct {
	State     string
	CardID    string
	AccountID string
	DraftID   string
	// RFCMessageIDs keeps messages carrying exactly one of these Message-IDs.
	RFCMessageIDs []string
	// NeedsCardLink keeps sent messages whose stored copy is known and not
	// yet linked to the card.
	NeedsCardLink bool
	After         int64
}

// ListOutbound reads outbound messages oldest first, each with its history.
func (s *Store) ListOutbound(ctx context.Context, filter OutboundFilter, limit int) ([]OutboundMessage, error) {
	switch {
	case limit == 0:
		limit = MaxOutboundPage
	case limit < 0 || limit > MaxOutboundPage:
		return nil, fmt.Errorf("ticketmail: limit must be between 1 and %d, got %d", MaxOutboundPage, limit)
	}
	query := `SELECT ` + outboundColumns + ` FROM outbound_messages WHERE seq > ?`
	args := []any{filter.After}
	for _, condition := range []struct{ column, value string }{
		{"state", filter.State}, {"card_id", filter.CardID}, {"account_id", filter.AccountID},
	} {
		if condition.value != "" {
			query += ` AND ` + condition.column + ` = ?`
			args = append(args, condition.value)
		}
	}
	if filter.DraftID != "" {
		draftSeq, ok := sequenceOfID(replyDraftIDPrefix, filter.DraftID)
		if !ok {
			return []OutboundMessage{}, nil
		}
		query += ` AND draft_seq = ?`
		args = append(args, draftSeq)
	}
	if filter.RFCMessageIDs != nil {
		if len(filter.RFCMessageIDs) == 0 {
			return []OutboundMessage{}, nil
		}
		query += ` AND rfc_message_id IN (` + placeholders(len(filter.RFCMessageIDs)) + `)`
		for _, id := range filter.RFCMessageIDs {
			args = append(args, id)
		}
	}
	if filter.NeedsCardLink {
		query += ` AND state = ? AND link_state <> ? AND sent_message_id <> ''`
		args = append(args, OutboundSent, LinkLinked)
	}
	query += ` ORDER BY seq LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("ticketmail: list outbound messages: %w", err)
	}
	out := []OutboundMessage{}
	for rows.Next() {
		message, err := scanOutbound(rows.Scan)
		if err != nil {
			rows.Close()
			return nil, fmt.Errorf("ticketmail: scan an outbound message: %w", err)
		}
		out = append(out, message)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("ticketmail: list outbound messages: %w", err)
	}
	for index := range out {
		if err := s.fillHistory(ctx, &out[index]); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// withOutbound runs change on the message's locked row in one transaction
// and answers the message as it stands after it.
func (s *Store) withOutbound(ctx context.Context, id string, change func(tx *mailmodule.Tx, message OutboundMessage, now int64) error) (OutboundMessage, error) {
	seq, ok := sequenceOfID(outboundIDPrefix, id)
	if !ok {
		return OutboundMessage{}, ErrNotFound
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return OutboundMessage{}, fmt.Errorf("ticketmail: begin a change to %s: %w", id, err)
	}
	defer tx.Rollback()
	message, err := scanOutbound(tx.QueryRowContext(ctx, `SELECT `+outboundColumns+` FROM outbound_messages WHERE seq = ? FOR UPDATE`, seq).Scan)
	if err == sql.ErrNoRows {
		return OutboundMessage{}, ErrNotFound
	}
	if err != nil {
		return OutboundMessage{}, fmt.Errorf("ticketmail: lock %s: %w", id, err)
	}
	if err := change(tx, message, nowMilliseconds()); err != nil {
		return OutboundMessage{}, err
	}
	if err := tx.Commit(); err != nil {
		return OutboundMessage{}, fmt.Errorf("ticketmail: commit a change to %s: %w", id, err)
	}
	return s.outboundBySequence(ctx, seq)
}

// OutboundStateError is a change to an outbound message that is not in a
// state the change starts from. It carries the state it is in.
type OutboundStateError struct {
	ID, State string
	Needed    []string
}

func (e *OutboundStateError) Error() string {
	return fmt.Sprintf("ticketmail: %s is %s, and this needs it %s", e.ID, e.State, strings.Join(e.Needed, " or "))
}

func requireOutboundState(message OutboundMessage, needed ...string) error {
	for _, state := range needed {
		if message.State == state {
			return nil
		}
	}
	return &OutboundStateError{ID: message.ID, State: message.State, Needed: needed}
}

// BeginAttempt records, before a transport is called, that a send is
// starting: the message goes from queued to sending and gets an attempt whose
// lease says by when the transport must have answered. Of two callers at
// once, one begins and the other gets OutboundStateError.
func (s *Store) BeginAttempt(ctx context.Context, id, startedByPrincipalID string, lease time.Duration) (OutboundMessage, int, error) {
	attempt := 0
	message, err := s.withOutbound(ctx, id, func(tx *mailmodule.Tx, message OutboundMessage, now int64) error {
		if err := requireOutboundState(message, OutboundQueued); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(attempt), 0) + 1 FROM outbound_delivery_attempts WHERE outbound_seq = ?`,
			message.seq).Scan(&attempt); err != nil {
			return fmt.Errorf("ticketmail: number the attempt of %s: %w", id, err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO outbound_delivery_attempts (outbound_seq, attempt, started_by_principal_id, started_at, lease_expires_at)
			VALUES (?,?,?,?,?)`, message.seq, attempt, startedByPrincipalID, now, now+lease.Milliseconds()); err != nil {
			return fmt.Errorf("ticketmail: record attempt %d of %s: %w", attempt, id, err)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE outbound_messages SET state = ?, last_error = '', updated_at = ? WHERE seq = ?`,
			OutboundSending, now, message.seq); err != nil {
			return fmt.Errorf("ticketmail: mark %s sending: %w", id, err)
		}
		return nil
	})
	return message, attempt, err
}

// ProviderReceipt is what a provider says identifies a message it took or
// holds.
type ProviderReceipt struct {
	ProviderMessageID string
	ProviderThreadID  string
	// SentMessageID is the id of the sent copy in the account's own mailbox
	// here, when the transport stored one.
	SentMessageID string
}

// FinishAttempt records how an attempt ended. An attempt whose lease already
// ran out was settled as uncertain by ExpireLeases, and a late answer for it
// is OutboundStateError: the message waits for reconciliation, which is where
// a late "accepted" belongs.
func (s *Store) FinishAttempt(ctx context.Context, id string, attempt int, outcome string, receipt ProviderReceipt, detail string) (OutboundMessage, error) {
	toState, known := map[string]string{AttemptAccepted: OutboundSent, AttemptRefused: OutboundFailed, AttemptUncertain: OutboundUncertain}[outcome]
	if !known {
		return OutboundMessage{}, fmt.Errorf("ticketmail: an attempt ends %s, not %q", strings.Join(AttemptOutcomes, ", "), outcome)
	}
	return s.withOutbound(ctx, id, func(tx *mailmodule.Tx, message OutboundMessage, now int64) error {
		if err := requireOutboundState(message, OutboundSending); err != nil {
			return err
		}
		finished, err := tx.ExecContext(ctx, `UPDATE outbound_delivery_attempts SET outcome = ?, finished_at = ?, provider_message_id = ?, detail = ?
			WHERE outbound_seq = ? AND attempt = ? AND outcome = ''`, outcome, now, receipt.ProviderMessageID, detail, message.seq, attempt)
		if err != nil {
			return fmt.Errorf("ticketmail: finish attempt %d of %s: %w", attempt, id, err)
		}
		if affected, _ := finished.RowsAffected(); affected == 0 {
			return &OutboundStateError{ID: message.ID, State: message.State, Needed: []string{"sending under attempt " + fmt.Sprint(attempt)}}
		}
		sentAt, lastError := int64(0), detail
		if outcome == AttemptAccepted {
			sentAt, lastError = now, ""
		}
		if _, err := tx.ExecContext(ctx, `UPDATE outbound_messages SET state = ?, provider_message_id = ?, provider_thread_id = ?,
			sent_message_id = ?, sent_at = ?, last_error = ?, updated_at = ? WHERE seq = ?`, toState, receipt.ProviderMessageID,
			receipt.ProviderThreadID, receipt.SentMessageID, sentAt, lastError, now, message.seq); err != nil {
			return fmt.Errorf("ticketmail: record the end of attempt %d of %s: %w", attempt, id, err)
		}
		return nil
	})
}

// ExpireLeases settles every attempt whose lease ran out with no answer as
// uncertain, and its message with it. It answers the ids it settled. A send
// cut off by a crash or a restart is found here, by the next pass of any
// process.
func (s *Store) ExpireLeases(ctx context.Context) ([]string, error) {
	now := nowMilliseconds()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("ticketmail: begin expiring leases: %w", err)
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `UPDATE outbound_delivery_attempts SET outcome = ?, finished_at = ?, detail = ?
		WHERE outcome = '' AND lease_expires_at < ? RETURNING outbound_seq`, AttemptUncertain, now,
		"the attempt's lease ran out with no answer recorded: the process sending it stopped, or the transport never answered", now)
	if err != nil {
		return nil, fmt.Errorf("ticketmail: expire attempt leases: %w", err)
	}
	var sequences []int64
	for rows.Next() {
		var seq int64
		if err := rows.Scan(&seq); err != nil {
			rows.Close()
			return nil, fmt.Errorf("ticketmail: scan an expired attempt: %w", err)
		}
		sequences = append(sequences, seq)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("ticketmail: expire attempt leases: %w", err)
	}
	ids := make([]string, 0, len(sequences))
	for _, seq := range sequences {
		if _, err := tx.ExecContext(ctx, `UPDATE outbound_messages SET state = ?, last_error = ?, updated_at = ? WHERE seq = ? AND state = ?`,
			OutboundUncertain, "an attempt began and nobody saw how it ended", now, seq, OutboundSending); err != nil {
			return nil, fmt.Errorf("ticketmail: mark outbound message %d uncertain: %w", seq, err)
		}
		ids = append(ids, recordID(outboundIDPrefix, seq))
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("ticketmail: commit expiring leases: %w", err)
	}
	return ids, nil
}

// Reconcile records one look at an uncertain send and what it settles: found
// or confirmed_sent makes it sent, absent or confirmed_not_sent makes it
// not_sent, and unknown leaves it uncertain.
func (s *Store) Reconcile(ctx context.Context, id string, reconciliation Reconciliation, receipt ProviderReceipt) (OutboundMessage, error) {
	return s.withOutbound(ctx, id, func(tx *mailmodule.Tx, message OutboundMessage, now int64) error {
		if err := requireOutboundState(message, OutboundUncertain); err != nil {
			return err
		}
		return applyReconciliation(ctx, tx, message, reconciliation, receipt, now)
	})
}

func applyReconciliation(ctx context.Context, tx *mailmodule.Tx, message OutboundMessage, reconciliation Reconciliation, receipt ProviderReceipt, now int64) error {
	if _, err := tx.ExecContext(ctx, `INSERT INTO outbound_reconciliations (outbound_seq, kind, result, by_principal_id, provider_message_id, detail, created_at)
		VALUES (?,?,?,?,?,?,?)`, message.seq, reconciliation.Kind, reconciliation.Result, reconciliation.ByPrincipalID,
		receipt.ProviderMessageID, reconciliation.Detail, now); err != nil {
		return fmt.Errorf("ticketmail: record a reconciliation of %s: %w", message.ID, err)
	}
	switch reconciliation.Result {
	case ResultFound, ResultConfirmedSent:
		providerMessageID, providerThreadID, sentMessageID := message.ProviderMessageID, message.ProviderThreadID, message.SentMessageID
		if receipt.ProviderMessageID != "" {
			providerMessageID = receipt.ProviderMessageID
		}
		if receipt.ProviderThreadID != "" {
			providerThreadID = receipt.ProviderThreadID
		}
		if receipt.SentMessageID != "" {
			sentMessageID = receipt.SentMessageID
		}
		if _, err := tx.ExecContext(ctx, `UPDATE outbound_messages SET state = ?, provider_message_id = ?, provider_thread_id = ?,
			sent_message_id = ?, sent_at = ?, last_error = '', updated_at = ? WHERE seq = ?`, OutboundSent, providerMessageID,
			providerThreadID, sentMessageID, now, now, message.seq); err != nil {
			return fmt.Errorf("ticketmail: mark %s sent: %w", message.ID, err)
		}
	case ResultAbsent, ResultConfirmedNotSent:
		if _, err := tx.ExecContext(ctx, `UPDATE outbound_messages SET state = ?, last_error = ?, updated_at = ? WHERE seq = ?`,
			OutboundNotSent, "settled as not sent: "+reconciliation.Detail, now, message.seq); err != nil {
			return fmt.Errorf("ticketmail: mark %s not sent: %w", message.ID, err)
		}
	case ResultUnknown:
	default:
		return fmt.Errorf("ticketmail: a reconciliation ends %s, not %q", strings.Join(ReconciliationResults, ", "), reconciliation.Result)
	}
	return nil
}

// RecordSentCopy records that the mailbox now holds the reply's own copy, by
// its Message-ID. inSentFolder says the copy sits in the account's Sent
// folder, which is evidence the reply left: an uncertain send is then settled
// as sent. A copy anywhere else settles nothing. The answer says whether
// anything changed.
func (s *Store) RecordSentCopy(ctx context.Context, id, sentMessageID string, inSentFolder bool) (OutboundMessage, bool, error) {
	changed := false
	message, err := s.withOutbound(ctx, id, func(tx *mailmodule.Tx, message OutboundMessage, now int64) error {
		if message.SentMessageID != sentMessageID {
			if _, err := tx.ExecContext(ctx, `UPDATE outbound_messages SET sent_message_id = ?, updated_at = ? WHERE seq = ?`,
				sentMessageID, now, message.seq); err != nil {
				return fmt.Errorf("ticketmail: record the sent copy of %s: %w", message.ID, err)
			}
			message.SentMessageID = sentMessageID
			changed = true
		}
		if inSentFolder && message.State == OutboundUncertain {
			changed = true
			return applyReconciliation(ctx, tx, message, Reconciliation{Kind: ReconciledBySentCopy, Result: ResultFound,
				Detail: "the account's Sent folder holds a message with this Message-ID: " + message.AccountID + ":" + sentMessageID},
				ProviderReceipt{SentMessageID: sentMessageID}, now)
		}
		return nil
	})
	return message, changed, err
}

// Requeue puts a failed or not_sent message back in the queue: a person's
// decision to try again. An uncertain message is never requeued; it is
// reconciled first.
func (s *Store) Requeue(ctx context.Context, id string) (OutboundMessage, error) {
	return s.withOutbound(ctx, id, func(tx *mailmodule.Tx, message OutboundMessage, now int64) error {
		if err := requireOutboundState(message, OutboundFailed, OutboundNotSent); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE outbound_messages SET state = ?, updated_at = ? WHERE seq = ?`, OutboundQueued, now, message.seq); err != nil {
			return fmt.Errorf("ticketmail: requeue %s: %w", message.ID, err)
		}
		return nil
	})
}

// Cancel withdraws a message no attempt has started on, or one that failed or
// settled as not sent, and reopens its draft. The draft's revision stays
// spent: a new send needs a new revision.
func (s *Store) Cancel(ctx context.Context, id, reason string) (OutboundMessage, error) {
	return s.withOutbound(ctx, id, func(tx *mailmodule.Tx, message OutboundMessage, now int64) error {
		if err := requireOutboundState(message, OutboundQueued, OutboundFailed, OutboundNotSent); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE outbound_messages SET state = ?, last_error = ?, updated_at = ? WHERE seq = ?`,
			OutboundCancelled, "cancelled: "+reason, now, message.seq); err != nil {
			return fmt.Errorf("ticketmail: cancel %s: %w", message.ID, err)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE reply_drafts SET state = ?, updated_at = ? WHERE seq = ? AND state = ?`,
			DraftOpen, now, message.draftSeq, DraftAuthorized); err != nil {
			return fmt.Errorf("ticketmail: reopen the draft of %s: %w", message.ID, err)
		}
		return nil
	})
}

// RecordCardLink records whether issues linked the sent copy to the card.
func (s *Store) RecordCardLink(ctx context.Context, id, linkState, cardLinkID, lastError string) (OutboundMessage, error) {
	return s.withOutbound(ctx, id, func(tx *mailmodule.Tx, message OutboundMessage, now int64) error {
		if _, err := tx.ExecContext(ctx, `UPDATE outbound_messages SET link_state = ?, card_link_id = ?, last_error = ?, updated_at = ? WHERE seq = ?`,
			linkState, cardLinkID, lastError, now, message.seq); err != nil {
			return fmt.Errorf("ticketmail: record the card link of %s: %w", message.ID, err)
		}
		return nil
	})
}

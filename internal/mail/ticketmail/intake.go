// Package ticketmail keeps the two records that tie mail to tickets: the
// intake ledger, which says what was decided about each stored message, and
// the reply outbox, which holds the replies people review and authorize and
// what became of each one sent.
//
// It stores no ticket: a card, a board and a person are named by the ids
// their owners gave them, and a card is changed only by asking issues. It
// reads a message's own ids from the local mailbox's tables, which live in
// the same module.
package ticketmail

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/mail/mailmodule"
)

// Store is the intake ledger and the reply outbox over the mail module.
type Store struct {
	db *mailmodule.DB
}

// New is the store over the mail module's connection.
func New(db *mailmodule.DB) *Store {
	if db == nil {
		panic("ticketmail: New needs the mail module's connection")
	}
	return &Store{db: db}
}

// ============================ ids ============================

const (
	intakeIDPrefix     = "mail_intake_"
	replyDraftIDPrefix = "reply_draft_"
	outboundIDPrefix   = "outbound_mail_"
)

var recordIDPattern = regexp.MustCompile(`^[a-z_]+_([0-9]{6,})$`)

func recordID(prefix string, seq int64) string { return fmt.Sprintf("%s%06d", prefix, seq) }

// sequenceOfID reads the number out of an id with this prefix.
func sequenceOfID(prefix, id string) (int64, bool) {
	if !strings.HasPrefix(id, prefix) || !recordIDPattern.MatchString(id) {
		return 0, false
	}
	seq, err := strconv.ParseInt(strings.TrimPrefix(id, prefix), 10, 64)
	if err != nil || seq <= 0 {
		return 0, false
	}
	return seq, true
}

// ErrNotFound is an id that names no record of its kind.
var ErrNotFound = errors.New("ticketmail: no such record")

// ErrStateChanged is a change refused because the record is no longer in the
// state the change starts from: someone else changed it first.
var ErrStateChanged = errors.New("ticketmail: the record is no longer in the state this change starts from")

func nowMilliseconds() int64 { return time.Now().UTC().UnixMilli() }

func timeOf(milliseconds int64) time.Time { return time.UnixMilli(milliseconds).UTC() }

func optionalTimeOf(milliseconds int64) *time.Time {
	if milliseconds == 0 {
		return nil
	}
	at := timeOf(milliseconds)
	return &at
}

// ============================ the intake ledger ============================

// Sequence is the row's number, the cursor of a list.
func (m IntakeMessage) Sequence() int64 { return m.seq }

const intakeColumns = `seq, account_id, message_id, provider_message_id, first_event_seq, last_event_seq,
	last_revision, state, pending_reason, card_id, matched_by, matched_ref, decided_by_kind,
	decided_by_principal_id, decided_reason, effect_started_at, card_link_id, last_error, created_at, updated_at`

func scanIntake(scan func(...any) error) (IntakeMessage, error) {
	var m IntakeMessage
	var effectStartedAt, createdAt, updatedAt int64
	if err := scan(&m.seq, &m.AccountID, &m.MessageID, &m.ProviderMessageID, &m.FirstEventSeq, &m.LastEventSeq,
		&m.LastRevision, &m.State, &m.PendingReason, &m.CardID, &m.MatchedBy, &m.MatchedRef, &m.DecidedByKind,
		&m.DecidedByPrincipalID, &m.DecidedReason, &effectStartedAt, &m.CardLinkID, &m.LastError, &createdAt, &updatedAt); err != nil {
		return IntakeMessage{}, err
	}
	m.ID = recordID(intakeIDPrefix, m.seq)
	m.Locator = m.AccountID + ":" + m.MessageID
	m.EffectStartedAt = optionalTimeOf(effectStartedAt)
	m.CreatedAt, m.UpdatedAt = timeOf(createdAt), timeOf(updatedAt)
	return m, nil
}

// ErrPositionNotSet is a pass asked for before anyone said where in the
// outbox intake starts. Starting is a decision: from the beginning files
// every message the mailbox ever stored, from the end only what comes next.
var ErrPositionNotSet = errors.New("ticketmail: intake has no position in the outbox yet")

// ErrPositionAlreadySet is a start position given when intake already has one.
var ErrPositionAlreadySet = errors.New("ticketmail: intake already has a position in the outbox")

// Position is the last outbox event intake took in; ErrPositionNotSet when
// nobody has started it.
func (s *Store) Position(ctx context.Context) (int64, error) {
	var position int64
	err := s.db.QueryRowContext(ctx, `SELECT last_seq FROM ticket_intake_reader_positions WHERE reader = ?`, IntakeReader).Scan(&position)
	if err == sql.ErrNoRows {
		return 0, ErrPositionNotSet
	}
	if err != nil {
		return 0, fmt.Errorf("ticketmail: read the intake position: %w", err)
	}
	return position, nil
}

// NewestEventSequence is the newest event in the outbox, 0 when it is empty.
func (s *Store) NewestEventSequence(ctx context.Context) (int64, error) {
	var newest int64
	if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq), 0) FROM message_events`).Scan(&newest); err != nil {
		return 0, fmt.Errorf("ticketmail: read the newest outbox event: %w", err)
	}
	return newest, nil
}

// StartAfter sets where intake starts: it will take in the events after
// afterSeq. It is refused once a position exists.
func (s *Store) StartAfter(ctx context.Context, afterSeq int64) error {
	if afterSeq < 0 {
		return fmt.Errorf("ticketmail: a position is 0 or more, got %d", afterSeq)
	}
	result, err := s.db.ExecContext(ctx, `INSERT INTO ticket_intake_reader_positions (reader, last_seq, updated_at)
		VALUES (?,?,?) ON CONFLICT (reader) DO NOTHING`, IntakeReader, afterSeq, nowMilliseconds())
	if err != nil {
		return fmt.Errorf("ticketmail: set the intake position: %w", err)
	}
	if affected, _ := result.RowsAffected(); affected == 0 {
		return ErrPositionAlreadySet
	}
	return nil
}

// TakeInEvents reads up to limit outbox events after intake's position and
// records what they say in the ledger, moving the position in the same
// transaction. The position row is locked for the whole read, so two passes
// never take the same event in twice, and a pass cut off before its commit
// changed nothing.
func (s *Store) TakeInEvents(ctx context.Context, limit int) (TakeInResult, error) {
	if limit < 1 {
		return TakeInResult{}, fmt.Errorf("ticketmail: a pass reads at least one event, got limit %d", limit)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return TakeInResult{}, fmt.Errorf("ticketmail: begin intake: %w", err)
	}
	defer tx.Rollback()
	var position int64
	err = tx.QueryRowContext(ctx, `SELECT last_seq FROM ticket_intake_reader_positions WHERE reader = ? FOR UPDATE`, IntakeReader).Scan(&position)
	if err == sql.ErrNoRows {
		return TakeInResult{}, ErrPositionNotSet
	}
	if err != nil {
		return TakeInResult{}, fmt.Errorf("ticketmail: lock the intake position: %w", err)
	}
	rows, err := tx.QueryContext(ctx, `SELECT seq, kind, account_id, id, provider_message_id, revision
		FROM message_events WHERE seq > ? ORDER BY seq LIMIT ?`, position, limit)
	if err != nil {
		return TakeInResult{}, fmt.Errorf("ticketmail: read the outbox: %w", err)
	}
	type outboxEvent struct {
		seq, revision                          int64
		kind, accountID, id, providerMessageID string
	}
	var events []outboxEvent
	for rows.Next() {
		var event outboxEvent
		if err := rows.Scan(&event.seq, &event.kind, &event.accountID, &event.id, &event.providerMessageID, &event.revision); err != nil {
			rows.Close()
			return TakeInResult{}, fmt.Errorf("ticketmail: scan an outbox event: %w", err)
		}
		events = append(events, event)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return TakeInResult{}, fmt.Errorf("ticketmail: read the outbox: %w", err)
	}
	result := TakeInResult{EventsRead: len(events), Position: position}
	now := nowMilliseconds()
	for _, event := range events {
		switch event.kind {
		case eventRevisionAvailable:
			var inserted bool
			err := tx.QueryRowContext(ctx, `INSERT INTO ticket_intake_messages
				(account_id, message_id, provider_message_id, first_event_seq, last_event_seq, last_revision, state, created_at, updated_at)
				VALUES (?,?,?,?,?,?,?,?,?)
				ON CONFLICT (account_id, message_id) DO UPDATE SET
					last_event_seq = excluded.last_event_seq, last_revision = excluded.last_revision, updated_at = excluded.updated_at
				RETURNING (xmax = 0)`,
				event.accountID, event.id, event.providerMessageID, event.seq, event.seq, event.revision, IntakePending, now, now).Scan(&inserted)
			if err != nil {
				return TakeInResult{}, fmt.Errorf("ticketmail: record message %s:%s from event %d: %w", event.accountID, event.id, event.seq, err)
			}
			if inserted {
				result.MessagesAdded++
			}
		case eventPurged:
			purged, err := tx.ExecContext(ctx, `UPDATE ticket_intake_messages
				SET state = ?, last_event_seq = ?, updated_at = ? WHERE account_id = ? AND message_id = ? AND state <> ?`,
				IntakePurged, event.seq, now, event.accountID, event.id, IntakePurged)
			if err != nil {
				return TakeInResult{}, fmt.Errorf("ticketmail: record the purge of %s:%s from event %d: %w", event.accountID, event.id, event.seq, err)
			}
			if affected, _ := purged.RowsAffected(); affected > 0 {
				result.MessagesPurged++
			}
		default:
			// An event kind this reader does not know is passed over: the
			// position still moves, so it is not read again, and the outbox
			// keeps it for a reader that does know it.
		}
		result.Position = event.seq
	}
	if len(events) > 0 {
		if _, err := tx.ExecContext(ctx, `UPDATE ticket_intake_reader_positions SET last_seq = ?, updated_at = ? WHERE reader = ?`,
			result.Position, now, IntakeReader); err != nil {
			return TakeInResult{}, fmt.Errorf("ticketmail: move the intake position: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return TakeInResult{}, fmt.Errorf("ticketmail: commit intake: %w", err)
	}
	return result, nil
}

// The outbox's event kinds, as the local mailbox writes them.
const (
	eventRevisionAvailable = "message.revision_available"
	eventPurged            = "message.purged"
)

// IntakeFilter narrows a list of the ledger. Empty fields do not filter.
type IntakeFilter struct {
	State     string
	AccountID string
	CardID    string
	// PendingReasons keeps rows whose pending reason is one of these; nil
	// does not filter. PendingNotLookedAt, the empty reason, is one of them.
	PendingReasons []string
	// After keeps rows whose sequence is greater; the page cursor.
	After int64
}

// ListIntake reads the ledger oldest first.
func (s *Store) ListIntake(ctx context.Context, filter IntakeFilter, limit int) ([]IntakeMessage, error) {
	switch {
	case limit == 0:
		limit = MaxIntakePage
	case limit < 0 || limit > MaxIntakePage:
		return nil, fmt.Errorf("ticketmail: limit must be between 1 and %d, got %d", MaxIntakePage, limit)
	}
	query := `SELECT ` + intakeColumns + ` FROM ticket_intake_messages WHERE seq > ?`
	args := []any{filter.After}
	if filter.State != "" {
		query += ` AND state = ?`
		args = append(args, filter.State)
	}
	if filter.AccountID != "" {
		query += ` AND account_id = ?`
		args = append(args, filter.AccountID)
	}
	if filter.CardID != "" {
		query += ` AND card_id = ?`
		args = append(args, filter.CardID)
	}
	if filter.PendingReasons != nil {
		if len(filter.PendingReasons) == 0 {
			return []IntakeMessage{}, nil
		}
		query += ` AND pending_reason IN (` + placeholders(len(filter.PendingReasons)) + `)`
		for _, reason := range filter.PendingReasons {
			args = append(args, reason)
		}
	}
	query += ` ORDER BY seq LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("ticketmail: list the intake ledger: %w", err)
	}
	defer rows.Close()
	out := []IntakeMessage{}
	for rows.Next() {
		message, err := scanIntake(rows.Scan)
		if err != nil {
			return nil, fmt.Errorf("ticketmail: scan an intake row: %w", err)
		}
		out = append(out, message)
	}
	return out, rows.Err()
}

// IntakeCounts is how many ledger rows are in each state; a state with none
// is 0.
func (s *Store) IntakeCounts(ctx context.Context) (map[string]int, error) {
	counts := map[string]int{}
	for _, state := range IntakeStates {
		counts[state] = 0
	}
	rows, err := s.db.QueryContext(ctx, `SELECT state, COUNT(*) FROM ticket_intake_messages GROUP BY state`)
	if err != nil {
		return nil, fmt.Errorf("ticketmail: count the intake ledger: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var state string
		var count int
		if err := rows.Scan(&state, &count); err != nil {
			return nil, fmt.Errorf("ticketmail: scan an intake count: %w", err)
		}
		counts[state] = count
	}
	return counts, rows.Err()
}

// Intake reads one ledger row by its id.
func (s *Store) Intake(ctx context.Context, id string) (IntakeMessage, error) {
	seq, ok := sequenceOfID(intakeIDPrefix, id)
	if !ok {
		return IntakeMessage{}, ErrNotFound
	}
	message, err := scanIntake(s.db.QueryRowContext(ctx, `SELECT `+intakeColumns+` FROM ticket_intake_messages WHERE seq = ?`, seq).Scan)
	if err == sql.ErrNoRows {
		return IntakeMessage{}, ErrNotFound
	}
	if err != nil {
		return IntakeMessage{}, fmt.Errorf("ticketmail: read intake row %s: %w", id, err)
	}
	return message, nil
}

// changeIntake runs one guarded state change and reads the row back.
// ErrStateChanged when the row was not in fromState.
func (s *Store) changeIntake(ctx context.Context, seq int64, fromState, assignments string, args ...any) (IntakeMessage, error) {
	all := append(append([]any{}, args...), nowMilliseconds(), seq, fromState)
	message, err := scanIntake(s.db.QueryRowContext(ctx, `UPDATE ticket_intake_messages SET `+assignments+`, updated_at = ?
		WHERE seq = ? AND state = ? RETURNING `+intakeColumns, all...).Scan)
	if err == sql.ErrNoRows {
		return IntakeMessage{}, ErrStateChanged
	}
	if err != nil {
		return IntakeMessage{}, fmt.Errorf("ticketmail: change intake row %d: %w", seq, err)
	}
	return message, nil
}

// StillPending records why a pending message stays pending.
func (s *Store) StillPending(ctx context.Context, message IntakeMessage, reason, lastError string) (IntakeMessage, error) {
	return s.changeIntake(ctx, message.seq, IntakePending, `pending_reason = ?, last_error = ?`, reason, lastError)
}

// LinkDecision is what was decided about a pending message.
type LinkDecision struct {
	CardID      string
	MatchedBy   string
	MatchedRef  string
	DecidedBy   string
	PrincipalID string
	Reason      string
}

// BeginLinking records, before issues is asked, that this message is being
// linked to the card and why.
func (s *Store) BeginLinking(ctx context.Context, message IntakeMessage, decision LinkDecision) (IntakeMessage, error) {
	return s.changeIntake(ctx, message.seq, IntakePending,
		`state = ?, pending_reason = '', card_id = ?, matched_by = ?, matched_ref = ?, decided_by_kind = ?,
		 decided_by_principal_id = ?, decided_reason = ?, effect_started_at = ?, last_error = ''`,
		IntakeLinking, decision.CardID, decision.MatchedBy, decision.MatchedRef, decision.DecidedBy,
		decision.PrincipalID, decision.Reason, nowMilliseconds())
}

// FinishLinking records issues' link.
func (s *Store) FinishLinking(ctx context.Context, message IntakeMessage, cardLinkID string) (IntakeMessage, error) {
	return s.changeIntake(ctx, message.seq, IntakeLinking, `state = ?, card_link_id = ?`, IntakeLinked, cardLinkID)
}

// AbandonLinking puts a message whose link was not made back to pending,
// with what issues answered.
func (s *Store) AbandonLinking(ctx context.Context, message IntakeMessage, reason, lastError string) (IntakeMessage, error) {
	return s.changeIntake(ctx, message.seq, IntakeLinking,
		`state = ?, pending_reason = ?, card_id = '', matched_by = '', matched_ref = '', decided_by_kind = '',
		 decided_by_principal_id = '', decided_reason = '', effect_started_at = 0, last_error = ?`,
		IntakePending, reason, lastError)
}

// AlreadyLinked records that a card linked the message before intake did
// anything: somebody else filed it.
func (s *Store) AlreadyLinked(ctx context.Context, message IntakeMessage, cardID string) (IntakeMessage, error) {
	return s.changeIntake(ctx, message.seq, IntakePending,
		`state = ?, pending_reason = '', card_id = ?, matched_by = ?, matched_ref = ?, decided_by_kind = '', last_error = ''`,
		IntakeLinked, cardID, MatchedByExistingLink, message.Locator)
}

// NotATicket records a person's decision that the message belongs to no
// ticket.
func (s *Store) NotATicket(ctx context.Context, message IntakeMessage, decidedBy, principalID, reason string) (IntakeMessage, error) {
	return s.changeIntake(ctx, message.seq, IntakePending,
		`state = ?, pending_reason = '', decided_by_kind = ?, decided_by_principal_id = ?, decided_reason = ?, last_error = ''`,
		IntakeNotATicket, decidedBy, principalID, reason)
}

// BackToPending undoes NotATicket.
func (s *Store) BackToPending(ctx context.Context, message IntakeMessage) (IntakeMessage, error) {
	return s.changeIntake(ctx, message.seq, IntakeNotATicket,
		`state = ?, pending_reason = '', decided_by_kind = '', decided_by_principal_id = '', decided_reason = ''`, IntakePending)
}

// ============================ a message's own ids ============================

// ErrMessageGone is a message the mailbox no longer holds.
var ErrMessageGone = errors.New("ticketmail: the mailbox holds no such message")

// ErrMessageMalformed is a stored message whose ids cannot be read, such as
// a references list that is not a list.
var ErrMessageMalformed = errors.New("ticketmail: the stored message's ids cannot be read")

const identityColumns = `account_id, id, message_id, thread_id, in_reply_to, references_ids, folder_id, date_ms`

func scanIdentity(scan func(...any) error) (MessageIdentity, error) {
	var identity MessageIdentity
	var references string
	var dateMilliseconds int64
	if err := scan(&identity.AccountID, &identity.ID, &identity.RFCMessageID, &identity.ThreadID, &identity.InReplyTo,
		&references, &identity.FolderID, &dateMilliseconds); err != nil {
		return MessageIdentity{}, err
	}
	if references != "" {
		if err := json.Unmarshal([]byte(references), &identity.References); err != nil {
			return MessageIdentity{}, fmt.Errorf("%w: the references of %s:%s are not a list: %v", ErrMessageMalformed, identity.AccountID, identity.ID, err)
		}
	}
	identity.Locator = identity.AccountID + ":" + identity.ID
	identity.Date = timeOf(dateMilliseconds)
	return identity, nil
}

// MessageIdentity reads one stored message's ids.
func (s *Store) MessageIdentity(ctx context.Context, accountID, id string) (MessageIdentity, error) {
	identity, err := scanIdentity(s.db.QueryRowContext(ctx, `SELECT `+identityColumns+` FROM local_messages WHERE account_id = ? AND id = ?`, accountID, id).Scan)
	if err == sql.ErrNoRows {
		return MessageIdentity{}, ErrMessageGone
	}
	if err != nil {
		return MessageIdentity{}, fmt.Errorf("ticketmail: read the ids of %s:%s: %w", accountID, id, err)
	}
	return identity, nil
}

func (s *Store) identitiesWhere(ctx context.Context, where string, args ...any) ([]MessageIdentity, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+identityColumns+` FROM local_messages WHERE `+where+` ORDER BY date_ms, account_id, id`, args...)
	if err != nil {
		return nil, fmt.Errorf("ticketmail: read messages by id: %w", err)
	}
	defer rows.Close()
	var out []MessageIdentity
	for rows.Next() {
		identity, err := scanIdentity(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, identity)
	}
	return out, rows.Err()
}

func placeholders(count int) string {
	return strings.TrimSuffix(strings.Repeat("?,", count), ",")
}

// MessagesWithRFCMessageIDs is every stored message, in any local account,
// whose Message-ID is exactly one of ids.
func (s *Store) MessagesWithRFCMessageIDs(ctx context.Context, ids []string) ([]MessageIdentity, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	args := make([]any, len(ids))
	for index, id := range ids {
		args[index] = id
	}
	return s.identitiesWhere(ctx, `message_id IN (`+placeholders(len(ids))+`)`, args...)
}

// MessagesOfProviderThread is every other message of the account with
// exactly this provider thread id.
func (s *Store) MessagesOfProviderThread(ctx context.Context, accountID, threadID, exceptID string) ([]MessageIdentity, error) {
	if threadID == "" {
		return nil, nil
	}
	return s.identitiesWhere(ctx, `account_id = ? AND thread_id = ? AND id <> ?`, accountID, threadID, exceptID)
}

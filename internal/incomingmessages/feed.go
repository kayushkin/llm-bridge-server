// Package incomingmessages keeps what services hand this server's feed — the
// messages people send on chat platforms that multichat delivers, sessions
// that stopped working, scheduler runs that finished — and lets readers in
// this process follow them in order.
//
// A sender in this process (multichat's sync worker and bot accounts, the
// session core, the scheduler) hands a message to Feed.Accept. The message is
// kept in one row of incoming_messages, in the module of this package, and
// the transaction that keeps it also sends a Postgres notification, which
// Postgres delivers only once the row is committed. Each reader keeps the
// position of the last message it handled in its own module, wakes on the
// notification (and on a slow timer, in case one was missed while the
// listening connection was down), reads every message after its position, and
// saves the new position with the work the messages caused. A message that
// arrives while a reader is busy or restarting waits in the table.
//
// Positions are handed out in commit order: accepting takes a lock that
// lasts until its transaction ends, so a message with a lower position can
// never commit after a reader has already read past it.
package incomingmessages

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"time"

	"github.com/kayushkin/llm-bridge-server/postgresstorage"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

// ModuleSchema is the schema the messages live in.
const ModuleSchema = "incoming_messages"

// NotificationChannel is the Postgres channel a kept message is announced on.
// The payload is the message's kind.
const NotificationChannel = "incoming_messages"

// Module is the Postgres schema and role the messages live in.
func Module() (postgresstorage.Module, error) {
	migrations, err := postgresstorage.MigrationsFromFiles(migrationFiles, "migrations")
	if err != nil {
		return postgresstorage.Module{}, err
	}
	return postgresstorage.Module{Schema: ModuleSchema, Role: "incoming_messages_module", Migrations: migrations}, nil
}

// ErrNotFound is a position no message has.
var ErrNotFound = errors.New("incoming message not found")

// Message is one kept message.
type Message struct {
	Position        int64     `json:"position"`
	Kind            string    `json:"kind"`
	SourceMessageID string    `json:"source_message_id"`
	Body            []byte    `json:"-"`
	DeliveredBy     string    `json:"delivered_by_principal_id"`
	AcceptedAt      time.Time `json:"accepted_at"`
}

// Acceptance is what keeping one message did.
type Acceptance struct {
	// Position is the message's position, the one it was given the first time
	// when this delivery is a repeat.
	Position int64 `json:"position"`
	// Repeat says the sender had delivered this message before, so nothing
	// was kept and no reader was woken.
	Repeat bool `json:"repeat"`
}

// Feed is the module's records and the readers' wake-ups.
type Feed struct {
	db *sql.DB
	// wakeups fans the listener's notifications out to readers.
	wakeups *wakeupBroadcaster
	// now is the clock.
	now func() time.Time
}

// maximumOpenConnections bounds the module's pool: one held by Listen, the
// rest shared by accepts and reads. Accepts take one lock in turn, so more
// connections would only wait on it, and a burst of deliveries with no bound
// opened one connection each, until Postgres refused every module's next one
// ("too many clients", measured 2026-11-29 with 200 at once).
const maximumOpenConnections = 8

// New keeps the messages in db, the module's pool, provisioned, migrated and
// opened with postgresstorage.ScanTimestampsInUTC, and bounds that pool. Run
// Listen for readers to wake as messages arrive.
func New(db *sql.DB) *Feed {
	db.SetMaxOpenConns(maximumOpenConnections)
	db.SetMaxIdleConns(maximumOpenConnections)
	return &Feed{db: db, wakeups: newWakeupBroadcaster(), now: func() time.Time { return time.Now().UTC() }}
}

// Accept keeps one message of kind, whose body the sender sent as JSON, and
// tells the readers. A body that does not decode into the kind's type, or
// carries no source id, is an error and nothing is kept. deliveredBy is the
// principal that sent it, or "" for this server's service token.
func (feed *Feed) Accept(ctx context.Context, kindName string, body []byte, deliveredBy string) (Acceptance, error) {
	kind, known := FindKind(kindName)
	if !known {
		return Acceptance{}, fmt.Errorf("%w: %q; this server takes %v", ErrUnknownKind, kindName, KindNames())
	}
	_, sourceMessageID, err := kind.DecodeBody(body)
	if err != nil {
		return Acceptance{}, fmt.Errorf("%w: %v", ErrInvalidBody, err)
	}
	var acceptance Acceptance
	err = postgresstorage.InTransaction(ctx, feed.db, func(tx *sql.Tx) error {
		// Held to the end of the transaction, so positions commit in the
		// order they are handed out; see the package comment.
		if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext('incoming_messages.accept'))`); err != nil {
			return fmt.Errorf("taking the accept lock: %w", err)
		}
		err := tx.QueryRowContext(ctx, `INSERT INTO incoming_messages (kind, source_message_id, body, delivered_by_principal_id, accepted_at)
			VALUES ($1, $2, $3, $4, $5) ON CONFLICT (kind, source_message_id) DO NOTHING RETURNING position`,
			kind.Name, sourceMessageID, string(body), deliveredBy, feed.now()).Scan(&acceptance.Position)
		if errors.Is(err, sql.ErrNoRows) {
			acceptance.Repeat = true
			return tx.QueryRowContext(ctx, `SELECT position FROM incoming_messages WHERE kind = $1 AND source_message_id = $2`,
				kind.Name, sourceMessageID).Scan(&acceptance.Position)
		}
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `SELECT pg_notify($1, $2)`, NotificationChannel, kind.Name)
		return err
	})
	if err != nil {
		return Acceptance{}, fmt.Errorf("keeping a %s message: %w", kind.Name, err)
	}
	return acceptance, nil
}

// ErrUnknownKind is a kind this server does not take.
var ErrUnknownKind = errors.New("unknown incoming message kind")

// ErrInvalidBody is a body that is not a message of its kind.
var ErrInvalidBody = errors.New("invalid incoming message")

const messageColumns = `position, kind, source_message_id, body, delivered_by_principal_id, accepted_at`

func scanMessage(row interface{ Scan(...any) error }) (Message, error) {
	var message Message
	var body string
	if err := row.Scan(&message.Position, &message.Kind, &message.SourceMessageID, &body, &message.DeliveredBy, &message.AcceptedAt); err != nil {
		return Message{}, err
	}
	message.Body = []byte(body)
	return message, nil
}

// ReadAfter answers up to limit messages of kind after position, oldest
// first.
func (feed *Feed) ReadAfter(ctx context.Context, kind string, position int64, limit int) ([]Message, error) {
	rows, err := feed.db.QueryContext(ctx, `SELECT `+messageColumns+` FROM incoming_messages WHERE kind = $1 AND position > $2 ORDER BY position LIMIT $3`,
		kind, position, limit)
	if err != nil {
		return nil, fmt.Errorf("reading %s messages after %d: %w", kind, position, err)
	}
	defer rows.Close()
	var messages []Message
	for rows.Next() {
		message, err := scanMessage(rows)
		if err != nil {
			return nil, err
		}
		messages = append(messages, message)
	}
	return messages, rows.Err()
}

// Get answers the message at position.
func (feed *Feed) Get(ctx context.Context, position int64) (Message, error) {
	message, err := scanMessage(feed.db.QueryRowContext(ctx, `SELECT `+messageColumns+` FROM incoming_messages WHERE position = $1`, position))
	if errors.Is(err, sql.ErrNoRows) {
		return Message{}, ErrNotFound
	}
	return message, err
}

// LastPosition answers the position of the newest message of kind, or 0 when
// there is none. A reader with no position of its own starts there, so
// starting one does not replay what came before it.
func (feed *Feed) LastPosition(ctx context.Context, kind string) (int64, error) {
	var position sql.NullInt64
	if err := feed.db.QueryRowContext(ctx, `SELECT max(position) FROM incoming_messages WHERE kind = $1`, kind).Scan(&position); err != nil {
		return 0, fmt.Errorf("reading the last %s position: %w", kind, err)
	}
	return position.Int64, nil
}

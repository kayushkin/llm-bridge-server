package googlemessagesweb

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"time"

	"github.com/kayushkin/llm-bridge-server/postgresstorage"
)

// Outbox states.
const (
	OutboxStateQueued      = "queued"
	OutboxStateClaimed     = "claimed"
	OutboxStateSent        = "sent"
	OutboxStateFailed      = "failed"
	OutboxStateUnconfirmed = "unconfirmed"
)

// Store is the module's records.
type Store struct {
	database *sql.DB
}

//go:embed migrations/*.sql
var migrationFiles embed.FS

// ModuleSchema is the Postgres schema the records live in.
const ModuleSchema = "google_messages_web"

// Module is the Postgres schema and role the records live in.
func Module() (postgresstorage.Module, error) {
	migrations, err := postgresstorage.MigrationsFromFiles(migrationFiles, "migrations")
	if err != nil {
		return postgresstorage.Module{}, err
	}
	return postgresstorage.Module{Schema: ModuleSchema, Role: "google_messages_web_module", Migrations: migrations}, nil
}

// NewStore keeps the records in database, the module's pool, provisioned and
// migrated.
func NewStore(database *sql.DB) *Store {
	return &Store{database: database}
}

// Close closes the database.
func (s *Store) Close() error { return s.database.Close() }

func now() int64 { return time.Now().UnixMilli() }

// Conversation is one Messages for web conversation.
type Conversation struct {
	ConversationID string `json:"conversation_id"`
	Name           string `json:"name"`
	RoomID         string `json:"room_id"`
	// ImageSaving is what the operator chose for the images in it.
	ImageSaving ImageSavingChoice `json:"image_saving"`
}

const conversationColumns = `conversation_id, name, room_id, image_saving`

func scanConversation(row interface{ Scan(...any) error }) (Conversation, error) {
	var c Conversation
	err := row.Scan(&c.ConversationID, &c.Name, &c.RoomID, &c.ImageSaving)
	return c, err
}

// UpsertConversation records a conversation's name and returns the stored row
// and whether the name changed.
func (s *Store) UpsertConversation(conversationID, name string) (Conversation, bool, error) {
	existing, found, err := s.Conversation(conversationID)
	if err != nil {
		return Conversation{}, false, err
	}
	if !found {
		_, err := s.database.Exec(`INSERT INTO conversations (conversation_id, name, created_at, updated_at) VALUES ($1, $2, $3, $4)`, conversationID, name, now(), now())
		if err != nil {
			return Conversation{}, false, err
		}
		return Conversation{ConversationID: conversationID, Name: name, ImageSaving: ImageSavingDefault}, false, nil
	}
	if existing.Name == name {
		return existing, false, nil
	}
	if _, err := s.database.Exec(`UPDATE conversations SET name = $1, updated_at = $2 WHERE conversation_id = $3`, name, now(), conversationID); err != nil {
		return Conversation{}, false, err
	}
	existing.Name = name
	return existing, true, nil
}

// Conversation reads one conversation.
func (s *Store) Conversation(conversationID string) (Conversation, bool, error) {
	c, err := scanConversation(s.database.QueryRow(`SELECT `+conversationColumns+` FROM conversations WHERE conversation_id = $1`, conversationID))
	if errors.Is(err, sql.ErrNoRows) {
		return Conversation{}, false, nil
	}
	return c, err == nil, err
}

// ListConversations reads every conversation, by name.
func (s *Store) ListConversations() ([]Conversation, error) {
	rows, err := s.database.Query(`SELECT ` + conversationColumns + ` FROM conversations ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	conversations := []Conversation{}
	for rows.Next() {
		c, err := scanConversation(rows)
		if err != nil {
			return nil, err
		}
		conversations = append(conversations, c)
	}
	return conversations, rows.Err()
}

// ConversationByRoom finds the conversation a Matrix room belongs to.
func (s *Store) ConversationByRoom(roomID string) (Conversation, bool, error) {
	c, err := scanConversation(s.database.QueryRow(`SELECT `+conversationColumns+` FROM conversations WHERE room_id = $1 AND room_id != ''`, roomID))
	if errors.Is(err, sql.ErrNoRows) {
		return Conversation{}, false, nil
	}
	return c, err == nil, err
}

// SetConversationRoom records the room made for a conversation.
func (s *Store) SetConversationRoom(conversationID, roomID string) error {
	_, err := s.database.Exec(`UPDATE conversations SET room_id = $1, updated_at = $2 WHERE conversation_id = $3`, roomID, now(), conversationID)
	return err
}

// Puppet is the Matrix user that speaks for one sender in one conversation.
type Puppet struct {
	UserID         string
	ConversationID string
	SenderLabel    string
	DisplayName    string
	Registered     bool
}

// PuppetFor reads the puppet for a sender in a conversation.
func (s *Store) PuppetFor(conversationID, senderLabel string) (Puppet, bool, error) {
	var p Puppet
	var registered int
	err := s.database.QueryRow(`SELECT user_id, conversation_id, sender_label, display_name, registered FROM puppets WHERE conversation_id = $1 AND sender_label = $2`, conversationID, senderLabel).
		Scan(&p.UserID, &p.ConversationID, &p.SenderLabel, &p.DisplayName, &registered)
	if errors.Is(err, sql.ErrNoRows) {
		return Puppet{}, false, nil
	}
	p.Registered = registered == 1
	return p, err == nil, err
}

// SavePuppet inserts or updates a puppet.
func (s *Store) SavePuppet(p Puppet) error {
	registered := 0
	if p.Registered {
		registered = 1
	}
	_, err := s.database.Exec(`INSERT INTO puppets (user_id, conversation_id, sender_label, display_name, registered) VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT(user_id) DO UPDATE SET display_name = excluded.display_name, registered = excluded.registered`,
		p.UserID, p.ConversationID, p.SenderLabel, p.DisplayName, registered)
	return err
}

// IsRoomMember reports whether this service already joined userID to roomID.
func (s *Store) IsRoomMember(roomID, userID string) (bool, error) {
	var one int
	err := s.database.QueryRow(`SELECT 1 FROM room_members WHERE room_id = $1 AND user_id = $2`, roomID, userID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// AddRoomMember records that userID joined roomID.
func (s *Store) AddRoomMember(roomID, userID string) error {
	_, err := s.database.Exec(`INSERT INTO room_members (room_id, user_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`, roomID, userID)
	return err
}

// KnownMessageIDs returns which of messageIDs are already in Matrix.
func (s *Store) KnownMessageIDs(messageIDs []string) (map[string]bool, error) {
	known := map[string]bool{}
	for _, id := range messageIDs {
		var one int
		err := s.database.QueryRow(`SELECT 1 FROM messages WHERE message_id = $1`, id).Scan(&one)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		known[id] = true
	}
	return known, nil
}

// RecordMessage records that a page message is in Matrix as eventID, with the
// images of it that were withheld.
func (s *Store) RecordMessage(messageID, conversationID, eventID string, outgoing bool, senderUserID string, timestampMilliseconds int64, withheld ...WithheldImage) error {
	outgoingInteger := 0
	if outgoing {
		outgoingInteger = 1
	}
	return postgresstorage.InTransaction(context.Background(), s.database, func(transaction *sql.Tx) error {
		if _, err := transaction.Exec(`INSERT INTO messages (message_id, conversation_id, event_id, outgoing, sender_user_id, timestamp_ms, created_at) VALUES ($1, $2, $3, $4, $5, $6, $7)`,
			messageID, conversationID, eventID, outgoingInteger, senderUserID, timestampMilliseconds, now()); err != nil {
			return err
		}
		for _, image := range withheld {
			if _, err := transaction.Exec(`INSERT INTO withheld_images (conversation_id, message_id, part_index, room_id, placeholder_event_id, sender_user_id, timestamp_ms, state, created_at, updated_at)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $9)`,
				conversationID, messageID, image.PartIndex, image.RoomID, image.PlaceholderEventID, senderUserID, timestampMilliseconds, WithheldImageStateWithheld, now()); err != nil {
				return fmt.Errorf("withheld image %d of message %s: %w", image.PartIndex, messageID, err)
			}
		}
		return nil
	})
}

// OutboxItem is one message the operator sent from Matrix.
type OutboxItem struct {
	OutboxID       int64  `json:"outbox_id"`
	RoomID         string `json:"-"`
	ConversationID string `json:"conversation_id"`
	MatrixEventID  string `json:"-"`
	Body           string `json:"body"`
	State          string `json:"state"`
	Error          string `json:"error,omitempty"`
	MessageID      string `json:"message_id,omitempty"`
	CreatedAt      int64  `json:"created_at"`
	UpdatedAt      int64  `json:"updated_at"`
}

// EnqueueOutbox queues a Matrix message for the extension to type. A second
// call for the same event changes nothing.
func (s *Store) EnqueueOutbox(roomID, conversationID, matrixEventID, body string) error {
	_, err := s.database.Exec(`INSERT INTO outbox (room_id, conversation_id, matrix_event_id, body, state, created_at, updated_at) VALUES ($1, $2, $3, $4, $5, $6, $7) ON CONFLICT DO NOTHING`,
		roomID, conversationID, matrixEventID, body, OutboxStateQueued, now(), now())
	return err
}

// ClaimQueuedOutbox hands out every queued item once, oldest first.
func (s *Store) ClaimQueuedOutbox() ([]OutboxItem, error) {
	transaction, err := s.database.Begin()
	if err != nil {
		return nil, err
	}
	defer transaction.Rollback()
	// FOR UPDATE holds each queued row until the claim commits, so a second
	// claim waits and then finds it claimed: an item is never handed out
	// twice, since typing it twice sends the text twice.
	rows, err := transaction.Query(`SELECT outbox_id, room_id, conversation_id, matrix_event_id, body, state, created_at, updated_at FROM outbox WHERE state = $1 ORDER BY outbox_id FOR UPDATE`, OutboxStateQueued)
	if err != nil {
		return nil, err
	}
	var items []OutboxItem
	for rows.Next() {
		var item OutboxItem
		if err := rows.Scan(&item.OutboxID, &item.RoomID, &item.ConversationID, &item.MatrixEventID, &item.Body, &item.State, &item.CreatedAt, &item.UpdatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		items = append(items, item)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range items {
		if _, err := transaction.Exec(`UPDATE outbox SET state = $1, updated_at = $2 WHERE outbox_id = $3`, OutboxStateClaimed, now(), items[i].OutboxID); err != nil {
			return nil, err
		}
		items[i].State = OutboxStateClaimed
	}
	return items, transaction.Commit()
}

// OutboxItemByID reads one outbox item.
func (s *Store) OutboxItemByID(outboxID int64) (OutboxItem, bool, error) {
	var item OutboxItem
	err := s.database.QueryRow(`SELECT outbox_id, room_id, conversation_id, matrix_event_id, body, state, error, message_id, created_at, updated_at FROM outbox WHERE outbox_id = $1`, outboxID).
		Scan(&item.OutboxID, &item.RoomID, &item.ConversationID, &item.MatrixEventID, &item.Body, &item.State, &item.Error, &item.MessageID, &item.CreatedAt, &item.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return OutboxItem{}, false, nil
	}
	return item, err == nil, err
}

// FinishOutbox records how a claimed item ended. Only a claimed item can end.
func (s *Store) FinishOutbox(outboxID int64, state, errorText, messageID string) error {
	result, err := s.database.Exec(`UPDATE outbox SET state = $1, error = $2, message_id = $3, updated_at = $4 WHERE outbox_id = $5 AND state = $6`,
		state, errorText, messageID, now(), outboxID, OutboxStateClaimed)
	if err != nil {
		return err
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if changed != 1 {
		return fmt.Errorf("outbox item %d is not claimed", outboxID)
	}
	return nil
}

// UnmatchedOutboxItemWithBody finds a reply in conversationID with exactly
// body that the extension typed but never matched to a page message: one it
// still holds, or one it gave up confirming.
func (s *Store) UnmatchedOutboxItemWithBody(conversationID, body string) (OutboxItem, bool, error) {
	var item OutboxItem
	err := s.database.QueryRow(`SELECT outbox_id, room_id, conversation_id, matrix_event_id, body, state FROM outbox
		WHERE conversation_id = $1 AND body = $2 AND message_id = '' AND state IN ($3, $4) ORDER BY outbox_id LIMIT 1`,
		conversationID, body, OutboxStateClaimed, OutboxStateUnconfirmed).
		Scan(&item.OutboxID, &item.RoomID, &item.ConversationID, &item.MatrixEventID, &item.Body, &item.State)
	if errors.Is(err, sql.ErrNoRows) {
		return OutboxItem{}, false, nil
	}
	return item, err == nil, err
}

// MatchOutboxToPageMessage records that an outbox item did go out as messageID.
func (s *Store) MatchOutboxToPageMessage(outboxID int64, messageID string) error {
	_, err := s.database.Exec(`UPDATE outbox SET state = $1, message_id = $2, error = '', updated_at = $3 WHERE outbox_id = $4`, OutboxStateSent, messageID, now(), outboxID)
	return err
}

// ClaimedOutboxOlderThan lists claimed items the extension never finished.
func (s *Store) ClaimedOutboxOlderThan(cutoffMilliseconds int64) ([]OutboxItem, error) {
	rows, err := s.database.Query(`SELECT outbox_id, room_id, conversation_id, matrix_event_id, body, state, created_at, updated_at FROM outbox WHERE state = $1 AND updated_at < $2`, OutboxStateClaimed, cutoffMilliseconds)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []OutboxItem
	for rows.Next() {
		var item OutboxItem
		if err := rows.Scan(&item.OutboxID, &item.RoomID, &item.ConversationID, &item.MatrixEventID, &item.Body, &item.State, &item.CreatedAt, &item.UpdatedAt); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

// FirstTimeForTransaction records a transaction id and reports whether it is new.
func (s *Store) FirstTimeForTransaction(transactionID string) (bool, error) {
	result, err := s.database.Exec(`INSERT INTO appservice_transactions (transaction_id, received_at) VALUES ($1, $2) ON CONFLICT DO NOTHING`, transactionID, now())
	if err != nil {
		return false, err
	}
	changed, err := result.RowsAffected()
	return changed == 1, err
}

// ForgetTransaction removes a transaction id so Synapse's retry is handled.
func (s *Store) ForgetTransaction(transactionID string) error {
	_, err := s.database.Exec(`DELETE FROM appservice_transactions WHERE transaction_id = $1`, transactionID)
	return err
}

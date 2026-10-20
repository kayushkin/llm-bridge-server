package gmessageswebbridge

import (
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

//go:embed schema.sql
var schemaSQL string

// Outbox states.
const (
	OutboxStateQueued      = "queued"
	OutboxStateClaimed     = "claimed"
	OutboxStateSent        = "sent"
	OutboxStateFailed      = "failed"
	OutboxStateUnconfirmed = "unconfirmed"
)

// Store is the service's SQLite database.
type Store struct {
	database *sql.DB
}

// OpenStore opens (and creates) gmessages-web-bridge.db in dataDirectory.
func OpenStore(dataDirectory string) (*Store, error) {
	if dataDirectory == "" {
		return nil, errors.New("no data directory: set GMESSAGES_WEB_BRIDGE_DATA_DIR")
	}
	if err := os.MkdirAll(dataDirectory, 0o700); err != nil {
		return nil, fmt.Errorf("create data directory: %w", err)
	}
	path := filepath.Join(dataDirectory, "gmessages-web-bridge.db")
	database, err := sql.Open("sqlite3", path+"?_journal_mode=WAL&_busy_timeout=5000&_foreign_keys=on")
	if err != nil {
		return nil, err
	}
	database.SetMaxOpenConns(1)
	if _, err := database.Exec(schemaSQL); err != nil {
		database.Close()
		return nil, fmt.Errorf("apply schema: %w", err)
	}
	if err := addColumnIfMissing(database, "conversations", "read_while_unread", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		database.Close()
		return nil, err
	}
	return &Store{database: database}, nil
}

// addColumnIfMissing brings a table made by an older schema up to date.
func addColumnIfMissing(database *sql.DB, table, column, definition string) error {
	rows, err := database.Query(`SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		return fmt.Errorf("read columns of %s: %w", table, err)
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return err
		}
		if name == column {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if _, err := database.Exec(`ALTER TABLE ` + table + ` ADD COLUMN ` + column + ` ` + definition); err != nil {
		return fmt.Errorf("add %s.%s: %w", table, column, err)
	}
	return nil
}

// Close closes the database.
func (s *Store) Close() error { return s.database.Close() }

func now() int64 { return time.Now().UnixMilli() }

// Conversation is one Messages for web conversation.
type Conversation struct {
	ConversationID  string `json:"conversation_id"`
	Name            string `json:"name"`
	RoomID          string `json:"room_id"`
	ReadWhileUnread bool   `json:"read_while_unread"`
}

// UpsertConversation records a conversation's name and returns the stored row
// and whether the name changed.
func (s *Store) UpsertConversation(conversationID, name string) (Conversation, bool, error) {
	existing, found, err := s.Conversation(conversationID)
	if err != nil {
		return Conversation{}, false, err
	}
	if !found {
		_, err := s.database.Exec(`INSERT INTO conversations (conversation_id, name, created_at, updated_at) VALUES (?, ?, ?, ?)`, conversationID, name, now(), now())
		if err != nil {
			return Conversation{}, false, err
		}
		return Conversation{ConversationID: conversationID, Name: name}, false, nil
	}
	if existing.Name == name {
		return existing, false, nil
	}
	if _, err := s.database.Exec(`UPDATE conversations SET name = ?, updated_at = ? WHERE conversation_id = ?`, name, now(), conversationID); err != nil {
		return Conversation{}, false, err
	}
	existing.Name = name
	return existing, true, nil
}

// Conversation reads one conversation.
func (s *Store) Conversation(conversationID string) (Conversation, bool, error) {
	var c Conversation
	err := s.database.QueryRow(`SELECT conversation_id, name, room_id FROM conversations WHERE conversation_id = ?`, conversationID).Scan(&c.ConversationID, &c.Name, &c.RoomID)
	if errors.Is(err, sql.ErrNoRows) {
		return Conversation{}, false, nil
	}
	return c, err == nil, err
}

// SetReadWhileUnread allows or forbids the extension to open a conversation
// while it holds unread messages.
func (s *Store) SetReadWhileUnread(conversationID string, allowed bool) error {
	value := 0
	if allowed {
		value = 1
	}
	result, err := s.database.Exec(`UPDATE conversations SET read_while_unread = ?, updated_at = ? WHERE conversation_id = ?`, value, now(), conversationID)
	if err != nil {
		return err
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if changed != 1 {
		return fmt.Errorf("no conversation %s", conversationID)
	}
	return nil
}

// ReadWhileUnreadConversationIDs lists the conversations the extension may
// open while they hold unread messages.
func (s *Store) ReadWhileUnreadConversationIDs() ([]string, error) {
	rows, err := s.database.Query(`SELECT conversation_id FROM conversations WHERE read_while_unread = 1 ORDER BY conversation_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// ListConversations reads every conversation, by name.
func (s *Store) ListConversations() ([]Conversation, error) {
	rows, err := s.database.Query(`SELECT conversation_id, name, room_id, read_while_unread FROM conversations ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	conversations := []Conversation{}
	for rows.Next() {
		var c Conversation
		var readWhileUnread int
		if err := rows.Scan(&c.ConversationID, &c.Name, &c.RoomID, &readWhileUnread); err != nil {
			return nil, err
		}
		c.ReadWhileUnread = readWhileUnread == 1
		conversations = append(conversations, c)
	}
	return conversations, rows.Err()
}

// ConversationByRoom finds the conversation a Matrix room belongs to.
func (s *Store) ConversationByRoom(roomID string) (Conversation, bool, error) {
	var c Conversation
	err := s.database.QueryRow(`SELECT conversation_id, name, room_id FROM conversations WHERE room_id = ? AND room_id != ''`, roomID).Scan(&c.ConversationID, &c.Name, &c.RoomID)
	if errors.Is(err, sql.ErrNoRows) {
		return Conversation{}, false, nil
	}
	return c, err == nil, err
}

// SetConversationRoom records the room made for a conversation.
func (s *Store) SetConversationRoom(conversationID, roomID string) error {
	_, err := s.database.Exec(`UPDATE conversations SET room_id = ?, updated_at = ? WHERE conversation_id = ?`, roomID, now(), conversationID)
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
	err := s.database.QueryRow(`SELECT user_id, conversation_id, sender_label, display_name, registered FROM puppets WHERE conversation_id = ? AND sender_label = ?`, conversationID, senderLabel).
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
	_, err := s.database.Exec(`INSERT INTO puppets (user_id, conversation_id, sender_label, display_name, registered) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(user_id) DO UPDATE SET display_name = excluded.display_name, registered = excluded.registered`,
		p.UserID, p.ConversationID, p.SenderLabel, p.DisplayName, registered)
	return err
}

// IsRoomMember reports whether this service already joined userID to roomID.
func (s *Store) IsRoomMember(roomID, userID string) (bool, error) {
	var one int
	err := s.database.QueryRow(`SELECT 1 FROM room_members WHERE room_id = ? AND user_id = ?`, roomID, userID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// AddRoomMember records that userID joined roomID.
func (s *Store) AddRoomMember(roomID, userID string) error {
	_, err := s.database.Exec(`INSERT OR IGNORE INTO room_members (room_id, user_id) VALUES (?, ?)`, roomID, userID)
	return err
}

// KnownMessageIDs returns which of messageIDs are already in Matrix.
func (s *Store) KnownMessageIDs(messageIDs []string) (map[string]bool, error) {
	known := map[string]bool{}
	for _, id := range messageIDs {
		var one int
		err := s.database.QueryRow(`SELECT 1 FROM messages WHERE message_id = ?`, id).Scan(&one)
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

// RecordMessage records that a page message is in Matrix as eventID.
func (s *Store) RecordMessage(messageID, conversationID, eventID string, outgoing bool, senderUserID string, timestampMilliseconds int64) error {
	outgoingInteger := 0
	if outgoing {
		outgoingInteger = 1
	}
	_, err := s.database.Exec(`INSERT INTO messages (message_id, conversation_id, event_id, outgoing, sender_user_id, timestamp_ms, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		messageID, conversationID, eventID, outgoingInteger, senderUserID, timestampMilliseconds, now())
	return err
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
	_, err := s.database.Exec(`INSERT OR IGNORE INTO outbox (room_id, conversation_id, matrix_event_id, body, state, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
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
	rows, err := transaction.Query(`SELECT outbox_id, room_id, conversation_id, matrix_event_id, body, state, created_at, updated_at FROM outbox WHERE state = ? ORDER BY outbox_id`, OutboxStateQueued)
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
		if _, err := transaction.Exec(`UPDATE outbox SET state = ?, updated_at = ? WHERE outbox_id = ?`, OutboxStateClaimed, now(), items[i].OutboxID); err != nil {
			return nil, err
		}
		items[i].State = OutboxStateClaimed
	}
	return items, transaction.Commit()
}

// OutboxItemByID reads one outbox item.
func (s *Store) OutboxItemByID(outboxID int64) (OutboxItem, bool, error) {
	var item OutboxItem
	err := s.database.QueryRow(`SELECT outbox_id, room_id, conversation_id, matrix_event_id, body, state, error, message_id, created_at, updated_at FROM outbox WHERE outbox_id = ?`, outboxID).
		Scan(&item.OutboxID, &item.RoomID, &item.ConversationID, &item.MatrixEventID, &item.Body, &item.State, &item.Error, &item.MessageID, &item.CreatedAt, &item.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return OutboxItem{}, false, nil
	}
	return item, err == nil, err
}

// FinishOutbox records how a claimed item ended. Only a claimed item can end.
func (s *Store) FinishOutbox(outboxID int64, state, errorText, messageID string) error {
	result, err := s.database.Exec(`UPDATE outbox SET state = ?, error = ?, message_id = ?, updated_at = ? WHERE outbox_id = ? AND state = ?`,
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
		WHERE conversation_id = ? AND body = ? AND message_id = '' AND state IN (?, ?) ORDER BY outbox_id LIMIT 1`,
		conversationID, body, OutboxStateClaimed, OutboxStateUnconfirmed).
		Scan(&item.OutboxID, &item.RoomID, &item.ConversationID, &item.MatrixEventID, &item.Body, &item.State)
	if errors.Is(err, sql.ErrNoRows) {
		return OutboxItem{}, false, nil
	}
	return item, err == nil, err
}

// MatchOutboxToPageMessage records that an outbox item did go out as messageID.
func (s *Store) MatchOutboxToPageMessage(outboxID int64, messageID string) error {
	_, err := s.database.Exec(`UPDATE outbox SET state = ?, message_id = ?, error = '', updated_at = ? WHERE outbox_id = ?`, OutboxStateSent, messageID, now(), outboxID)
	return err
}

// ClaimedOutboxOlderThan lists claimed items the extension never finished.
func (s *Store) ClaimedOutboxOlderThan(cutoffMilliseconds int64) ([]OutboxItem, error) {
	rows, err := s.database.Query(`SELECT outbox_id, room_id, conversation_id, matrix_event_id, body, state, created_at, updated_at FROM outbox WHERE state = ? AND updated_at < ?`, OutboxStateClaimed, cutoffMilliseconds)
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
	result, err := s.database.Exec(`INSERT OR IGNORE INTO appservice_transactions (transaction_id, received_at) VALUES (?, ?)`, transactionID, now())
	if err != nil {
		return false, err
	}
	changed, err := result.RowsAffected()
	return changed == 1, err
}

// ForgetTransaction removes a transaction id so Synapse's retry is handled.
func (s *Store) ForgetTransaction(transactionID string) error {
	_, err := s.database.Exec(`DELETE FROM appservice_transactions WHERE transaction_id = ?`, transactionID)
	return err
}

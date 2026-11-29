package store

import (
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// IncomingMessageReaderPosition answers where a reader of the
// incoming_messages module stands, and false when it has never saved a
// position.
func (s *Store) IncomingMessageReaderPosition(readerName string) (int64, bool, error) {
	var position int64
	err := s.db.QueryRow(`SELECT position FROM incoming_message_reader_positions WHERE reader_name = $1`, readerName).Scan(&position)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("reading the position of %s: %w", readerName, err)
	}
	return position, true, nil
}

// SetIncomingMessageReaderPosition saves where a reader stands.
func (s *Store) SetIncomingMessageReaderPosition(readerName string, position int64) error {
	return setIncomingMessageReaderPosition(s.db, readerName, position)
}

func setIncomingMessageReaderPosition(executor interface {
	Exec(query string, arguments ...any) (sql.Result, error)
}, readerName string, position int64) error {
	_, err := executor.Exec(`INSERT INTO incoming_message_reader_positions (reader_name, position, updated_at) VALUES ($1, $2, $3)
		ON CONFLICT (reader_name) DO UPDATE SET position = excluded.position, updated_at = excluded.updated_at`,
		readerName, position, time.Now().UTC())
	if err != nil {
		return fmt.Errorf("saving the position of %s: %w", readerName, err)
	}
	return nil
}

// KeepInboundChatLinkMessagesAndAdvance keeps each message a person sent a
// linked conversation, pending, and saves readerName's position, in one
// transaction, so a reader that stops between the two never keeps a message
// twice or skips one. A message already kept for its link adds nothing. It
// answers the messages it kept.
func (s *Store) KeepInboundChatLinkMessagesAndAdvance(inbound []InboundChatLinkMessage, readerName string, position int64) ([]InboundChatLinkMessage, error) {
	transaction, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer transaction.Rollback()
	var kept []InboundChatLinkMessage
	for _, message := range inbound {
		inserted, err := addInboundChatLinkMessage(transaction, message)
		if err != nil {
			return nil, fmt.Errorf("keeping %s for %s: %w", message.MultichatEventID, message.LinkID, err)
		}
		if inserted {
			kept = append(kept, message)
		}
	}
	if err := setIncomingMessageReaderPosition(transaction, readerName, position); err != nil {
		return nil, err
	}
	if err := transaction.Commit(); err != nil {
		return nil, err
	}
	return kept, nil
}

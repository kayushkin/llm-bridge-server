package db

import (
	"database/sql"
	"errors"
	"fmt"
)

// IncomingMessageReaderPosition answers where a reader of this server's
// incoming messages has read to, and false when it has never saved one.
func IncomingMessageReaderPosition(database *sql.DB, reader string) (int64, bool, error) {
	var position int64
	err := database.QueryRow(`SELECT position FROM incoming_message_reader_positions WHERE reader = $1`, reader).Scan(&position)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("read the position of reader %s: %w", reader, err)
	}
	return position, true, nil
}

// SaveIncomingMessageReaderPosition records where a reader has read to.
func SaveIncomingMessageReaderPosition(database *sql.DB, reader string, position int64) error {
	_, err := database.Exec(`INSERT INTO incoming_message_reader_positions (reader, position, updated_at) VALUES ($1, $2, now())
		ON CONFLICT (reader) DO UPDATE SET position = excluded.position, updated_at = excluded.updated_at`, reader, position)
	if err != nil {
		return fmt.Errorf("save the position of reader %s: %w", reader, err)
	}
	return nil
}

package db

import (
	"database/sql"
	"errors"
	"fmt"
)

// --- sync state ---------------------------------------------------------------

const syncStateNextBatchKey = "next_batch"

// SyncNextBatch returns the stored /sync resume token, "" when there is none.
func SyncNextBatch(database *sql.DB) (string, error) {
	var value string
	err := database.QueryRow(`SELECT value FROM matrix_sync_state WHERE key = $1`, syncStateNextBatchKey).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read sync next_batch: %w", err)
	}
	return value, nil
}

// SaveSyncNextBatch stores the /sync resume token.
func SaveSyncNextBatch(database *sql.DB, nextBatch string) error {
	_, err := database.Exec(`INSERT INTO matrix_sync_state (key, value, updated_at) VALUES ($1, $2, now())
		ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = now()`, syncStateNextBatchKey, nextBatch)
	if err != nil {
		return fmt.Errorf("save sync next_batch: %w", err)
	}
	return nil
}

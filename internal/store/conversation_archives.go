package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge/msg"
)

// conversation_archives records every conversation this server moved off the
// disk a harness reads and into its conversation archive
// (internal/sessions/conversationarchives). The migration says what a row
// holds; rows are never deleted except one discarded before its files were
// ever removed from the harness's disk.

// ConversationArchiveIDPrefix starts every archive id: conversation_archive_000001.
const ConversationArchiveIDPrefix = "conversation_archive_"

// ConversationArchiveOrigin says how a conversation reached the archive.
type ConversationArchiveOrigin string

const (
	// ConversationArchiveOriginArchivePass: an archive pass moved it, because
	// none of its files had changed for the configured number of days.
	ConversationArchiveOriginArchivePass ConversationArchiveOrigin = "archive_pass"
	// ConversationArchiveOriginImport: it came from files moved off this host
	// by another way, imported into the archive afterwards.
	ConversationArchiveOriginImport ConversationArchiveOrigin = "import"
)

// ConversationArchive is one archived conversation.
type ConversationArchive struct {
	ID                   string                    `json:"id"`
	Harness              msg.Harness               `json:"harness"`
	HarnessSessionID     string                    `json:"harness_session_id"`
	WorkingDir           string                    `json:"working_dir"`
	NewestModification   time.Time                 `json:"newest_modification"`
	ArchivedAt           time.Time                 `json:"archived_at"`
	Origin               ConversationArchiveOrigin `json:"origin"`
	ArchiveFileName      string                    `json:"archive_file_name"`
	UncompressedBytes    int64                     `json:"uncompressed_bytes"`
	CompressedBytes      int64                     `json:"compressed_bytes"`
	UncompressedSHA256   string                    `json:"uncompressed_sha256"`
	FileCount            int                       `json:"file_count"`
	RestoredAt           *time.Time                `json:"restored_at,omitempty"`
	RestoredForSessionID string                    `json:"restored_for_session_id,omitempty"`
	SupersededAt         *time.Time                `json:"superseded_at,omitempty"`
	SupersededByID       string                    `json:"superseded_by_id,omitempty"`
}

// Waiting reports whether the archive still holds the only copy: neither put
// back nor replaced by a later archive of the same conversation.
func (archive ConversationArchive) Waiting() bool {
	return archive.RestoredAt == nil && archive.SupersededAt == nil
}

func conversationArchiveID(number int64) string {
	return fmt.Sprintf("%s%06d", ConversationArchiveIDPrefix, number)
}

func conversationArchiveNumber(id string) (int64, error) {
	number, err := strconv.ParseInt(strings.TrimPrefix(id, ConversationArchiveIDPrefix), 10, 64)
	if err != nil || !strings.HasPrefix(id, ConversationArchiveIDPrefix) {
		return 0, fmt.Errorf("%q is not a conversation archive id", id)
	}
	return number, nil
}

// ErrConversationArchiveNotFound is returned for an id no row has.
var ErrConversationArchiveNotFound = errors.New("no such conversation archive")

const conversationArchiveColumns = `number, harness, harness_session_id, working_dir, newest_modification, archived_at, origin,
	archive_file_name, uncompressed_bytes, compressed_bytes, uncompressed_sha256, file_count,
	restored_at, restored_for_session_id, superseded_at, superseded_by_number`

func scanConversationArchive(row rowScanner) (ConversationArchive, error) {
	var archive ConversationArchive
	var number int64
	var harness, origin string
	var restoredAt, supersededAt sql.NullTime
	var restoredForSessionID sql.NullString
	var supersededByNumber sql.NullInt64
	if err := row.Scan(&number, &harness, &archive.HarnessSessionID, &archive.WorkingDir, &archive.NewestModification, &archive.ArchivedAt, &origin,
		&archive.ArchiveFileName, &archive.UncompressedBytes, &archive.CompressedBytes, &archive.UncompressedSHA256, &archive.FileCount,
		&restoredAt, &restoredForSessionID, &supersededAt, &supersededByNumber); err != nil {
		return archive, err
	}
	archive.ID = conversationArchiveID(number)
	archive.Harness = msg.Harness(harness)
	archive.Origin = ConversationArchiveOrigin(origin)
	archive.NewestModification = archive.NewestModification.UTC()
	archive.ArchivedAt = archive.ArchivedAt.UTC()
	if restoredAt.Valid {
		at := restoredAt.Time.UTC()
		archive.RestoredAt = &at
	}
	archive.RestoredForSessionID = restoredForSessionID.String
	if supersededAt.Valid {
		at := supersededAt.Time.UTC()
		archive.SupersededAt = &at
	}
	if supersededByNumber.Valid {
		archive.SupersededByID = conversationArchiveID(supersededByNumber.Int64)
	}
	return archive, nil
}

// RecordConversationArchive writes an archive whose file is already written
// and checked, and returns it with its id. In the same transaction it marks
// any row of the same conversation still waiting as superseded by this one:
// the conversation's files were back on disk by another way, and the new
// archive holds what was there.
func (s *Store) RecordConversationArchive(archive ConversationArchive) (ConversationArchive, error) {
	if archive.Harness == "" || archive.HarnessSessionID == "" || archive.ArchiveFileName == "" || archive.UncompressedSHA256 == "" {
		return archive, fmt.Errorf("record conversation archive: harness, harness session id, file name and hash are all required")
	}
	if archive.Origin != ConversationArchiveOriginArchivePass && archive.Origin != ConversationArchiveOriginImport {
		return archive, fmt.Errorf("record conversation archive: unknown origin %q", archive.Origin)
	}
	transaction, err := s.db.Begin()
	if err != nil {
		return archive, err
	}
	defer transaction.Rollback()
	now := time.Now().UTC()
	supersededRows, err := transaction.Query(`UPDATE conversation_archives SET superseded_at = $1
		WHERE harness = $2 AND harness_session_id = $3 AND restored_at IS NULL AND superseded_at IS NULL RETURNING number`,
		now, string(archive.Harness), archive.HarnessSessionID)
	if err != nil {
		return archive, fmt.Errorf("supersede the waiting archive of %s: %w", archive.HarnessSessionID, err)
	}
	var superseded []int64
	for supersededRows.Next() {
		var number int64
		if err := supersededRows.Scan(&number); err != nil {
			supersededRows.Close()
			return archive, err
		}
		superseded = append(superseded, number)
	}
	if err := supersededRows.Close(); err != nil {
		return archive, err
	}
	var number int64
	if err := transaction.QueryRow(`INSERT INTO conversation_archives (harness, harness_session_id, working_dir, newest_modification, archived_at, origin,
		archive_file_name, uncompressed_bytes, compressed_bytes, uncompressed_sha256, file_count)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11) RETURNING number`,
		string(archive.Harness), archive.HarnessSessionID, archive.WorkingDir, archive.NewestModification.UTC(), archive.ArchivedAt.UTC(), string(archive.Origin),
		archive.ArchiveFileName, archive.UncompressedBytes, archive.CompressedBytes, archive.UncompressedSHA256, archive.FileCount).Scan(&number); err != nil {
		return archive, fmt.Errorf("record the archive of %s: %w", archive.HarnessSessionID, err)
	}
	for _, old := range superseded {
		if _, err := transaction.Exec(`UPDATE conversation_archives SET superseded_by_number = $1 WHERE number = $2`, number, old); err != nil {
			return archive, fmt.Errorf("point %s at the archive that superseded it: %w", conversationArchiveID(old), err)
		}
	}
	if err := transaction.Commit(); err != nil {
		return archive, err
	}
	archive.ID = conversationArchiveID(number)
	return archive, nil
}

// WaitingConversationArchive returns the archive of a conversation that
// still holds its only copy, and false when there is none.
func (s *Store) WaitingConversationArchive(harness msg.Harness, harnessSessionID string) (ConversationArchive, bool, error) {
	archive, err := scanConversationArchive(s.dbRO.QueryRow(`SELECT `+conversationArchiveColumns+` FROM conversation_archives
		WHERE harness = $1 AND harness_session_id = $2 AND restored_at IS NULL AND superseded_at IS NULL`, string(harness), harnessSessionID))
	if errors.Is(err, sql.ErrNoRows) {
		return ConversationArchive{}, false, nil
	}
	if err != nil {
		return ConversationArchive{}, false, fmt.Errorf("read the waiting archive of %s: %w", harnessSessionID, err)
	}
	return archive, true, nil
}

// MarkConversationArchiveRestored records that a waiting archive was put
// back on disk before sessionID resumed.
func (s *Store) MarkConversationArchiveRestored(id, sessionID string, restoredAt time.Time) error {
	number, err := conversationArchiveNumber(id)
	if err != nil {
		return err
	}
	result, err := s.db.Exec(`UPDATE conversation_archives SET restored_at = $1, restored_for_session_id = $2
		WHERE number = $3 AND restored_at IS NULL AND superseded_at IS NULL`, restoredAt.UTC(), sessionID, number)
	if err != nil {
		return fmt.Errorf("mark %s restored: %w", id, err)
	}
	if affected, err := result.RowsAffected(); err != nil {
		return err
	} else if affected != 1 {
		return fmt.Errorf("mark %s restored: it is not waiting to be restored", id)
	}
	return nil
}

// DiscardConversationArchive deletes the row of an archive whose
// conversation changed on disk after it was exported, so its files were
// never removed, and puts back as waiting any row it had superseded.
func (s *Store) DiscardConversationArchive(id string) error {
	number, err := conversationArchiveNumber(id)
	if err != nil {
		return err
	}
	transaction, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer transaction.Rollback()
	// Unlink, delete, then un-supersede, in that order: the rows it superseded
	// point at it, and the one-waiting index refuses the old row waiting again
	// while this one still does.
	var superseded []int64
	rows, err := transaction.Query(`UPDATE conversation_archives SET superseded_by_number = NULL
		WHERE superseded_by_number = $1 RETURNING number`, number)
	if err != nil {
		return fmt.Errorf("unlink the archives %s superseded: %w", id, err)
	}
	for rows.Next() {
		var old int64
		if err := rows.Scan(&old); err != nil {
			rows.Close()
			return err
		}
		superseded = append(superseded, old)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	result, err := transaction.Exec(`DELETE FROM conversation_archives WHERE number = $1 AND restored_at IS NULL`, number)
	if err != nil {
		return fmt.Errorf("discard %s: %w", id, err)
	}
	if affected, err := result.RowsAffected(); err != nil {
		return err
	} else if affected != 1 {
		return fmt.Errorf("discard %s: %w, or it was already restored", id, ErrConversationArchiveNotFound)
	}
	for _, old := range superseded {
		if _, err := transaction.Exec(`UPDATE conversation_archives SET superseded_at = NULL WHERE number = $1`, old); err != nil {
			return fmt.Errorf("put back %s as waiting: %w", conversationArchiveID(old), err)
		}
	}
	return transaction.Commit()
}

// ConversationArchiveFilter narrows a list of archives. An empty field
// narrows nothing.
type ConversationArchiveFilter struct {
	HarnessSessionID string
	OnlyWaiting      bool
	Limit            int
}

// ListConversationArchives answers archives newest first.
func (s *Store) ListConversationArchives(filter ConversationArchiveFilter) ([]ConversationArchive, error) {
	if filter.Limit < 1 {
		return nil, fmt.Errorf("list conversation archives: limit must be at least 1")
	}
	query := `SELECT ` + conversationArchiveColumns + ` FROM conversation_archives WHERE ($1 = '' OR harness_session_id = $1)`
	if filter.OnlyWaiting {
		query += ` AND restored_at IS NULL AND superseded_at IS NULL`
	}
	query += ` ORDER BY number DESC LIMIT $2`
	rows, err := s.dbRO.Query(query, filter.HarnessSessionID, filter.Limit)
	if err != nil {
		return nil, fmt.Errorf("list conversation archives: %w", err)
	}
	defer rows.Close()
	archives := []ConversationArchive{}
	for rows.Next() {
		archive, err := scanConversationArchive(rows)
		if err != nil {
			return nil, err
		}
		archives = append(archives, archive)
	}
	return archives, rows.Err()
}

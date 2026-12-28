package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/kayushkin/llm-bridge/msg"
)

// SessionFile is the canonical type from llm-bridge/msg/event.go.
type SessionFile = msg.SessionFile

// ErrSessionFileNotFound is a file id this session does not hold.
var ErrSessionFileNotFound = errors.New("session file not found")

// InsertSessionFile records a file shared into a session.
func (s *Store) InsertSessionFile(file SessionFile) error {
	generation := ""
	if file.Generation != nil {
		encoded, err := json.Marshal(file.Generation)
		if err != nil {
			return fmt.Errorf("encode generation of session file %s: %w", file.FileID, err)
		}
		generation = string(encoded)
	}
	_, err := s.db.Exec(
		`INSERT INTO session_files (file_id, session_id, filename, media_type, size_bytes, shared_by, path, source_path, generation, width_pixels, height_pixels, created_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)`,
		file.FileID, file.SessionID, file.Filename, file.MediaType, file.SizeBytes, string(file.SharedBy), file.Path, file.SourcePath, generation, file.WidthPixels, file.HeightPixels, file.CreatedAt.UTC(),
	)
	if err != nil {
		return fmt.Errorf("insert session file %s: %w", file.FileID, err)
	}
	return nil
}

// ListSessionFiles returns every file shared into a session, oldest first.
func (s *Store) ListSessionFiles(sessionID string) ([]SessionFile, error) {
	rows, err := s.db.Query(
		`SELECT `+sessionFileColumns+`
		 FROM session_files WHERE session_id = $1 ORDER BY created_at, file_id`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	files := []SessionFile{}
	for rows.Next() {
		file, err := scanSessionFile(rows)
		if err != nil {
			return nil, err
		}
		files = append(files, file)
	}
	return files, rows.Err()
}

// GetSessionFile returns one file of one session. A file shared into another
// session is ErrSessionFileNotFound here, the same answer as a missing one:
// the session in the path is what access was checked against.
func (s *Store) GetSessionFile(sessionID, fileID string) (SessionFile, error) {
	row := s.db.QueryRow(
		`SELECT `+sessionFileColumns+`
		 FROM session_files WHERE session_id = $1 AND file_id = $2`, sessionID, fileID)
	file, err := scanSessionFile(row)
	if errors.Is(err, sql.ErrNoRows) {
		return SessionFile{}, ErrSessionFileNotFound
	}
	return file, err
}

// sessionFileColumns are the columns scanSessionFile reads, in its order.
const sessionFileColumns = `file_id, session_id, filename, media_type, size_bytes, shared_by, path, source_path, generation,
	COALESCE(width_pixels, 0), COALESCE(height_pixels, 0), created_at`

// PictureSize is how large a picture is as a browser draws it.
type PictureSize struct {
	WidthPixels, HeightPixels int
}

// PictureSizesOfSessionFiles answers the size of each named file whose size
// is known. A file that is no picture, or was never measured, is left out.
func (s *Store) PictureSizesOfSessionFiles(fileIDs []string) (map[string]PictureSize, error) {
	rows, err := s.db.Query(
		`SELECT file_id, width_pixels, height_pixels FROM session_files
		 WHERE file_id = ANY($1) AND width_pixels > 0 AND height_pixels > 0`, fileIDs)
	if err != nil {
		return nil, fmt.Errorf("read picture sizes: %w", err)
	}
	defer rows.Close()
	sizes := map[string]PictureSize{}
	for rows.Next() {
		var fileID string
		var size PictureSize
		if err := rows.Scan(&fileID, &size.WidthPixels, &size.HeightPixels); err != nil {
			return nil, fmt.Errorf("read picture sizes: %w", err)
		}
		sizes[fileID] = size
	}
	return sizes, rows.Err()
}

// SessionPicturesNotMeasured lists the pictures nobody has read the size of,
// the newest first: those shared before the server kept it.
func (s *Store) SessionPicturesNotMeasured() ([]SessionFile, error) {
	rows, err := s.db.Query(
		`SELECT ` + sessionFileColumns + ` FROM session_files
		 WHERE width_pixels IS NULL AND media_type LIKE 'image/%' ORDER BY created_at DESC`)
	if err != nil {
		return nil, fmt.Errorf("list pictures not measured: %w", err)
	}
	defer rows.Close()
	files := []SessionFile{}
	for rows.Next() {
		file, err := scanSessionFile(rows)
		if err != nil {
			return nil, err
		}
		files = append(files, file)
	}
	return files, rows.Err()
}

// SetSessionFilePictureSize records the size read from a file, or a zero size
// for one that cannot be told, which keeps it from being read again.
func (s *Store) SetSessionFilePictureSize(fileID string, size PictureSize) error {
	if _, err := s.db.Exec(
		`UPDATE session_files SET width_pixels = $2, height_pixels = $3 WHERE file_id = $1`,
		fileID, size.WidthPixels, size.HeightPixels); err != nil {
		return fmt.Errorf("record the picture size of %s: %w", fileID, err)
	}
	return nil
}

type sessionFileScanner interface {
	Scan(dest ...any) error
}

func scanSessionFile(scanner sessionFileScanner) (SessionFile, error) {
	var file SessionFile
	var sharedBy, generation string
	var createdAt time.Time
	if err := scanner.Scan(&file.FileID, &file.SessionID, &file.Filename, &file.MediaType, &file.SizeBytes, &sharedBy, &file.Path, &file.SourcePath, &generation, &file.WidthPixels, &file.HeightPixels, &createdAt); err != nil {
		return SessionFile{}, err
	}
	file.SharedBy = msg.SessionFileSharer(sharedBy)
	if generation != "" {
		file.Generation = &msg.SessionFileGeneration{}
		if err := json.Unmarshal([]byte(generation), file.Generation); err != nil {
			return SessionFile{}, fmt.Errorf("session file %s: stored generation is not valid JSON: %w", file.FileID, err)
		}
	}
	file.CreatedAt = createdAt.UTC()
	return file, nil
}

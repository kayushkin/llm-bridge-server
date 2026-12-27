package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strings"
	"time"
)

// A tool result that holds a screenshot carries it as base64, up to three
// times: in the result, and twice in the harness's own frame beside it. On
// 2026-12-26 images were seven tenths of the table. So an image or PDF in
// an event's body is kept once, as a file in file-store, and the body stored
// holds a marker in its place (migration 0004).
//
// Nothing outside this package sees a marker: every method that answers an
// event's body puts the files back first, so it reads byte for byte as it was
// sent. A body is only stored without its files once putting them back has
// been seen to give the same bytes; one that fails that, or whose files
// file-store will not take, is stored whole.

// FileKeeper keeps the files taken out of events. file-store does
// (internal/server, SessionLogFileKeeper).
type FileKeeper interface {
	// KeepFile keeps content, whose SHA-256 is sha256Hex, for the session. A
	// file the session already has is kept once.
	KeepFile(sessionID, sha256Hex, contentType string, content []byte) error
	// ReadKeptFile is the content kept under a SHA-256, or an error when it
	// is missing or no longer has that hash.
	ReadKeptFile(sha256Hex string) ([]byte, error)
}

const (
	// keptFileMarker stands where a kept file's base64 stood, followed by the
	// file's SHA-256 in hex. It needs no escape in a JSON string.
	keptFileMarker  = "session-log-file:sha256:"
	sha256HexLength = 2 * sha256.Size

	// minimumKeptFileCharacters is the shortest base64 taken out of a body: a
	// smaller file costs more as a file than it saves.
	minimumKeptFileCharacters = 8192

	// keepPatience is how long a live event waits for file-store before it is
	// stored whole. The write as a whole may take five seconds (pushTimeout
	// in the server package).
	keepPatience = 2 * time.Second
)

// errNoFileKeeper is an event whose files are kept elsewhere, read by a store
// that was never told where.
var errNoFileKeeper = errors.New("session log: the event's files are kept in file-store, which this store was not given (SetFileKeeper)")

// SetFileKeeper gives the store the place events' files are kept. Until it is
// set events are stored whole, and reading one stored without its files fails.
func (s *Store) SetFileKeeper(keeper FileKeeper) { s.fileKeeper.Store(&keeper) }

func (s *Store) currentFileKeeper() FileKeeper {
	if keeper := s.fileKeeper.Load(); keeper != nil {
		return *keeper
	}
	return nil
}

// bodyWithoutFiles is an event's body as it is stored: data with a marker for
// each file, and the SHA-256 of each file it stands for. With none, data is
// the whole body.
type bodyWithoutFiles struct {
	data            []byte
	keptFileSHA256s []string
}

// takeFilesOut keeps the files body carries and answers it without them. The
// answer has been checked: putting the files back gives body again.
func takeFilesOut(keeper FileKeeper, sessionID string, body []byte) (bodyWithoutFiles, error) {
	carried := filesCarriedIn(body)
	if len(carried) == 0 {
		return bodyWithoutFiles{data: body}, nil
	}
	var without bodyWithoutFiles
	var rest int
	for _, file := range carried {
		if !slices.Contains(without.keptFileSHA256s, file.sha256Hex) {
			if err := keeper.KeepFile(sessionID, file.sha256Hex, file.contentType, file.content); err != nil {
				return bodyWithoutFiles{}, fmt.Errorf("keep the file %s: %w", file.sha256Hex, err)
			}
			without.keptFileSHA256s = append(without.keptFileSHA256s, file.sha256Hex)
		}
		without.data = append(without.data, body[rest:file.start]...)
		without.data = append(without.data, keptFileMarker...)
		without.data = append(without.data, file.sha256Hex...)
		rest = file.end
	}
	without.data = append(without.data, body[rest:]...)

	restored, err := putFilesBack(keeper, without)
	if err != nil {
		return bodyWithoutFiles{}, err
	}
	if !bytes.Equal(restored, body) {
		return bodyWithoutFiles{}, errBodyNotRestored
	}
	return without, nil
}

// errBodyNotRestored is a body that does not come back the same from its
// files, such as one that already holds the marker of a file it carries.
var errBodyNotRestored = errors.New("the body with its files put back is not the body that was sent")

// putFilesBack is the body as it was sent.
func putFilesBack(keeper FileKeeper, without bodyWithoutFiles) ([]byte, error) {
	if len(without.keptFileSHA256s) == 0 {
		return without.data, nil
	}
	if keeper == nil {
		return nil, errNoFileKeeper
	}
	contents := make(map[string][]byte, len(without.keptFileSHA256s))
	size := len(without.data)
	for _, sha256Hex := range without.keptFileSHA256s {
		content, err := keeper.ReadKeptFile(sha256Hex)
		if err != nil {
			return nil, fmt.Errorf("read the kept file %s: %w", sha256Hex, err)
		}
		contents[sha256Hex] = content
		size += bytes.Count(without.data, []byte(keptFileMarker+sha256Hex)) * base64.StdEncoding.EncodedLen(len(content))
	}
	whole := make([]byte, 0, size)
	rest := without.data
	for {
		at := bytes.Index(rest, []byte(keptFileMarker))
		if at < 0 || len(rest) < at+len(keptFileMarker)+sha256HexLength {
			return append(whole, rest...), nil
		}
		hashStart := at + len(keptFileMarker)
		content, kept := contents[string(rest[hashStart:hashStart+sha256HexLength])]
		if !kept {
			whole = append(whole, rest[:hashStart]...)
			rest = rest[hashStart:]
			continue
		}
		whole = append(whole, rest[:at]...)
		whole = base64.StdEncoding.AppendEncode(whole, content)
		rest = rest[hashStart+sha256HexLength:]
	}
}

// carriedFile is a file found as base64 at body[start:end].
type carriedFile struct {
	start, end  int
	sha256Hex   string
	contentType string
	content     []byte
}

// filesCarriedIn finds the images and PDFs in a body: each a JSON string that
// is nothing but the file's base64, alone or as a data: URL. A string under a
// "text" key is left alone: it is what a person or a model wrote, and queries
// read it in the database.
func filesCarriedIn(body []byte) []carriedFile {
	var found []carriedFile
	for start := 0; start+minimumKeptFileCharacters <= len(body); {
		if blocked := lastNotBase64(body[start : start+minimumKeptFileCharacters]); blocked >= 0 {
			start += blocked + 1
			continue
		}
		end := start + minimumKeptFileCharacters
		for end < len(body) && isBase64Character[body[end]] {
			end++
		}
		for padding := 0; padding < 2 && end < len(body) && body[end] == '='; padding++ {
			end++
		}
		if isWholeJSONString(body, start, end) {
			if content, err := base64.StdEncoding.Strict().DecodeString(string(body[start:end])); err == nil {
				if contentType := http.DetectContentType(content); strings.HasPrefix(contentType, "image/") || contentType == "application/pdf" {
					sum := sha256.Sum256(content)
					found = append(found, carriedFile{start: start, end: end, sha256Hex: hex.EncodeToString(sum[:]), contentType: contentType, content: content})
				}
			}
		}
		start = end
	}
	return found
}

var isBase64Character = func() (is [256]bool) {
	for _, character := range "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/" {
		is[character] = true
	}
	return is
}()

// lastNotBase64 is the position of the window's last byte that is not a
// base64 character, or -1. Reading from the end lets the search step over
// ordinary text a window at a time.
func lastNotBase64(window []byte) int {
	for position := len(window) - 1; position >= 0; position-- {
		if !isBase64Character[window[position]] {
			return position
		}
	}
	return -1
}

// isWholeJSONString says that body[start:end] is all of a JSON string, or all
// of it after "data:<type>;base64,", and that the string is not the value of a
// "text" key. The string may stand in JSON that is itself a string, whose
// quotes are escaped.
func isWholeJSONString(body []byte, start, end int) bool {
	after := bytes.TrimLeft(body[end:min(end+8, len(body))], `\`)
	if len(after) == 0 || after[0] != '"' {
		return false
	}
	opening := start
	if bytes.HasSuffix(body[:start], []byte(";base64,")) {
		opening = bytes.LastIndexByte(body[:start], '"') + 1
		if !bytes.HasPrefix(body[opening:start], []byte("data:")) {
			return false
		}
	}
	if opening == 0 || body[opening-1] != '"' {
		return false
	}
	const space = " \t\r\n"
	before := bytes.TrimRight(body[:opening-1], `\`+space)
	key, isValueOfKey := bytes.CutSuffix(before, []byte(":"))
	if !isValueOfKey {
		return true
	}
	return !bytes.HasSuffix(bytes.TrimRight(key, `"\`+space), []byte(`"text`))
}

// bodyToStore is the body AppendEvent stores for a new event: without its
// files, or whole when they cannot be kept. An event is never lost, nor held
// up for long, because file-store is failing.
func (s *Store) bodyToStore(event EventToAppend) bodyWithoutFiles {
	whole := bodyWithoutFiles{data: event.Data}
	keeper := s.currentFileKeeper()
	if keeper == nil || len(event.Data) < minimumKeptFileCharacters {
		return whole
	}
	type outcome struct {
		body bodyWithoutFiles
		err  error
	}
	// In a goroutine of its own, since a write to a disk that has stopped
	// answering cannot be cancelled.
	taken := make(chan outcome, 1)
	go func() {
		body, err := takeFilesOut(keeper, event.SessionID, event.Data)
		taken <- outcome{body, err}
	}()
	patience := time.NewTimer(keepPatience)
	defer patience.Stop()
	select {
	case result := <-taken:
		if result.err != nil {
			log.Printf("[log-store] ERROR: a %s event of %s is stored with its files inside it: %v", event.Type, event.SessionID, result.err)
			return whole
		}
		return result.body
	case <-patience.C:
		log.Printf("[log-store] ERROR: a %s event of %s is stored with its files inside it: file-store did not keep them within %s", event.Type, event.SessionID, keepPatience)
		return whole
	}
}

// keptFilesColumn reads events.kept_file_sha256s as one string, "" for a body
// stored whole. storedBody takes it and events.data.
const keptFilesColumn = `COALESCE(array_to_string(kept_file_sha256s, ' '), '')`

// storedBody is a body as a query answered it.
type storedBody struct {
	data      string
	keptFiles string
}

// wholeBody is the body as it was sent.
func (s *Store) wholeBody(eventID int64, stored storedBody) ([]byte, error) {
	whole, err := putFilesBack(s.currentFileKeeper(), bodyWithoutFiles{data: []byte(stored.data), keptFileSHA256s: strings.Fields(stored.keptFiles)})
	if err != nil {
		return nil, fmt.Errorf("the body of event %d: %w", eventID, err)
	}
	return whole, nil
}

const (
	// keptFilesPassWindow is how many event ids the pass looks through at a time.
	keptFilesPassWindow = 20_000
	// keptFilesPassBytesPerSecond paces the pass, which shares its disk with
	// every live event.
	keptFilesPassBytesPerSecond = 10_000_000
	keptFilesPassRecheck        = time.Minute
)

// KeepFilesOfStoredEvents takes the files out of the events stored before
// events were stored without them, and of any stored whole since because
// file-store could not be asked. It reads on from where it last stopped to the
// newest event there is when it starts, and returns. While enabled answers
// false it waits.
//
// A row changes only after its files have been read back from file-store and
// put in the new body, and that gave the body the row holds.
func (s *Store) KeepFilesOfStoredEvents(ctx context.Context, enabled func() bool) error {
	keeper := s.currentFileKeeper()
	if keeper == nil {
		return errNoFileKeeper
	}
	var checkedThrough, last int64
	if err := s.reader.QueryRowContext(ctx,
		`SELECT checked_through_event_id, (SELECT COALESCE(MAX(id), 0) FROM events) FROM kept_files_pass`,
	).Scan(&checkedThrough, &last); err != nil {
		return fmt.Errorf("read how far the pass has got: %w", err)
	}
	started := time.Now()
	var total keptFilesPassCounts
	for checkedThrough < last {
		for !enabled() {
			if err := sleepUnlessDone(ctx, keptFilesPassRecheck); err != nil {
				return err
			}
		}
		through := min(checkedThrough+keptFilesPassWindow, last)
		counts, err := s.keepFilesOfEventsInRange(ctx, keeper, checkedThrough, through, enabled)
		total.add(counts)
		if err != nil {
			return errors.Join(err, s.recordKeptFilesPass(context.WithoutCancel(ctx), checkedThrough, counts))
		}
		if counts.stoppedBeforeTheEnd {
			// Switched off part way: the window is read again from its start,
			// where the events already changed are passed over.
			through = checkedThrough
		}
		if err := s.recordKeptFilesPass(ctx, through, counts); err != nil {
			return err
		}
		checkedThrough = through
	}
	if total.eventsChanged > 0 {
		log.Printf("[log-store] took the files out of %d stored events in %s: their bodies went from %d MB to %d MB",
			total.eventsChanged, time.Since(started).Round(time.Second), total.bytesBefore/1e6, total.bytesAfter/1e6)
	}
	return nil
}

type keptFilesPassCounts struct {
	eventsChanged, bytesBefore, bytesAfter int64
	stoppedBeforeTheEnd                    bool
}

func (counts *keptFilesPassCounts) add(more keptFilesPassCounts) {
	counts.eventsChanged += more.eventsChanged
	counts.bytesBefore += more.bytesBefore
	counts.bytesAfter += more.bytesAfter
}

func (s *Store) recordKeptFilesPass(ctx context.Context, checkedThrough int64, counts keptFilesPassCounts) error {
	if _, err := s.writer.ExecContext(ctx, `UPDATE kept_files_pass SET checked_through_event_id = $1,
			events_changed = events_changed + $2, body_bytes_before = body_bytes_before + $3,
			body_bytes_after = body_bytes_after + $4, updated_at = now()`,
		checkedThrough, counts.eventsChanged, counts.bytesBefore, counts.bytesAfter); err != nil {
		return fmt.Errorf("record how far the pass has got: %w", err)
	}
	return nil
}

func (s *Store) keepFilesOfEventsInRange(ctx context.Context, keeper FileKeeper, after, through int64, enabled func() bool) (keptFilesPassCounts, error) {
	var counts keptFilesPassCounts
	// pg_column_size reads the length a body is stored at without reading the
	// body. Base64 of an image hardly compresses, so one worth taking out is
	// never stored shorter than this.
	rows, err := s.reader.QueryContext(ctx, `SELECT id FROM events
		WHERE id > $1 AND id <= $2 AND kept_file_sha256s IS NULL AND pg_column_size(data) >= $3 ORDER BY id`,
		after, through, minimumKeptFileCharacters/2)
	if err != nil {
		return counts, fmt.Errorf("find the large events: %w", err)
	}
	var eventIDs []int64
	for rows.Next() {
		var eventID int64
		if err := rows.Scan(&eventID); err != nil {
			rows.Close()
			return counts, err
		}
		eventIDs = append(eventIDs, eventID)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return counts, fmt.Errorf("find the large events: %w", err)
	}
	for _, eventID := range eventIDs {
		if !enabled() {
			counts.stoppedBeforeTheEnd = true
			return counts, nil
		}
		began := time.Now()
		before, afterwards, err := s.keepFilesOfStoredEvent(ctx, keeper, eventID)
		if err != nil {
			return counts, fmt.Errorf("event %d: %w", eventID, err)
		}
		if afterwards < before {
			counts.eventsChanged++
			counts.bytesBefore += before
			counts.bytesAfter += afterwards
		}
		pace := time.Duration(before) * time.Second / keptFilesPassBytesPerSecond
		if err := sleepUnlessDone(ctx, pace-time.Since(began)); err != nil {
			return counts, err
		}
	}
	return counts, nil
}

// keepFilesOfStoredEvent takes the files out of one stored event and answers
// its body's length before and after: the same when it was left as it is.
func (s *Store) keepFilesOfStoredEvent(ctx context.Context, keeper FileKeeper, eventID int64) (before, after int64, err error) {
	var sessionID, data, rowVersion string
	if err := s.reader.QueryRowContext(ctx, `SELECT session_id, data::text, xmin::text FROM events WHERE id = $1`, eventID).
		Scan(&sessionID, &data, &rowVersion); err != nil {
		return 0, 0, fmt.Errorf("read its body: %w", err)
	}
	before = int64(len(data))
	without, err := takeFilesOut(keeper, sessionID, []byte(data))
	if errors.Is(err, errBodyNotRestored) {
		log.Printf("[log-store] event %d keeps its files inside it: %v", eventID, err)
		return before, before, nil
	}
	if err != nil {
		return before, before, err
	}
	if len(without.keptFileSHA256s) == 0 {
		return before, before, nil
	}
	// xmin is the row's version: a row changed since it was read is left alone.
	result, err := s.writer.ExecContext(ctx, `UPDATE events SET data = $1, kept_file_sha256s = $2 WHERE id = $3 AND xmin::text = $4`,
		string(without.data), without.keptFileSHA256s, eventID, rowVersion)
	if err != nil {
		return before, before, fmt.Errorf("store it without its files: %w", err)
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return before, before, err
	}
	if changed != 1 {
		return before, before, errors.New("its row changed while its files were being kept")
	}
	return before, int64(len(without.data)), nil
}

func sleepUnlessDone(ctx context.Context, duration time.Duration) error {
	if duration <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

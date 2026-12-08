// Package conversationarchives keeps the conversations a harness writes to
// its own folder on this machine — Claude Code's transcripts — once nobody
// has touched them for a while, and puts one back before its session
// resumes, so a session never starts over with a blank conversation under
// its old id.
//
// An archive pass asks the wrapper for the conversations none of whose files
// changed in conversation_archives.untouched_days, and for each: has the
// wrapper write its files as one tar, compresses that with zstd into a file
// under conversation_archives.directory, reads the file back and checks its
// hash, records a conversation_archives row, and only then has the wrapper
// remove the files, unless one changed after the export began, in which
// case the archive is thrown away and the files stay.
//
// Before a session on this machine resumes (EnsureConversationOnDisk), the
// wrapper is asked whether its conversation is on disk. If not, the archive's
// copy is put back; if the archive has none and the session had turns, the
// conversation is rebuilt from this server's event log. Either way the chat
// gets a conversation_restored notice saying which. A conversation that can
// be neither restored nor rebuilt stops the start, saying why, rather than
// starting blank.
package conversationarchives

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/klauspost/compress/zstd"

	"github.com/kayushkin/llm-bridge-server/internal/config"
	"github.com/kayushkin/llm-bridge-server/internal/harness"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
	"github.com/kayushkin/llm-bridge/servicesettings"
)

// Dependencies is what this package's code reads from the server that composes it.
type Dependencies struct {
	Cfg      *config.Config
	Harness  *harness.Manager
	Settings *servicesettings.Registry
	Store    *store.Store
}

// Service is the package's state and what it was built with.
type Service struct {
	Dependencies
	// passRunning lets one archive pass or import run at a time.
	passRunning sync.Mutex
}

// ErrPassAlreadyRunning answers a pass asked for while another runs.
var ErrPassAlreadyRunning = errors.New("an archive pass is already running")

// consecutiveFailuresThatStopAPass ends a pass that fails this many
// conversations in a row: something is wrong with all of them (a full disk,
// a broken wrapper), and going on only repeats it.
const consecutiveFailuresThatStopAPass = 10

// archivePassRequest says what one pass archives.
type archivePassRequest struct {
	harness        msg.Harness
	untouchedSince time.Time
	// harnessConfigDirectory is the harness folder to archive from: empty
	// for the harness's own, an unpacked folder for an import.
	harnessConfigDirectory string
	// archivedAt is when the files left the harness's folder: now for a
	// pass, the day they were moved for an import.
	archivedAt time.Time
	origin     store.ConversationArchiveOrigin
}

// ArchiveFailure is one conversation a pass could not archive.
type ArchiveFailure struct {
	HarnessSessionID string `json:"harness_session_id"`
	Error            string `json:"error"`
}

// ArchivePassResult is what a pass did.
type ArchivePassResult struct {
	Harness                   msg.Harness                     `json:"harness"`
	Origin                    store.ConversationArchiveOrigin `json:"origin"`
	UntouchedSince            time.Time                       `json:"untouched_since"`
	StartedAt                 time.Time                       `json:"started_at"`
	FinishedAt                time.Time                       `json:"finished_at"`
	Candidates                int                             `json:"candidates"`
	Archived                  int                             `json:"archived"`
	ArchivedUncompressedBytes int64                           `json:"archived_uncompressed_bytes"`
	ArchivedCompressedBytes   int64                           `json:"archived_compressed_bytes"`
	ChangedSinceExport        int                             `json:"changed_since_export"`
	Failures                  []ArchiveFailure                `json:"failures"`
	StoppedEarly              string                          `json:"stopped_early,omitempty"`
}

// runArchivePass archives every candidate the wrapper names, one at a time.
// A conversation that fails is recorded and the pass goes on, until
// consecutiveFailuresThatStopAPass fail in a row or ctx ends.
func (s *Service) runArchivePass(ctx context.Context, request archivePassRequest) (ArchivePassResult, error) {
	if !s.passRunning.TryLock() {
		return ArchivePassResult{}, ErrPassAlreadyRunning
	}
	defer s.passRunning.Unlock()
	result := ArchivePassResult{Harness: request.harness, Origin: request.origin, UntouchedSince: request.untouchedSince.UTC(),
		StartedAt: time.Now().UTC(), Failures: []ArchiveFailure{}}
	if err := os.MkdirAll(s.Cfg.ConversationArchiveDir, 0o700); err != nil {
		return result, fmt.Errorf("make the conversation archive folder: %w", err)
	}
	candidates, err := archiveCandidates(ctx, request.harness, request.harnessConfigDirectory, request.untouchedSince)
	if err != nil {
		return result, err
	}
	result.Candidates = len(candidates)
	log.Printf("[conversation-archive] %s pass: %d conversations untouched since %s", request.origin, len(candidates), request.untouchedSince.UTC().Format(time.RFC3339))
	consecutiveFailures := 0
	for _, candidate := range candidates {
		if err := ctx.Err(); err != nil {
			result.StoppedEarly = "the request ended: " + err.Error()
			break
		}
		archived, changed, err := s.archiveConversation(ctx, request, candidate)
		switch {
		case err != nil:
			consecutiveFailures++
			log.Printf("[conversation-archive] ERROR %s: %v", candidate.HarnessSessionID, err)
			result.Failures = append(result.Failures, ArchiveFailure{HarnessSessionID: candidate.HarnessSessionID, Error: err.Error()})
		case changed:
			consecutiveFailures = 0
			result.ChangedSinceExport++
		default:
			consecutiveFailures = 0
			result.Archived++
			result.ArchivedUncompressedBytes += archived.UncompressedBytes
			result.ArchivedCompressedBytes += archived.CompressedBytes
		}
		if consecutiveFailures >= consecutiveFailuresThatStopAPass {
			result.StoppedEarly = fmt.Sprintf("%d conversations failed in a row", consecutiveFailures)
			break
		}
	}
	result.FinishedAt = time.Now().UTC()
	log.Printf("[conversation-archive] %s pass done: archived %d of %d (%d MB to %d MB), %d changed since export, %d failed%s",
		request.origin, result.Archived, result.Candidates, result.ArchivedUncompressedBytes>>20, result.ArchivedCompressedBytes>>20,
		result.ChangedSinceExport, len(result.Failures), stoppedEarlyNote(result.StoppedEarly))
	return result, nil
}

func stoppedEarlyNote(reason string) string {
	if reason == "" {
		return ""
	}
	return "; stopped early: " + reason
}

// archiveConversation archives one conversation. It answers changed when a
// file changed after the export began, in which case nothing was kept and
// nothing removed.
func (s *Service) archiveConversation(ctx context.Context, request archivePassRequest, candidate archiveCandidate) (store.ConversationArchive, bool, error) {
	exportStartedAt := time.Now()
	fileName := fmt.Sprintf("%s-%s-%d.tar.zst", request.harness, candidate.HarnessSessionID, exportStartedAt.UnixNano())
	finalPath := filepath.Join(s.Cfg.ConversationArchiveDir, fileName)
	written, err := writeCompressedExport(ctx, request, candidate.HarnessSessionID, finalPath)
	if err != nil {
		return store.ConversationArchive{}, false, err
	}
	fileCount, err := checkArchiveFile(finalPath, written.uncompressedSHA256)
	if err != nil {
		return store.ConversationArchive{}, false, errors.Join(err, removeFileNamingIt(finalPath))
	}
	archive, err := s.Store.RecordConversationArchive(store.ConversationArchive{
		Harness: request.harness, HarnessSessionID: candidate.HarnessSessionID, WorkingDir: candidate.WorkingDir,
		NewestModification: candidate.NewestModification, ArchivedAt: request.archivedAt, Origin: request.origin,
		ArchiveFileName: fileName, UncompressedBytes: written.uncompressedBytes, CompressedBytes: written.compressedBytes,
		UncompressedSHA256: written.uncompressedSHA256, FileCount: fileCount,
	})
	if err != nil {
		return archive, false, errors.Join(err, removeFileNamingIt(finalPath))
	}
	removed, changedFiles, err := removeConversation(ctx, request.harness, request.harnessConfigDirectory, candidate.HarnessSessionID, exportStartedAt)
	if err != nil {
		// The row and the file stay: the conversation is archived, and its
		// files are still on disk too, which the next pass sees and archives
		// again, superseding this row.
		return archive, false, fmt.Errorf("archived as %s, but removing its files failed: %w", archive.ID, err)
	}
	if !removed {
		log.Printf("[conversation-archive] %s changed while it was archived (%v); kept on disk, archive discarded", candidate.HarnessSessionID, changedFiles)
		return archive, true, errors.Join(s.Store.DiscardConversationArchive(archive.ID), removeFileNamingIt(finalPath))
	}
	return archive, false, nil
}

func removeFileNamingIt(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove %s: %w", path, err)
	}
	return nil
}

type writtenExport struct {
	uncompressedBytes  int64
	uncompressedSHA256 string
	compressedBytes    int64
}

// countingWriter counts the bytes that pass through it.
type countingWriter struct{ bytes int64 }

func (counter *countingWriter) Write(chunk []byte) (int, error) {
	counter.bytes += int64(len(chunk))
	return len(chunk), nil
}

// writeCompressedExport has the wrapper export a conversation and writes it,
// compressed, to path, through a partial file renamed only once complete.
func writeCompressedExport(ctx context.Context, request archivePassRequest, harnessSessionID, path string) (writtenExport, error) {
	partialPath := path + ".partial"
	partial, err := os.OpenFile(partialPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return writtenExport{}, fmt.Errorf("create %s: %w", partialPath, err)
	}
	written, writeErr := compressExportInto(ctx, request, harnessSessionID, partial)
	closeErr := partial.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		return writtenExport{}, errors.Join(err, removeFileNamingIt(partialPath))
	}
	if err := os.Rename(partialPath, path); err != nil {
		return writtenExport{}, errors.Join(fmt.Errorf("rename %s: %w", partialPath, err), removeFileNamingIt(partialPath))
	}
	return written, nil
}

func compressExportInto(ctx context.Context, request archivePassRequest, harnessSessionID string, file *os.File) (writtenExport, error) {
	compressedCounter := &countingWriter{}
	encoder, err := zstd.NewWriter(io.MultiWriter(file, compressedCounter), zstd.WithEncoderLevel(zstd.SpeedBetterCompression))
	if err != nil {
		return writtenExport{}, err
	}
	hash := sha256.New()
	uncompressedCounter := &countingWriter{}
	exportErr := exportConversation(ctx, request.harness, request.harnessConfigDirectory, harnessSessionID, io.MultiWriter(encoder, hash, uncompressedCounter))
	if err := errors.Join(exportErr, encoder.Close()); err != nil {
		return writtenExport{}, err
	}
	if err := file.Sync(); err != nil {
		return writtenExport{}, err
	}
	if uncompressedCounter.bytes == 0 {
		return writtenExport{}, fmt.Errorf("the export of %s was empty", harnessSessionID)
	}
	return writtenExport{uncompressedBytes: uncompressedCounter.bytes, uncompressedSHA256: hex.EncodeToString(hash.Sum(nil)), compressedBytes: compressedCounter.bytes}, nil
}

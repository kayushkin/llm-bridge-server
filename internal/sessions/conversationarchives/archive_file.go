package conversationarchives

import (
	"archive/tar"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/klauspost/compress/zstd"

	"github.com/kayushkin/llm-bridge-server/internal/store"
)

// checkArchiveFile reads a written archive back from disk: it must
// decompress, hash to what was exported, and hold a whole tar. It answers how
// many files the tar holds.
func checkArchiveFile(path, uncompressedSHA256 string) (int, error) {
	file, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer file.Close()
	decoder, err := zstd.NewReader(file)
	if err != nil {
		return 0, fmt.Errorf("read back %s: %w", path, err)
	}
	defer decoder.Close()
	hash := sha256.New()
	archive := tar.NewReader(io.TeeReader(decoder, hash))
	fileCount := 0
	for {
		header, err := archive.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return 0, fmt.Errorf("read back %s: %w", path, err)
		}
		if header.Typeflag == tar.TypeReg {
			fileCount++
		}
	}
	// The tar reader stops at the end-of-archive marker; the hash covers
	// every byte the export wrote, padding included.
	if _, err := io.Copy(hash, decoder); err != nil {
		return 0, fmt.Errorf("read back %s: %w", path, err)
	}
	if got := hex.EncodeToString(hash.Sum(nil)); got != uncompressedSHA256 {
		return 0, fmt.Errorf("read back %s: it hashes to %s, and the export hashed to %s", path, got, uncompressedSHA256)
	}
	if fileCount == 0 {
		return 0, fmt.Errorf("read back %s: the tar holds no files", path)
	}
	return fileCount, nil
}

// openCheckedArchive checks an archive's file whole, then opens it again
// for reading its tar. The check comes first because whoever reads the tar
// may stop at its end marker, short of the bytes a hash would need.
func openCheckedArchive(directory string, archive store.ConversationArchive) (io.Reader, func() error, error) {
	path := filepath.Join(directory, archive.ArchiveFileName)
	if _, err := checkArchiveFile(path, archive.UncompressedSHA256); err != nil {
		return nil, nil, fmt.Errorf("check the file of %s: %w", archive.ID, err)
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, nil, fmt.Errorf("open the file of %s: %w", archive.ID, err)
	}
	decoder, err := zstd.NewReader(file)
	if err != nil {
		return nil, nil, errors.Join(fmt.Errorf("read the file of %s: %w", archive.ID, err), file.Close())
	}
	return decoder, func() error {
		decoder.Close()
		return file.Close()
	}, nil
}

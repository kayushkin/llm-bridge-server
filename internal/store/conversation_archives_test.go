package store

import (
	"errors"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge/msg"
)

func archiveOf(harnessSessionID, fileName string, archivedAt time.Time) ConversationArchive {
	return ConversationArchive{
		Harness:            msg.HarnessClaudeCode,
		HarnessSessionID:   harnessSessionID,
		WorkingDir:         "/srv/project",
		NewestModification: archivedAt.Add(-40 * 24 * time.Hour),
		ArchivedAt:         archivedAt,
		Origin:             ConversationArchiveOriginArchivePass,
		ArchiveFileName:    fileName,
		UncompressedBytes:  2048,
		CompressedBytes:    512,
		UncompressedSHA256: "ab12",
		FileCount:          3,
	}
}

func TestConversationArchiveWaitsUntilRestored(t *testing.T) {
	s := newTestStore(t)
	archivedAt := time.Date(2026, 12, 2, 19, 44, 7, 0, time.UTC)
	recorded, err := s.RecordConversationArchive(archiveOf("conversation-a", "a-1.tar.zst", archivedAt))
	if err != nil {
		t.Fatal(err)
	}
	if recorded.ID != "conversation_archive_000001" {
		t.Errorf("id = %q", recorded.ID)
	}

	waiting, found, err := s.WaitingConversationArchive(msg.HarnessClaudeCode, "conversation-a")
	if err != nil || !found {
		t.Fatalf("waiting archive: found=%v err=%v", found, err)
	}
	if waiting.ID != recorded.ID || !waiting.ArchivedAt.Equal(archivedAt) || waiting.FileCount != 3 {
		t.Errorf("waiting = %+v", waiting)
	}

	if err := s.MarkConversationArchiveRestored(recorded.ID, "br_1", archivedAt.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, found, err := s.WaitingConversationArchive(msg.HarnessClaudeCode, "conversation-a"); err != nil || found {
		t.Errorf("after restore: found=%v err=%v", found, err)
	}
	if err := s.MarkConversationArchiveRestored(recorded.ID, "br_2", archivedAt.Add(2*time.Hour)); err == nil {
		t.Error("restoring the same archive twice should fail")
	}

	listed, err := s.ListConversationArchives(ConversationArchiveFilter{HarnessSessionID: "conversation-a", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 1 || listed[0].RestoredForSessionID != "br_1" || listed[0].Waiting() {
		t.Errorf("listed = %+v", listed)
	}
}

// A conversation archived while an older archive of it still waits had its
// files back on disk by another way: the new archive holds them and the old
// one stops waiting. Discarding the new one makes the old one wait again.
func TestConversationArchiveSupersedesAndDiscardPutsTheOldOneBack(t *testing.T) {
	s := newTestStore(t)
	archivedAt := time.Date(2026, 12, 2, 19, 44, 7, 0, time.UTC)
	older, err := s.RecordConversationArchive(archiveOf("conversation-b", "b-1.tar.zst", archivedAt))
	if err != nil {
		t.Fatal(err)
	}
	newer, err := s.RecordConversationArchive(archiveOf("conversation-b", "b-2.tar.zst", archivedAt.Add(24*time.Hour)))
	if err != nil {
		t.Fatal(err)
	}

	waiting, found, err := s.WaitingConversationArchive(msg.HarnessClaudeCode, "conversation-b")
	if err != nil || !found || waiting.ID != newer.ID {
		t.Fatalf("waiting = %+v found=%v err=%v, want %s", waiting, found, err, newer.ID)
	}
	listed, err := s.ListConversationArchives(ConversationArchiveFilter{HarnessSessionID: "conversation-b", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 2 || listed[1].ID != older.ID || listed[1].SupersededByID != newer.ID || listed[1].Waiting() {
		t.Fatalf("listed = %+v", listed)
	}

	if err := s.DiscardConversationArchive(newer.ID); err != nil {
		t.Fatal(err)
	}
	waiting, found, err = s.WaitingConversationArchive(msg.HarnessClaudeCode, "conversation-b")
	if err != nil || !found || waiting.ID != older.ID || waiting.SupersededByID != "" {
		t.Errorf("after discard: waiting = %+v found=%v err=%v, want %s", waiting, found, err, older.ID)
	}
	if err := s.DiscardConversationArchive(newer.ID); !errors.Is(err, ErrConversationArchiveNotFound) {
		t.Errorf("discarding twice: err = %v", err)
	}
}

func TestConversationArchiveListOnlyWaiting(t *testing.T) {
	s := newTestStore(t)
	archivedAt := time.Date(2026, 12, 2, 19, 44, 7, 0, time.UTC)
	first, err := s.RecordConversationArchive(archiveOf("conversation-c", "c-1.tar.zst", archivedAt))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.RecordConversationArchive(archiveOf("conversation-d", "d-1.tar.zst", archivedAt)); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkConversationArchiveRestored(first.ID, "br_3", archivedAt); err != nil {
		t.Fatal(err)
	}
	listed, err := s.ListConversationArchives(ConversationArchiveFilter{OnlyWaiting: true, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 1 || listed[0].HarnessSessionID != "conversation-d" {
		t.Errorf("listed = %+v", listed)
	}
	if _, err := s.ListConversationArchives(ConversationArchiveFilter{}); err == nil {
		t.Error("a list with no limit should be refused")
	}
}

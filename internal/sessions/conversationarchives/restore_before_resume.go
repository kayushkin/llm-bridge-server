package conversationarchives

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/harness"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

// conversationToFind is the harness conversation a start needs on disk, and
// the bridge session whose event log holds it.
type conversationToFind struct {
	harnessSessionID  string
	eventLogSessionID string
}

// conversationNeededBy answers the conversation a start reads: the session's
// own when it resumes, its parent's when it is a fork's first start, and
// none for a session that has never started.
func conversationNeededBy(sess *store.Session) (conversationToFind, bool) {
	if sess.HarnessSessionID != "" {
		return conversationToFind{harnessSessionID: sess.HarnessSessionID, eventLogSessionID: sess.SessionID}, true
	}
	//nolint:staticcheck // a fork's spawn passes ParentID to --fork, so it names the conversation that must be on disk
	if sess.ParentID != "" {
		return conversationToFind{harnessSessionID: sess.ParentID, eventLogSessionID: sess.ForkedFromSessionID}, true //nolint:staticcheck // as above
	}
	return conversationToFind{}, false
}

// EnsureConversationOnDisk makes sure the harness will find the conversation
// a session on this machine is about to resume or fork from. When it is not
// on disk, the archive's copy is put back; when the archive has none, the
// conversation is rebuilt from the event log; either way the chat is told.
// A conversation that had turns and can be neither restored nor rebuilt is
// an error, so the start stops instead of opening a blank conversation under
// the old id.
func (s *Service) EnsureConversationOnDisk(ctx context.Context, sess *store.Session, inst *msg.Instance) error {
	if inst.Machine == nil || inst.Machine.Transport != msg.TransportLocal || !harnessIsArchivable(sess.Harness) {
		return nil
	}
	conversation, needed := conversationNeededBy(sess)
	if !needed {
		return nil
	}
	onDisk, err := conversationIsOnDisk(ctx, sess.Harness, conversation.harnessSessionID)
	if err != nil {
		return fmt.Errorf("ask whether conversation %s is on disk before starting %s: %w", conversation.harnessSessionID, sess.SessionID, err)
	}
	if onDisk {
		return nil
	}
	archive, waiting, err := s.Store.WaitingConversationArchive(sess.Harness, conversation.harnessSessionID)
	if err != nil {
		return err
	}
	if waiting {
		return s.restoreFromArchive(ctx, sess, archive)
	}
	return s.rebuildFromEventLog(ctx, sess, inst, conversation)
}

func (s *Service) restoreFromArchive(ctx context.Context, sess *store.Session, archive store.ConversationArchive) error {
	tarReader, closeArchive, err := openCheckedArchive(s.Cfg.ConversationArchiveDir, archive)
	if err != nil {
		return fmt.Errorf("conversation %s is not on disk, and its archive %s cannot be read: %w", archive.HarnessSessionID, archive.ID, err)
	}
	restoredFiles, restoreErr := restoreConversation(ctx, archive.Harness, archive.HarnessSessionID, tarReader)
	if err := errors.Join(restoreErr, closeArchive()); err != nil {
		return fmt.Errorf("conversation %s is not on disk, and restoring it from %s failed: %w", archive.HarnessSessionID, archive.ID, err)
	}
	if err := s.Store.MarkConversationArchiveRestored(archive.ID, sess.SessionID, time.Now()); err != nil {
		return err
	}
	log.Printf("[conversation-archive] %s: restored conversation %s from %s (%d files)", sess.SessionID, archive.HarnessSessionID, archive.ID, restoredFiles)
	return s.noteInConversation(sess.SessionID, fmt.Sprintf(
		"This conversation was archived on %s, so %s's copy of it was not on disk. It was restored from %s (%s) before resuming.",
		archive.ArchivedAt.Local().Format("2006-01-02"), harnessDisplayName(archive.Harness), archive.ID, fileCountText(restoredFiles)))
}

// eventHarnessSession is the one field rebuildFromEventLog reads of each
// stored event before passing it on whole.
type eventHarnessSession struct {
	HarnessSessionID string `json:"harness_session_id"`
}

func (s *Service) rebuildFromEventLog(ctx context.Context, sess *store.Session, inst *msg.Instance, conversation conversationToFind) error {
	if conversation.eventLogSessionID == "" {
		return fmt.Errorf("conversation %s is not on disk or in the archive, and no session's event log is known to hold it", conversation.harnessSessionID)
	}
	events := s.Harness.SessionEvents()
	turns, err := events.CountUserTurns(conversation.eventLogSessionID)
	if err != nil {
		return fmt.Errorf("count the turns of %s: %w", conversation.eventLogSessionID, err)
	}
	if turns == 0 {
		// A session that never had a turn has no conversation to lose: the
		// harness starts it fresh under its id, as it always has.
		return nil
	}
	stored, err := events.ListEventsSinceID(conversation.eventLogSessionID, 0)
	if err != nil {
		return fmt.Errorf("read the event log of %s: %w", conversation.eventLogSessionID, err)
	}
	var lines bytes.Buffer
	for _, event := range stored {
		var belongsTo eventHarnessSession
		if err := json.Unmarshal(event.Data, &belongsTo); err != nil {
			return fmt.Errorf("read event %d of %s: %w", event.RowID, conversation.eventLogSessionID, err)
		}
		// Events of another conversation the same bridge session once held
		// are not this conversation's. Events that name none (the user's
		// messages) are kept.
		if belongsTo.HarnessSessionID != "" && belongsTo.HarnessSessionID != conversation.harnessSessionID {
			continue
		}
		lines.Write(bytes.TrimSpace(event.Data))
		lines.WriteByte('\n')
	}
	workingDir, _ := harness.WorkingDirForSession(sess, inst)
	if workingDir == "" {
		return fmt.Errorf("conversation %s is not on disk or in the archive, and rebuilding it needs a working folder, which session %s has none of", conversation.harnessSessionID, sess.SessionID)
	}
	messages, err := rebuildConversation(ctx, sess.Harness, conversation.harnessSessionID, workingDir, &lines)
	if err != nil {
		return fmt.Errorf("conversation %s is not on disk or in the archive, and rebuilding it from the event log of %s failed: %w", conversation.harnessSessionID, conversation.eventLogSessionID, err)
	}
	log.Printf("[conversation-archive] %s: rebuilt conversation %s from the event log of %s (%d messages)", sess.SessionID, conversation.harnessSessionID, conversation.eventLogSessionID, messages)
	return s.noteInConversation(sess.SessionID, fmt.Sprintf(
		"%s's copy of this conversation was missing from disk and not in the archive, so it was rebuilt from this session's event log (%d messages) before resuming. Summaries from any earlier compaction, and notes %s added on its own, are not in the log, so they are gone.",
		harnessDisplayName(sess.Harness), messages, harnessDisplayName(sess.Harness)))
}

// fileCountText is "1 file" or "N files".
func fileCountText(count int) string {
	if count == 1 {
		return "1 file"
	}
	return fmt.Sprintf("%d files", count)
}

func harnessDisplayName(h msg.Harness) string {
	if h == msg.HarnessClaudeCode {
		return "Claude Code"
	}
	return string(h)
}

// noteInConversation puts a conversation_restored notice in the session's
// chat.
func (s *Service) noteInConversation(sessionID, message string) error {
	if _, err := s.Harness.BroadcastEvent(&msg.Event{
		Type:            msg.EventSystem,
		BridgeSessionID: sessionID,
		Timestamp:       time.Now().UTC(),
		System:          &msg.SystemEvent{Subtype: msg.SystemSubtypeConversationRestored, Message: message},
	}); err != nil {
		return fmt.Errorf("the conversation was put back, but telling the chat failed: %w", err)
	}
	return nil
}

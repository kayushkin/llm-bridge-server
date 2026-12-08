package conversationarchives

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/config"
	"github.com/kayushkin/llm-bridge-server/internal/harness"
	"github.com/kayushkin/llm-bridge-server/internal/sessionlog"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge-server/internal/store/storetest"
	"github.com/kayushkin/llm-bridge/msg"
)

// fakeWrapperScript stands in for the Claude Code wrapper's one-off modes. A
// conversation is a folder under $FAKE_HARNESS_HOME/conversations, and a file
// touched-during-export-<id> makes -remove-conversation report a change.
const fakeWrapperScript = `#!/bin/sh
set -eu
home="$FAKE_HARNESS_HOME"
case "$1" in
-conversation-status)
  if [ -d "$home/conversations/$2" ]; then saved=true; else saved=false; fi
  printf '{"harness_session_id":"%s","saved":%s}\n' "$2" "$saved" ;;
-archive-candidates)
  for dir in "$home"/conversations/*/; do
    [ -d "$dir" ] || continue
    printf '{"harness_session_id":"%s","working_dir":"/srv/project","newest_modification":"2026-10-01T00:00:00Z","total_bytes":10,"file_count":2}\n' "$(basename "$dir")"
  done ;;
-export-conversation)
  tar -cf - -C "$home/conversations/$2" . ;;
-remove-conversation)
  if [ -e "$home/touched-during-export-$2" ]; then
    printf '{"outcome":"changed_since_export","changed_files":["%s.jsonl"]}\n' "$2"
  else
    rm -rf "$home/conversations/$2"
    printf '{"outcome":"removed","removed_files":2}\n'
  fi ;;
-restore-conversation)
  mkdir -p "$home/conversations/$2"
  tar -xf - -C "$home/conversations/$2"
  printf '{"outcome":"restored","restored_files":%d}\n' "$(find "$home/conversations/$2" -type f | wc -l)" ;;
-rebuild-conversation)
  mkdir -p "$home/conversations/$2"
  cat > "$home/conversations/$2/rebuilt-from.ndjson"
  printf '%s' "$4" > "$home/conversations/$2/working-dir"
  printf '{"outcome":"rebuilt","messages":%d}\n' "$(wc -l < "$home/conversations/$2/rebuilt-from.ndjson")" ;;
*)
  echo "unknown mode $1" >&2
  exit 2 ;;
esac
`

type archiveTest struct {
	service     *Service
	bridge      *store.Store
	harnessHome string
	instance    *msg.Instance
}

func newArchiveTest(t *testing.T) *archiveTest {
	t.Helper()
	binaries := t.TempDir()
	wrapper := filepath.Join(binaries, msg.HarnessBinaryName(msg.HarnessClaudeCode))
	if err := os.WriteFile(wrapper, []byte(fakeWrapperScript), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binaries+string(os.PathListSeparator)+os.Getenv("PATH"))
	harnessHome := t.TempDir()
	t.Setenv("FAKE_HARNESS_HOME", harnessHome)

	database := storetest.NewDatabase(t)
	bridge := database.OpenStore()
	sessionLog := database.OpenSessionLog(false)
	singleCopy, err := sessionlog.OpenSingleCopy(context.Background(), bridge, sessionLog)
	if err != nil {
		t.Fatal(err)
	}
	manager := harness.NewManager(bridge, "", "", 0, nil)
	manager.SetSessionEventLog(sessionLog)
	manager.SetSessionEventStore(singleCopy)
	return &archiveTest{
		service: &Service{Dependencies: Dependencies{
			Cfg:     &config.Config{ConversationArchiveDir: t.TempDir()},
			Harness: manager,
			Store:   bridge,
		}},
		bridge:      bridge,
		harnessHome: harnessHome,
		instance:    &msg.Instance{ID: "inst-test", Machine: &msg.Machine{Transport: msg.TransportLocal}},
	}
}

func (test *archiveTest) writeConversation(t *testing.T, harnessSessionID string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(test.harnessHome, "conversations", harnessSessionID, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func (test *archiveTest) conversationFile(harnessSessionID, name string) (string, error) {
	content, err := os.ReadFile(filepath.Join(test.harnessHome, "conversations", harnessSessionID, name))
	return string(content), err
}

func (test *archiveTest) pass(t *testing.T) ArchivePassResult {
	t.Helper()
	result, err := test.service.runArchivePass(context.Background(), archivePassRequest{
		harness: msg.HarnessClaudeCode, untouchedSince: time.Now().Add(-30 * 24 * time.Hour),
		archivedAt: time.Now(), origin: store.ConversationArchiveOriginArchivePass,
	})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func (test *archiveTest) session(t *testing.T, sessionID, harnessSessionID string) *store.Session {
	t.Helper()
	sess := &store.Session{SessionID: sessionID, Harness: msg.HarnessClaudeCode, HarnessSessionID: harnessSessionID, WorkingDir: "/srv/project", State: string(msg.SessionIdle)}
	if err := test.bridge.CreateSession(sess); err != nil {
		t.Fatal(err)
	}
	return sess
}

// restoredNotices answers the text of every conversation_restored notice in
// the session's chat.
func (test *archiveTest) restoredNotices(t *testing.T, sessionID string) []string {
	t.Helper()
	stored, err := test.service.Harness.SessionEvents().ListEventsSinceID(sessionID, 0)
	if err != nil {
		t.Fatal(err)
	}
	var notices []string
	for _, event := range stored {
		var decoded msg.Event
		if err := json.Unmarshal(event.Data, &decoded); err != nil {
			t.Fatal(err)
		}
		if decoded.Type == msg.EventSystem && decoded.System != nil && decoded.System.Subtype == msg.SystemSubtypeConversationRestored {
			notices = append(notices, decoded.System.Message)
		}
	}
	return notices
}

func TestArchivedConversationIsRestoredBeforeResume(t *testing.T) {
	test := newArchiveTest(t)
	transcript := strings.Repeat(`{"type":"user","message":"hello"}`+"\n", 200)
	test.writeConversation(t, "conversation-1", map[string]string{
		"conversation-1.jsonl":           transcript,
		"tool-results/tool-result-1.txt": "a tool's whole output",
	})

	result := test.pass(t)
	if result.Candidates != 1 || result.Archived != 1 || len(result.Failures) != 0 {
		t.Fatalf("pass = %+v", result)
	}
	if result.ArchivedCompressedBytes >= result.ArchivedUncompressedBytes {
		t.Errorf("compressed %d bytes is not smaller than %d", result.ArchivedCompressedBytes, result.ArchivedUncompressedBytes)
	}
	if _, err := test.conversationFile("conversation-1", "conversation-1.jsonl"); !os.IsNotExist(err) {
		t.Fatalf("the transcript should be gone from the harness folder: %v", err)
	}
	archive, waiting, err := test.bridge.WaitingConversationArchive(msg.HarnessClaudeCode, "conversation-1")
	if err != nil || !waiting {
		t.Fatalf("waiting archive: waiting=%v err=%v", waiting, err)
	}
	if archive.FileCount != 2 || archive.WorkingDir != "/srv/project" {
		t.Errorf("archive = %+v", archive)
	}
	if _, err := os.Stat(filepath.Join(test.service.Cfg.ConversationArchiveDir, archive.ArchiveFileName)); err != nil {
		t.Fatal(err)
	}

	sess := test.session(t, "br_1", "conversation-1")
	if err := test.service.EnsureConversationOnDisk(context.Background(), sess, test.instance); err != nil {
		t.Fatal(err)
	}
	if restored, err := test.conversationFile("conversation-1", "conversation-1.jsonl"); err != nil || restored != transcript {
		t.Fatalf("restored transcript differs (err %v)", err)
	}
	if restored, err := test.conversationFile("conversation-1", "tool-results/tool-result-1.txt"); err != nil || restored != "a tool's whole output" {
		t.Fatalf("restored tool result = %q (err %v)", restored, err)
	}
	if _, waiting, err := test.bridge.WaitingConversationArchive(msg.HarnessClaudeCode, "conversation-1"); err != nil || waiting {
		t.Errorf("after restore: waiting=%v err=%v", waiting, err)
	}
	notices := test.restoredNotices(t, "br_1")
	if len(notices) != 1 || !strings.Contains(notices[0], archive.ID) || !strings.Contains(notices[0], "restored") {
		t.Errorf("notices = %q", notices)
	}

	// On disk now, so a second start changes nothing and says nothing.
	if err := test.service.EnsureConversationOnDisk(context.Background(), sess, test.instance); err != nil {
		t.Fatal(err)
	}
	if notices := test.restoredNotices(t, "br_1"); len(notices) != 1 {
		t.Errorf("a start with the conversation on disk added a notice: %q", notices)
	}
}

func TestConversationChangedDuringExportStaysOnDisk(t *testing.T) {
	test := newArchiveTest(t)
	test.writeConversation(t, "conversation-2", map[string]string{"conversation-2.jsonl": "{}\n"})
	if err := os.WriteFile(filepath.Join(test.harnessHome, "touched-during-export-conversation-2"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	result := test.pass(t)
	if result.Archived != 0 || result.ChangedSinceExport != 1 || len(result.Failures) != 0 {
		t.Fatalf("pass = %+v", result)
	}
	if _, err := test.conversationFile("conversation-2", "conversation-2.jsonl"); err != nil {
		t.Fatalf("the conversation should still be on disk: %v", err)
	}
	listed, err := test.bridge.ListConversationArchives(store.ConversationArchiveFilter{Limit: 10})
	if err != nil || len(listed) != 0 {
		t.Fatalf("archives = %+v (err %v)", listed, err)
	}
	left, err := os.ReadDir(test.service.Cfg.ConversationArchiveDir)
	if err != nil || len(left) != 0 {
		t.Fatalf("archive folder holds %v (err %v)", left, err)
	}
}

func TestConversationMissingWithNoArchiveIsRebuiltFromTheEventLog(t *testing.T) {
	test := newArchiveTest(t)
	sess := test.session(t, "br_3", "conversation-3")
	for _, event := range []*msg.Event{
		{Type: msg.EventUserMessage, BridgeSessionID: "br_3", TurnID: "turn-1", Result: &msg.ResultEvent{Text: "first request"}},
		{Type: msg.EventResult, BridgeSessionID: "br_3", TurnID: "turn-1", HarnessSessionID: "conversation-3", Result: &msg.ResultEvent{Text: "first answer"}},
		{Type: msg.EventResult, BridgeSessionID: "br_3", TurnID: "turn-0", HarnessSessionID: "another-conversation", Result: &msg.ResultEvent{Text: "not this one"}},
	} {
		if _, err := test.service.Harness.BroadcastEvent(event); err != nil {
			t.Fatal(err)
		}
	}

	if err := test.service.EnsureConversationOnDisk(context.Background(), sess, test.instance); err != nil {
		t.Fatal(err)
	}
	given, err := test.conversationFile("conversation-3", "rebuilt-from.ndjson")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(given, "first request") || !strings.Contains(given, "first answer") || strings.Contains(given, "not this one") {
		t.Errorf("the wrapper was given:\n%s", given)
	}
	if workingDir, err := test.conversationFile("conversation-3", "working-dir"); err != nil || workingDir != "/srv/project" {
		t.Errorf("working dir = %q (err %v)", workingDir, err)
	}
	notices := test.restoredNotices(t, "br_3")
	if len(notices) != 1 || !strings.Contains(notices[0], "rebuilt from this session's event log (") {
		t.Errorf("notices = %q", notices)
	}
}

func TestSessionWithNoTurnsStartsFresh(t *testing.T) {
	test := newArchiveTest(t)
	sess := test.session(t, "br_4", "conversation-4")
	if err := test.service.EnsureConversationOnDisk(context.Background(), sess, test.instance); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(test.harnessHome, "conversations", "conversation-4")); !os.IsNotExist(err) {
		t.Errorf("nothing should have been rebuilt: %v", err)
	}
	if notices := test.restoredNotices(t, "br_4"); len(notices) != 0 {
		t.Errorf("notices = %q", notices)
	}
}

package db

import (
	"context"
	"database/sql"
	"flag"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

// standaloneMultichatCopy names a .backup copy of a live multichat.db; the
// test that reads it is skipped without one.
var standaloneMultichatCopy = flag.String("standalone-multichat-copy", "", "a copy of a standalone multichat.db to import and compare")

// standaloneFixtureSchema is the live multichat.db's schema (sqlite3 .schema,
// 2026-11-29) for the tables the fixture fills, plus two left-behind ones.
const standaloneFixtureSchema = `
CREATE TABLE tags (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL UNIQUE, color TEXT NOT NULL DEFAULT '#f5d40c', created_at DATETIME DEFAULT CURRENT_TIMESTAMP);
CREATE TABLE contact_tags (contact_user_id TEXT NOT NULL, tag_id INTEGER NOT NULL, PRIMARY KEY (contact_user_id, tag_id));
CREATE TABLE conversation_tags (room_id TEXT NOT NULL, tag_id INTEGER NOT NULL, created_at DATETIME DEFAULT CURRENT_TIMESTAMP, PRIMARY KEY (room_id, tag_id));
CREATE TABLE matrix_sync_state (key TEXT PRIMARY KEY, value TEXT NOT NULL, updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP);
CREATE TABLE message_log (id INTEGER PRIMARY KEY AUTOINCREMENT, event_id TEXT UNIQUE, discord_message_id TEXT UNIQUE, source TEXT NOT NULL, room_id TEXT NOT NULL,
  room_name TEXT NOT NULL, platform TEXT NOT NULL, network_id TEXT NOT NULL, network_name TEXT NOT NULL, channel_id TEXT NOT NULL, channel_name TEXT NOT NULL,
  channel_external_url TEXT NOT NULL, sender_user_id TEXT NOT NULL, sender_display_name TEXT NOT NULL, message_type TEXT NOT NULL, body TEXT NOT NULL,
  format TEXT NOT NULL DEFAULT '', formatted_body TEXT NOT NULL DEFAULT '', media_url TEXT NOT NULL DEFAULT '', media_mimetype TEXT NOT NULL DEFAULT '',
  reply_to_event_id TEXT NOT NULL DEFAULT '', content_json TEXT NOT NULL, replaces_event_id TEXT NOT NULL DEFAULT '', sent_at DATETIME NOT NULL,
  logged_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP, redacted_at DATETIME, redaction_event_id TEXT NOT NULL DEFAULT '', redacted_by_user_id TEXT NOT NULL DEFAULT '');
CREATE TABLE discord_message_parts (event_id TEXT PRIMARY KEY, discord_message_id TEXT NOT NULL, discord_attachment_id TEXT NOT NULL, recorded_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP);
CREATE TABLE reaction_log (event_id TEXT PRIMARY KEY, target_event_id TEXT NOT NULL, room_id TEXT NOT NULL, platform TEXT NOT NULL, sender_user_id TEXT NOT NULL,
  sender_display_name TEXT NOT NULL, reaction_key TEXT NOT NULL, shortcode TEXT NOT NULL DEFAULT '', content_json TEXT NOT NULL, sent_at DATETIME NOT NULL,
  logged_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP, redacted_at DATETIME, redaction_event_id TEXT NOT NULL DEFAULT '', redacted_by_user_id TEXT NOT NULL DEFAULT '');
CREATE TABLE discord_custom_emoji (discord_emoji_id TEXT PRIMARY KEY, name TEXT NOT NULL, animated INTEGER NOT NULL, discord_server_id TEXT NOT NULL, discord_server_name TEXT NOT NULL, fetched_at DATETIME NOT NULL);
CREATE TABLE discord_custom_emoji_refreshes (discord_server_id TEXT PRIMARY KEY, discord_server_name TEXT NOT NULL, refreshed_at DATETIME NOT NULL);
CREATE TABLE emoji_favorites (emoji_key TEXT PRIMARY KEY, position INTEGER NOT NULL);
CREATE TABLE emoji_settings (id INTEGER PRIMARY KEY CHECK (id = 1), skin_tone TEXT NOT NULL DEFAULT '', quick_reaction_count INTEGER NOT NULL DEFAULT 5);
CREATE TABLE discord_nitro_checks (id INTEGER PRIMARY KEY AUTOINCREMENT, checked_at DATETIME NOT NULL, discord_user_id TEXT NOT NULL DEFAULT '', premium_type INTEGER, error TEXT NOT NULL DEFAULT '');
CREATE TABLE conversation_links (id INTEGER PRIMARY KEY AUTOINCREMENT, created_at DATETIME DEFAULT CURRENT_TIMESTAMP);
CREATE TABLE conversation_link_rooms (room_id TEXT PRIMARY KEY, link_id INTEGER NOT NULL, linked_at DATETIME DEFAULT CURRENT_TIMESTAMP);
CREATE TABLE auto_reactions (id INTEGER PRIMARY KEY AUTOINCREMENT, sender_user_id TEXT NOT NULL, room_id TEXT NOT NULL DEFAULT '', reaction_key TEXT NOT NULL,
  enabled INTEGER NOT NULL DEFAULT 1, reaction_count INTEGER NOT NULL DEFAULT 0, last_reacted_at INTEGER NOT NULL DEFAULT 0, last_error TEXT NOT NULL DEFAULT '',
  last_error_at INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL, UNIQUE (sender_user_id, room_id, reaction_key));
CREATE TABLE auto_reaction_claims (rule_id INTEGER NOT NULL, event_id TEXT NOT NULL, claimed_at INTEGER NOT NULL, reaction_event_id TEXT NOT NULL DEFAULT '', platform_error TEXT NOT NULL DEFAULT '', PRIMARY KEY (rule_id, event_id));
CREATE TABLE conversation_visibility (room_id TEXT PRIMARY KEY, visibility TEXT NOT NULL, updated_at DATETIME DEFAULT CURRENT_TIMESTAMP);
CREATE TABLE conversation_visibility_settings (id INTEGER PRIMARY KEY CHECK (id = 1), auto_hide_enabled INTEGER NOT NULL, auto_hide_member_count_threshold INTEGER NOT NULL);
CREATE TABLE awaiting_reply_settings (id INTEGER PRIMARY KEY CHECK (id = 1), tag_ids TEXT NOT NULL, max_group_member_count INTEGER NOT NULL, max_message_age_days INTEGER NOT NULL,
  clear_when_opened INTEGER NOT NULL, clear_when_replied INTEGER NOT NULL, updated_at DATETIME NOT NULL, count_every_known_person INTEGER NOT NULL DEFAULT 0,
  any_size_person_tags TEXT NOT NULL DEFAULT '[]', never_count_person_tags TEXT NOT NULL DEFAULT '[]');
CREATE TABLE awaiting_reply_room_clears (room_id TEXT PRIMARY KEY, cleared_through DATETIME NOT NULL, cleared_at DATETIME NOT NULL, reason TEXT NOT NULL);
CREATE TABLE contact_identity_links (contact_user_id TEXT PRIMARY KEY, principal_id TEXT NOT NULL, linked_by TEXT NOT NULL, reason TEXT NOT NULL DEFAULT '', linked_at INTEGER NOT NULL);
CREATE TABLE contact_link_refusals (first_contact_user_id TEXT NOT NULL, second_contact_user_id TEXT NOT NULL, refused_by TEXT NOT NULL, refused_at INTEGER NOT NULL, PRIMARY KEY (first_contact_user_id, second_contact_user_id));
CREATE TABLE contact_link_suggestions (id INTEGER PRIMARY KEY AUTOINCREMENT, contact_user_id TEXT NOT NULL, other_contact_user_id TEXT NOT NULL, reason TEXT NOT NULL,
  suggested_by TEXT NOT NULL, created_at INTEGER NOT NULL, status TEXT NOT NULL DEFAULT 'open', decided_by TEXT NOT NULL DEFAULT '', decided_at INTEGER NOT NULL DEFAULT 0);
CREATE TABLE contact_reviews (contact_user_id TEXT PRIMARY KEY, reviewed_by TEXT NOT NULL, reviewed_at INTEGER NOT NULL);
CREATE TABLE contact_review_claims (contact_user_id TEXT PRIMARY KEY, claimed_by TEXT NOT NULL, claimed_at INTEGER NOT NULL);
CREATE TABLE loads (id INTEGER PRIMARY KEY AUTOINCREMENT, reference_number TEXT UNIQUE NOT NULL);
CREATE TABLE users (id INTEGER PRIMARY KEY AUTOINCREMENT, username TEXT UNIQUE NOT NULL);
`

func writeStandaloneMultichat(t *testing.T, rows string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "multichat.db")
	database, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if _, err := database.Exec(standaloneFixtureSchema + rows); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestImportKeepsIDsTimesAndDeletedMessagesAndNumbersOnAfterTheHighest(t *testing.T) {
	path := writeStandaloneMultichat(t, `
INSERT INTO tags VALUES (3, 'family', '#00ff00', '2026-09-29 18:06:48');
INSERT INTO contact_tags VALUES ('@whatsapp_15550001:example.org', 3);
INSERT INTO matrix_sync_state VALUES ('next_batch', 's123_456', '2026-11-30 07:37:51'), ('message_log_started_at', '2026-09-28T17:15:17.945511378Z', '2026-09-28 17:15:17');
INSERT INTO message_log (id, event_id, source, room_id, room_name, platform, network_id, network_name, channel_id, channel_name, channel_external_url,
  sender_user_id, sender_display_name, message_type, body, content_json, sent_at, logged_at, redacted_at, redaction_event_id)
  VALUES (26563, '$deleted', 'matrix', '!room:example.org', 'Room', 'whatsapp', '', '', '', '', '', '@whatsapp_15550001:example.org', 'Sam', 'm.text',
  'the text that was deleted', '{}', '2026-11-30 07:28:50.167+00:00', '2026-11-30 07:28:50', '2026-11-30 08:00:00.5+00:00', '$redaction');
INSERT INTO message_log (id, discord_message_id, source, room_id, room_name, platform, network_id, network_name, channel_id, channel_name, channel_external_url,
  sender_user_id, sender_display_name, message_type, body, format, content_json, sent_at)
  VALUES (26570, '9001', 'discord-archive', '!general:example.org', 'general', 'discord', 's1', 'Server', 'c1', 'general', '', '@discord_1:example.org', 'Kim', '',
  'hello', 'discord-markdown', '{"reactions":[{"emoji":{"id":null,"name":"👍"},"count":2}]}', '2026-09-20 10:00:00+00:00');
INSERT INTO reaction_log VALUES ('$reaction', '$deleted', '!room:example.org', 'whatsapp', '@whatsapp_15550001:example.org', 'Sam', '🥛', '', '{}',
  '2026-11-30 07:33:51.791+00:00', '2026-11-30 07:33:52', NULL, '', '');
INSERT INTO discord_custom_emoji VALUES ('77', 'party', 1, 's1', 'Server', '2026-10-23 00:01:54.544899609+00:00');
INSERT INTO auto_reactions VALUES (2, '@discord_1:example.org', '', '🥛', 1, 300, 1790000000, '', 0, 1789000000, 1789000000);
INSERT INTO auto_reaction_claims VALUES (2, '$deleted', 1790000000, '$reaction', '');
INSERT INTO conversation_visibility_settings VALUES (1, 0, 30);
INSERT INTO awaiting_reply_settings VALUES (1, '[3]', 5, 30, 1, 0, '2026-11-07 22:57:37.390783824+00:00', 1, '[]', '["spam"]');
INSERT INTO contact_identity_links VALUES ('@whatsapp_15550001:example.org', 'principal_000002', 'operator', 'legacy', 1790000000);
INSERT INTO loads (id, reference_number) VALUES (1, 'LD-1');
INSERT INTO sqlite_sequence (name, seq) VALUES ('message_log', 26600);`)
	database, _ := openTestDatabase(t)
	counts, err := ImportStandaloneDatabase(context.Background(), database, path)
	if err != nil {
		t.Fatal(err)
	}
	if counts.Copied["message_log"] != 2 || counts.Copied["contact_identity_links"] != 1 || counts.LeftBehind["loads"] != 1 {
		t.Fatalf("counts = %+v", counts)
	}
	if counts.NumberingContinuesAfter["message_log"] != 26600 || counts.NumberingContinuesAfter["tags"] != 3 {
		t.Fatalf("numbering = %+v", counts.NumberingContinuesAfter)
	}
	deleted, err := GetLoggedMessage(database, 26563)
	if err != nil {
		t.Fatal(err)
	}
	if deleted.Ref != "message_026563" || deleted.Body != "the text that was deleted" || deleted.RedactedAt == nil ||
		!deleted.RedactedAt.Equal(time.Date(2026, 11, 30, 8, 0, 0, 500_000_000, time.UTC)) ||
		!deleted.SentAt.Equal(time.Date(2026, 11, 30, 7, 28, 50, 167_000_000, time.UTC)) {
		t.Fatalf("deleted message = %+v", deleted)
	}
	page, err := ListLoggedMessages(database, MessageLogFilter{Limit: 10})
	if err != nil || len(page) != 2 {
		t.Fatalf("list = %d rows, %v", len(page), err)
	}
	reactions, err := MessageLogReactions(database, page, OwnSenders{})
	if err != nil || len(reactions["$deleted"]) != 1 || reactions["$deleted"][0].Key != "🥛" || len(reactions[ArchiveReactionsKey("9001")]) != 1 {
		t.Fatalf("reactions = %+v, %v", reactions, err)
	}
	started, err := RecordedMessageLogStartedAt(database)
	if err != nil || !started.Equal(time.Date(2026, 9, 28, 17, 15, 17, 945511378, time.UTC)) {
		t.Fatalf("log start = %v, %v", started, err)
	}
	if token, err := SyncNextBatch(database); err != nil || token != "s123_456" {
		t.Fatalf("next batch = %q, %v", token, err)
	}
	emoji, err := DiscordCustomEmojiByID(database, "77")
	if err != nil || !emoji.Animated {
		t.Fatalf("emoji = %+v, %v", emoji, err)
	}
	rules, err := EnabledAutoReactionsFor(database, "@discord_1:example.org", "!any:example.org")
	if err != nil || len(rules) != 1 || rules[0].ReactionCount != 300 || rules[0].CreatedAt != 1789000000 {
		t.Fatalf("rules = %+v, %v", rules, err)
	}
	settings, err := ReadAwaitingReplySettings(database)
	if err != nil || !settings.ClearWhenOpened || settings.ClearWhenReplied || !settings.CountEveryKnownPerson || len(settings.NeverCountPersonTags) != 1 {
		t.Fatalf("awaiting reply settings = %+v, %v", settings, err)
	}
	visibility, err := ReadConversationVisibilitySettings(database)
	if err != nil || visibility.AutoHideEnabled || visibility.AutoHideMemberCountThreshold != 30 {
		t.Fatalf("visibility settings = %+v, %v", visibility, err)
	}
	// A new message numbers on after the highest id SQLite ever handed out.
	if err := LogMessage(database, LoggedMessage{EventID: "$new", Source: MessageLogSourceMatrix, RoomID: "!room:example.org", ContentJSON: "{}", SentAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	newest, err := ListLoggedMessages(database, MessageLogFilter{RoomID: "!room:example.org", Limit: 1})
	if err != nil || len(newest) != 1 || newest[0].ID != 26601 {
		t.Fatalf("the next message = %+v, %v", newest, err)
	}
	if id, err := CreateTag(database, "work", "#000000"); err != nil || id != 4 {
		t.Fatalf("the next tag = %d, %v", id, err)
	}
	if _, err := ImportStandaloneDatabase(context.Background(), database, path); err == nil || !strings.Contains(err.Error(), "already holds") {
		t.Fatalf("a second import = %v, want a refusal", err)
	}
}

func TestImportRefusesRowsItWouldLoseAndTablesItDoesNotKnow(t *testing.T) {
	database, _ := openTestDatabase(t)
	withUser := writeStandaloneMultichat(t, `INSERT INTO users (id, username) VALUES (1, 'someone');`)
	if _, err := ImportStandaloneDatabase(context.Background(), database, withUser); err == nil || !strings.Contains(err.Error(), "users holds 1 rows") {
		t.Fatalf("import with a user = %v, want a refusal", err)
	}
	withUnknownTable := writeStandaloneMultichat(t, `CREATE TABLE something_new (x TEXT);`)
	if _, err := ImportStandaloneDatabase(context.Background(), database, withUnknownTable); err == nil || !strings.Contains(err.Error(), "something_new") {
		t.Fatalf("import with an unknown table = %v, want a refusal", err)
	}
	badTime := writeStandaloneMultichat(t, `INSERT INTO discord_custom_emoji_refreshes VALUES ('s1', 'Server', 'yesterday');`)
	if _, err := ImportStandaloneDatabase(context.Background(), database, badTime); err == nil || !strings.Contains(err.Error(), "yesterday") {
		t.Fatalf("import with a bad time = %v, want a refusal", err)
	}
	var held int
	if err := database.QueryRow(`SELECT COUNT(*) FROM discord_custom_emoji_refreshes`).Scan(&held); err != nil || held != 0 {
		t.Fatalf("after refused imports %d rows, %v", held, err)
	}
}

// TestImportOfAStandaloneCopy imports a copy of a live multichat.db and
// compares every table's row count and the message log's first and last
// rows. Run with -standalone-multichat-copy <file>.
func TestImportOfAStandaloneCopy(t *testing.T) {
	if *standaloneMultichatCopy == "" {
		t.Skip("no -standalone-multichat-copy")
	}
	database, _ := openTestDatabase(t)
	started := time.Now()
	counts, err := ImportStandaloneDatabase(context.Background(), database, *standaloneMultichatCopy)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("imported in %s: copied %v; left behind %v; numbering %v", time.Since(started).Round(time.Millisecond), counts.Copied, counts.LeftBehind, counts.NumberingContinuesAfter)
	source, err := sql.Open("sqlite", "file:"+*standaloneMultichatCopy+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	for _, table := range standaloneTables {
		var inFile, inModule int64
		if err := source.QueryRow(`SELECT COUNT(*) FROM ` + table.name).Scan(&inFile); err != nil {
			t.Fatal(err)
		}
		if err := database.QueryRow(`SELECT COUNT(*) FROM ` + table.name).Scan(&inModule); err != nil {
			t.Fatal(err)
		}
		if inFile != inModule {
			t.Errorf("%s: %d rows in the file, %d in the module", table.name, inFile, inModule)
		}
	}
	for _, query := range []string{
		`SELECT count(*), count(redacted_at), count(DISTINCT room_id), sum(length(body)) FROM message_log`,
		`SELECT count(*), count(redacted_at), sum(length(reaction_key)) FROM reaction_log`,
	} {
		var fileCounts, moduleCounts [4]sql.NullInt64
		fileTargets := []any{&fileCounts[0], &fileCounts[1], &fileCounts[2]}
		moduleTargets := []any{&moduleCounts[0], &moduleCounts[1], &moduleCounts[2]}
		if strings.Count(query, ",") == 3 {
			fileTargets = append(fileTargets, &fileCounts[3])
			moduleTargets = append(moduleTargets, &moduleCounts[3])
		}
		if err := source.QueryRow(query).Scan(fileTargets...); err != nil {
			t.Fatal(err)
		}
		// SQLite's length() counts characters, as Postgres's does.
		if err := database.QueryRow(query).Scan(moduleTargets...); err != nil {
			t.Fatal(err)
		}
		if fileCounts != moduleCounts {
			t.Errorf("%s: file %v, module %v", query, fileCounts, moduleCounts)
		}
	}
}

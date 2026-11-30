package googlemessagesweb

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

// standaloneSchema is gmessages-web-bridge.db's schema (its schema.sql).
const standaloneSchema = `
CREATE TABLE conversations (conversation_id TEXT PRIMARY KEY, name TEXT NOT NULL, room_id TEXT NOT NULL DEFAULT '', created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL);
CREATE TABLE puppets (user_id TEXT PRIMARY KEY, conversation_id TEXT NOT NULL, sender_label TEXT NOT NULL, display_name TEXT NOT NULL DEFAULT '', registered INTEGER NOT NULL DEFAULT 0, UNIQUE (conversation_id, sender_label));
CREATE TABLE room_members (room_id TEXT NOT NULL, user_id TEXT NOT NULL, PRIMARY KEY (room_id, user_id));
CREATE TABLE messages (message_id TEXT PRIMARY KEY, conversation_id TEXT NOT NULL, event_id TEXT NOT NULL, outgoing INTEGER NOT NULL, sender_user_id TEXT NOT NULL, timestamp_ms INTEGER NOT NULL, created_at INTEGER NOT NULL);
CREATE TABLE outbox (outbox_id INTEGER PRIMARY KEY AUTOINCREMENT, room_id TEXT NOT NULL, conversation_id TEXT NOT NULL, matrix_event_id TEXT NOT NULL UNIQUE, body TEXT NOT NULL,
  state TEXT NOT NULL, error TEXT NOT NULL DEFAULT '', message_id TEXT NOT NULL DEFAULT '', created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL);
CREATE TABLE appservice_transactions (transaction_id TEXT PRIMARY KEY, received_at INTEGER NOT NULL);`

func TestImportKeepsEveryRoomAndNumbersTheOutboxOn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gmessages-web-bridge.db")
	source, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := source.Exec(standaloneSchema + `
INSERT INTO conversations VALUES ('c1', 'Kim', '!kim:example.org', 1, 2);
INSERT INTO puppets VALUES ('@gmessagesweb_abc:example.org', 'c1', 'Kim', 'Kim', 1);
INSERT INTO room_members VALUES ('!kim:example.org', '@gmessagesweb_abc:example.org');
INSERT INTO messages VALUES ('page-1', 'c1', '$e1', 0, '@gmessagesweb_abc:example.org', 1790000000000, 3);
INSERT INTO outbox VALUES (7, '!kim:example.org', 'c1', '$r7', 'on my way', 'sent', '', 'page-2', 4, 5);
INSERT INTO appservice_transactions VALUES ('t1', 6);
DELETE FROM outbox WHERE outbox_id > 7;
UPDATE sqlite_sequence SET seq = 9 WHERE name = 'outbox';`); err != nil {
		t.Fatal(err)
	}
	source.Close()
	store := newTestStore(t)
	counts, err := ImportStandaloneDatabase(context.Background(), store.database, path)
	if err != nil {
		t.Fatal(err)
	}
	if counts.Copied["messages"] != 1 || counts.Copied["outbox"] != 1 || counts.LastOutboxID != 9 {
		t.Fatalf("counts = %+v", counts)
	}
	conversation, found, err := store.ConversationByRoom("!kim:example.org")
	if err != nil || !found || conversation.ConversationID != "c1" {
		t.Fatalf("conversation = %+v, %v, %v", conversation, found, err)
	}
	puppet, found, err := store.PuppetFor("c1", "Kim")
	if err != nil || !found || !puppet.Registered {
		t.Fatalf("puppet = %+v, %v, %v", puppet, found, err)
	}
	if known, err := store.KnownMessageIDs([]string{"page-1", "page-9"}); err != nil || !known["page-1"] || known["page-9"] {
		t.Fatalf("known = %v, %v", known, err)
	}
	if err := store.EnqueueOutbox("!kim:example.org", "c1", "$r8", "next"); err != nil {
		t.Fatal(err)
	}
	items, err := store.ClaimQueuedOutbox()
	if err != nil || len(items) != 1 || items[0].OutboxID != 10 {
		t.Fatalf("the next outbox item = %+v, %v", items, err)
	}
	if again, err := store.ClaimQueuedOutbox(); err != nil || len(again) != 0 {
		t.Fatalf("a second claim = %+v, %v", again, err)
	}
	if fresh, err := store.FirstTimeForTransaction("t1"); err != nil || fresh {
		t.Fatalf("an imported transaction = new %v, %v", fresh, err)
	}
	if _, err := ImportStandaloneDatabase(context.Background(), store.database, path); err == nil || !strings.Contains(err.Error(), "already holds") {
		t.Fatalf("a second import = %v", err)
	}
}

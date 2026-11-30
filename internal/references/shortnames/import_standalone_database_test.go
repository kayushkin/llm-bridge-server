package shortnames

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kayushkin/llm-bridge-server/postgresstorage/postgrestest"

	_ "modernc.org/sqlite"
)

// standaloneSchema is the standalone short-name-store's schema.sql.
const standaloneSchema = `
CREATE TABLE namespaces (name TEXT PRIMARY KEY, description TEXT NOT NULL DEFAULT '', reserved_segments TEXT NOT NULL DEFAULT '[]', created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL);
CREATE TABLE short_names (seq INTEGER PRIMARY KEY AUTOINCREMENT, id TEXT NOT NULL UNIQUE, namespace TEXT NOT NULL REFERENCES namespaces(name), path TEXT NOT NULL,
  first_segment TEXT NOT NULL, entity_type TEXT NOT NULL, entity_id TEXT NOT NULL, created_by TEXT NOT NULL, reason TEXT NOT NULL, created_at INTEGER NOT NULL,
  superseded_at INTEGER NOT NULL DEFAULT 0, superseded_by TEXT NOT NULL DEFAULT '', UNIQUE (namespace, path));`

func writeStandaloneFile(t *testing.T, rows string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "short-name-store.db")
	database, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if _, err := database.Exec(standaloneSchema + rows); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestImportKeepsEveryIDAndNumbersOnAfterTheHighest(t *testing.T) {
	path := writeStandaloneFile(t, `
INSERT INTO namespaces VALUES ('messages', 'chats', '["contacts","search"]', 10, 11);
INSERT INTO short_names VALUES (1, 'short_name_000001', 'messages', 'kim', 'kim', 'multichat_room', '!a:example.org', 'operator', 'first', 20, 30, 'short_name_000004');
INSERT INTO short_names VALUES (4, 'short_name_000004', 'messages', 'kimberly', 'kimberly', 'multichat_room', '!a:example.org', 'operator', 'renamed', 30, 0, '');
INSERT INTO short_names VALUES (5, 'short_name_000005', 'messages', 'social/general', 'social', 'multichat_room', '!b:example.org', 'multichat-short-namer', 'a channel', 40, 0, '');`)
	module, err := Module()
	if err != nil {
		t.Fatal(err)
	}
	store := New(postgrestest.NewDatabase(t, module).Open(module))
	counts, err := ImportStandaloneDatabase(context.Background(), store.db, path)
	if err != nil {
		t.Fatal(err)
	}
	if counts.Namespaces != 1 || counts.ShortNames != 3 || counts.LastSequence != 5 {
		t.Fatalf("counts = %+v", counts)
	}
	resolution, err := store.Resolve("messages", "kim")
	if err != nil || resolution.ShortName.ID != "short_name_000001" || resolution.Current.ID != "short_name_000004" || resolution.ShortName.SupersededBy != "short_name_000004" {
		t.Fatalf("Resolve(kim) = %+v, %v", resolution, err)
	}
	namespace, err := store.GetNamespace("messages")
	if err != nil || strings.Join(namespace.ReservedSegments, ",") != "contacts,search" || namespace.CreatedAt != 10 {
		t.Fatalf("namespace = %+v, %v", namespace, err)
	}
	created, isNew, err := store.CreateShortName(room("bea", "!c:example.org"))
	if err != nil || !isNew || created.ID != "short_name_000006" {
		t.Fatalf("the next name = %+v, new=%v, %v", created, isNew, err)
	}
	if _, err := ImportStandaloneDatabase(context.Background(), store.db, path); err == nil || !strings.Contains(err.Error(), "already holds") {
		t.Fatalf("a second import = %v, want a refusal", err)
	}
}

func TestImportRefusesAnIDItsNumberDoesNotMake(t *testing.T) {
	path := writeStandaloneFile(t, `
INSERT INTO namespaces VALUES ('messages', '', '[]', 10, 10);
INSERT INTO short_names VALUES (2, 'short_name_000009', 'messages', 'kim', 'kim', 'multichat_room', '!a:example.org', 'operator', 'x', 20, 0, '');`)
	module, err := Module()
	if err != nil {
		t.Fatal(err)
	}
	store := New(postgrestest.NewDatabase(t, module).Open(module))
	if _, err := ImportStandaloneDatabase(context.Background(), store.db, path); err == nil || !strings.Contains(err.Error(), "the id its seq 2 makes") {
		t.Fatalf("import = %v, want a refusal naming the id", err)
	}
	if counts, err := store.Counts(); err != nil || counts.Namespaces != 0 {
		t.Fatalf("after a refused import: %+v, %v", counts, err)
	}
}

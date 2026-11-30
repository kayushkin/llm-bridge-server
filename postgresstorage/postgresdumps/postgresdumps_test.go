package postgresdumps

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kayushkin/llm-bridge-server/postgresstorage/postgrestest"
)

func requirePostgresTools(t *testing.T) {
	t.Helper()
	for _, tool := range []string{"pg_dump", "pg_dumpall", "pg_restore"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not installed", tool)
		}
	}
}

// A database with two schemas, as two modules would leave it, and rows in
// each.
func databaseWithRows(t *testing.T) *postgrestest.Database {
	t.Helper()
	database := postgrestest.NewDatabase(t)
	administrator := database.OpenAsAdministrator()
	for _, statement := range []string{
		`CREATE SCHEMA notes_for_dump`,
		`CREATE TABLE notes_for_dump.items (id text PRIMARY KEY, body text NOT NULL)`,
		`INSERT INTO notes_for_dump.items SELECT 'item-' || n, 'body ' || n FROM generate_series(1, 25) n`,
		`CREATE SCHEMA log_for_dump`,
		`CREATE TABLE log_for_dump.events (id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, data json NOT NULL)`,
		`INSERT INTO log_for_dump.events (data) SELECT json_build_object('n', n) FROM generate_series(1, 40) n`,
	} {
		if _, err := administrator.Exec(statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	return database
}

func TestADumpRestoresWithEveryRowCount(t *testing.T) {
	requirePostgresTools(t)
	database := databaseWithRows(t)
	var log bytes.Buffer
	settings := Settings{PostgresURL: database.URL(), Directory: t.TempDir(), Keep: 2, Log: &log}
	ctx := context.Background()

	dump, err := Dump(ctx, settings)
	if err != nil {
		t.Fatalf("dump: %v\n%s", err, log.String())
	}
	encoded, err := os.ReadFile(filepath.Join(dump, manifestFileName))
	if err != nil {
		t.Fatal(err)
	}
	var manifest Manifest
	if err := json.Unmarshal(encoded, &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.RowCounts["notes_for_dump.items"] != 25 || manifest.RowCounts["log_for_dump.events"] != 40 {
		t.Fatalf("manifest counts %v", manifest.RowCounts)
	}
	if _, err := os.Stat(filepath.Join(dump, rolesFileName)); err != nil {
		t.Errorf("the dump holds no roles: %v", err)
	}

	result, err := RestoreCheck(ctx, settings, nil)
	if err != nil {
		t.Fatalf("restore check: %v (%v)\n%s", err, result.Mismatches, log.String())
	}
	if result.TablesCompared != 2 {
		t.Errorf("compared %d tables, want 2", result.TablesCompared)
	}

	left, err := RestoreCheck(ctx, settings, []string{"log_for_dump"})
	if err != nil || left.TablesCompared != 1 {
		t.Fatalf("restore check leaving a schema out: %v, %d tables", err, left.TablesCompared)
	}
}

// A restore whose counts differ from the dump's snapshot is a failure, and the
// scratch database goes either way.
func TestARestoreThatDiffersFromItsManifestFails(t *testing.T) {
	requirePostgresTools(t)
	database := databaseWithRows(t)
	settings := Settings{PostgresURL: database.URL(), Directory: t.TempDir(), Keep: 1}
	ctx := context.Background()
	dump, err := Dump(ctx, settings)
	if err != nil {
		t.Fatal(err)
	}
	manifestPath := filepath.Join(dump, manifestFileName)
	encoded, _ := os.ReadFile(manifestPath)
	var manifest Manifest
	if err := json.Unmarshal(encoded, &manifest); err != nil {
		t.Fatal(err)
	}
	manifest.RowCounts["notes_for_dump.items"] = 26
	manifest.RowCounts["notes_for_dump.gone"] = 3
	encoded, _ = json.Marshal(manifest)
	if err := os.WriteFile(manifestPath, encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	result, err := RestoreCheck(ctx, settings, nil)
	if err == nil || len(result.Mismatches) != 2 {
		t.Fatalf("a restore differing from its manifest passed: %v %v", err, result.Mismatches)
	}
	joined := strings.Join(result.Mismatches, "\n")
	if !strings.Contains(joined, "notes_for_dump.items: 26 rows in the dump's snapshot, 25 restored") || !strings.Contains(joined, "missing from the restore") {
		t.Errorf("mismatches %q", joined)
	}
	connection, _ := parseConnection(database.URL())
	var scratchLeft int
	if err := database.OpenAsAdministrator().QueryRow(`SELECT count(*) FROM pg_database WHERE datname = $1`, connection.database+"_restore_check").Scan(&scratchLeft); err != nil {
		t.Fatal(err)
	}
	if scratchLeft != 0 {
		t.Error("the scratch database was left behind")
	}
}

// Only Keep finished dumps stay, and a folder that never finished goes; a
// folder whose name is not a dump's is left alone.
func TestDumpKeepsTheNewestAndClearsUnfinishedOnes(t *testing.T) {
	directory := t.TempDir()
	for _, name := range []string{"20260101T000000Z", "20260102T000000Z", "20260103T000000Z", "20260101T120000Z" + partialSuffix, "notes"} {
		if err := os.Mkdir(filepath.Join(directory, name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := prune(Settings{Directory: directory, Keep: 2}, "20260103T000000Z"); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(directory)
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	if strings.Join(names, ",") != "20260102T000000Z,20260103T000000Z,notes" {
		t.Fatalf("left %v", names)
	}
}

func TestTheURLsPasswordStaysOffTheCommandLine(t *testing.T) {
	connection, err := parseConnection("postgres://bridge:secret-password@127.0.0.1:5432/bridge?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(connection.withoutPassword, "secret-password") || connection.password != "secret-password" || connection.database != "bridge" {
		t.Fatalf("%+v", connection)
	}
	if _, err := parseConnection("postgres:///?host=/run/postgresql"); err == nil {
		t.Error("a URL naming no database was taken")
	}
}

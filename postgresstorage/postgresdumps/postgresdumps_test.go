package postgresdumps

import (
	"bytes"
	"context"
	"encoding/json"
	"net/url"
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
	settings := Settings{Directory: directory, Keep: 2}
	if _, err := settings.removeUnfinishedAndMeasureLast(); err != nil {
		t.Fatal(err)
	}
	if err := prune(settings); err != nil {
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

// A table that forces row-level security, as the connected-records stores'
// do, dumped by a login that is not a superuser: without BYPASSRLS the dump
// stops before it starts and says what to grant; with it, every row is
// counted and restored.
func TestADumpOfRowSecuredTablesNeedsALoginThatBypassesIt(t *testing.T) {
	requirePostgresTools(t)
	database := databaseWithRows(t)
	administrator := database.OpenAsAdministrator()
	suffix := strings.ToLower(strings.ReplaceAll(t.Name(), "Test", ""))[:12]
	owner, login := "dump_owner_"+suffix, "dump_login_"+suffix
	for _, statement := range []string{
		`CREATE ROLE ` + owner,
		`CREATE ROLE ` + login + ` LOGIN PASSWORD 'made-up-dump-password' CREATEDB`,
		`CREATE SCHEMA owned_records AUTHORIZATION ` + owner,
		`CREATE TABLE owned_records.things (id int PRIMARY KEY, owner_principal_id text NOT NULL)`,
		`INSERT INTO owned_records.things SELECT n, 'principal_000001' FROM generate_series(1, 7) n`,
		`ALTER TABLE owned_records.things OWNER TO ` + owner,
		`ALTER TABLE owned_records.things ENABLE ROW LEVEL SECURITY`,
		`ALTER TABLE owned_records.things FORCE ROW LEVEL SECURITY`,
		`CREATE POLICY one_owner ON owned_records.things USING (owner_principal_id = current_setting('owned_records.owner', true))`,
		`GRANT USAGE ON SCHEMA owned_records, notes_for_dump, log_for_dump TO ` + login,
		`GRANT SELECT ON ALL TABLES IN SCHEMA owned_records, notes_for_dump, log_for_dump TO ` + login,
		`GRANT SELECT ON ALL SEQUENCES IN SCHEMA log_for_dump TO ` + login,
	} {
		if _, err := administrator.Exec(statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	t.Cleanup(func() {
		for _, statement := range []string{`DROP SCHEMA owned_records CASCADE`, `DROP OWNED BY ` + login, `DROP ROLE ` + login, `DROP ROLE ` + owner} {
			_, _ = administrator.Exec(statement)
		}
	})
	parsed, err := url.Parse(database.URL())
	if err != nil {
		t.Fatal(err)
	}
	parsed.User = url.UserPassword(login, "made-up-dump-password")
	loginURL := parsed.String()
	var log bytes.Buffer
	settings := Settings{PostgresURL: loginURL, Directory: t.TempDir(), Keep: 2, Log: &log}

	_, err = Dump(context.Background(), settings)
	if err == nil || !strings.Contains(err.Error(), "BYPASSRLS") || !strings.Contains(err.Error(), "owned_records.things") {
		t.Fatalf("a dump by a login that cannot read past row security: want an error naming BYPASSRLS and the table, got %v\n%s", err, log.String())
	}

	if _, err := administrator.Exec(`ALTER ROLE ` + login + ` BYPASSRLS`); err != nil {
		t.Fatal(err)
	}
	if left, _ := os.ReadDir(settings.Directory); len(left) != 0 {
		t.Errorf("the refused dump left %v behind", left)
	}
	dump, err := Dump(context.Background(), settings)
	if err != nil {
		t.Fatalf("dump with BYPASSRLS: %v\n%s", err, log.String())
	}
	encoded, err := os.ReadFile(filepath.Join(dump, manifestFileName))
	if err != nil {
		t.Fatal(err)
	}
	var manifest Manifest
	if err := json.Unmarshal(encoded, &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.RowCounts["owned_records.things"] != 7 {
		t.Errorf("the manifest counts %d rows of the row-secured table, want 7", manifest.RowCounts["owned_records.things"])
	}
	if _, err := RestoreCheck(context.Background(), settings, nil); err == nil || !strings.Contains(err.Error(), "GRANT pg_read_all_settings") {
		t.Fatalf("a restore check by a login that cannot find Postgres's disk: want an error naming the grant, got %v", err)
	}
	if _, err := administrator.Exec(`GRANT pg_read_all_settings TO ` + login); err != nil {
		t.Fatal(err)
	}
	result, err := RestoreCheck(context.Background(), settings, nil)
	if err != nil {
		t.Fatalf("restore check with BYPASSRLS: %v (%v)\n%s", err, result.Mismatches, log.String())
	}
}

// Package postgresdumps dumps the server's whole Postgres database with
// pg_dump, keeps the newest few, and proves the newest one restores.
//
// Each dump is a folder named by the time it was taken, holding:
//
//   - database/, pg_dump's directory format of every schema in the database;
//   - roles.sql, every role with no password (pg_dumpall --roles-only
//     --no-role-passwords), since each module's schema is owned by a role of
//     its own and a fresh cluster has none of them;
//   - manifest.json, the row count of every table, counted inside the very
//     snapshot pg_dump read (pg_export_snapshot), so a restore of this dump
//     must give exactly these counts.
//
// A dump is written into a folder ending in .partial and renamed only once
// pg_dump, pg_dumpall and the manifest have all finished, so a dump that
// failed half way is never taken for the newest. A dump that fails removes its
// own folder, and one the server died under is removed when the next starts.
//
// RestoreCheck restores the newest dump into a scratch database on the same
// server, counts every table again and compares, then drops the scratch
// database whatever happened. It needs the login to have CREATEDB, and free
// space for a second copy of the schemas it restores.
//
// Neither takes the last of a disk: each refuses to start without room for what
// it will write beside MinimumFreeBytes, and stops when the disk falls below
// that while it runs (disk_room.go). To find Postgres's disk the restore
// check's login must hold pg_read_all_settings, or be a superuser.
//
// The restore check's login should also hold pg_signal_autovacuum_worker,
// to end the autovacuum workers that hold a fresh scratch database.
//
// Both need the login to read past row-level security (BYPASSRLS, or a
// superuser) once any table has it: the connected-records stores force it
// by owner, so pg_dump refuses such a table and a count reads 0, and the
// restored tables, owned by the login, force it on the login too. Both check
// this first and stop, naming the tables, rather than dump or count less.
package postgresdumps

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/kayushkin/llm-bridge-server/internal/childprocessenv"
)

// dumpNameLayout names each dump's folder; names sort in time order.
const dumpNameLayout = "20060102T150405Z"

// partialSuffix marks a dump still being written, or one that failed.
const partialSuffix = ".partial"

// manifestFileName, rolesFileName and databaseFolderName are the parts of a dump.
const (
	manifestFileName   = "manifest.json"
	rolesFileName      = "roles.sql"
	databaseFolderName = "database"
)

// Manifest is what a dump says about itself.
type Manifest struct {
	Database string    `json:"database"`
	TakenAt  time.Time `json:"taken_at"`
	// RowCounts is every table's row count in the dump's snapshot, keyed
	// "schema.table".
	RowCounts map[string]int64 `json:"row_counts"`
}

// Settings are where dumps go and how many are kept.
type Settings struct {
	// PostgresURL is the database to dump, as the server reaches it.
	PostgresURL string
	// Directory holds one folder per dump.
	Directory string
	// Keep is how many finished dumps to keep, at least 1.
	Keep int
	// MinimumFreeBytes must stay free on the disk a dump or a restore check
	// writes to.
	MinimumFreeBytes int64
	// Log receives one line per step.
	Log io.Writer

	// These stand in for the disk, the clock and Postgres's answer in tests.
	// Left empty they are diskFreeBytes, diskWatchInterval and
	// postgresDataFolder.
	measureFreeBytes func(folder string) (int64, error)
	watchInterval    time.Duration
	dataFolder       string
}

func (settings Settings) check() error {
	if settings.PostgresURL == "" {
		return errors.New("no Postgres URL")
	}
	if settings.Directory == "" {
		return errors.New("no dumps folder is set")
	}
	if !filepath.IsAbs(settings.Directory) {
		return fmt.Errorf("the dumps folder %q is not an absolute path", settings.Directory)
	}
	if settings.Keep < 1 {
		return fmt.Errorf("keep is %d; at least one dump must be kept", settings.Keep)
	}
	if settings.MinimumFreeBytes < 0 {
		return fmt.Errorf("the space to keep free is %d bytes, below 0", settings.MinimumFreeBytes)
	}
	return nil
}

func (settings Settings) logf(format string, arguments ...any) {
	if settings.Log != nil {
		fmt.Fprintf(settings.Log, format+"\n", arguments...)
	}
}

// Dump takes a new dump and removes the oldest beyond Keep. It answers the
// folder of the new dump.
func Dump(ctx context.Context, settings Settings) (folder string, dumpError error) {
	if err := settings.check(); err != nil {
		return "", err
	}
	connection, err := parseConnection(settings.PostgresURL)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(settings.Directory, 0o700); err != nil {
		return "", fmt.Errorf("making the dumps folder: %w", err)
	}
	lastDumpBytes, err := settings.removeUnfinishedAndMeasureLast()
	if err != nil {
		return "", err
	}
	if err := settings.requireRoom(settings.Directory, lastDumpBytes); err != nil {
		return "", err
	}
	takenAt := time.Now().UTC()
	name := takenAt.Format(dumpNameLayout)
	partial := filepath.Join(settings.Directory, name+partialSuffix)
	if err := os.Mkdir(partial, 0o700); err != nil {
		return "", fmt.Errorf("making the dump's folder: %w", err)
	}
	// Renamed when the dump finishes, so this finds a folder only after a
	// failure.
	defer func() {
		if err := os.RemoveAll(partial); err != nil {
			dumpError = errors.Join(dumpError, fmt.Errorf("removing the unfinished dump: %w", err))
		}
	}()

	database, err := sql.Open("pgx", settings.PostgresURL)
	if err != nil {
		return "", fmt.Errorf("the Postgres URL: %w", err)
	}
	defer database.Close()
	// One connection holds the snapshot open while pg_dump reads it.
	snapshotConnection, err := database.Conn(ctx)
	if err != nil {
		return "", fmt.Errorf("reaching Postgres: %w", err)
	}
	defer snapshotConnection.Close()
	transaction, err := snapshotConnection.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return "", fmt.Errorf("starting the snapshot: %w", err)
	}
	defer transaction.Rollback()
	var snapshot string
	if err := transaction.QueryRowContext(ctx, `SELECT pg_export_snapshot()`).Scan(&snapshot); err != nil {
		return "", fmt.Errorf("exporting the snapshot: %w", err)
	}
	if err := requireReadingPastRowSecurity(ctx, transaction); err != nil {
		return "", err
	}
	// Off, a count row-level security would narrow fails instead of
	// answering fewer rows.
	if _, err := transaction.ExecContext(ctx, `SET LOCAL row_security = off`); err != nil {
		return "", fmt.Errorf("switching row security off for the counts: %w", err)
	}
	settings.logf("counting the rows of every table in snapshot %s", snapshot)
	counts, err := countRows(ctx, transaction, nil)
	if err != nil {
		return "", err
	}
	settings.logf("%d tables counted; pg_dump reads the same snapshot", len(counts))
	if err := settings.whileThereIsRoom(ctx, settings.Directory, func(ctx context.Context) error {
		return run(ctx, connection, settings.Log, "pg_dump", "--format=directory", "--jobs=2", "--snapshot="+snapshot,
			"--file="+filepath.Join(partial, databaseFolderName), "--dbname="+connection.withoutPassword)
	}); err != nil {
		return "", err
	}
	if err := transaction.Commit(); err != nil {
		return "", fmt.Errorf("ending the snapshot: %w", err)
	}
	if err := run(ctx, connection, settings.Log, "pg_dumpall", "--roles-only", "--no-role-passwords",
		"--file="+filepath.Join(partial, rolesFileName), "--dbname="+connection.withoutPassword); err != nil {
		return "", err
	}
	manifest := Manifest{Database: connection.database, TakenAt: takenAt, RowCounts: counts}
	encoded, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(partial, manifestFileName), encoded, 0o600); err != nil {
		return "", fmt.Errorf("writing the manifest: %w", err)
	}
	finished := filepath.Join(settings.Directory, name)
	if err := os.Rename(partial, finished); err != nil {
		return "", fmt.Errorf("marking the dump finished: %w", err)
	}
	settings.logf("dump finished: %s", finished)
	if err := prune(settings); err != nil {
		return finished, err
	}
	return finished, nil
}

// removeUnfinishedAndMeasureLast removes the folders of dumps that never
// finished, which only a server that died mid-dump leaves, and answers the
// size of the newest finished dump: about what the next will take. It is 0
// when there is none.
func (settings Settings) removeUnfinishedAndMeasureLast() (int64, error) {
	finished, partials, err := listDumps(settings.Directory)
	if err != nil {
		return 0, err
	}
	for _, name := range partials {
		settings.logf("removing a dump that never finished: %s", name+partialSuffix)
		if err := os.RemoveAll(filepath.Join(settings.Directory, name+partialSuffix)); err != nil {
			return 0, fmt.Errorf("removing %s: %w", name+partialSuffix, err)
		}
	}
	if len(finished) == 0 {
		return 0, nil
	}
	return folderBytes(filepath.Join(settings.Directory, finished[len(finished)-1]))
}

// prune removes the finished dumps beyond Keep, oldest first.
func prune(settings Settings) error {
	finished, _, err := listDumps(settings.Directory)
	if err != nil {
		return err
	}
	for len(finished) > settings.Keep {
		oldest := finished[0]
		finished = finished[1:]
		settings.logf("removing the oldest dump beyond %d: %s", settings.Keep, oldest)
		if err := os.RemoveAll(filepath.Join(settings.Directory, oldest)); err != nil {
			return fmt.Errorf("removing %s: %w", oldest, err)
		}
	}
	return nil
}

// listDumps names the finished dumps and the partial ones, each oldest first.
// A folder whose name is not a dump's is left alone.
func listDumps(directory string) (finished, partials []string, err error) {
	entries, err := os.ReadDir(directory)
	if err != nil {
		return nil, nil, fmt.Errorf("reading the dumps folder: %w", err)
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		base, isPartial := strings.CutSuffix(name, partialSuffix)
		if _, err := time.Parse(dumpNameLayout, base); err != nil {
			continue
		}
		if isPartial {
			partials = append(partials, base)
		} else {
			finished = append(finished, base)
		}
	}
	sort.Strings(finished)
	sort.Strings(partials)
	return finished, partials, nil
}

// RestoreCheckResult says what a restore check found.
type RestoreCheckResult struct {
	Dump string
	// TablesCompared is how many tables were counted in the restore.
	TablesCompared int
	// Mismatches names each table whose count differs from the manifest's,
	// or that the restore lacks.
	Mismatches []string
	// SchemasLeftOut are the schemas the check did not restore.
	SchemasLeftOut []string
}

// RestoreCheck restores the newest finished dump into a scratch database
// (the database's name with _restore_check after it), leaving out the schemas
// in excludeSchemas, and compares every table's row count with the manifest.
// The scratch database is dropped at the end, and one left by an earlier
// check is dropped first. A mismatch is an error.
func RestoreCheck(ctx context.Context, settings Settings, excludeSchemas []string) (result RestoreCheckResult, checkError error) {
	if err := settings.check(); err != nil {
		return result, err
	}
	finished, _, err := listDumps(settings.Directory)
	if err != nil {
		return result, err
	}
	if len(finished) == 0 {
		return result, fmt.Errorf("no finished dump in %s", settings.Directory)
	}
	newest := filepath.Join(settings.Directory, finished[len(finished)-1])
	result.Dump = newest
	result.SchemasLeftOut = excludeSchemas
	encoded, err := os.ReadFile(filepath.Join(newest, manifestFileName))
	if err != nil {
		return result, fmt.Errorf("reading the manifest of %s: %w", newest, err)
	}
	var manifest Manifest
	if err := json.Unmarshal(encoded, &manifest); err != nil {
		return result, fmt.Errorf("the manifest of %s: %w", newest, err)
	}
	connection, err := parseConnection(settings.PostgresURL)
	if err != nil {
		return result, err
	}
	scratchName := connection.database + "_restore_check"
	scratch, err := connection.forDatabase(scratchName)
	if err != nil {
		return result, err
	}

	administrator, err := sql.Open("pgx", settings.PostgresURL)
	if err != nil {
		return result, fmt.Errorf("the Postgres URL: %w", err)
	}
	defer administrator.Close()
	if err := requireReadingPastRowSecurity(ctx, administrator); err != nil {
		return result, err
	}
	quotedScratch := pgx.Identifier{scratchName}.Sanitize()
	if err := dropScratchDatabase(ctx, administrator, quotedScratch); err != nil {
		return result, fmt.Errorf("dropping the scratch database an earlier check left: %w", err)
	}
	dataFolder := settings.dataFolder
	if dataFolder == "" {
		if dataFolder, err = postgresDataFolder(ctx, administrator); err != nil {
			return result, err
		}
	}
	if dataFolder == "" {
		settings.logf("room: Postgres's data is not on this machine, so its disk is not checked")
	} else {
		needed, err := restoredSchemasBytes(ctx, administrator, excludeSchemas)
		if err != nil {
			return result, err
		}
		if err := settings.requireRoom(dataFolder, needed); err != nil {
			return result, err
		}
	}
	if _, err := administrator.ExecContext(ctx, `CREATE DATABASE `+quotedScratch); err != nil {
		return result, fmt.Errorf("creating the scratch database %s (the login needs CREATEDB): %w", scratchName, err)
	}
	settings.logf("restoring %s into %s", newest, scratchName)
	defer func() {
		// A fresh context: the check's own may be what ended.
		dropContext, cancel := context.WithTimeout(context.Background(), scratchDropPatience+time.Minute)
		defer cancel()
		if dropError := dropScratchDatabase(dropContext, administrator, quotedScratch); dropError != nil {
			settings.logf("ERROR: the scratch database %s was not dropped: %v", scratchName, dropError)
			// A scratch database left behind holds a second copy of the
			// database; the check must not read as passed.
			checkError = errors.Join(checkError, fmt.Errorf("the scratch database %s was not dropped: %w", scratchName, dropError))
		} else {
			settings.logf("scratch database %s dropped", scratchName)
		}
	}()

	arguments := []string{"--no-owner", "--no-privileges", "--exit-on-error", "--jobs=2", "--dbname=" + scratch.withoutPassword}
	for _, schema := range excludeSchemas {
		arguments = append(arguments, "--exclude-schema="+schema)
	}
	arguments = append(arguments, filepath.Join(newest, databaseFolderName))
	restore := func(ctx context.Context) error {
		return run(ctx, connection, settings.Log, "pg_restore", arguments...)
	}
	if dataFolder == "" {
		err = restore(ctx)
	} else {
		err = settings.whileThereIsRoom(ctx, dataFolder, restore)
	}
	if err != nil {
		return result, err
	}

	restored, err := sql.Open("pgx", scratch.full)
	if err != nil {
		return result, err
	}
	defer restored.Close()
	excluded := map[string]bool{}
	for _, schema := range excludeSchemas {
		excluded[schema] = true
	}
	restoredCounts, err := countRows(ctx, restored, excluded)
	if err != nil {
		return result, fmt.Errorf("counting the restore: %w", err)
	}
	tables := make([]string, 0, len(manifest.RowCounts))
	for table := range manifest.RowCounts {
		schema, _, _ := strings.Cut(table, ".")
		if !excluded[schema] {
			tables = append(tables, table)
		}
	}
	sort.Strings(tables)
	for _, table := range tables {
		want := manifest.RowCounts[table]
		got, present := restoredCounts[table]
		result.TablesCompared++
		switch {
		case !present:
			result.Mismatches = append(result.Mismatches, fmt.Sprintf("%s: in the dump with %d rows, missing from the restore", table, want))
		case got != want:
			result.Mismatches = append(result.Mismatches, fmt.Sprintf("%s: %d rows in the dump's snapshot, %d restored", table, want, got))
		}
	}
	if len(result.Mismatches) > 0 {
		return result, fmt.Errorf("the restore of %s differs from its manifest in %d tables", newest, len(result.Mismatches))
	}
	settings.logf("restore check passed: %d tables, every count the same", result.TablesCompared)
	return result, nil
}

// scratchDropPatience is how long dropScratchDatabase keeps trying. Right
// after a restore, autovacuum workers analyze the new tables, and a login
// that is not a superuser may end them only when it holds
// pg_signal_autovacuum_worker (Postgres 18), so without that DROP DATABASE …
// WITH (FORCE) fails until they finish (measured on a 5.6 GB restore: two
// workers, still running 20 minutes on).
const scratchDropPatience = 15 * time.Minute

// dropScratchDatabase drops the scratch database, trying again every few
// seconds while something it may not end still holds it.
func dropScratchDatabase(ctx context.Context, administrator *sql.DB, quotedScratch string) error {
	deadline := time.Now().Add(scratchDropPatience)
	for {
		_, err := administrator.ExecContext(ctx, `DROP DATABASE IF EXISTS `+quotedScratch+` WITH (FORCE)`)
		if err == nil || time.Now().After(deadline) {
			return err
		}
		select {
		case <-ctx.Done():
			return errors.Join(err, ctx.Err())
		case <-time.After(5 * time.Second):
		}
	}
}

// requireReadingPastRowSecurity fails when a table has row-level security and
// the login can neither bypass it nor is a superuser, naming the login and a
// few of the tables.
func requireReadingPastRowSecurity(ctx context.Context, database querier) error {
	var login string
	var bypasses bool
	if err := database.QueryRowContext(ctx, `SELECT rolname, rolsuper OR rolbypassrls FROM pg_roles WHERE rolname = current_user`).Scan(&login, &bypasses); err != nil {
		return fmt.Errorf("reading whether the login bypasses row-level security: %w", err)
	}
	if bypasses {
		return nil
	}
	rows, err := database.QueryContext(ctx, `
		SELECT n.nspname || '.' || c.relname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE c.relrowsecurity AND c.relkind IN ('r', 'p') ORDER BY 1`)
	if err != nil {
		return fmt.Errorf("listing the tables with row-level security: %w", err)
	}
	defer rows.Close()
	var tables []string
	for rows.Next() {
		var table string
		if err := rows.Scan(&table); err != nil {
			return err
		}
		tables = append(tables, table)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(tables) == 0 {
		return nil
	}
	shown := tables
	if len(shown) > 5 {
		shown = shown[:5]
	}
	return fmt.Errorf("the login %s cannot read past row-level security, which %d tables have (%s…): pg_dump would refuse them and their counts would read 0; a superuser grants it with ALTER ROLE %s BYPASSRLS",
		login, len(tables), strings.Join(shown, ", "), pgx.Identifier{login}.Sanitize())
}

// querier is a transaction or a database.
type querier interface {
	QueryContext(ctx context.Context, query string, arguments ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, arguments ...any) *sql.Row
}

// countRows counts every ordinary or partitioned table outside the system
// schemas and the excluded ones, keyed "schema.table".
func countRows(ctx context.Context, database querier, excluded map[string]bool) (map[string]int64, error) {
	rows, err := database.QueryContext(ctx, `
		SELECT n.nspname, c.relname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE c.relkind IN ('r', 'p') AND NOT c.relispartition
		  AND n.nspname NOT IN ('pg_catalog', 'information_schema') AND n.nspname NOT LIKE 'pg_toast%' AND n.nspname NOT LIKE 'pg_temp%'
		ORDER BY 1, 2`)
	if err != nil {
		return nil, fmt.Errorf("listing the tables: %w", err)
	}
	var tables [][2]string
	for rows.Next() {
		var schema, table string
		if err := rows.Scan(&schema, &table); err != nil {
			rows.Close()
			return nil, err
		}
		if !excluded[schema] {
			tables = append(tables, [2]string{schema, table})
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	counts := make(map[string]int64, len(tables))
	for _, table := range tables {
		var count int64
		if err := database.QueryRowContext(ctx, `SELECT count(*) FROM `+pgx.Identifier{table[0], table[1]}.Sanitize()).Scan(&count); err != nil {
			return nil, fmt.Errorf("counting %s.%s: %w", table[0], table[1], err)
		}
		counts[table[0]+"."+table[1]] = count
	}
	return counts, nil
}

// connection is the Postgres URL split for the command-line tools: the URL
// with its password taken out, which goes on the command line where any
// process of the user can read it, and the password, which goes in the
// tools' environment instead.
type connection struct {
	full            string
	withoutPassword string
	password        string
	database        string
}

func parseConnection(postgresURL string) (connection, error) {
	parsed, err := url.Parse(postgresURL)
	if err != nil || (parsed.Scheme != "postgres" && parsed.Scheme != "postgresql") {
		return connection{}, errors.New("the Postgres URL is not a postgres:// URL")
	}
	database := strings.TrimPrefix(parsed.Path, "/")
	if database == "" {
		return connection{}, errors.New("the Postgres URL names no database")
	}
	result := connection{full: postgresURL, database: database}
	if parsed.User != nil {
		result.password, _ = parsed.User.Password()
		parsed.User = url.User(parsed.User.Username())
	}
	result.withoutPassword = parsed.String()
	return result, nil
}

// forDatabase is the same connection to another database.
func (c connection) forDatabase(database string) (connection, error) {
	parsed, err := url.Parse(c.full)
	if err != nil {
		return connection{}, err
	}
	parsed.Path = "/" + database
	return parseConnection(parsed.String())
}

// toolEndPatience is how long a tool asked to end may take.
const toolEndPatience = 30 * time.Second

// run runs one Postgres tool, with the password in PGPASSWORD, its output
// going to the log. A failure names the tool and its exit.
func run(ctx context.Context, connection connection, log io.Writer, tool string, arguments ...string) error {
	command := exec.CommandContext(ctx, tool, arguments...)
	// Asked to end rather than killed, a tool cancels its queries and stops the
	// workers it started; one that does not within toolEndPatience is killed.
	command.Cancel = func() error { return command.Process.Signal(syscall.SIGTERM) }
	command.WaitDelay = toolEndPatience
	// pg_dump and pg_restore need none of the server's secrets; the password
	// they need goes in PGPASSWORD below.
	command.Env = childprocessenv.EnvironmentWithoutServerSecrets()
	if connection.password != "" {
		command.Env = append(command.Env, "PGPASSWORD="+connection.password)
	}
	if log == nil {
		log = io.Discard
	}
	command.Stdout = log
	command.Stderr = log
	if err := command.Run(); err != nil {
		return fmt.Errorf("%s failed: %w", tool, err)
	}
	return nil
}

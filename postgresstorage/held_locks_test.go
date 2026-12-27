package postgresstorage_test

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/kayushkin/llm-bridge-server/postgresstorage"
	"github.com/kayushkin/llm-bridge-server/postgresstorage/postgrestest"
)

// A server that is killed mid-query leaves the query running in Postgres, with
// its lock, unless Postgres looks for the client.
func TestAQueryEndsSoonAfterTheServerThatAskedForItHasGone(t *testing.T) {
	ctx := context.Background()
	database := postgrestest.NewDatabase(t, notesModule)
	connection, err := database.Open(notesModule).Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()

	var backend uint32
	if err := connection.Raw(func(driverConnection any) error {
		// Hijacked, the socket is the test's alone. The driver would send a
		// cancel when its socket breaks, which a killed server cannot.
		wire, err := driverConnection.(*stdlib.Conn).Conn().PgConn().Hijack()
		if err != nil {
			return err
		}
		defer wire.Conn.Close()
		backend = wire.PID
		wire.Frontend.Send(&pgproto3.Query{String: "SELECT count(*), pg_sleep(120) FROM notes"})
		if err := wire.Frontend.Flush(); err != nil {
			return err
		}
		waitForBackend(t, database.OpenAsAdministrator(), backend, true, 10*time.Second)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	waitForBackend(t, database.OpenAsAdministrator(), backend, false, 20*time.Second)
}

// waitForBackend waits until the backend runs its query, or no longer exists.
func waitForBackend(t *testing.T, administrator *sql.DB, backend uint32, running bool, limit time.Duration) {
	t.Helper()
	for deadline := time.Now().Add(limit); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		var found bool
		if err := administrator.QueryRow("SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE pid = $1 AND state = 'active')", int64(backend)).Scan(&found); err != nil {
			t.Fatal(err)
		}
		if found == running {
			return
		}
	}
	t.Fatalf("after %s the backend's query running is still not %v", limit, running)
}

func readingNotes(t *testing.T, db *sql.DB) *sql.Tx {
	t.Helper()
	reader, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reader.Rollback() })
	var rows int
	if err := reader.QueryRow("SELECT count(*) FROM notes").Scan(&rows); err != nil {
		t.Fatal(err)
	}
	return reader
}

func notesModuleBeforeItsSecondMigration() postgresstorage.Module {
	earlier := notesModule
	earlier.Migrations = notesModule.Migrations[:1]
	return earlier
}

func TestAMigrationWaitingForALongReadLetsOtherQueriesThrough(t *testing.T) {
	ctx := context.Background()
	database := postgrestest.NewDatabase(t, notesModuleBeforeItsSecondMigration())
	longRead := readingNotes(t, database.Open(notesModule))

	migrated := make(chan error, 1)
	go func() {
		_, err := postgresstorage.Migrate(ctx, database.Open(notesModule), notesModule)
		migrated <- err
	}()

	// The migration waits for the long read. Queries that come meanwhile are
	// answered, each held up by one try at most.
	others := database.Open(notesModule)
	for ended := time.Now().Add(6 * time.Second); time.Now().Before(ended); time.Sleep(200 * time.Millisecond) {
		answeredWithin, cancel := context.WithTimeout(ctx, 5*time.Second)
		var rows int
		err := others.QueryRowContext(answeredWithin, "SELECT count(*) FROM notes").Scan(&rows)
		cancel()
		if err != nil {
			t.Fatalf("a query behind the waiting migration was not answered: %v", err)
		}
	}
	select {
	case err := <-migrated:
		t.Fatalf("the migration ended (%v) while the table was still being read", err)
	default:
	}

	if err := longRead.Rollback(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-migrated:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the migration did not run once the long read ended")
	}
	if _, err := others.ExecContext(ctx, "INSERT INTO notes (title, body) VALUES ('a', 'b')"); err != nil {
		t.Fatalf("the migrated table does not take a row: %v", err)
	}
}

func TestAMigrationGivesUpOnALockThatIsNeverReleased(t *testing.T) {
	postgresstorage.SetMigrationLockPatience(t, time.Second)
	database := postgrestest.NewDatabase(t, notesModuleBeforeItsSecondMigration())
	readingNotes(t, database.Open(notesModule))

	report, err := postgresstorage.Migrate(context.Background(), database.Open(notesModule), notesModule)
	if err == nil {
		t.Fatal("the migration ran while the table was being read")
	}
	if !strings.Contains(err.Error(), "add_body") || !strings.Contains(err.Error(), "held the lock") {
		t.Errorf("the error does not say which migration waited, and for what: %v", err)
	}
	if len(report.Applied) != 0 {
		t.Errorf("reported as applied: %v", report.Applied)
	}
}

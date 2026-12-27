package postgresdumps

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func scratchDatabaseLeft(t *testing.T, databaseURL string, count func(string) int) bool {
	t.Helper()
	connection, err := parseConnection(databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	return count(connection.database+"_restore_check") != 0
}

// A dump expected to leave too little room writes nothing: the newest dump's
// size is what the next is expected to take.
func TestADumpWithoutRoomDoesNotStart(t *testing.T) {
	requirePostgresTools(t)
	database := databaseWithRows(t)
	settings := Settings{PostgresURL: database.URL(), Directory: t.TempDir(), Keep: 2, MinimumFreeBytes: 1000}
	last := filepath.Join(settings.Directory, "20260101T000000Z")
	if err := os.MkdirAll(filepath.Join(last, databaseFolderName), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(last, databaseFolderName, "toc.dat"), make([]byte, 5000), 0o600); err != nil {
		t.Fatal(err)
	}
	settings.measureFreeBytes = func(folder string) (int64, error) {
		if folder != settings.Directory {
			t.Errorf("measured %s, want the dumps folder", folder)
		}
		return 5999, nil
	}
	_, err := Dump(context.Background(), settings)
	var shortage *NotEnoughDiskRoomError
	if !errors.As(err, &shortage) || shortage.NeededBytes != 5000 || !strings.HasPrefix(err.Error(), "not started: ") {
		t.Fatalf("a dump of 5,000 bytes with 5,999 free and 1,000 to keep: %v", err)
	}
	finished, partials, err := listDumps(settings.Directory)
	if err != nil || len(finished) != 1 || len(partials) != 0 {
		t.Fatalf("left %v and unfinished %v (%v), want the earlier dump alone", finished, partials, err)
	}

	settings.measureFreeBytes = func(string) (int64, error) { return 6000, nil }
	if _, err := Dump(context.Background(), settings); err != nil {
		t.Fatalf("a dump with exactly the room it needs: %v", err)
	}
}

// Work whose disk runs short is ended, and says so rather than how it died.
func TestWorkStopsWhenItsDiskRunsShort(t *testing.T) {
	free := make(chan int64, 2)
	free <- 2000
	free <- 999
	settings := Settings{MinimumFreeBytes: 1000, watchInterval: time.Millisecond,
		measureFreeBytes: func(string) (int64, error) { return <-free, nil }}
	err := settings.whileThereIsRoom(context.Background(), "/dumps", func(ctx context.Context) error {
		<-ctx.Done()
		return errors.New("signal: terminated")
	})
	var shortage *NotEnoughDiskRoomError
	if !errors.As(err, &shortage) || shortage.FreeBytes != 999 || !strings.HasPrefix(err.Error(), "stopped: ") {
		t.Fatalf("got %v, want the shortage", err)
	}

	// The work's own failure, with room to spare, is answered as it is.
	settings.measureFreeBytes = func(string) (int64, error) { return 2000, nil }
	broken := errors.New("pg_dump failed")
	if err := settings.whileThereIsRoom(context.Background(), "/dumps", func(context.Context) error { return broken }); err != broken {
		t.Fatalf("got %v, want the work's own error", err)
	}
}

// A dump stopped part way leaves nothing behind.
func TestADumpStoppedForRoomRemovesWhatItWrote(t *testing.T) {
	requirePostgresTools(t)
	database := databaseWithRows(t)
	settings := Settings{PostgresURL: database.URL(), Directory: t.TempDir(), Keep: 2, MinimumFreeBytes: 1000, watchInterval: time.Microsecond}
	looks := 0
	settings.measureFreeBytes = func(string) (int64, error) {
		// Room at the look before the dump, none once it runs.
		if looks++; looks == 1 {
			return 2000, nil
		}
		return 0, nil
	}
	_, err := Dump(context.Background(), settings)
	var shortage *NotEnoughDiskRoomError
	if !errors.As(err, &shortage) {
		t.Fatalf("got %v, want the shortage", err)
	}
	if left, _ := os.ReadDir(settings.Directory); len(left) != 0 {
		t.Fatalf("the stopped dump left %v", left)
	}
}

// A restore check without room makes no scratch database, and one that runs
// short drops the one it made.
func TestARestoreCheckLeavesRoomForTheLiveDatabase(t *testing.T) {
	requirePostgresTools(t)
	database := databaseWithRows(t)
	administrator := database.OpenAsAdministrator()
	countDatabases := func(name string) int {
		var count int
		if err := administrator.QueryRow(`SELECT count(*) FROM pg_database WHERE datname = $1`, name).Scan(&count); err != nil {
			t.Fatal(err)
		}
		return count
	}
	var log bytes.Buffer
	settings := Settings{PostgresURL: database.URL(), Directory: t.TempDir(), Keep: 1, Log: &log}
	if _, err := Dump(context.Background(), settings); err != nil {
		t.Fatal(err)
	}

	settings.dataFolder, settings.MinimumFreeBytes = "/data/of/postgres", 1000
	settings.measureFreeBytes = func(folder string) (int64, error) {
		if folder != "/data/of/postgres" {
			t.Errorf("measured %s, want Postgres's data folder", folder)
		}
		return 1001, nil
	}
	_, err := RestoreCheck(context.Background(), settings, nil)
	var shortage *NotEnoughDiskRoomError
	if !errors.As(err, &shortage) || shortage.NeededBytes < 8192 {
		t.Fatalf("a restore of two tables with 1 byte to spare: %v", err)
	}
	needed := shortage.NeededBytes
	if _, err := RestoreCheck(context.Background(), settings, []string{"log_for_dump"}); !errors.As(err, &shortage) || shortage.NeededBytes >= needed {
		t.Errorf("leaving a schema out needs %d bytes, want less than %d (%v)", shortage.NeededBytes, needed, err)
	}
	if scratchDatabaseLeft(t, database.URL(), countDatabases) {
		t.Error("a check that did not start left a scratch database")
	}

	settings.watchInterval = time.Microsecond
	looks := 0
	settings.measureFreeBytes = func(string) (int64, error) {
		if looks++; looks == 1 {
			return 1 << 40, nil
		}
		return 0, nil
	}
	if _, err := RestoreCheck(context.Background(), settings, nil); !errors.As(err, &shortage) || !strings.HasPrefix(shortage.Error(), "stopped: ") {
		t.Fatalf("a restore whose disk ran short: %v", err)
	}
	if scratchDatabaseLeft(t, database.URL(), countDatabases) {
		t.Error("the stopped check left its scratch database")
	}
}

func TestDiskFreeBytesMeasuresTheDisk(t *testing.T) {
	free, err := diskFreeBytes(t.TempDir())
	if err != nil || free <= 0 {
		t.Fatalf("%d bytes free, %v", free, err)
	}
	if _, err := diskFreeBytes(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Error("a folder that is not there was measured")
	}
}

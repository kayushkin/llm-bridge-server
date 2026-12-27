package postgresdumps

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// A dump and a restore check each write gigabytes, on a disk the live database
// usually shares. Postgres refuses every write once that disk is full, and can
// crash, so neither may take the last of it: each looks for room before it
// starts, and watches the disk while its tool runs. What it needs is only an
// estimate, and other programs write to the disk too, so the look before is
// for a clear refusal and the watch is what keeps the disk from filling.

// diskWatchInterval is how often the disk is looked at while a tool runs.
const diskWatchInterval = 2 * time.Second

// NotEnoughDiskRoomError is a dump or a restore check that did not start, or
// was stopped, to keep MinimumFreeBytes free on a disk.
type NotEnoughDiskRoomError struct {
	// Folder is on the disk that ran short.
	Folder string
	// FreeBytes was free there; NeededBytes is what the work was expected to
	// write, 0 for work stopped part way.
	FreeBytes, NeededBytes int64
	// MinimumFreeBytes is what must stay free.
	MinimumFreeBytes int64
}

func (shortage *NotEnoughDiskRoomError) Error() string {
	if shortage.NeededBytes > 0 {
		return fmt.Sprintf("not started: the disk of %s has %s free, this needs about %s, and %s must stay free",
			shortage.Folder, gigabytes(shortage.FreeBytes), gigabytes(shortage.NeededBytes), gigabytes(shortage.MinimumFreeBytes))
	}
	return fmt.Sprintf("stopped: the disk of %s is down to %s free, and %s must stay free",
		shortage.Folder, gigabytes(shortage.FreeBytes), gigabytes(shortage.MinimumFreeBytes))
}

func gigabytes(bytes int64) string { return fmt.Sprintf("%.1f GB", float64(bytes)/1e9) }

// diskFreeBytes is what a program without root's reserve may still write on
// the disk that holds folder.
func diskFreeBytes(folder string) (int64, error) {
	var filesystem syscall.Statfs_t
	if err := syscall.Statfs(folder, &filesystem); err != nil {
		return 0, fmt.Errorf("measuring the free space of %s: %w", folder, err)
	}
	return int64(uint64(filesystem.Bavail) * uint64(filesystem.Bsize)), nil
}

func (settings Settings) freeBytesOf(folder string) (int64, error) {
	if settings.measureFreeBytes != nil {
		return settings.measureFreeBytes(folder)
	}
	return diskFreeBytes(folder)
}

// requireRoom fails with NotEnoughDiskRoomError when writing neededBytes on
// folder's disk would leave less than MinimumFreeBytes.
func (settings Settings) requireRoom(folder string, neededBytes int64) error {
	free, err := settings.freeBytesOf(folder)
	if err != nil {
		return err
	}
	settings.logf("room: %s free on the disk of %s, about %s needed, %s must stay free",
		gigabytes(free), folder, gigabytes(neededBytes), gigabytes(settings.MinimumFreeBytes))
	if free-neededBytes < settings.MinimumFreeBytes {
		// A need of 0 would read as work stopped part way.
		return &NotEnoughDiskRoomError{Folder: folder, FreeBytes: free, NeededBytes: max(neededBytes, 1), MinimumFreeBytes: settings.MinimumFreeBytes}
	}
	return nil
}

// whileThereIsRoom runs work under a context that ends when folder's disk falls
// below MinimumFreeBytes, and answers the shortage in place of the error the
// ended work gives.
func (settings Settings) whileThereIsRoom(ctx context.Context, folder string, work func(context.Context) error) error {
	watched, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	interval := settings.watchInterval
	if interval == 0 {
		interval = diskWatchInterval
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-watched.Done():
				return
			case <-ticker.C:
				free, err := settings.freeBytesOf(folder)
				if err != nil {
					stop(err)
					return
				}
				if free < settings.MinimumFreeBytes {
					stop(&NotEnoughDiskRoomError{Folder: folder, FreeBytes: free, MinimumFreeBytes: settings.MinimumFreeBytes})
					return
				}
			}
		}
	}()
	err := work(watched)
	if err != nil && ctx.Err() == nil && watched.Err() != nil {
		return context.Cause(watched)
	}
	return err
}

// folderBytes is the size of every file under folder.
func folderBytes(folder string) (int64, error) {
	var total int64
	err := filepath.WalkDir(folder, func(_ string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		total += info.Size()
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("measuring %s: %w", folder, err)
	}
	return total, nil
}

// restoredSchemasBytes is what the live database's tables and indexes take
// outside the excluded schemas: about what restoring the rest writes.
func restoredSchemasBytes(ctx context.Context, database querier, excludeSchemas []string) (int64, error) {
	if excludeSchemas == nil {
		excludeSchemas = []string{}
	}
	var total int64
	err := database.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(pg_total_relation_size(c.oid)), 0)::bigint FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE c.relkind IN ('r', 'm') AND n.nspname <> ALL ($1::text[])
		  AND n.nspname NOT IN ('pg_catalog', 'information_schema') AND n.nspname NOT LIKE 'pg_toast%' AND n.nspname NOT LIKE 'pg_temp%'`,
		excludeSchemas).Scan(&total)
	if err != nil {
		return 0, fmt.Errorf("measuring the schemas to restore: %w", err)
	}
	return total, nil
}

// postgresDataFolder is the folder Postgres keeps its data in when that folder
// is on this machine, or "" when Postgres runs somewhere this process cannot
// see, such as a container or another host.
func postgresDataFolder(ctx context.Context, administrator *sql.DB) (string, error) {
	var folder string
	err := administrator.QueryRowContext(ctx, `SELECT current_setting('data_directory')`).Scan(&folder)
	var refused *pgconn.PgError
	if errors.As(err, &refused) && refused.Code == "42501" {
		return "", errors.New("the login may not read where Postgres keeps its data, so the restore check cannot tell whether its disk has room: a superuser grants it with GRANT pg_read_all_settings TO the login")
	}
	if err != nil {
		return "", fmt.Errorf("reading where Postgres keeps its data: %w", err)
	}
	if _, err := os.Stat(folder); errors.Is(err, fs.ErrNotExist) {
		return "", nil
	} else if err != nil {
		return "", fmt.Errorf("looking at Postgres's data folder: %w", err)
	}
	return folder, nil
}

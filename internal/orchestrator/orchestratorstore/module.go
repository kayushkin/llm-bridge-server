// Package orchestratorstore keeps the orchestrator's own records in the
// orchestrator module in Postgres: autonomous mode and the weekly limit, the
// week's spend, the sweep cursor, the home session the orchestrator lives in,
// the leftovers and remarks it keeps, the sweeps' receipts, its input board,
// what the home session last received, every version of each context part,
// and, as history, the one-shot runs from before the home session.
//
// Durable task state lives in the issues store; this module holds only what
// the orchestrator itself owns. Until 2026-12 the standalone orchestratord
// kept it in files under its state directory; ImportStateDirectory copies
// them in, keeping every id.
package orchestratorstore

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"time"

	"github.com/kayushkin/llm-bridge-server/postgresstorage"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

// ModuleSchema is the Postgres schema the orchestrator's records live in.
const ModuleSchema = "orchestrator"

// Module is the Postgres schema and role the orchestrator's records live in.
func Module() (postgresstorage.Module, error) {
	migrations, err := postgresstorage.MigrationsFromFiles(migrationFiles, "migrations")
	if err != nil {
		return postgresstorage.Module{}, err
	}
	return postgresstorage.Module{Schema: ModuleSchema, Role: "orchestrator_module", Migrations: migrations}, nil
}

// Store owns the module's records. Open its pool with
// postgresstorage.ScanTimestampsInUTC, so a time reads back as it was
// written.
type Store struct {
	db *sql.DB
}

// New keeps the orchestrator's records in db, the module's pool,
// provisioned and migrated.
func New(db *sql.DB) *Store {
	return &Store{db: db}
}

// inLockedTransaction runs work in a transaction that waits for every other
// write of this module to finish first, as the standalone store's one mutex
// did, so a read-modify-write never interleaves with another.
func (s *Store) inLockedTransaction(ctx context.Context, work func(tx *sql.Tx) error) error {
	return postgresstorage.InTransaction(ctx, s.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext('orchestrator.write'))`); err != nil {
			return fmt.Errorf("orchestrator: waiting for the write lock: %w", err)
		}
		return work(tx)
	})
}

// nullTime is t for a nullable timestamptz column: NULL for the zero time.
func nullTime(t time.Time) sql.NullTime {
	return sql.NullTime{Time: t, Valid: !t.IsZero()}
}

// timeOf is a nullable column's time, the zero time for NULL.
func timeOf(t sql.NullTime) time.Time {
	if !t.Valid {
		return time.Time{}
	}
	return t.Time
}

// errNoRows is sql.ErrNoRows, named where a missing singleton row means
// "nothing recorded yet".
var errNoRows = sql.ErrNoRows

// isNoRows says whether err is a query that found no row.
func isNoRows(err error) bool { return errors.Is(err, errNoRows) }

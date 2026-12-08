// Package db keeps the support learning store's records in its own Postgres
// module: classification datasets and their frozen revisions, candidates,
// evaluations, promotions, replays, and people's feedback on support
// intelligence. Everything it knows of boards, cards, labels, reviews and
// decisions is the issues module's, and reaches it only as values the API
// read from issues in Go; nothing here runs SQL against issues' schema.
package db

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/postgresstorage"
)

// The statements here are written with ? placeholders, as issues' are, and
// every statement passes through numberPlaceholders on its way to the
// database, which turns them into Postgres's $1, $2, … in order. Every row
// read passes its destinations through utcDestinations, which reads a
// timestamptz into a time.Time in UTC: the driver gives it back in the
// process's own zone, and the store answers in UTC.

//go:embed migrations/*.sql
var migrationFiles embed.FS

// Module is the Postgres schema and role the store keeps its rows in, with
// the migrations that build them.
func Module() (postgresstorage.Module, error) {
	migrations, err := postgresstorage.MigrationsFromFiles(migrationFiles, "migrations")
	if err != nil {
		return postgresstorage.Module{}, err
	}
	return postgresstorage.Module{Schema: "support_learning", Role: "support_learning_module", Migrations: migrations}, nil
}

// ErrNotFound is a record the store does not hold.
var ErrNotFound = errors.New("not found")

// ErrBadCursor is a page cursor the store did not hand out. Its text is the
// one these lists answered while they lived in issues, kept so the move
// changed no answer.
var ErrBadCursor = errors.New("cursor is not one this board's decision list issued")

// Store reads and writes the module's records through its connection pool.
type Store struct {
	db pool
}

// New returns the store over database, the pool postgresstorage.Open gave
// Module. The schema must already be migrated.
func New(database *sql.DB) *Store {
	return &Store{db: pool{postgresExecutor: postgresExecutor{database}, database: database}}
}

// ClassificationRefusalKind is why a write was refused, which the API turns
// into a status.
type ClassificationRefusalKind int

const (
	// ClassificationRefusalInvalid: the request is wrong whatever the state (400).
	ClassificationRefusalInvalid ClassificationRefusalKind = iota
	// ClassificationRefusalStale: what the caller read is no longer current (412).
	ClassificationRefusalStale
	// ClassificationRefusalConflict: the request is well formed but the state
	// refuses it (409).
	ClassificationRefusalConflict
	// ClassificationRefusalNotFound: the named record is not on this board (404).
	ClassificationRefusalNotFound
)

// ClassificationRefusal is a refused write. Code is a stable word a client
// can branch on; Current, when set, is the state the caller should have sent
// against.
type ClassificationRefusal struct {
	Kind    ClassificationRefusalKind
	Code    string
	Message string
	Current any
}

func (refusal *ClassificationRefusal) Error() string { return refusal.Code + ": " + refusal.Message }

func refuse(kind ClassificationRefusalKind, code, format string, arguments ...any) *ClassificationRefusal {
	return &ClassificationRefusal{Kind: kind, Code: code, Message: fmt.Sprintf(format, arguments...)}
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// now is the time the store stamps on what it writes: UTC, cut to the
// microsecond Postgres keeps, so a row read back equals the row written.
func now() time.Time { return time.Now().UTC().Truncate(time.Microsecond) }

// numberPlaceholders turns each ? outside a quoted literal into $1, $2, … in
// order.
func numberPlaceholders(query string) string {
	if strings.Contains(query, "$1") {
		panic("support learning db: a statement mixes ? and $n placeholders: " + query)
	}
	var numbered strings.Builder
	number := 0
	inLiteral := false
	for _, character := range query {
		switch {
		case character == '\'':
			inLiteral = !inLiteral
			numbered.WriteRune(character)
		case character == '?' && !inLiteral:
			number++
			numbered.WriteString("$" + strconv.Itoa(number))
		default:
			numbered.WriteRune(character)
		}
	}
	if inLiteral {
		panic("support learning db: a statement has an unclosed quoted literal: " + query)
	}
	return numbered.String()
}

// utcTime reads a timestamptz into a time.Time in UTC.
type utcTime time.Time

func (t *utcTime) Scan(source any) error {
	value, ok := source.(time.Time)
	if !ok {
		return fmt.Errorf("support learning db: a time column held %T, not a time", source)
	}
	*t = utcTime(value.UTC())
	return nil
}

// nullUTCTime reads a nullable timestamptz into a sql.NullTime in UTC.
type nullUTCTime sql.NullTime

func (t *nullUTCTime) Scan(source any) error {
	if source == nil {
		*t = nullUTCTime{}
		return nil
	}
	value, ok := source.(time.Time)
	if !ok {
		return fmt.Errorf("support learning db: a time column held %T, not a time", source)
	}
	*t = nullUTCTime{Time: value.UTC(), Valid: true}
	return nil
}

// utcDestinations swaps each time destination for its UTC reader.
func utcDestinations(destinations []any) []any {
	swapped := make([]any, len(destinations))
	for index, destination := range destinations {
		switch typed := destination.(type) {
		case *time.Time:
			swapped[index] = (*utcTime)(typed)
		case *sql.NullTime:
			swapped[index] = (*nullUTCTime)(typed)
		default:
			swapped[index] = destination
		}
	}
	return swapped
}

// scanner is a row, or the current row of rows.
type scanner interface {
	Scan(destinations ...any) error
}

// resultRow is a *sql.Row whose times come back in UTC.
type resultRow struct{ row *sql.Row }

func (r resultRow) Scan(destinations ...any) error {
	return r.row.Scan(utcDestinations(destinations)...)
}

// resultRows is *sql.Rows whose times come back in UTC.
type resultRows struct{ *sql.Rows }

func (r *resultRows) Scan(destinations ...any) error {
	return r.Rows.Scan(utcDestinations(destinations)...)
}

// queryAll runs a query and scans each row it answers. It answers an empty
// slice, never nil, when there is no row.
func queryAll[T any](run executor, scan func(scanner) (T, error), query string, arguments ...any) ([]T, error) {
	rows, err := run.Query(query, arguments...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	all := []T{}
	for rows.Next() {
		value, err := scan(rows)
		if err != nil {
			return nil, err
		}
		all = append(all, value)
	}
	return all, rows.Err()
}

// executor is what the pool and a transaction both offer the store's reads
// and writes.
type executor interface {
	Exec(query string, arguments ...any) (sql.Result, error)
	Query(query string, arguments ...any) (*resultRows, error)
	QueryRow(query string, arguments ...any) resultRow
}

// sqlRunner is *sql.DB or *sql.Tx.
type sqlRunner interface {
	ExecContext(ctx context.Context, query string, arguments ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, arguments ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, arguments ...any) *sql.Row
}

// postgresExecutor numbers each statement's placeholders and reads its times
// in UTC.
type postgresExecutor struct{ runner sqlRunner }

func (e postgresExecutor) Exec(query string, arguments ...any) (sql.Result, error) {
	return e.runner.ExecContext(context.Background(), numberPlaceholders(query), arguments...)
}

func (e postgresExecutor) Query(query string, arguments ...any) (*resultRows, error) {
	rows, err := e.runner.QueryContext(context.Background(), numberPlaceholders(query), arguments...)
	if err != nil {
		return nil, err
	}
	return &resultRows{rows}, nil
}

func (e postgresExecutor) QueryRow(query string, arguments ...any) resultRow {
	return resultRow{e.runner.QueryRowContext(context.Background(), numberPlaceholders(query), arguments...)}
}

// pool is the module's connection pool as the store uses it.
type pool struct {
	postgresExecutor
	database *sql.DB
}

// inTransaction runs work in one transaction: committed when work returns
// nil, rolled back when it returns an error, which comes back unchanged.
func (p pool) inTransaction(work func(executor) error) error {
	return postgresstorage.InTransaction(context.Background(), p.database, func(tx *sql.Tx) error {
		return work(postgresExecutor{tx})
	})
}

// writeLockKey names the advisory lock writeImmediately takes.
const writeLockKey = "support-learning.write-immediately"

// writeImmediately runs work in a transaction that first takes one advisory
// lock, which every caller of writeImmediately takes, so a writer that checks
// the store's state and then writes on it holds the lock across both, and no
// other such writer changes that state in between.
//
// The lock is this store's alone. A check of issues' records made inside work
// reads them through issues' own calls, at that moment, and issues' writers
// do not wait for this lock: the README's *What the split left open* says
// which checks that leaves a moment's gap in.
func (p pool) writeImmediately(work func(executor) error) error {
	return p.inTransaction(func(run executor) error {
		if _, err := run.Exec(`SELECT pg_advisory_xact_lock(hashtext(?))`, writeLockKey); err != nil {
			return fmt.Errorf("taking the store's write lock: %w", err)
		}
		return work(run)
	})
}

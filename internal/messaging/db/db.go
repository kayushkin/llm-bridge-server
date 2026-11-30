// Package db keeps multichat's records in the messaging module of this
// server's Postgres: the message and reaction logs, tags, conversation links
// and visibility, auto-reactions, emoji, the awaiting-reply rules and the
// /sync resume token. The schema is built by the embedded migrations; every
// function here takes the module's pool.
package db

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/kayushkin/llm-bridge-server/postgresstorage"
)

// ErrNotFound is returned when a row does not exist.
var ErrNotFound = errors.New("not found")

//go:embed migrations/*.sql
var migrationFiles embed.FS

// ModuleSchema is the Postgres schema multichat's records live in.
const ModuleSchema = "messaging"

// Module is the Postgres schema and role multichat's records live in.
func Module() (postgresstorage.Module, error) {
	migrations, err := postgresstorage.MigrationsFromFiles(migrationFiles, "migrations")
	if err != nil {
		return postgresstorage.Module{}, fmt.Errorf("the messaging module's migrations: %w", err)
	}
	return postgresstorage.Module{Schema: ModuleSchema, Role: "messaging_module", Migrations: migrations}, nil
}

// numberedPlaceholders answers count placeholders, $first to $first+count-1,
// joined by commas, for an IN list.
func numberedPlaceholders(first, count int) string {
	placeholders := make([]string, count)
	for index := range placeholders {
		placeholders[index] = "$" + strconv.Itoa(first+index)
	}
	return strings.Join(placeholders, ", ")
}

// isUniqueViolation reports whether err is Postgres refusing a row that
// breaks a UNIQUE constraint (SQLSTATE 23505).
func isUniqueViolation(err error) bool {
	var postgresError *pgconn.PgError
	return errors.As(err, &postgresError) && postgresError.Code == "23505"
}

// OpenModule opens the messaging module of the Postgres at url, for a
// command that writes into it beside the server (a history import or a
// room backfill). The module must exist already: the server provisions it at
// start. It is brought up to this binary's migrations.
func OpenModule(ctx context.Context, url string) (*sql.DB, error) {
	module, err := Module()
	if err != nil {
		return nil, err
	}
	database, err := postgresstorage.Open(ctx, url, module, postgresstorage.ScanTimestampsInUTC)
	if err != nil {
		return nil, fmt.Errorf("open the messaging module: %w", err)
	}
	if _, err := postgresstorage.Migrate(ctx, database, module); err != nil {
		database.Close()
		return nil, fmt.Errorf("migrate the messaging module: %w", err)
	}
	return database, nil
}

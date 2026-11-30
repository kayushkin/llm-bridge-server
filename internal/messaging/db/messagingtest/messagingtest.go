// Package messagingtest gives a test a messaging module of its own, on a
// Postgres database copied from a migrated template
// (postgresstorage/postgrestest). It needs POSTGRESTEST_ADMINISTRATOR_URL.
package messagingtest

import (
	"database/sql"
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/messaging/db"
	"github.com/kayushkin/llm-bridge-server/postgresstorage"
	"github.com/kayushkin/llm-bridge-server/postgresstorage/postgrestest"
)

// Open answers the pool of a fresh, migrated messaging module. The error is
// always nil: a failure stops the test. It has the shape of the SQLite open
// the tests were written against.
func Open(t testing.TB) (*sql.DB, error) {
	t.Helper()
	module, err := db.Module()
	if err != nil {
		t.Fatal(err)
	}
	return postgrestest.NewDatabase(t, module).Open(module, postgresstorage.ScanTimestampsInUTC), nil
}

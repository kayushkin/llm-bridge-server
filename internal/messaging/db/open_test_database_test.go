package db

import (
	"database/sql"
	"testing"

	"github.com/kayushkin/llm-bridge-server/postgresstorage"
	"github.com/kayushkin/llm-bridge-server/postgresstorage/postgrestest"
)

// openTestDatabase answers the pool of a fresh, migrated messaging module.
func openTestDatabase(t testing.TB) (*sql.DB, error) {
	t.Helper()
	module, err := Module()
	if err != nil {
		t.Fatal(err)
	}
	return postgrestest.NewDatabase(t, module).Open(module, postgresstorage.ScanTimestampsInUTC), nil
}

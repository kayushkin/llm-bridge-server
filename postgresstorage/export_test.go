package postgresstorage

import (
	"testing"
	"time"
)

// SetMigrationLockPatience has Migrate give up on a held lock after patience,
// for one test.
func SetMigrationLockPatience(t *testing.T, patience time.Duration) {
	before := migrationLockPatience
	migrationLockPatience = patience
	t.Cleanup(func() { migrationLockPatience = before })
}

package db

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/kayushkin/llm-bridge-server/postgresstorage"
	"github.com/kayushkin/llm-bridge-server/postgresstorage/postgrestest"
)

// learningTablesOfMigration0006 are the tables migration 0006 made and
// migration 0007 drops, now kept by the support learning store.
var learningTablesOfMigration0006 = []string{
	"classification_datasets", "classification_dataset_revisions", "classification_dataset_items",
	"classification_candidates", "classification_evaluations", "classification_evaluation_results",
	"classification_promotions", "classification_replays", "classification_replay_items",
	"incident_group_feedback", "next_work_feedback",
}

// openedBeforeMigration0007 is a database migrated up to and including
// migration 0006, and the whole module to migrate it with afterwards.
func openedBeforeMigration0007(t *testing.T) (*sql.DB, postgresstorage.Module) {
	t.Helper()
	module, err := Module()
	if err != nil {
		t.Fatal(err)
	}
	if len(module.Migrations) < 7 || module.Migrations[6].Version != 7 || module.Migrations[6].Name != "drop_classification_learning_and_support_intelligence" {
		t.Fatalf("migration 0007 is not the seventh: %d migrations", len(module.Migrations))
	}
	before := module
	before.Migrations = module.Migrations[:6]
	return postgrestest.NewDatabase(t, before).Open(before), module
}

func learningTablesLeft(t *testing.T, pool *sql.DB) int {
	t.Helper()
	var left int
	if err := pool.QueryRow(`SELECT count(*) FROM information_schema.tables WHERE table_schema = current_schema() AND table_name = ANY($1)`,
		learningTablesOfMigration0006).Scan(&left); err != nil {
		t.Fatal(err)
	}
	return left
}

// Empty, as every install's are while the learning switches were off,
// migration 0007 drops them all.
func TestMigration0007DropsTheEmptyLearningTables(t *testing.T) {
	pool, module := openedBeforeMigration0007(t)
	if left := learningTablesLeft(t, pool); left != len(learningTablesOfMigration0006) {
		t.Fatalf("before migration 0007, %d of the learning tables exist", left)
	}
	if _, err := postgresstorage.Migrate(context.Background(), pool, module); err != nil {
		t.Fatal(err)
	}
	if left := learningTablesLeft(t, pool); left != 0 {
		t.Fatalf("after migration 0007, %d of the learning tables are left", left)
	}
}

// A learning table that holds a row stops migration 0007, naming the table,
// and leaves every table and the row where they were.
func TestMigration0007RefusesALearningTableThatHoldsARow(t *testing.T) {
	pool, module := openedBeforeMigration0007(t)
	if _, err := pool.Exec(`INSERT INTO next_work_feedback (board_id, card_id, rule, recommendation_version, verdict, given_by, created_at)
		VALUES ('board-1', 'card-1', 'oldest_first', 'version-1', 'useful', 'principal_000001', now())`); err != nil {
		t.Fatal(err)
	}
	if _, err := postgresstorage.Migrate(context.Background(), pool, module); err == nil || !strings.Contains(err.Error(), "next_work_feedback holds rows") {
		t.Fatalf("migrating with a row in next_work_feedback = %v; want a refusal naming the table", err)
	}
	if left := learningTablesLeft(t, pool); left != len(learningTablesOfMigration0006) {
		t.Fatalf("after the refusal, %d of the learning tables are left", left)
	}
	var rows int
	if err := pool.QueryRow(`SELECT count(*) FROM next_work_feedback`).Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("next_work_feedback rows = %d, %v", rows, err)
	}
}

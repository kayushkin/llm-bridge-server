package budget

import (
	"context"
	"testing"

	"github.com/kayushkin/llm-bridge-server/postgresstorage"
	"github.com/kayushkin/llm-bridge-server/postgresstorage/postgrestest"
)

// The table forces its owner policies on the role that migrates it, so a
// backfill that did not lift them would run, change no row and report nothing.
func TestTheRecheckMigrationSaysWhatEveryOwnersOldDecisionsRestOn(t *testing.T) {
	module, err := Module()
	if err != nil {
		t.Fatal(err)
	}
	older := module
	older.Migrations = module.Migrations[:1]
	database := postgrestest.NewDatabase(t, older)
	// The rows alone: as an administrator with triggers off, no transaction
	// has to stand behind them.
	administrator := database.OpenAsAdministrator()
	administrator.SetMaxOpenConns(1)
	if _, err := administrator.Exec(`SET session_replication_role = replica`); err != nil {
		t.Fatal(err)
	}
	seq := 0
	for _, owner := range []string{testOwnerPrincipalID, otherOwnerPrincipalID} {
		for _, row := range [][2]string{{"accepted", "operator on a page"}, {"accepted", "best guess at the operator's request"}, {"pending", ""}} {
			seq++
			if _, err := administrator.Exec(`INSERT INTO budget.category_suggestions (seq, id, owner_principal_id, transaction_id, confidence, model, operation_id, status, decided_by, created_at)
				VALUES ($1, budget.record_id('category_suggestion', $1), $2, 'transaction_000001', 0.5, 'm', 'o', $3, $4, 0)`, seq, owner, row[0], row[1]); err != nil {
				t.Fatal(err)
			}
		}
	}
	db := database.Open(older)
	db.SetMaxOpenConns(1) // one connection, so its owner setting holds
	if _, err := postgresstorage.Migrate(context.Background(), db, module); err != nil {
		t.Fatal(err)
	}
	var seen int
	if err := db.QueryRow(`SELECT COUNT(*) FROM category_suggestions`).Scan(&seen); err != nil || seen != 0 {
		t.Fatalf("with no owner set the migrated table shows %d rows, %v; its policies must be forced again", seen, err)
	}
	for _, owner := range []string{testOwnerPrincipalID, otherOwnerPrincipalID} {
		if _, err := db.Exec(`SELECT set_config($1, $2, false)`, ownerSetting, owner); err != nil {
			t.Fatal(err)
		}
		rows, err := db.Query(`SELECT decision_basis FROM category_suggestions ORDER BY seq`)
		if err != nil {
			t.Fatal(err)
		}
		got := []string{}
		for rows.Next() {
			var basis string
			if err := rows.Scan(&basis); err != nil {
				t.Fatal(err)
			}
			got = append(got, basis)
		}
		rows.Close()
		if len(got) != 3 || got[0] != "person" || got[1] != "best_guess" || got[2] != "" {
			t.Errorf("%s's decisions rest on %q, want person, best_guess and nothing", owner, got)
		}
	}
}

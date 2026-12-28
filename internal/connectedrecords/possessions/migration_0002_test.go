package possessions_test

import (
	"context"
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/possessions"
	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/possessions/possessionstest"
	"github.com/kayushkin/llm-bridge-server/postgresstorage"
	"github.com/kayushkin/llm-bridge-server/postgresstorage/postgrestest"
)

// The table forces its owner policies on the role that migrates it, so a
// repair that did not lift them would run, change no row and report nothing.
func TestTheCoverMigrationGivesEveryOwnersPossessionItsEarliestPhoto(t *testing.T) {
	module, err := possessions.Module()
	if err != nil {
		t.Fatal(err)
	}
	older := module
	older.Migrations = module.Migrations[:1]
	database := postgrestest.NewDatabase(t, older)
	// The links alone: as an administrator with triggers off, no possession
	// has to stand behind them.
	administrator := database.OpenAsAdministrator()
	administrator.SetMaxOpenConns(1)
	if _, err := administrator.Exec(`SET session_replication_role = replica`); err != nil {
		t.Fatal(err)
	}
	// Per owner: a possession whose cover was lost, and one that has a cover
	// that is not its earliest photo.
	covers := map[string][2]string{possessionstest.TestOwner: {"possession_000001", "possession_000002"}, otherOwner: {"possession_000003", "possession_000004"}}
	for owner, ids := range covers {
		for _, row := range []struct {
			possessionID, photoID string
			cover, linkedAt       int
		}{{ids[0], "photo_000002", 0, 5}, {ids[0], "photo_000001", 0, 9}, {ids[1], "photo_000001", 0, 5}, {ids[1], "photo_000002", 1, 9}} {
			if _, err := administrator.Exec(`INSERT INTO possessions.possession_photos (owner_principal_id, possession_id, photo_id, is_cover, linked_by, linked_at) VALUES ($1, $2, $3, $4, 'agreement', $5)`,
				owner, row.possessionID, row.photoID, row.cover, row.linkedAt); err != nil {
				t.Fatal(err)
			}
		}
	}
	db := database.Open(older)
	db.SetMaxOpenConns(1)
	if _, err := postgresstorage.Migrate(context.Background(), db, module); err != nil {
		t.Fatal(err)
	}
	var seen int
	if err := db.QueryRow(`SELECT COUNT(*) FROM possession_photos`).Scan(&seen); err != nil || seen != 0 {
		t.Fatalf("with no owner set the migrated table shows %d rows, %v; its policies must be forced again", seen, err)
	}
	for owner, ids := range covers {
		for _, id := range ids {
			var photoID string
			if err := administrator.QueryRow(`SELECT photo_id FROM possessions.possession_photos WHERE possession_id = $1 AND is_cover = 1`, id).Scan(&photoID); err != nil || photoID != "photo_000002" {
				t.Errorf("%s's %s has cover %q, %v; want photo_000002", owner, id, photoID, err)
			}
		}
	}
}

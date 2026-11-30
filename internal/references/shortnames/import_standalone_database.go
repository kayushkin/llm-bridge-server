package shortnames

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/kayushkin/llm-bridge-server/postgresstorage"
	"github.com/kayushkin/llm-bridge-server/postgresstorage/standalonesqlite"
)

// standaloneColumns are the columns of each table of the SQLite file the
// standalone short-name-store kept. The import refuses any other: a column it
// does not know is data it would drop.
var standaloneColumns = map[string][]string{
	"namespaces":  {"name", "description", "reserved_segments", "created_at", "updated_at"},
	"short_names": {"seq", "id", "namespace", "path", "first_segment", "entity_type", "entity_id", "created_by", "reason", "created_at", "superseded_at", "superseded_by"},
}

// ImportCounts says what an import copied.
type ImportCounts struct {
	Namespaces   int64 `json:"namespaces"`
	ShortNames   int64 `json:"short_names"`
	LastSequence int64 `json:"last_sequence"`
}

// ImportStandaloneDatabase copies every namespace and short name from the
// SQLite file of a standalone short-name-store into the module behind db, as
// they are: numbers, ids, times and superseded rows. It runs in one
// transaction, so it copies everything or nothing. It refuses a module that
// already holds a row, a table with a column it does not know, and an id that
// is not the one its number makes; afterwards new names number on from the
// highest copied.
func ImportStandaloneDatabase(ctx context.Context, db *sql.DB, sqlitePath string) (ImportCounts, error) {
	var counts ImportCounts
	source, err := standalonesqlite.Open(sqlitePath)
	if err != nil {
		return counts, err
	}
	defer source.Close()
	for table, columns := range standaloneColumns {
		if err := standalonesqlite.CheckColumns(ctx, source, "short-name-store", table, columns); err != nil {
			return counts, err
		}
	}
	err = postgresstorage.InTransaction(ctx, db, func(tx *sql.Tx) error {
		if err := standalonesqlite.RefuseRowsInModule(ctx, tx, ModuleSchema, "namespaces", "short_names"); err != nil {
			return err
		}
		var err error
		if counts.Namespaces, err = standalonesqlite.Copy(ctx, source, tx, standalonesqlite.Table{
			Name: "namespaces", Columns: standaloneColumns["namespaces"], OrderBy: "name",
			Insert: `INSERT INTO namespaces (name, description, reserved_segments, created_at, updated_at) VALUES ($1, $2, $3, $4, $5)`,
		}); err != nil {
			return err
		}
		if counts.ShortNames, err = standalonesqlite.Copy(ctx, source, tx, standalonesqlite.Table{
			Name: "short_names", Columns: standaloneColumns["short_names"], OrderBy: "seq",
			// id is generated from seq; the file's id must be the one seq makes.
			Insert: `INSERT INTO short_names (seq, namespace, path, first_segment, entity_type, entity_id, created_by, reason, created_at, superseded_at, superseded_by)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`,
			Convert: func(row []any) ([]any, error) {
				sequence, err := standalonesqlite.Integer("seq", row[0])
				if err != nil {
					return nil, err
				}
				id, err := standalonesqlite.Text("id", row[1])
				if err != nil {
					return nil, err
				}
				if want := postgresstorage.FormatRecordID("short_name", sequence); id != want {
					return nil, fmt.Errorf("id %q is not %q, the id its seq %d makes", id, want, sequence)
				}
				if sequence > counts.LastSequence {
					counts.LastSequence = sequence
				}
				return append([]any{sequence}, row[2:]...), nil
			},
		}); err != nil {
			return err
		}
		return postgresstorage.ContinueNumberingAfter(ctx, tx, "short_names", "seq", counts.LastSequence)
	})
	if err != nil {
		return ImportCounts{}, fmt.Errorf("importing short-name-store %s: %w", strings.TrimSpace(sqlitePath), err)
	}
	return counts, nil
}

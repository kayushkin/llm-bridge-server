package googlemessagesweb

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/kayushkin/llm-bridge-server/postgresstorage"
	"github.com/kayushkin/llm-bridge-server/postgresstorage/standalonesqlite"
)

// standaloneTables are the tables of gmessages-web-bridge.db and their
// columns, copied in this order. The import refuses any other column: one it
// does not know is data it would drop.
var standaloneTables = []struct {
	name, orderBy string
	columns       []string
}{
	{"conversations", "conversation_id", []string{"conversation_id", "name", "room_id", "created_at", "updated_at"}},
	{"puppets", "user_id", []string{"user_id", "conversation_id", "sender_label", "display_name", "registered"}},
	{"room_members", "room_id, user_id", []string{"room_id", "user_id"}},
	{"messages", "message_id", []string{"message_id", "conversation_id", "event_id", "outgoing", "sender_user_id", "timestamp_ms", "created_at"}},
	{"outbox", "outbox_id", []string{"outbox_id", "room_id", "conversation_id", "matrix_event_id", "body", "state", "error", "message_id", "created_at", "updated_at"}},
	{"appservice_transactions", "transaction_id", []string{"transaction_id", "received_at"}},
}

// ImportCounts says how many rows of each table an import copied, and the
// outbox id new items number on after.
type ImportCounts struct {
	Copied       map[string]int64 `json:"copied"`
	LastOutboxID int64            `json:"last_outbox_id"`
}

// ImportStandaloneDatabase copies every record of a standalone
// gmessages-web-bridge's SQLite file (a .backup copy of
// gmessages-web-bridge.db) into the module behind database, as it is, in one
// transaction. Losing these rows would give every conversation a second
// room, so it refuses a module that already holds one and a table whose
// columns it does not know. The outbox numbers on after the highest id
// SQLite ever handed out.
func ImportStandaloneDatabase(ctx context.Context, database *sql.DB, sqlitePath string) (ImportCounts, error) {
	counts := ImportCounts{Copied: map[string]int64{}}
	source, err := standalonesqlite.Open(sqlitePath)
	if err != nil {
		return counts, err
	}
	defer source.Close()
	names := make([]string, len(standaloneTables))
	for index, table := range standaloneTables {
		names[index] = table.name
		if err := standalonesqlite.CheckColumns(ctx, source, "gmessages-web-bridge", table.name, table.columns); err != nil {
			return counts, err
		}
	}
	var highestHandedOut sql.NullInt64
	if err := source.QueryRowContext(ctx, `SELECT max(seq) FROM sqlite_sequence WHERE name = 'outbox'`).Scan(&highestHandedOut); err != nil {
		return counts, fmt.Errorf("reading sqlite_sequence: %w", err)
	}
	err = postgresstorage.InTransaction(ctx, database, func(tx *sql.Tx) error {
		if err := standalonesqlite.RefuseRowsInModule(ctx, tx, ModuleSchema, names...); err != nil {
			return err
		}
		highest := highestHandedOut.Int64
		for _, table := range standaloneTables {
			placeholders := make([]string, len(table.columns))
			for index := range placeholders {
				placeholders[index] = fmt.Sprintf("$%d", index+1)
			}
			copied, err := standalonesqlite.Copy(ctx, source, tx, standalonesqlite.Table{
				Name: table.name, Columns: table.columns, OrderBy: table.orderBy,
				Insert: "INSERT INTO " + table.name + " (" + strings.Join(table.columns, ", ") + ") VALUES (" + strings.Join(placeholders, ", ") + ")",
				Convert: func(row []any) ([]any, error) {
					if table.name == "outbox" {
						id, err := standalonesqlite.Integer("outbox_id", row[0])
						if err != nil {
							return nil, err
						}
						highest = max(highest, id)
					}
					return row, nil
				},
			})
			if err != nil {
				return err
			}
			counts.Copied[table.name] = copied
		}
		counts.LastOutboxID = highest
		return postgresstorage.ContinueNumberingAfter(ctx, tx, "outbox", "outbox_id", highest)
	})
	if err != nil {
		return ImportCounts{}, fmt.Errorf("importing gmessages-web-bridge %s: %w", sqlitePath, err)
	}
	return counts, nil
}

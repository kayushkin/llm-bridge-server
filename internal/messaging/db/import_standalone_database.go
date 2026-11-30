package db

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/postgresstorage"
	"github.com/kayushkin/llm-bridge-server/postgresstorage/standalonesqlite"
)

// columnKind says how one SQLite column's values become Postgres ones.
type columnKind int

const (
	// asIs passes the value as SQLite holds it: text, integers, NULL.
	asIs columnKind = iota
	// asTime reads text in one of the forms the standalone service's SQLite
	// driver wrote (or CURRENT_TIMESTAMP's), or NULL, into a timestamptz.
	asTime
	// asBoolean reads the integers 0 and 1 into a boolean.
	asBoolean
)

// standaloneTable is one table of multichat.db the import copies whole.
type standaloneTable struct {
	name    string
	orderBy string
	columns []string
	kinds   map[string]columnKind
	// identity is the column whose numbers new rows continue after; "" for
	// a table with no numbering of its own.
	identity string
}

// standaloneTables are copied in this order, so a row is copied after the
// rows it points at.
var standaloneTables = []standaloneTable{
	{name: "tags", orderBy: "id", identity: "id", columns: []string{"id", "name", "color", "created_at"},
		kinds: map[string]columnKind{"created_at": asTime}},
	{name: "contact_tags", orderBy: "contact_user_id, tag_id", columns: []string{"contact_user_id", "tag_id"}},
	{name: "conversation_tags", orderBy: "room_id, tag_id", columns: []string{"room_id", "tag_id", "created_at"},
		kinds: map[string]columnKind{"created_at": asTime}},
	{name: "matrix_sync_state", orderBy: "key", columns: []string{"key", "value", "updated_at"},
		kinds: map[string]columnKind{"updated_at": asTime}},
	{name: "message_log", orderBy: "id", identity: "id", columns: []string{"id", "event_id", "discord_message_id", "source", "room_id",
		"room_name", "platform", "network_id", "network_name", "channel_id", "channel_name", "channel_external_url", "sender_user_id",
		"sender_display_name", "message_type", "body", "format", "formatted_body", "media_url", "media_mimetype", "reply_to_event_id",
		"content_json", "replaces_event_id", "sent_at", "logged_at", "redacted_at", "redaction_event_id", "redacted_by_user_id"},
		kinds: map[string]columnKind{"sent_at": asTime, "logged_at": asTime, "redacted_at": asTime}},
	{name: "discord_message_parts", orderBy: "event_id", columns: []string{"event_id", "discord_message_id", "discord_attachment_id", "recorded_at"},
		kinds: map[string]columnKind{"recorded_at": asTime}},
	{name: "reaction_log", orderBy: "event_id", columns: []string{"event_id", "target_event_id", "room_id", "platform", "sender_user_id",
		"sender_display_name", "reaction_key", "shortcode", "content_json", "sent_at", "logged_at", "redacted_at", "redaction_event_id",
		"redacted_by_user_id"},
		kinds: map[string]columnKind{"sent_at": asTime, "logged_at": asTime, "redacted_at": asTime}},
	{name: "discord_custom_emoji", orderBy: "discord_emoji_id", columns: []string{"discord_emoji_id", "name", "animated", "discord_server_id",
		"discord_server_name", "fetched_at"},
		kinds: map[string]columnKind{"animated": asBoolean, "fetched_at": asTime}},
	{name: "discord_custom_emoji_refreshes", orderBy: "discord_server_id", columns: []string{"discord_server_id", "discord_server_name", "refreshed_at"},
		kinds: map[string]columnKind{"refreshed_at": asTime}},
	{name: "emoji_favorites", orderBy: "position", columns: []string{"emoji_key", "position"}},
	{name: "emoji_settings", orderBy: "id", columns: []string{"id", "skin_tone", "quick_reaction_count"}},
	{name: "discord_nitro_checks", orderBy: "id", identity: "id", columns: []string{"id", "checked_at", "discord_user_id", "premium_type", "error"},
		kinds: map[string]columnKind{"checked_at": asTime}},
	{name: "conversation_links", orderBy: "id", identity: "id", columns: []string{"id", "created_at"},
		kinds: map[string]columnKind{"created_at": asTime}},
	{name: "conversation_link_rooms", orderBy: "room_id", columns: []string{"room_id", "link_id", "linked_at"},
		kinds: map[string]columnKind{"linked_at": asTime}},
	{name: "auto_reactions", orderBy: "id", identity: "id", columns: []string{"id", "sender_user_id", "room_id", "reaction_key", "enabled",
		"reaction_count", "last_reacted_at", "last_error", "last_error_at", "created_at", "updated_at"},
		kinds: map[string]columnKind{"enabled": asBoolean}},
	{name: "auto_reaction_claims", orderBy: "rule_id, event_id", columns: []string{"rule_id", "event_id", "claimed_at", "reaction_event_id", "platform_error"}},
	{name: "conversation_visibility", orderBy: "room_id", columns: []string{"room_id", "visibility", "updated_at"},
		kinds: map[string]columnKind{"updated_at": asTime}},
	{name: "conversation_visibility_settings", orderBy: "id", columns: []string{"id", "auto_hide_enabled", "auto_hide_member_count_threshold"},
		kinds: map[string]columnKind{"auto_hide_enabled": asBoolean}},
	{name: "awaiting_reply_settings", orderBy: "id", columns: []string{"id", "tag_ids", "max_group_member_count", "max_message_age_days",
		"clear_when_opened", "clear_when_replied", "updated_at", "count_every_known_person", "any_size_person_tags", "never_count_person_tags"},
		kinds: map[string]columnKind{"clear_when_opened": asBoolean, "clear_when_replied": asBoolean, "count_every_known_person": asBoolean, "updated_at": asTime}},
	{name: "awaiting_reply_room_clears", orderBy: "room_id", columns: []string{"room_id", "cleared_through", "cleared_at", "reason"},
		kinds: map[string]columnKind{"cleared_through": asTime, "cleared_at": asTime}},
	{name: "contact_identity_links", orderBy: "contact_user_id", columns: []string{"contact_user_id", "principal_id", "linked_by", "reason", "linked_at"}},
	{name: "contact_link_refusals", orderBy: "first_contact_user_id, second_contact_user_id", columns: []string{"first_contact_user_id",
		"second_contact_user_id", "refused_by", "refused_at"}},
	{name: "contact_link_suggestions", orderBy: "id", identity: "id", columns: []string{"id", "contact_user_id", "other_contact_user_id", "reason",
		"suggested_by", "created_at", "status", "decided_by", "decided_at"}},
	{name: "contact_reviews", orderBy: "contact_user_id", columns: []string{"contact_user_id", "reviewed_by", "reviewed_at"}},
	{name: "contact_review_claims", orderBy: "contact_user_id", columns: []string{"contact_user_id", "claimed_by", "claimed_at"}},
}

// tablesLeftBehind are the tables of multichat.db the import does not copy,
// and why. mayHoldRows says whether rows in one are left behind knowingly;
// any other row in them stops the import, since it would be lost.
var tablesLeftBehind = map[string]struct {
	reason      string
	mayHoldRows bool
}{
	"sqlite_sequence":    {"SQLite's own numbering; each copied table numbers on after its highest id instead", true},
	"users":              {"an earlier design's login table, never used", false},
	"sessions":           {"an earlier design's login sessions, never used", false},
	"user_platforms":     {"an earlier design's platform logins, never used", false},
	"conversations":      {"an earlier design's conversations, never used; Matrix rooms are the conversations", false},
	"messages":           {"an earlier design's messages, never used; message_log is the log", false},
	"message_reactions":  {"an earlier design's reactions, never used; reaction_log is the log", false},
	"platforms":          {"an earlier design's three seeded platform names, never read; matrix.KnownPlatforms is the list", true},
	"loads":              {"the freight demo's seeded loads; the /loads routes are retired", true},
	"conversation_loads": {"the freight demo's loads attached to rooms; the /loads routes are retired", true},
	"alert_keywords":     {"the retired /alerts route's keywords", false},
	"local_contacts":     {"the retired POST /contacts/add's contacts", false},
}

// ImportCounts says what an import copied and what it left behind.
type ImportCounts struct {
	// Copied is the rows copied, by table.
	Copied map[string]int64 `json:"copied"`
	// LeftBehind is the rows of each table left behind that held any.
	LeftBehind map[string]int64 `json:"left_behind"`
	// NumberingContinuesAfter is, for each numbered table, the number new
	// rows continue after: the highest the standalone file ever handed out.
	NumberingContinuesAfter map[string]int64 `json:"numbering_continues_after"`
}

// ImportStandaloneDatabase copies every record of a standalone multichat's
// SQLite file (a .backup copy of multichat.db) into the messaging module
// behind database, as it is: ids, event ids, times, deleted messages and the
// legacy contact tables. It runs in one transaction, so it copies everything
// or nothing.
//
// It refuses a module that already holds a row, a table it does not know, a
// table whose columns differ from what it copies, a row in a left-behind
// table that should be empty, and a time it cannot read. Each numbered table
// numbers on after the highest id SQLite ever handed out in it, so a message
// ref (message_026563) that a note or a timeline cites never names a second
// message.
func ImportStandaloneDatabase(ctx context.Context, database *sql.DB, sqlitePath string) (ImportCounts, error) {
	counts := ImportCounts{Copied: map[string]int64{}, LeftBehind: map[string]int64{}, NumberingContinuesAfter: map[string]int64{}}
	source, err := standalonesqlite.Open(sqlitePath)
	if err != nil {
		return counts, err
	}
	defer source.Close()
	if err := checkStandaloneTables(ctx, source, counts); err != nil {
		return counts, err
	}
	highestHandedOut, err := sqliteSequences(ctx, source)
	if err != nil {
		return counts, err
	}
	tableNames := make([]string, len(standaloneTables))
	for index, table := range standaloneTables {
		tableNames[index] = table.name
	}
	err = postgresstorage.InTransaction(ctx, database, func(tx *sql.Tx) error {
		if err := standalonesqlite.RefuseRowsInModule(ctx, tx, ModuleSchema, tableNames...); err != nil {
			return err
		}
		for _, table := range standaloneTables {
			highest := highestHandedOut[table.name]
			copied, err := standalonesqlite.Copy(ctx, source, tx, standalonesqlite.Table{
				Name: table.name, Columns: table.columns, OrderBy: table.orderBy,
				Insert: "INSERT INTO " + table.name + " (" + strings.Join(table.columns, ", ") + ") VALUES (" + numberedPlaceholders(1, len(table.columns)) + ")",
				Convert: func(row []any) ([]any, error) {
					converted := make([]any, len(row))
					for index, value := range row {
						column := table.columns[index]
						var err error
						switch table.kinds[column] {
						case asTime:
							converted[index], err = standaloneTime(column, value)
						case asBoolean:
							converted[index], err = standalonesqlite.Boolean(column, value)
						default:
							converted[index] = value
						}
						if err != nil {
							return nil, err
						}
						if column == table.identity && table.identity != "" {
							number, err := standalonesqlite.Integer(column, value)
							if err != nil {
								return nil, err
							}
							highest = max(highest, number)
						}
					}
					return converted, nil
				},
			})
			if err != nil {
				return err
			}
			counts.Copied[table.name] = copied
			if table.identity != "" {
				if err := postgresstorage.ContinueNumberingAfter(ctx, tx, table.name, table.identity, highest); err != nil {
					return err
				}
				counts.NumberingContinuesAfter[table.name] = highest
			}
		}
		return nil
	})
	if err != nil {
		return ImportCounts{}, fmt.Errorf("importing multichat %s: %w", sqlitePath, err)
	}
	return counts, nil
}

// checkStandaloneTables refuses a file holding a table the import neither
// copies nor names as left behind, a copied table whose columns are not the
// ones it copies, and a row in a left-behind table that must be empty. It
// counts the rows left behind.
func checkStandaloneTables(ctx context.Context, source *sql.DB, counts ImportCounts) error {
	rows, err := source.QueryContext(ctx, `SELECT name FROM sqlite_master WHERE type = 'table' ORDER BY name`)
	if err != nil {
		return fmt.Errorf("listing the tables: %w", err)
	}
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			return err
		}
		names = append(names, name)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	copied := map[string]standaloneTable{}
	for _, table := range standaloneTables {
		copied[table.name] = table
	}
	found := map[string]bool{}
	for _, name := range names {
		found[name] = true
		if table, isCopied := copied[name]; isCopied {
			if err := standalonesqlite.CheckColumns(ctx, source, "multichat", name, table.columns); err != nil {
				return err
			}
			continue
		}
		leftBehind, known := tablesLeftBehind[name]
		if !known {
			return fmt.Errorf("it holds table %s, which the import neither copies nor knows to leave behind", name)
		}
		var held int64
		if err := source.QueryRowContext(ctx, `SELECT COUNT(*) FROM "`+name+`"`).Scan(&held); err != nil {
			return fmt.Errorf("counting %s: %w", name, err)
		}
		if held > 0 && !leftBehind.mayHoldRows {
			return fmt.Errorf("table %s holds %d rows, and the import leaves it behind (%s); copy them first", name, held, leftBehind.reason)
		}
		if held > 0 {
			counts.LeftBehind[name] = held
		}
	}
	var missing []string
	for name := range copied {
		if !found[name] {
			missing = append(missing, name)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		return fmt.Errorf("it has no table %s, so it is not a multichat database of the shape this import copies", strings.Join(missing, ", "))
	}
	return nil
}

// sqliteSequences answers the highest id SQLite's AUTOINCREMENT ever handed
// out in each table, which is above the highest row when the newest rows were
// deleted.
func sqliteSequences(ctx context.Context, source *sql.DB) (map[string]int64, error) {
	highest := map[string]int64{}
	rows, err := source.QueryContext(ctx, `SELECT name, seq FROM sqlite_sequence`)
	if err != nil {
		return nil, fmt.Errorf("reading sqlite_sequence: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		var sequence int64
		if err := rows.Scan(&name, &sequence); err != nil {
			return nil, err
		}
		highest[name] = sequence
	}
	return highest, rows.Err()
}

// standaloneTimeLayouts are the forms a time takes in multichat.db: what the
// mattn SQLite driver writes for a time.Time, and CURRENT_TIMESTAMP's.
var standaloneTimeLayouts = []string{
	"2006-01-02 15:04:05.999999999-07:00",
	"2006-01-02T15:04:05.999999999-07:00",
	"2006-01-02 15:04:05.999999999",
	"2006-01-02T15:04:05.999999999",
	"2006-01-02 15:04:05",
	"2006-01-02T15:04:05",
	"2006-01-02 15:04",
	"2006-01-02T15:04",
	"2006-01-02",
}

// standaloneTime reads one stored time. A time without a zone is UTC, as
// CURRENT_TIMESTAMP writes it.
func standaloneTime(column string, value any) (any, error) {
	switch typed := value.(type) {
	case nil:
		return nil, nil
	case time.Time:
		return typed.UTC(), nil
	case string:
		for _, layout := range standaloneTimeLayouts {
			if parsed, err := time.ParseInLocation(layout, typed, time.UTC); err == nil {
				return parsed.UTC(), nil
			}
		}
		return nil, fmt.Errorf("%s %q is not a time in any form multichat wrote", column, typed)
	case []byte:
		return standaloneTime(column, string(typed))
	}
	return nil, fmt.Errorf("%s holds %T, not a time", column, value)
}

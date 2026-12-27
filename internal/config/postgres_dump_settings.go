package config

import (
	"github.com/kayushkin/llm-bridge/msg"
	"github.com/kayushkin/llm-bridge/servicesettings"
)

// Keys of the settings of the Postgres dumps: the postgres_dump and
// postgres_restore_check background jobs, and the llm-bridge-server
// postgres-dump and postgres-restore-check commands.
const (
	SettingPostgresDumpsDirectory = "database.dumps.directory"
	SettingPostgresDumpsKeep      = "database.dumps.keep"
	// SettingPostgresDumpsMinimumFreeGigabytes is the room a dump and a
	// restore check leave on the disk they write to.
	SettingPostgresDumpsMinimumFreeGigabytes = "database.dumps.minimum_free_gigabytes"
	// SettingPostgresRestoreCheckExcludeSchemas names the schemas the
	// restore check leaves out.
	SettingPostgresRestoreCheckExcludeSchemas = "database.restore_check.exclude_schemas"
	// SettingPostgresMaximumConnectionsPerPool bounds each module's pool.
	SettingPostgresMaximumConnectionsPerPool = "database.maximum_connections_per_pool"
)

// postgresDumpSettingDefinitions declares the settings above.
func postgresDumpSettingDefinitions() []servicesettings.Definition {
	return []servicesettings.Definition{
		{Key: SettingPostgresDumpsDirectory, EnvironmentVariable: "LLMBRIDGE_DATABASE_DUMPS_DIRECTORY", Kind: msg.ServiceSettingKindPath, ValueType: msg.ServiceSettingValueTypeString,
			Description: "The folder postgres-dump writes each dump of the whole database into (one folder per dump, named by its time, with the row count of every table and the roles), and postgres-restore-check reads the newest from. The host's file backup copies it, which is how the dumps leave the machine. It names a place on a host, so it has no default; both commands refuse to run without it."},
		{Key: SettingPostgresDumpsKeep, EnvironmentVariable: "LLMBRIDGE_DATABASE_DUMPS_KEEP", Kind: msg.ServiceSettingKindBehavior, ValueType: msg.ServiceSettingValueTypeInteger, Default: "7",
			Description: "How many finished dumps postgres-dump keeps; after a new one finishes it removes the oldest beyond this number. At least 1."},
		{Key: SettingPostgresDumpsMinimumFreeGigabytes, EnvironmentVariable: "LLMBRIDGE_DATABASE_DUMPS_MINIMUM_FREE_GIGABYTES", Kind: msg.ServiceSettingKindBehavior, ValueType: msg.ServiceSettingValueTypeInteger, Editable: true, Default: "10",
			Description: "The gigabytes (a billion bytes each) a dump and a restore check leave free on the disk they write to, which the live database usually shares and stops writing without. A dump is expected to take what the newest one took, and a restore what the live tables it copies take; either refuses to start when that would leave less than this, and stops, removing what it wrote, when the disk falls below this while it runs. Read at each run."},
		{Key: SettingPostgresRestoreCheckExcludeSchemas, EnvironmentVariable: "LLMBRIDGE_DATABASE_RESTORE_CHECK_EXCLUDE_SCHEMAS", Kind: msg.ServiceSettingKindBehavior, ValueType: msg.ServiceSettingValueTypeStringList, Editable: true, Default: "session_log",
			Description: "The schemas the postgres_restore_check job leaves out of the restore and the comparison, so the scratch copy fits in the disk the database leaves free. session_log, the default, holds every session event and is most of the database. Empty restores everything. Read at each run; the postgres-restore-check command takes its own -exclude-schemas instead."},
		{Key: SettingPostgresMaximumConnectionsPerPool, EnvironmentVariable: "LLMBRIDGE_DATABASE_MAXIMUM_CONNECTIONS_PER_POOL", Kind: msg.ServiceSettingKindBehavior, ValueType: msg.ServiceSettingValueTypeInteger, Default: "10",
			Description: "How many connections each module's Postgres pool may hold open, unless the module sets its own bound (the session log's and the bridge's own writers hold one). Without a bound a burst opens a connection per caller, and about fifty pools could open more than max_connections allows, which refuses every module's next connection. GET /database/pools reports each pool's bound and the sum, which max_connections must exceed. Read at start; at least 1."},
	}
}

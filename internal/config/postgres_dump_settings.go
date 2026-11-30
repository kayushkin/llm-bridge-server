package config

import (
	"github.com/kayushkin/llm-bridge/msg"
	"github.com/kayushkin/llm-bridge/servicesettings"
)

// Keys of the settings of the Postgres dumps: llm-bridge-server postgres-dump
// and postgres-restore-check, which a scheduler job runs every night.
const (
	SettingPostgresDumpsDirectory = "database.dumps.directory"
	SettingPostgresDumpsKeep      = "database.dumps.keep"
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
		{Key: SettingPostgresMaximumConnectionsPerPool, EnvironmentVariable: "LLMBRIDGE_DATABASE_MAXIMUM_CONNECTIONS_PER_POOL", Kind: msg.ServiceSettingKindBehavior, ValueType: msg.ServiceSettingValueTypeInteger, Default: "10",
			Description: "How many connections each module's Postgres pool may hold open, unless the module sets its own bound (the session log's and the bridge's own writers hold one). Without a bound a burst opens a connection per caller, and about fifty pools could open more than max_connections allows, which refuses every module's next connection. GET /database/pools reports each pool's bound and the sum, which max_connections must exceed. Read at start; at least 1."},
	}
}

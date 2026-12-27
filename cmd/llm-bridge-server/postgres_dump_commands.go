package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/kayushkin/llm-bridge-server/internal/config"
	"github.com/kayushkin/llm-bridge-server/postgresstorage/postgresdumps"
)

// postgresDumpSettings reads the Postgres URL and the dump settings, refusing
// to go on without them.
func postgresDumpSettings() postgresdumps.Settings {
	cfg := config.Load()
	settings := postgresdumps.Settings{
		PostgresURL:      cfg.PostgresURL,
		Directory:        cfg.Settings.String(config.SettingPostgresDumpsDirectory),
		Keep:             cfg.Settings.Integer(config.SettingPostgresDumpsKeep),
		MinimumFreeBytes: int64(cfg.Settings.Integer(config.SettingPostgresDumpsMinimumFreeGigabytes)) * 1e9,
		Log:              os.Stdout,
	}
	if settings.PostgresURL == "" {
		importFailed(fmt.Errorf("%s is not set, so there is no database to dump", config.PostgresURLEnvironmentVariable))
	}
	if settings.Directory == "" {
		importFailed(fmt.Errorf("LLMBRIDGE_DATABASE_DUMPS_DIRECTORY is not set, so there is nowhere to keep dumps"))
	}
	return settings
}

// postgresDumpCmd: llm-bridge-server postgres-dump. Dumps the whole database
// and keeps the newest database.dumps.keep dumps.
func postgresDumpCmd(args []string) {
	flags := flag.NewFlagSet("postgres-dump", flag.ExitOnError)
	flags.Parse(args)
	dump, err := postgresdumps.Dump(context.Background(), postgresDumpSettings())
	if err != nil {
		importFailed(err)
	}
	fmt.Printf("dump: %s\n", dump)
}

// postgresRestoreCheckCmd: llm-bridge-server postgres-restore-check
// [-exclude-schemas a,b]. Restores the newest dump into a scratch database and
// compares every table's row count with the dump's manifest.
func postgresRestoreCheckCmd(args []string) {
	flags := flag.NewFlagSet("postgres-restore-check", flag.ExitOnError)
	excludeSchemas := flags.String("exclude-schemas", "", "comma list of schemas left out of the restore and the comparison, for a check that must fit in the disk the database leaves free")
	flags.Parse(args)
	var excluded []string
	for _, schema := range strings.Split(*excludeSchemas, ",") {
		if schema = strings.TrimSpace(schema); schema != "" {
			excluded = append(excluded, schema)
		}
	}
	result, err := postgresdumps.RestoreCheck(context.Background(), postgresDumpSettings(), excluded)
	for _, mismatch := range result.Mismatches {
		fmt.Printf("MISMATCH %s\n", mismatch)
	}
	if err != nil {
		importFailed(err)
	}
	fmt.Printf("restore check of %s: %d tables, every count the same (left out: %s)\n", result.Dump, result.TablesCompared, strings.Join(result.SchemasLeftOut, ", "))
}

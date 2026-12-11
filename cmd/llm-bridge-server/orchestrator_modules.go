package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"

	"github.com/kayushkin/llm-bridge-server/internal/config"
	"github.com/kayushkin/llm-bridge-server/internal/orchestrator/orchestratorstore"
	"github.com/kayushkin/llm-bridge-server/internal/server"
)

// enableOrchestrator opens the orchestrator's module and serves
// /orchestrator/ from it. main calls it once every module the orchestrator
// reads through the server's routes is open, since it starts reading them at
// once when orchestrator.enabled is on.
func enableOrchestrator(ctx context.Context, postgresURL string, srv *server.Server) (func(), error) {
	module, err := orchestratorstore.Module()
	if err != nil {
		return nil, fmt.Errorf("orchestrator: %w", err)
	}
	db, err := openPostgresModule(ctx, postgresURL, module)
	if err != nil {
		return nil, fmt.Errorf("orchestrator: %w", err)
	}
	srv.EnableOrchestrator(orchestratorstore.New(db))
	log.Printf("postgres: orchestrator open, served at /orchestrator/ (on only while %s is on)", config.SettingOrchestratorEnabled)
	return func() { db.Close() }, nil
}

// importOrchestratorCmd copies the standalone orchestratord's state directory
// into the orchestrator module, keeping every id, and prints the counts it
// copied. It refuses a module that already holds any row.
func importOrchestratorCmd(args []string) {
	const command = "import-orchestrator"
	flags := flag.NewFlagSet(command, flag.ExitOnError)
	stateDirectory := flags.String("state-directory", "", "orchestratord's state directory, holding state.json, the context folder and the jsonl logs (copy it while orchestratord is stopped)")
	if err := flags.Parse(args); err != nil {
		os.Exit(2)
	}
	if *stateDirectory == "" || flags.NArg() != 0 {
		fmt.Fprintf(os.Stderr, "usage: llm-bridge-server %s -state-directory <directory>\n", command)
		os.Exit(2)
	}
	cfg := config.Load()
	if cfg.PostgresURL == "" {
		fmt.Fprintf(os.Stderr, "error: %s is not set, so there is no module to import into\n", config.PostgresURLEnvironmentVariable)
		os.Exit(1)
	}
	ctx := context.Background()
	module, err := orchestratorstore.Module()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	db, err := openPostgresModule(ctx, cfg.PostgresURL, module)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	defer db.Close()
	counts, err := orchestratorstore.ImportStateDirectory(ctx, db, *stateDirectory)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: nothing was imported: %v\n", err)
		os.Exit(1)
	}
	report, err := json.MarshalIndent(counts, "", "  ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: the import finished, but its counts could not be written: %v\n", err)
		os.Exit(1)
	}
	fmt.Println(string(report))
}

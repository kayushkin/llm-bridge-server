package main

import (
	"context"
	"fmt"
	"log"
	"sort"

	"github.com/kayushkin/llm-bridge-server/internal/config"
	"github.com/kayushkin/llm-bridge-server/internal/server"
	"github.com/kayushkin/llm-bridge-server/internal/sessionlog"
	sessionlogserver "github.com/kayushkin/llm-bridge-server/internal/sessionlog/server"
	sessionlogstore "github.com/kayushkin/llm-bridge-server/internal/sessionlog/store"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/servicesettings"
)

// openSessionLogStore provisions, migrates and opens the session_log module
// (log-store) on the Postgres at url: its writer pool, and a read-only pool
// beside it.
func openSessionLogStore(ctx context.Context, url string, asynchronousCommit bool) (*sessionlogstore.Store, error) {
	module, err := sessionlogstore.Module()
	if err != nil {
		return nil, err
	}
	writerURL, err := sessionlogstore.WriterURL(url, asynchronousCommit)
	if err != nil {
		return nil, err
	}
	writer, err := openPostgresModule(ctx, writerURL, module)
	if err != nil {
		return nil, err
	}
	reader, err := sessionlogstore.OpenReader(ctx, url, module)
	if err != nil {
		writer.Close()
		return nil, err
	}
	return sessionlogstore.New(writer, reader), nil
}

// enableSessionLog opens log-store in Postgres and makes it this server's
// session event log, and the only copy of session events: its routes at
// /session-log/, the bridge's session routes answered from it, and every event
// the harness manager writes stored in it, in this process, with the
// session row or runner spawn the event describes written in the same
// transaction. It must run before any session starts or resumes, and
// startSessionLogPasses once file-store is open. The caller closes the
// server's store after its readers stop.
func enableSessionLog(ctx context.Context, cfg *config.Config, srv *server.Server, bridge *store.Store) (*sessionlogserver.Server, error) {
	sessionLogStore, err := openSessionLogStore(ctx, cfg.PostgresURL, cfg.Settings.Boolean(config.SettingSessionLogAsynchronousCommit))
	if err != nil {
		return nil, fmt.Errorf("log-store: %w", err)
	}
	module, err := sessionlogstore.Module()
	if err != nil {
		sessionLogStore.Close()
		return nil, err
	}
	if err := bridge.GrantSessionLogWrites(ctx, module.Role); err != nil {
		sessionLogStore.Close()
		return nil, err
	}
	logServer := sessionlogserver.New(sessionLogStore)
	logServer.SetMediaSizes(bridge.MediaSizesOfSessionFiles)
	srv.EnableSessionLog(logServer, logServer)
	log.Printf("postgres: log-store open, served at /session-log/ and as the session event log")
	singleCopy, err := sessionlog.OpenSingleCopy(ctx, bridge, logServer)
	if err != nil {
		sessionLogStore.Close()
		return nil, fmt.Errorf("session events: %w", err)
	}
	srv.UseSessionEventStore(singleCopy)
	numbering := singleCopy.Numbering()
	log.Printf("session events: the session log is the only copy, numbering from %d (the archived events table had handed out %d)",
		numbering.FirstEventID, numbering.BridgeDatabaseHighestEventID)

	return logServer, nil
}

// startSessionLogPasses gives the session log file-store, where the images and
// PDFs of its events are kept, and starts what it does beside the server's
// work and never before it: the repairs of the derived tables, each of which
// reads every session, and then the pass that takes the files out of events
// stored with them inside. It answers a function that stops the last and waits
// for it. Beside them it reads the size of the pictures shared before the
// server kept it. Until it has run no event stored without its files can be read, so
// it must run before anything reads one.
func startSessionLogPasses(settings *servicesettings.Registry, srv *server.Server, logServer *sessionlogserver.Server) (stop func(), err error) {
	fileKeeper, err := srv.SessionLogFileKeeper()
	if err != nil {
		return nil, fmt.Errorf("log-store: %w", err)
	}
	sessionLogStore := logServer.Store()
	sessionLogStore.SetFileKeeper(fileKeeper)
	go func() {
		rebuilt, err := sessionLogStore.RebuildMissingSessionRows()
		if err != nil {
			log.Printf("[log-store] ERROR: rebuilding missing sessions rows STOPPED: %v", err)
		} else if rebuilt > 0 {
			log.Printf("[log-store] rebuilt %d missing sessions rows from their events", rebuilt)
		}
		if err := logServer.BackfillTurnIndex(); err != nil {
			log.Printf("[log-store] ERROR: turn index backfill STOPPED: %v", err)
		}
	}()
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		if err := srv.MeasureStoredSessionMedia(ctx); err != nil && ctx.Err() == nil {
			log.Printf("[session-files] ERROR: reading the size of stored pictures and videos STOPPED: %v", err)
		}
	}()
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		err := sessionLogStore.KeepFilesOfStoredEvents(ctx, func() bool {
			return settings.Boolean(config.SettingSessionLogStoredFilesPassEnabled)
		})
		if err != nil && ctx.Err() == nil {
			log.Printf("[log-store] ERROR: taking the files out of stored events STOPPED until the next start: %v", err)
		}
	}()
	return func() {
		cancel()
		<-finished
	}, nil
}

// importLogStoreCmd copies a standalone log-store's SQLite file into the
// session_log module, keeping every event id, body and time and every derived
// table, and prints what it copied. It refuses a module that already holds
// any row.
func importLogStoreCmd(args []string) {
	sqlitePath := importArguments("import-session-log", "log-store", args)
	ctx := context.Background()
	module, err := sessionlogstore.Module()
	if err != nil {
		importFailed(err)
	}
	db, err := openPostgresModule(ctx, importPostgresURL(), module)
	if err != nil {
		importFailed(err)
	}
	defer db.Close()
	counts, err := sessionlogstore.ImportStandaloneDatabase(ctx, db, sqlitePath)
	if err != nil {
		importFailed(fmt.Errorf("nothing was imported: %w", err))
	}
	tables := make([]string, 0, len(counts.RowsByTable))
	for table := range counts.RowsByTable {
		tables = append(tables, table)
	}
	sort.Strings(tables)
	for _, table := range tables {
		fmt.Printf("%-32s %d\n", table+":", counts.RowsByTable[table])
	}
	fmt.Printf("events number on after %d; took %s\n", counts.LastEventNumber, counts.Took.Round(1e6))
}

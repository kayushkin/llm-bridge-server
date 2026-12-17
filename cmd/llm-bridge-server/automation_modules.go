package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"maps"
	"net/http"
	"net/url"
	"os"
	"slices"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/access/principals"
	"github.com/kayushkin/llm-bridge-server/internal/automation/backgroundwork/backgroundworkroutes"
	"github.com/kayushkin/llm-bridge-server/internal/automation/backgroundwork/repositorytasks"
	"github.com/kayushkin/llm-bridge-server/internal/automation/rules"
	"github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/api"
	schedulerconfig "github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/config"
	schedulercron "github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/cron"
	schedulerdb "github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/db"
	"github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/eventtriggerconsumer"
	"github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/eventtriggers"
	"github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/executor"
	"github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/logging"
	"github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/modelstoreroles"
	"github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/runstatus"
	"github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/sessionmodelrole"
	"github.com/kayushkin/llm-bridge-server/internal/config"
	"github.com/kayushkin/llm-bridge-server/internal/httproutes"
	"github.com/kayushkin/llm-bridge-server/internal/incomingmessages"
	"github.com/kayushkin/llm-bridge-server/internal/server"
	"github.com/kayushkin/llm-bridge/servicesettings"
)

// jobIsFollowed reports whether an enabled job's event trigger or an open
// session subscription waits for the job's runs to finish. Only such a job's
// runs go to the feed: about 12,000 runs finish a day here (measured
// 2026-12-07), nearly all of every-minute jobs nobody waits on, and the
// scheduler keeps every run itself.
func jobIsFollowed(ctx context.Context, store *schedulerdb.Store, srv *server.Server, jobID int64) (bool, error) {
	jobs, err := store.ListJobs()
	if err != nil {
		return false, err
	}
	for _, job := range jobs {
		if job.Enabled && job.EventTrigger != nil && eventtriggers.FollowsJob(*job.EventTrigger, jobID) {
			return true, nil
		}
	}
	subscriptions := srv.SessionSubscriptions()
	if subscriptions == nil {
		return false, fmt.Errorf("the session_subscriptions module is not open")
	}
	return subscriptions.FollowsJob(ctx, jobID)
}

// handOverFinishedRun hands the feed a scheduler_run_finished message. It
// gives up after ten seconds, since the run's job cannot run again until it
// returns.
func handOverFinishedRun(ctx context.Context, feed *incomingmessages.Feed, run incomingmessages.SchedulerRunFinished) error {
	body, err := json.Marshal(run)
	if err != nil {
		return err
	}
	accepting, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	_, err = feed.Accept(accepting, incomingmessages.SchedulerRunFinishedKind, body, "")
	return err
}

func openSchedulerModule(ctx context.Context, url string) (*sql.DB, error) {
	module, err := schedulerdb.Module()
	if err != nil {
		return nil, err
	}
	return openPostgresModule(ctx, url, module)
}

// enableAutomation opens the scheduler's and rule-store's modules in Postgres
// and serves them from srv at /scheduler/ and /rules/. Both always start, and
// each acts only while its stored switch is on at that moment:
// scheduler.runs.enabled for the cron ticks, run now and the event triggers,
// rules.reactor.enabled for the reactor. The scheduler runs the scheduled tasks
// of backgroundWork.Registry as built-in jobs, and GET /background-work
// describes every task from backgroundWork with the scheduler's jobs and the
// settings filled in. The returned function stops both and closes the pools.
func enableAutomation(ctx context.Context, cfg *config.Config, srv *server.Server, backgroundWork backgroundworkroutes.Dependencies) (func(), error) {
	closeScheduler, err := enableScheduler(ctx, cfg, srv, backgroundWork)
	if err != nil {
		return nil, err
	}
	closeRuleStore, err := enableRuleStore(ctx, cfg, srv)
	if err != nil {
		closeScheduler()
		return nil, err
	}
	return func() {
		closeRuleStore()
		closeScheduler()
	}, nil
}

// schedulerNotesURL is the notes address an agent job's prompt names:
// scheduler.notes_url when it is set, otherwise this server's own /notes at
// its listen address, so the address is decided in one place.
func schedulerNotesURL(cfg *config.Config) string {
	if notesURL := cfg.Settings.String(config.SettingSchedulerNotesURL); notesURL != "" {
		return notesURL
	}
	return httproutes.PublicBaseURL(cfg.ListenAddr) + "/notes"
}

func enableScheduler(ctx context.Context, cfg *config.Config, srv *server.Server, backgroundWork backgroundworkroutes.Dependencies) (func(), error) {
	settings := cfg.Settings
	notesURL := schedulerNotesURL(cfg)
	agentJobPrincipalID := settings.String(config.SettingSchedulerAgentJobPrincipalID)

	pool, err := openSchedulerModule(ctx, cfg.PostgresURL)
	if err != nil {
		return nil, fmt.Errorf("scheduler: %w", err)
	}
	store := schedulerdb.New(pool)
	var closers []func()
	closeAll := func() {
		for index := len(closers) - 1; index >= 0; index-- {
			closers[index]()
		}
		if err := pool.Close(); err != nil {
			log.Printf("postgres: closing the scheduler module: %v", err)
		}
	}
	fail := func(err error) (func(), error) {
		closeAll()
		return nil, fmt.Errorf("scheduler: %w", err)
	}

	// Model roles are checked with model-store, and agent jobs read sessions,
	// instances and harnesses, by direct calls into this process.
	roles := modelstoreroles.Checker{Roles: srv.SchedulerModelStoreRoles()}

	storedSettings, err := schedulerconfig.NewStoredSettingsRegistry()
	if err != nil {
		return fail(err)
	}
	if err := storedSettings.AttachStoredValues(store.ServiceSettingValues(), nil); err != nil {
		return fail(fmt.Errorf("stored settings: %w", err))
	}
	for _, key := range schedulerconfig.ModelRoleSettingKeys {
		storedSettings.SetValidator(key, roles.CheckRole)
	}
	if err := moveWorkerModelRolesToServerSettings(store.ServiceSettingValues(), settings); err != nil {
		return fail(err)
	}

	scheduler := schedulercron.New(store)
	// Read at every tick, run now and triggered run, so switching runs on or
	// off takes effect at once.
	scheduler.SetRunsSwitch(func() bool { return settings.Boolean(config.SettingSchedulerRunsEnabled) },
		config.SettingSchedulerRunsEnabled+" is off on this server")
	settings.OnChange(func(key string) {
		if key == config.SettingSchedulerRunsEnabled {
			log.Printf("scheduler: %s is now %t", key, settings.Boolean(key))
		}
	})
	logger := logging.New()
	// Jobs started by an incoming message read the incoming_messages module,
	// from the scheduler's own position for each kind, and every run that
	// finishes is handed to it when something follows its job.
	feed := srv.IncomingMessagesFeed()
	if feed == nil {
		return fail(fmt.Errorf("the incoming_messages module is not open, so no event trigger could fire; open it before the scheduler"))
	}
	handOverRun := func(run incomingmessages.SchedulerRunFinished) {
		followed, err := jobIsFollowed(ctx, store, srv, run.JobID)
		if err != nil {
			log.Printf("scheduler: ERROR whether anything follows job %d (%s): %v; its run %d goes to the feed", run.JobID, run.JobName, err, run.RunID)
		}
		if !followed && err == nil {
			return
		}
		if err := handOverFinishedRun(ctx, feed, run); err != nil {
			log.Printf("scheduler: ERROR run %d of job %d (%s) finished %s, and the feed was not told: %v", run.RunID, run.JobID, run.JobName, run.Status, err)
		}
	}
	scheduler.SetRunFinishedObserver(handOverRun)
	// Any run still marked running belongs to a process that is gone: only
	// this process runs jobs, and it has not started one yet.
	interrupted, err := store.ReconcileOrphanedRuns()
	if err != nil {
		return fail(fmt.Errorf("closing the runs the last process left going: %w", err))
	}
	for _, run := range interrupted {
		logger.LogJobFinish(run.JobID, run.JobName, run.Schedule, run.RunID, runstatus.Interrupted, run.Output, run.FinishedAt.Sub(run.StartedAt))
		handOverRun(incomingmessages.SchedulerRunFinished{RunID: run.RunID, JobID: run.JobID, JobName: run.JobName, Status: runstatus.Interrupted, StartedAt: run.StartedAt, FinishedAt: run.FinishedAt})
	}
	log.Printf("scheduler: %d runs were going when the last process stopped, and are interrupted", len(interrupted))
	scheduler.SetLogger(logger)
	// Agent jobs start their sessions through this server's session core, as
	// the principal the setting names.
	agents := executor.NewAgentExecutor(srv.SchedulerBridge(), notesURL, agentJobPrincipalID,
		func() string { return storedSettings.ModelRole(schedulerconfig.SettingAgentJobModelRole) },
		sessionmodelrole.SourcesChecker{Sources: srv.SchedulerModelRoleSources()})
	scheduler.SetAgentExecutor(agents)
	if agentJobPrincipalID == "" {
		log.Printf("scheduler: %s is empty, so agent jobs start sessions as no principal: their agents hold no token, and a job with a workspace fails its run", config.SettingSchedulerAgentJobPrincipalID)
	} else {
		log.Printf("scheduler: agent jobs start sessions as %s, and their prompts name notes at %s", agentJobPrincipalID, notesURL)
	}
	triggersContext, stopTriggers := context.WithCancel(ctx)
	closers = append(closers, stopTriggers)
	consumer := &eventtriggerconsumer.Consumer{Store: store, Starter: scheduler}
	if err := consumer.Start(triggersContext, feed); err != nil {
		return fail(fmt.Errorf("event triggers: %w", err))
	}

	// Every scheduled task gets its built-in job before the first tick.
	scheduler.SetBuiltinTasks(backgroundWork.Registry)
	if err := scheduler.EnsureBuiltinJobs(); err != nil {
		return fail(err)
	}
	if err := repositorytasks.ReconcileJobs(store, backgroundWork.Registry); err != nil {
		return fail(err)
	}
	if err := scheduler.Start(); err != nil {
		return fail(err)
	}
	closers = append(closers, scheduler.Stop)

	routes := api.New(store, scheduler, "", storedSettings, roles.CheckRole)
	routes.SetLogger(logger)
	srv.EnableScheduler(routes)
	srv.EnableSchedulerJobReferences(routes)
	backgroundWork.Jobs, backgroundWork.Scheduler, backgroundWork.Settings = store, scheduler, settings
	srv.EnableBackgroundWork(backgroundworkroutes.New(backgroundWork))
	log.Printf("postgres: scheduler open, served at /scheduler/; jobs run here while %s is on (now %t)",
		config.SettingSchedulerRunsEnabled, settings.Boolean(config.SettingSchedulerRunsEnabled))
	return closeAll, nil
}

// importSchedulerCmd copies a standalone scheduler's SQLite file into the
// scheduler module, keeping every job id, hold and run it copies, and prints
// how many rows it copied.
func importSchedulerCmd(args []string) {
	flags := flag.NewFlagSet("import-scheduler", flag.ExitOnError)
	sqlitePath := flags.String("sqlite", "", "the standalone scheduler's scheduler.db to copy (a copy of it, made with sqlite3 .backup, while the scheduler runs)")
	newestRunsPerJob := flags.Int("newest-runs-per-job", 0, "copy only each job's newest runs, this many; 0 copies every run. 100 or more answers every route as the standalone scheduler did")
	if err := flags.Parse(args); err != nil {
		os.Exit(2)
	}
	if *sqlitePath == "" || flags.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "usage: llm-bridge-server import-scheduler -sqlite <file> [-newest-runs-per-job <n>]")
		os.Exit(2)
	}
	ctx := context.Background()
	pool, err := openSchedulerModule(ctx, importPostgresURL())
	if err != nil {
		importFailed(err)
	}
	defer pool.Close()
	counts, err := schedulerdb.ImportStandaloneDatabase(ctx, pool, *sqlitePath, schedulerdb.ImportOptions{NewestRunsPerJob: *newestRunsPerJob})
	if err != nil {
		importFailed(fmt.Errorf("nothing was imported: %w", err))
	}
	fmt.Printf("jobs:                     %d\n", counts.Jobs)
	fmt.Printf("runs:                     %d (left behind: %d)\n", counts.Runs, counts.RunsLeftBehind)
	fmt.Printf("service_settings:         %d\n", counts.ServiceSettings)
	fmt.Printf("event_trigger_deliveries: %d\n", counts.EventTriggerDeliveries)
	fmt.Printf("numbering goes on after: job %d, run %d\n", counts.LastJobNumber, counts.LastRunNumber)
}

// ruleStoreEffectCallTimeout bounds one call a live rule makes to an owner.
const ruleStoreEffectCallTimeout = 30 * time.Second

func openRuleStoreModule(ctx context.Context, url string) (*sql.DB, error) {
	module, err := rules.Module()
	if err != nil {
		return nil, err
	}
	return openPostgresModule(ctx, url, module)
}

// enableRuleStore opens rule-store's module and serves it at /rules/. It
// reads sessions from this server and cards and entity tags from kanban-store,
// both in this process as the internal service, as the standalone rule-store
// read them with the two service tokens; so it runs after kanban-store is
// enabled. The reactor always starts and decides only while
// rules.reactor.enabled is on.
func enableRuleStore(ctx context.Context, cfg *config.Config, srv *server.Server) (func(), error) {
	settings := cfg.Settings
	sweepInterval := settings.Duration(config.SettingRulesSweepInterval)
	if sweepInterval <= 0 {
		return nil, fmt.Errorf("rule-store: %s is %s; it must be longer than nothing", config.SettingRulesSweepInterval, sweepInterval)
	}
	kanbanClient, err := srv.IssuesHTTPClientAsInternalService()
	if err != nil {
		return nil, fmt.Errorf("rule-store: %w", err)
	}
	pool, err := openRuleStoreModule(ctx, cfg.PostgresURL)
	if err != nil {
		return nil, fmt.Errorf("rule-store: %w", err)
	}
	store := rules.New(pool)

	// Sessions, cards and entity tags are read through the stores' Go
	// methods. The session feed is this server's /session-events, a stream
	// read through its own handler, and a live rule's calls are HTTP-shaped
	// by design (each names a method, a path and a body, and its run records
	// the answer's status), so both still go through this server's and
	// kanban-store's handlers in this process, as the internal service.
	bridgeBaseURL, _ := srv.HTTPClientToThisServer(0)
	_, bridgeStream := srv.HTTPClientToThisServer(0)
	feed := &rules.LLMBridge{BaseURL: bridgeBaseURL, Stream: bridgeStream}
	sessions := srv.RuleStoreSessions(feed)
	kanban := srv.RuleStoreKanban()
	_, effectsOnThisServer := srv.HTTPClientToThisServer(0)
	owners := rules.NewOwnerCalls(feed, &rules.KanbanStore{BaseURL: server.IssuesInProcessBaseURL})
	owners.Client = &http.Client{Timeout: ruleStoreEffectCallTimeout, Transport: transportByHost{
		hostOf(bridgeBaseURL):                 effectsOnThisServer.Transport,
		hostOf(server.IssuesInProcessBaseURL): kanbanClient.Transport,
	}}
	reactor := rules.NewReactor(store, sessions, kanban, owners, sweepInterval)
	reactor.SetSwitch(func() bool { return settings.Boolean(config.SettingRulesReactorEnabled) },
		config.SettingRulesReactorEnabled+" is off on this server")

	lifetime, stop := context.WithCancel(ctx)
	// A live run left applying by the last process stopped mid-way: only this
	// process runs the reactor. Its calls are not made again: the run says
	// which answered.
	interrupted, err := store.MarkInterruptedRuns()
	if err != nil {
		stop()
		pool.Close()
		return nil, fmt.Errorf("rule-store: marking the runs the last process left applying: %w", err)
	}
	go reactor.Run(lifetime)
	routes := http.NewServeMux()
	rules.RegisterHandlers(lifetime, routes, store, reactor, kanban)
	srv.EnableRules(routes)
	log.Printf("postgres: rule-store open, served at /rules/; its reactor sweeps every %s while %s is on (now %t); %d live runs were applying when the last process stopped, and are interrupted",
		sweepInterval, config.SettingRulesReactorEnabled, settings.Boolean(config.SettingRulesReactorEnabled), interrupted)
	return func() {
		stop()
		if err := pool.Close(); err != nil {
			log.Printf("postgres: closing the rule-store module: %v", err)
		}
	}, nil
}

// transportByHost carries each request with the transport of its URL's host,
// so one client reaches both owners a live rule calls, each in this process.
type transportByHost map[string]http.RoundTripper

func (transports transportByHost) RoundTrip(request *http.Request) (*http.Response, error) {
	transport, known := transports[request.URL.Host]
	if !known {
		return nil, fmt.Errorf("rule-store: no owner in this process answers %s", request.URL.Host)
	}
	return transport.RoundTrip(request)
}

func hostOf(baseURL string) string {
	parsed, err := url.Parse(baseURL)
	if err != nil {
		panic(fmt.Sprintf("the in-process base URL %q does not parse: %v", baseURL, err))
	}
	return parsed.Host
}

// importRuleStoreCmd copies a standalone rule-store's SQLite file into its
// module, keeping every id, and prints how many rows it copied.
func importRuleStoreCmd(args []string) {
	path := importArguments("import-rules", "rule-store", args)
	ctx := context.Background()
	pool, err := openRuleStoreModule(ctx, importPostgresURL())
	if err != nil {
		importFailed(err)
	}
	defer pool.Close()
	counts, err := rules.ImportStandaloneDatabase(ctx, pool, path)
	if err != nil {
		importFailed(fmt.Errorf("nothing was imported: %w", err))
	}
	fmt.Printf("rules:            %d\n", counts.Rules)
	fmt.Printf("rule_revisions:   %d\n", counts.Revisions)
	fmt.Printf("rule_activations: %d\n", counts.Activations)
	fmt.Printf("subjects:         %d\n", counts.Subjects)
	fmt.Printf("rule_runs:        %d\n", counts.Runs)
}

// principalsThatHoldServicePrincipalTokens answers every principal of a kind
// principal-store says holds service principal tokens, disabled ones
// included: the principals a background work task may act as, and the names
// of those a task acts as now.
func principalsThatHoldServicePrincipalTokens(directory *principals.Store) func(ctx context.Context) ([]*principals.Principal, error) {
	return func(ctx context.Context) ([]*principals.Principal, error) {
		var holders []*principals.Principal
		for _, kind := range principals.KindDefinitions {
			if !kind.HoldsServicePrincipalTokens {
				continue
			}
			listed, err := directory.List(ctx, principals.Filter{Kind: kind.Name, IncludeDisabled: true})
			if err != nil {
				return nil, err
			}
			holders = append(holders, listed...)
		}
		return holders, nil
	}
}

// schedulerStoredSettings is the scheduler's stored settings as the move
// reads and deletes them (schedulerdb.ServiceSettingValues).
type schedulerStoredSettings interface {
	Load() (map[string]string, error)
	Delete(key string) error
}

// moveWorkerModelRolesToServerSettings moves each worker program's model
// role, which the scheduler stored until 2026-12-11, into this server's own
// setting, then deletes the scheduler's row, so it moves once. A role the
// server refuses (one model-store no longer has) is logged and left in the
// scheduler for the next start to try again; the server's setting keeps its
// default meanwhile.
func moveWorkerModelRolesToServerSettings(stored schedulerStoredSettings, settings *servicesettings.Registry) error {
	held, err := stored.Load()
	if err != nil {
		return fmt.Errorf("read the scheduler's stored settings: %w", err)
	}
	for _, serverKey := range slices.Sorted(maps.Keys(config.BackgroundWorkModelRolesMovedFromScheduler)) {
		schedulerKey := config.BackgroundWorkModelRolesMovedFromScheduler[serverKey]
		value, isHeld := held[schedulerKey]
		if !isHeld {
			continue
		}
		if value != "" {
			if err := settings.Set(serverKey, value); err != nil {
				log.Printf("scheduler: ERROR moving model role %s = %q to this server's %s: %v; the scheduler keeps it, and the next start tries again", schedulerKey, value, serverKey, err)
				continue
			}
		}
		if err := stored.Delete(schedulerKey); err != nil {
			return err
		}
		log.Printf("scheduler: moved model role %s = %q to this server's setting %s", schedulerKey, value, serverKey)
	}
	return nil
}

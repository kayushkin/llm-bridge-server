package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/agents/evaluations"
	"github.com/kayushkin/llm-bridge-server/internal/agents/models"
	"github.com/kayushkin/llm-bridge-server/internal/agents/usage"
	"github.com/kayushkin/llm-bridge-server/internal/agents/usage/anthropic"
	"github.com/kayushkin/llm-bridge-server/internal/agents/usage/codex"
	"github.com/kayushkin/llm-bridge-server/internal/agents/usage/devin"
	usagestorehttpapi "github.com/kayushkin/llm-bridge-server/internal/agents/usage/httpapi"
	"github.com/kayushkin/llm-bridge-server/internal/agents/usage/limitsrefresh"
	"github.com/kayushkin/llm-bridge-server/internal/agents/usage/spend"
	"github.com/kayushkin/llm-bridge-server/internal/agents/usage/spendrefresh"
	"github.com/kayushkin/llm-bridge-server/internal/authstoreclient"
	"github.com/kayushkin/llm-bridge-server/internal/config"
	"github.com/kayushkin/llm-bridge-server/internal/server"
	sessionlogstore "github.com/kayushkin/llm-bridge-server/internal/sessionlog/store"
	"github.com/kayushkin/llm-bridge-server/internal/store"
)

// limitsStaleAfterIdleIntervals is how many idle intervals old a limits
// snapshot may be before the routes mark it stale: three missed reads in a
// row, as the standalone usage-store had it.
const limitsStaleAfterIdleIntervals = 3

// limitsRefreshCheckEvery is how often the limits refresher looks for a
// provider whose next read is due, as the standalone usage-store did.
const limitsRefreshCheckEvery = 15 * time.Second

// registryPriceOf reads a model's rates from the model registry.
func registryPriceOf(registry *models.Store) spend.PriceOf {
	return func(id string) (spend.Pricing, error) {
		model, err := registry.ResolveModel(id)
		if err != nil {
			return spend.Pricing{}, err
		}
		if model.InputCost <= 0 || model.OutputCost <= 0 {
			return spend.Pricing{}, fmt.Errorf("the registry has no price for %s", model.ID)
		}
		return spend.Pricing{InputUSDPerMTok: model.InputCost, OutputUSDPerMTok: model.OutputCost}, nil
	}
}

// modelStoreTokenUsage answers usage-store's GET /api/usage from model-store's
// old daily usage rows.
type modelStoreTokenUsage struct {
	models *models.Store
}

func (reader modelStoreTokenUsage) TokenUsageOverTheLastDays(days int) ([]usagestorehttpapi.TokenUsageTotals, error) {
	totals, err := reader.models.TokenUsageOverTheLastDays(days)
	if err != nil {
		return nil, err
	}
	answered := make([]usagestorehttpapi.TokenUsageTotals, len(totals))
	for index, row := range totals {
		answered[index] = usagestorehttpapi.TokenUsageTotals{Agent: row.Agent, Orchestrator: row.Orchestrator, Model: row.Model,
			Messages: int(row.Requests), InputTokens: row.InputTokens, OutputTokens: row.OutputTokens,
			TotalTokens: row.InputTokens + row.OutputTokens, CostUSD: row.CostUSD}
	}
	return answered, nil
}

// enableUsageAndEvalStores opens usage-store and eval-store in Postgres and
// serves them from srv. usage-store's limits refresher and spend refresher and
// eval-store's runner always start, and each acts only while its stored switch
// (usage.limits_refresh.enabled, usage.spend_refresh.enabled,
// evaluations.runs.enabled) is on at that moment. It answers the function that
// stops the loops and closes the pools, and why spend refresh can do nothing
// on this server whatever its switch says, or "" when it can.
func enableUsageAndEvalStores(ctx context.Context, cfg *config.Config, srv *server.Server, models *models.Store, sessions *store.Store, sessionLog *sessionlogstore.Store) (func(), string, error) {
	settings := cfg.Settings
	usageDB, err := openAgentsModule(ctx, cfg.PostgresURL, usage.Module)
	if err != nil {
		return nil, "", fmt.Errorf("usage-store: %w", err)
	}
	evalDB, err := openAgentsModule(ctx, cfg.PostgresURL, evaluations.Module)
	if err != nil {
		usageDB.Close()
		return nil, "", fmt.Errorf("eval-store: %w", err)
	}
	loops, stopLoops := context.WithCancel(ctx)
	var runner *evaluations.Runner
	closeAll := func() {
		stopLoops()
		if runner != nil {
			runner.Close()
		}
		if err := errors.Join(evalDB.Close(), usageDB.Close()); err != nil {
			log.Printf("postgres: closing usage-store and eval-store: %v", err)
		}
	}
	fail := func(err error) (func(), string, error) {
		closeAll()
		return nil, "", err
	}

	usageStore := usage.New(usageDB)
	// Only this process asks a provider to use a reset credit, so a try still
	// running now was cut off by the restart; it is marked so a person can
	// retry it with the same key.
	interruptedResetCreditUses, err := usageStore.InterruptRunningResetCreditUses()
	if err != nil {
		return fail(fmt.Errorf("usage-store: mark the reset credit uses a restart cut off: %w", err))
	}
	if interruptedResetCreditUses > 0 {
		log.Printf("usage-store: ERROR: %d tries to use a reset credit were running when the server stopped; each is marked interrupted, and the Usage page offers its retry", interruptedResetCreditUses)
	}
	idleInterval := settings.Duration(config.SettingUsageLimitsRefreshIdleInterval)
	watchedInterval := settings.Duration(config.SettingUsageLimitsRefreshWatchedInterval)
	watcherExpiry := settings.Duration(config.SettingUsageLimitsRefreshWatcherExpiry)
	for key, interval := range map[string]time.Duration{config.SettingUsageLimitsRefreshIdleInterval: idleInterval,
		config.SettingUsageLimitsRefreshWatchedInterval: watchedInterval, config.SettingUsageLimitsRefreshWatcherExpiry: watcherExpiry} {
		if interval <= 0 {
			return fail(fmt.Errorf("usage-store: %s is %s; it must be longer than nothing", key, interval))
		}
	}

	anthropicLimits := anthropic.New()
	var codexClient *codex.Client
	if command := settings.String(config.SettingUsageCodexCommand); command == "" {
		log.Printf("usage-store: codex limits are off: %s is not set", config.SettingUsageCodexCommand)
	} else if codexClient, err = codex.New(command, settings.Duration(config.SettingUsageCodexTimeout)); err != nil {
		log.Printf("usage-store: ERROR: codex limits are off: %v", err)
		codexClient = nil
	}
	var devinLimits *devin.Reader
	if directory := settings.String(config.SettingUsageDevinStatusDirectory); directory == "" {
		log.Printf("usage-store: devin limits are off: %s is not set", config.SettingUsageDevinStatusDirectory)
	} else {
		devinLimits = &devin.Reader{Directory: directory}
	}
	providers := []limitsrefresh.Provider{{
		Name:  "anthropic",
		Fetch: func(context.Context) (*usage.ProviderLimits, []byte, error) { return anthropicLimits.Fetch() },
	}}
	if codexClient != nil {
		providers = append(providers, limitsrefresh.Provider{Name: "codex", Fetch: codexClient.Read})
	}
	if devinLimits != nil {
		providers = append(providers, limitsrefresh.Provider{Name: "devin",
			Fetch: func(context.Context) (*usage.ProviderLimits, []byte, error) { return devinLimits.Read() }})
	}
	limitsRefresher := limitsrefresh.New(limitsrefresh.Intervals{Idle: idleInterval, Watched: watchedInterval, WatcherExpiry: watcherExpiry},
		usageStore.SaveLimits, providers)

	var collectors usagestorehttpapi.SpendCollectors
	var spendRefreshProblem string
	spendInterval := settings.Duration(config.SettingUsageSpendRefreshInterval)
	if spendInterval <= 0 {
		return fail(fmt.Errorf("usage-store: %s is %s; it must be longer than nothing", config.SettingUsageSpendRefreshInterval, spendInterval))
	}
	// The admin key is looked for once, at start, whatever the switch says, so
	// switching spend refresh on later needs no restart. Without one the switch
	// does nothing, and the background work page says why.
	if cfg.AuthStoreToken == "" {
		spendRefreshProblem = "auth_store.token is not set, so this server cannot find the Anthropic admin key and reads no spend; set it and restart"
		log.Printf("usage-store: spend collection is off: %s", spendRefreshProblem)
	} else {
		collector, err := spendrefresh.DiscoverAnthropicCollector(ctx, authstoreclient.New(cfg.AuthStoreURL, cfg.AuthStoreToken, "usage-store"), registryPriceOf(models))
		switch {
		case err != nil:
			spendRefreshProblem = fmt.Sprintf("looking for the Anthropic admin key at start failed: %v; restart to look again", err)
			log.Printf("usage-store: ERROR: spend collection is off: %s", spendRefreshProblem)
		case collector == nil:
			spendRefreshProblem = "auth-store held no Anthropic admin key at start; add one and restart"
			log.Printf("usage-store: ERROR: spend collection is off: %s", spendRefreshProblem)
		default:
			collectors.Anthropic = collector
		}
	}

	usageHandlers := usagestorehttpapi.New(usageStore, modelStoreTokenUsage{models: models}, anthropicLimits, codexClient, devinLimits, limitsRefresher,
		time.Duration(limitsStaleAfterIdleIntervals)*idleInterval, collectors)
	usageHandlers.UseSessionCosts(sessions, sessionLog)
	srv.EnableUsage(usageHandlers)
	go limitsRefresher.Run(loops, limitsRefreshCheckEvery, func() bool { return settings.Boolean(config.SettingUsageLimitsRefreshEnabled) })
	log.Printf("usage-store: reading limits every %s, every %s while the usage page is open, while %s is on (now %t; codex: %t, devin: %t)",
		idleInterval, watchedInterval, config.SettingUsageLimitsRefreshEnabled, settings.Boolean(config.SettingUsageLimitsRefreshEnabled), codexClient != nil, devinLimits != nil)
	if collectors.Anthropic != nil {
		go spendrefresh.Run(loops, usageStore, usageHandlers, collectors.Anthropic, spendInterval,
			func() bool { return settings.Boolean(config.SettingUsageSpendRefreshEnabled) })
		log.Printf("usage-store: reading per-key spend every %s while %s is on (now %t)", spendInterval, config.SettingUsageSpendRefreshEnabled, settings.Boolean(config.SettingUsageSpendRefreshEnabled))
	}

	defaultLimits, err := evaluations.ParseBudgetLimits(settings.StringMap(config.SettingEvaluationsDefaultBudgetLimits))
	if err != nil {
		return fail(fmt.Errorf("eval-store: %s: %w", config.SettingEvaluationsDefaultBudgetLimits, err))
	}
	evalStore := evaluations.New(evalDB)
	runner, err = srv.EnableEvaluations(evalStore, server.EvalStoreOptions{
		RunsEnabled:              func() bool { return settings.Boolean(config.SettingEvaluationsRunsEnabled) },
		OperationPollingInterval: settings.Duration(config.SettingEvaluationsOperationPollingInterval),
		Defaults: evaluations.RunDefaults{
			Concurrency:           settings.Integer(config.SettingEvaluationsDefaultConcurrency),
			BudgetLimits:          defaultLimits,
			BudgetCheckEveryCalls: settings.Integer(config.SettingEvaluationsBudgetCheckEveryCalls),
			AnswerTimeout:         settings.Duration(config.SettingEvaluationsAnswerTimeout),
			JudgeTimeout:          settings.Duration(config.SettingEvaluationsJudgeTimeout),
			OrganizationID:        settings.String(config.SettingEvaluationsOrganizationID),
		},
	})
	if err != nil {
		return fail(err)
	}
	// Only this process runs evaluations, so a run still marked going was cut
	// off by the last stop, whatever the switch says now.
	interrupted, err := evalStore.MarkInterruptedRuns()
	if err != nil {
		return fail(fmt.Errorf("eval-store: marking the runs the last process left going: %w", err))
	}
	log.Printf("eval-store: %d runs were going when this server last stopped, and are interrupted and can be resumed; runs start while %s is on (now %t)",
		interrupted, config.SettingEvaluationsRunsEnabled, settings.Boolean(config.SettingEvaluationsRunsEnabled))
	log.Printf("postgres: usage-store and eval-store open, served at /usage/ and /evaluations/")
	return closeAll, spendRefreshProblem, nil
}

func importUsageStoreCmd(args []string) {
	importAgentsStoreCmd("import-usage", args, usage.Module, func(ctx context.Context, db *sql.DB, path string) (any, error) {
		return usage.ImportStandaloneDatabase(ctx, db, path)
	})
}

// importEvalStoreCmd copies a standalone eval-store's file into its module.
// Its cases hold real mail; the command prints only how many rows it copied.
func importEvalStoreCmd(args []string) {
	importAgentsStoreCmd("import-evaluations", args, evaluations.Module, func(ctx context.Context, db *sql.DB, path string) (any, error) {
		return evaluations.ImportStandaloneDatabase(ctx, db, path)
	})
}

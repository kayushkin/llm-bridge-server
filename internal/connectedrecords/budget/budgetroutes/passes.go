package budgetroutes

// budget-store's passes, run in the server's process when their settings say so
// (internal/config/budget_store_settings.go). Each is off by default, since
// each writes into someone's books: bank sync brings in every linked bank's
// transactions through Plaid and pairs transfers, recurring bill detection
// suggests bills, interest matching links transactions to interests, and
// trip matching suggests the spending dated during each journey.
//
// A round runs every pass that is on once for each owner named in
// budget.passes.owner_principal_ids, in that owner's books only, so
// two owners' money is never matched together. Trip matching reads the
// owner's journeys from location-store in this process, narrowed to that
// owner. What a pass reports is logged as counts, never an amount or a
// description.

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/config"
	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/budget"
	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/locations"
	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/ownership"
	"github.com/kayushkin/llm-bridge/servicesettings"
)

// PassDependencies is what the passes read from the server that runs them.
type PassDependencies struct {
	// Settings is the server's declared settings, read at start.
	Settings *servicesettings.Registry
	// Locations is location-store, or nil while the server does not serve
	// it. Trip matching reads the owner's journeys there.
	Locations func() *locations.Store
}

// passSettings is what the passes read at start.
type passSettings struct {
	owners                []string
	interval              time.Duration
	bankSync              bool
	recurringBills        bool
	interests             bool
	trips                 bool
	tripHomeMarkers       []string
	tripTimeZone          *time.Location
	tripTimeZoneName      string
	tripLookbackDays      int
	plaidIsOn             bool
	locationStoreIsServed bool
}

func (settings passSettings) anyOn() bool {
	return settings.bankSync || settings.recurringBills || settings.interests || settings.trips
}

// checkPassSettings refuses a combination that could not run.
// With every pass off nothing is checked.
func checkPassSettings(settings passSettings) error {
	if !settings.anyOn() {
		return nil
	}
	var problems []string
	for _, owner := range settings.owners {
		if err := ownership.CheckPrincipalID(config.SettingBudgetPassesOwnerPrincipalIDs, owner); err != nil {
			problems = append(problems, err.Error())
		}
	}
	if settings.interval <= 0 {
		problems = append(problems, config.SettingBudgetPassesInterval+" must be longer than nothing")
	}
	if settings.bankSync && !settings.plaidIsOn {
		problems = append(problems, config.SettingBudgetBankSyncEnabled+" is on, and Plaid is off: "+config.SettingBudgetPlaidEnvironment+" is empty")
	}
	if settings.trips {
		if len(settings.tripHomeMarkers) == 0 {
			problems = append(problems, config.SettingBudgetTripMatchingHomeMarkers+" names no marker, and trip matching would suggest every charge made at home")
		}
		if settings.tripTimeZoneName == "" {
			problems = append(problems, config.SettingBudgetTripMatchingTimeZone+" is empty")
		} else if settings.tripTimeZone == nil {
			problems = append(problems, config.SettingBudgetTripMatchingTimeZone+" "+settings.tripTimeZoneName+" is not an IANA time zone")
		}
		if settings.tripLookbackDays <= 0 {
			problems = append(problems, config.SettingBudgetTripMatchingLookbackDays+" must be at least 1")
		}
		if !settings.locationStoreIsServed {
			problems = append(problems, "trip matching reads location-store, which this server does not serve: EnablePhotosAndLocations must run first")
		}
	}
	if len(problems) > 0 {
		return fmt.Errorf("budget-store passes: %s", strings.Join(problems, "; "))
	}
	return nil
}

// readPassSettings reads the settings and checks them.
func readPassSettings(module *Module, dependencies PassDependencies) (passSettings, error) {
	settings := readPassSettingsUnchecked(module, dependencies)
	return settings, checkPassSettings(settings)
}

// passSwitchKeys are the four stored switches of the passes, each a
// person may turn on with PUT /settings/{key}.
var passSwitchKeys = []string{config.SettingBudgetBankSyncEnabled, config.SettingBudgetRecurringBillDetectionEnabled,
	config.SettingBudgetInterestMatchingEnabled, config.SettingBudgetTripMatchingEnabled}

// CheckPassSwitches refuses, on write, turning on a pass whose settings the
// next start would refuse: the switches apply at the next start, and
// StartPasses stops a start whose settings could not run, so a switch turned
// on here without its settings would keep the server from starting. The
// server calls it after Enable.
func (routes *Routes) CheckPassSwitches(dependencies PassDependencies) error {
	module := routes.module.Load()
	if module == nil {
		return errors.New("budget-store passes: EnableBudget must run first")
	}
	for _, key := range passSwitchKeys {
		dependencies.Settings.SetValidator(key, func(value string) error {
			on, err := strconv.ParseBool(value)
			if err != nil {
				return err
			}
			if !on {
				return nil
			}
			settings := readPassSettingsUnchecked(module, dependencies)
			switch key {
			case config.SettingBudgetBankSyncEnabled:
				settings.bankSync = true
			case config.SettingBudgetRecurringBillDetectionEnabled:
				settings.recurringBills = true
			case config.SettingBudgetInterestMatchingEnabled:
				settings.interests = true
			case config.SettingBudgetTripMatchingEnabled:
				settings.trips = true
			}
			if err := checkPassSettings(settings); err != nil {
				return fmt.Errorf("the next start would refuse it: %w", err)
			}
			return nil
		})
	}
	return nil
}

// readPassSettingsUnchecked reads the settings as they are now.
func readPassSettingsUnchecked(module *Module, dependencies PassDependencies) passSettings {
	settings := passSettings{
		owners:                dependencies.Settings.StringList(config.SettingBudgetPassesOwnerPrincipalIDs),
		interval:              dependencies.Settings.Duration(config.SettingBudgetPassesInterval),
		bankSync:              dependencies.Settings.Boolean(config.SettingBudgetBankSyncEnabled),
		recurringBills:        dependencies.Settings.Boolean(config.SettingBudgetRecurringBillDetectionEnabled),
		interests:             dependencies.Settings.Boolean(config.SettingBudgetInterestMatchingEnabled),
		trips:                 dependencies.Settings.Boolean(config.SettingBudgetTripMatchingEnabled),
		tripHomeMarkers:       dependencies.Settings.StringList(config.SettingBudgetTripMatchingHomeMarkers),
		tripTimeZoneName:      dependencies.Settings.String(config.SettingBudgetTripMatchingTimeZone),
		tripLookbackDays:      dependencies.Settings.Integer(config.SettingBudgetTripMatchingLookbackDays),
		plaidIsOn:             module.Store.PlaidIsOn(),
		locationStoreIsServed: dependencies.Locations() != nil,
	}
	if settings.tripTimeZoneName != "" {
		if location, err := time.LoadLocation(settings.tripTimeZoneName); err == nil {
			settings.tripTimeZone = location
		}
	}
	return settings
}

// StartPasses checks the pass settings and, when any pass is on, runs rounds
// until ctx ends. It refuses settings that could not run, so the server does
// not start with a pass that would only fail. The server calls it after
// Enable.
func (routes *Routes) StartPasses(ctx context.Context, dependencies PassDependencies) error {
	module := routes.module.Load()
	if module == nil {
		return errors.New("budget-store passes: EnableBudget must run first")
	}
	settings, err := readPassSettings(module, dependencies)
	if err != nil {
		return err
	}
	if !settings.anyOn() {
		log.Printf("budget-store: no pass runs here (%s, %s, %s and %s are off)", config.SettingBudgetBankSyncEnabled,
			config.SettingBudgetRecurringBillDetectionEnabled, config.SettingBudgetInterestMatchingEnabled, config.SettingBudgetTripMatchingEnabled)
		return nil
	}
	if len(settings.owners) == 0 {
		log.Printf("budget-store: passes are on, and %s names no owner, so they run for nobody", config.SettingBudgetPassesOwnerPrincipalIDs)
		return nil
	}
	log.Printf("budget-store: passes (bank sync %t, recurring bills %t, interests %t, trips %t) run every %s for %d owners",
		settings.bankSync, settings.recurringBills, settings.interests, settings.trips, settings.interval, len(settings.owners))
	go func() {
		for {
			runPassRound(ctx, module.Store, settings, dependencies)
			select {
			case <-ctx.Done():
				return
			case <-time.After(settings.interval):
			}
		}
	}()
	return nil
}

// runPassRound runs every pass that is on for every owner. A pass
// that fails is logged and the round goes on: one owner's failure must not
// stop another's work, and the next round tries again.
func runPassRound(ctx context.Context, store *budget.Store, settings passSettings, dependencies PassDependencies) {
	for _, owner := range settings.owners {
		if ctx.Err() != nil {
			return
		}
		if err := runPassesForOwner(ctx, store, settings, dependencies, owner); err != nil {
			log.Printf("[budget-store-passes] ERROR owner %s: %v", owner, err)
		}
	}
}

// runPassesForOwner runs, in owner's books, each pass that is on,
// in the order the standalone store's scheduler jobs ran them: the bank sync
// first, so the others see the new transactions.
func runPassesForOwner(ctx context.Context, store *budget.Store, settings passSettings, dependencies PassDependencies, owner string) error {
	books, err := store.OpenLedger(ctx, owner)
	if err != nil {
		return err
	}
	var errs []error
	defer func() {
		if err := books.Close(); err != nil {
			log.Printf("[budget-store-passes] ERROR owner %s: %v", owner, err)
		}
	}()
	prefix := "[budget-store-passes] " + owner
	if settings.bankSync {
		if err := runBankSync(ctx, books, prefix); err != nil {
			errs = append(errs, fmt.Errorf("bank sync: %w", err))
		}
	}
	if settings.recurringBills {
		result, err := books.DetectRecurringBills()
		if err != nil {
			errs = append(errs, fmt.Errorf("recurring bill detection: %w", err))
		} else {
			log.Printf("%s recurring bills: %d suggested, %d updated, %d ended, %d resumed", prefix, result.Suggested, result.Updated, result.Ended, result.Resumed)
		}
	}
	if settings.interests {
		added, err := books.MatchInterests()
		if err != nil {
			errs = append(errs, fmt.Errorf("interest matching: %w", err))
		} else {
			log.Printf("%s interests: %d transactions added", prefix, added)
		}
	}
	if settings.trips {
		suggested, journeys, err := runTripMatching(ctx, books, settings, dependencies, owner)
		if err != nil {
			errs = append(errs, fmt.Errorf("trip matching: %w", err))
		} else {
			log.Printf("%s trips: %d suggested across %d journeys", prefix, suggested, journeys)
		}
	}
	return errors.Join(errs...)
}

// runBankSync syncs every linked bank, then pairs transfers and
// applies payee rules, as the standalone store's scheduler job did. A bank
// that failed is kept as its item's last_error, which GET
// /budget/plaid/items shows; the log names only how many failed.
func runBankSync(ctx context.Context, books *budget.Ledger, prefix string) error {
	synced, err := books.SyncPlaid(ctx)
	if err != nil {
		return err
	}
	log.Printf("%s bank sync: %d added, %d updated, %d voided, %d before sync start, %d in unmatched accounts, %d banks failed",
		prefix, synced.Added, synced.Updated, synced.Voided, synced.BeforeSyncStart, synced.UnmatchedAccount, len(synced.Errors))
	transfers, err := books.MatchTransfers()
	if err != nil {
		return fmt.Errorf("matching transfers: %w", err)
	}
	log.Printf("%s transfers: %d paired, %d moved without a partner", prefix, transfers.Paired, transfers.AssignedWithoutPartner)
	payees, err := books.ApplyPayeeRules()
	if err != nil {
		return fmt.Errorf("applying payee rules: %w", err)
	}
	log.Printf("%s payee rules: %d payees set, %d categories changed", prefix, payees.PayeesSet, payees.CategoriesChanged)
	if len(synced.Errors) > 0 {
		return fmt.Errorf("%d linked banks did not sync; GET /budget/plaid/items shows each one's last_error", len(synced.Errors))
	}
	return nil
}

// tripJourneyPage is how many journeys one read of location-store
// takes: its most.
const tripJourneyPage = 1000

// runTripMatching reads owner's journeys that ended in the lookback
// from location-store, narrowed to owner, and suggests the spending dated
// during each. Answers how many links it suggested and how many journeys it
// read.
func runTripMatching(ctx context.Context, books *budget.Ledger, settings passSettings, dependencies PassDependencies, owner string) (int, int, error) {
	locationStore := dependencies.Locations()
	if locationStore == nil {
		return 0, 0, errors.New("location-store is not served here")
	}
	since := time.Now().In(settings.tripTimeZone).AddDate(0, 0, -settings.tripLookbackDays)
	sinceDay := time.Date(since.Year(), since.Month(), since.Day(), 0, 0, 0, 0, settings.tripTimeZone)
	var journeys []budget.TripJourney
	for offset := 0; ; offset += tripJourneyPage {
		page, err := locationStore.ListTrips(ctx, ownership.OwnedBy(owner), locations.TripFilter{
			TimeFilter: locations.TimeFilter{From: sinceDay.Unix(), Limit: tripJourneyPage, Offset: offset},
			Kind:       locations.TripKindJourney,
		})
		if err != nil {
			return 0, 0, fmt.Errorf("reading journeys from location-store: %w", err)
		}
		for _, trip := range page {
			journeys = append(journeys, budget.TripJourney{ID: trip.ID, StartedAt: trip.StartedAt, EndedAt: trip.EndedAt})
		}
		if len(page) < tripJourneyPage {
			break
		}
	}
	suggested, err := books.SuggestForJourneys(journeys, settings.tripTimeZone, settings.tripHomeMarkers, sinceDay.Format("2006-01-02"))
	return suggested, len(journeys), err
}

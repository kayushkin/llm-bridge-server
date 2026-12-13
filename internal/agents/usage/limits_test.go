package usage

import "testing"

func windowMinutes(minutes int64) *int64 { return &minutes }

func TestLatestLimitsOfAProviderNeverReadIsNil(t *testing.T) {
	s := newTestStore(t)
	latest, err := s.LatestLimits("codex")
	if err != nil {
		t.Fatalf("LatestLimits: %v", err)
	}
	if latest != nil {
		t.Fatalf("a provider with no snapshot has no latest limits, got %+v", latest)
	}
}

func TestLatestLimitsRebuildsTheNewestSnapshotAcrossItsWindows(t *testing.T) {
	s := newTestStore(t)
	older := ProviderLimits{Provider: "anthropic", PlanType: "max", Tier: "tier-a", SnapshotAt: 100, Source: "api",
		Windows: map[string]*LimitWindow{"five_hour": {UsedPercent: 10}, "seven_day": {UsedPercent: 20}}}
	newer := ProviderLimits{Provider: "anthropic", PlanType: "max", Tier: "tier-b", SnapshotAt: 200, Source: "api",
		Windows: map[string]*LimitWindow{"five_hour": {UsedPercent: 30, WindowMinutes: windowMinutes(300)}, "seven_day": {UsedPercent: 40}}}
	for _, snapshot := range []ProviderLimits{older, newer} {
		if err := s.SaveLimits(snapshot, []byte(`{"raw":true}`)); err != nil {
			t.Fatalf("SaveLimits: %v", err)
		}
	}
	if err := s.SaveLimits(ProviderLimits{Provider: "codex", SnapshotAt: 300, Source: "app-server",
		Windows: map[string]*LimitWindow{"weekly": {UsedPercent: 99}}}, nil); err != nil {
		t.Fatalf("SaveLimits codex: %v", err)
	}

	latest, err := s.LatestLimits("anthropic")
	if err != nil {
		t.Fatalf("LatestLimits: %v", err)
	}
	if latest.SnapshotAt != 200 || latest.Tier != "tier-b" || len(latest.Windows) != 2 {
		t.Fatalf("want the snapshot at 200 with two windows, got %+v", latest)
	}
	if latest.Windows["five_hour"].UsedPercent != 30 || *latest.Windows["five_hour"].WindowMinutes != 300 {
		t.Fatalf("five_hour window: %+v", latest.Windows["five_hour"])
	}
	if latest.Windows["seven_day"].WindowMinutes != nil {
		t.Fatalf("a window saved with no length must come back with none: %+v", latest.Windows["seven_day"])
	}
}

func TestHistoryLimitsFiltersByWindowAndTimeAndKeepsTheLimit(t *testing.T) {
	s := newTestStore(t)
	for at := int64(1); at <= 5; at++ {
		if err := s.SaveLimits(ProviderLimits{Provider: "anthropic", SnapshotAt: at * 100, Source: "api",
			Windows: map[string]*LimitWindow{"five_hour": {UsedPercent: float64(at)}, "seven_day": {UsedPercent: float64(at * 10)}}}, nil); err != nil {
			t.Fatalf("SaveLimits: %v", err)
		}
	}
	rows, err := s.HistoryLimits(LimitHistoryFilter{Provider: "anthropic", Window: "seven_day", Since: 200, Until: 400, Limit: 2})
	if err != nil {
		t.Fatalf("HistoryLimits: %v", err)
	}
	if len(rows) != 2 || rows[0].SnapshotAt != 200 || rows[1].SnapshotAt != 300 || rows[0].UsedPercent != 20 {
		t.Fatalf("want seven_day at 200 and 300, oldest first, got %+v", rows)
	}
	if _, err := s.HistoryLimits(LimitHistoryFilter{}); err == nil {
		t.Fatal("a history with no provider must be refused")
	}
}

func TestHistoryLimitsListsTheWindowsOfOneReadingByName(t *testing.T) {
	s := newTestStore(t)
	for attempt := 0; attempt < 5; attempt++ {
		if err := s.SaveLimits(ProviderLimits{Provider: "anthropic", SnapshotAt: int64(100 + attempt), Source: "api",
			Windows: map[string]*LimitWindow{"seven_day": {UsedPercent: 1}, "five_hour": {UsedPercent: 2}, "seven_day_opus": {UsedPercent: 3}}}, nil); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := s.HistoryLimits(LimitHistoryFilter{Provider: "anthropic"})
	if err != nil {
		t.Fatal(err)
	}
	for index, row := range rows {
		want := []string{"five_hour", "seven_day", "seven_day_opus"}[index%3]
		if row.WindowKey != want || row.SnapshotAt != int64(100+index/3) {
			t.Fatalf("row %d is %s at %d, want %s at %d", index, row.WindowKey, row.SnapshotAt, want, 100+index/3)
		}
	}
}

func TestLatestLimitsKeepsAWindowCountedInUnits(t *testing.T) {
	s := newTestStore(t)
	used, limit := 34.5, 1200.0
	if err := s.SaveLimits(ProviderLimits{Provider: "devin", SnapshotAt: 100, Source: "devin-cli-cache",
		Windows: map[string]*LimitWindow{"cycle": {UsedPercent: 2.875, Used: &used, Limit: &limit, Unit: "ACU"}}}, nil); err != nil {
		t.Fatalf("SaveLimits: %v", err)
	}
	latest, err := s.LatestLimits("devin")
	if err != nil {
		t.Fatalf("LatestLimits: %v", err)
	}
	window := latest.Windows["cycle"]
	if window.Used == nil || *window.Used != 34.5 || window.Limit == nil || *window.Limit != 1200 || window.Unit != "ACU" {
		t.Fatalf("cycle window = %+v; want 34.5 of 1200 ACU", window)
	}
	if err := s.SaveLimits(ProviderLimits{Provider: "anthropic", SnapshotAt: 100, Source: "api",
		Windows: map[string]*LimitWindow{"five_hour": {UsedPercent: 10}}}, nil); err != nil {
		t.Fatalf("SaveLimits: %v", err)
	}
	if percentOnly, err := s.LatestLimits("anthropic"); err != nil || percentOnly.Windows["five_hour"].Used != nil || percentOnly.Windows["five_hour"].Unit != "" {
		t.Fatalf("a percent-only window came back with amounts: %+v, %v", percentOnly, err)
	}
}

// The history carries what the latest snapshot does: Devin's ACUs and a scoped
// window's scope, not only the percent.
func TestHistoryLimitsKeepsUnitsAndScope(t *testing.T) {
	s := newTestStore(t)
	used, limit := 34.5, 1200.0
	if err := s.SaveLimits(ProviderLimits{Provider: "devin", SnapshotAt: 100, Source: "devin-cli-cache",
		Windows: map[string]*LimitWindow{"cycle": {UsedPercent: 2.875, Used: &used, Limit: &limit, Unit: "ACU"}}}, nil); err != nil {
		t.Fatalf("SaveLimits devin: %v", err)
	}
	if err := s.SaveLimits(ProviderLimits{Provider: "anthropic", SnapshotAt: 100, Source: "api",
		Windows: map[string]*LimitWindow{
			"seven_day":           {UsedPercent: 62},
			"weekly_scoped_fable": {UsedPercent: 44.3, Scope: &LimitScope{Kind: "weekly_scoped", ModelLabel: "Fable"}},
		}}, nil); err != nil {
		t.Fatalf("SaveLimits anthropic: %v", err)
	}

	devinRows, err := s.HistoryLimits(LimitHistoryFilter{Provider: "devin"})
	if err != nil || len(devinRows) != 1 {
		t.Fatalf("devin history = %+v, %v", devinRows, err)
	}
	if row := devinRows[0]; row.Used == nil || *row.Used != 34.5 || row.Limit == nil || *row.Limit != 1200 || row.Unit != "ACU" {
		t.Fatalf("devin history row = %+v; want 34.5 of 1200 ACU", row)
	}

	anthropicRows, err := s.HistoryLimits(LimitHistoryFilter{Provider: "anthropic"})
	if err != nil || len(anthropicRows) != 2 {
		t.Fatalf("anthropic history = %+v, %v", anthropicRows, err)
	}
	if anthropicRows[0].WindowKey != "seven_day" || anthropicRows[0].Scope != nil {
		t.Fatalf("seven_day row = %+v; want no scope", anthropicRows[0])
	}
	if scope := anthropicRows[1].Scope; scope == nil || scope.Kind != "weekly_scoped" || scope.ModelLabel != "Fable" || scope.ModelID != "" {
		t.Fatalf("Fable row scope = %+v", scope)
	}

	latest, err := s.LatestLimits("anthropic")
	if err != nil {
		t.Fatal(err)
	}
	if latest.Windows["seven_day"].Scope != nil || latest.Windows["weekly_scoped_fable"].Scope == nil || latest.Windows["weekly_scoped_fable"].Scope.ModelLabel != "Fable" {
		t.Fatalf("latest windows = %+v / %+v", latest.Windows["seven_day"], latest.Windows["weekly_scoped_fable"].Scope)
	}
}

func TestHistoryLimitsRefusesNegativeBounds(t *testing.T) {
	s := newTestStore(t)
	for _, filter := range []LimitHistoryFilter{
		{Provider: "anthropic", Since: -1},
		{Provider: "anthropic", Until: -1},
		{Provider: "anthropic", Limit: -1},
	} {
		if _, err := s.HistoryLimits(filter); err == nil {
			t.Errorf("HistoryLimits(%+v) accepted a negative bound", filter)
		}
	}
}

func TestAScopeWithNoKindIsRefused(t *testing.T) {
	s := newTestStore(t)
	err := s.SaveLimits(ProviderLimits{Provider: "anthropic", SnapshotAt: 100, Source: "api",
		Windows: map[string]*LimitWindow{"weekly_scoped_fable": {UsedPercent: 1, Scope: &LimitScope{ModelLabel: "Fable"}}}}, nil)
	if err == nil {
		t.Fatal("a scope with no kind was saved")
	}
}

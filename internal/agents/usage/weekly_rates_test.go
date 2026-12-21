package usage

import (
	"reflect"
	"testing"
)

func TestWeeklyRatesSeparatePlanTierAndUnexpectedResets(t *testing.T) {
	h := hourSeconds
	for _, test := range []struct {
		name   string
		change func(*LimitHistoryRow)
	}{
		{"tier", func(r *LimitHistoryRow) { r.Tier = "larger" }},
		{"plan", func(r *LimitHistoryRow) { r.PlanType = "other" }},
		{"meter falls with same plan and reset time", func(r *LimitHistoryRow) { r.UsedPercent = 0 }},
		{"new window even though percent rose", func(r *LimitHistoryRow) { r.ResetsAt = expiresAt(200 * h) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			history := []LimitHistoryRow{
				{SnapshotAt: h, UsedPercent: 0, ResetsAt: expiresAt(168 * h)},
				{SnapshotAt: 2 * h, UsedPercent: 10, ResetsAt: expiresAt(168*h + 1)},
				{SnapshotAt: 3 * h, UsedPercent: 20, ResetsAt: expiresAt(168 * h)},
			}
			test.change(&history[2])
			last := history[2]
			last.SnapshotAt += h
			last.UsedPercent += 2
			history = append(history, last)
			costs := map[int64]float64{h: 10, 2 * h: 500, 3 * h: 20, 4 * h: 30}
			rates := WeeklyRates(history, nil, costs)
			if len(rates) != 2 || *rates[0].WeeklyUSD() != 100 || rates[1].WeeklyUSD() != nil {
				t.Fatalf("old rate leaked into new window: %+v", rates)
			}
			last.SnapshotAt += h
			last.UsedPercent += 3
			rates = WeeklyRates(append(history, last), nil, costs)
			if *rates[1].WeeklyUSD() != 1000 {
				t.Fatalf("rates = %+v", rates)
			}
			var share SessionWeeklyShare
			share.ApplyPreviousCosts(rates, []float64{0, 5})
			if share.PreviousUSD != 5 || *share.PreviousPercent != 5 {
				t.Fatalf("previous share = %+v", share)
			}
		})
	}
}

func TestKnownResetCanUsePriorRateButNeverTheCrossingHour(t *testing.T) {
	h := hourSeconds
	for _, credit := range []bool{false, true} {
		at := 2*h + 1200
		history := []LimitHistoryRow{
			{SnapshotAt: h, UsedPercent: 0},
			{SnapshotAt: 2 * h, UsedPercent: 12},
			{SnapshotAt: at + 30, UsedPercent: 25},
			{SnapshotAt: 3 * h, UsedPercent: 25},
			{SnapshotAt: 4 * h, UsedPercent: 27},
		}
		var resets []int64
		if credit {
			resets = []int64{at}
		} else {
			history[1].ResetsAt = &at
		}
		rates := WeeklyRates(history, resets, map[int64]float64{h: 120, 2 * h: 900, 3 * h: 20})
		if len(rates) != 2 || rates[1].Start != at || rates[1].Percent != 14 || rates[1].USD != 140 {
			t.Fatalf("credit=%t rates=%+v", credit, rates)
		}
	}
}

func TestWeeklyRateOmitsUnpricedAndSaturatedHours(t *testing.T) {
	h := hourSeconds
	history := []LimitHistoryRow{
		{SnapshotAt: h, UsedPercent: 0, ResetsAt: expiresAt(101 * h)},
		{SnapshotAt: 2 * h, UsedPercent: 0, ResetsAt: expiresAt(102 * h)},
		{SnapshotAt: 3 * h, UsedPercent: 90},
		{SnapshotAt: 4 * h, UsedPercent: 90},
		{SnapshotAt: 5 * h, UsedPercent: 95},
		{SnapshotAt: 6 * h, UsedPercent: 100},
	}
	rates := WeeklyRates(history, nil, map[int64]float64{3 * h: 10, 4 * h: 40, 5 * h: 500})
	if len(rates) != 1 || rates[0].Percent != 5 || rates[0].USD != 50 {
		t.Fatalf("rates=%+v", rates)
	}
}

func TestOnlySuccessfulResetCreditsCount(t *testing.T) {
	s := newTestStore(t)
	var reset int64
	for _, outcome := range []string{"reset", "nothingToReset", "noCredit", "alreadyRedeemed"} {
		use, err := s.BeginResetCreditUse("codex", outcome, "test", "principal_000001")
		if err != nil {
			t.Fatal(err)
		}
		answer, err := s.FinishResetCreditUse(use.ID, outcome)
		if err != nil {
			t.Fatal(err)
		}
		if outcome == "reset" {
			reset = *answer.FinishedAt
		}
	}
	resets, err := s.SuccessfulResets(t.Context(), "codex", 0)
	if err != nil || !reflect.DeepEqual(resets, []int64{reset}) {
		t.Fatalf("got %v, %v", resets, err)
	}
}

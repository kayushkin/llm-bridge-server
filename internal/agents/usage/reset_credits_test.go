package usage

import (
	"errors"
	"testing"
)

func codexSnapshot(at int64, credits *ResetCredits) ProviderLimits {
	return ProviderLimits{
		Provider: "codex", SnapshotAt: at, Source: "app-server", PlanType: "prolite",
		Windows:      map[string]*LimitWindow{"weekly": {UsedPercent: 51}},
		ResetCredits: credits,
	}
}

func expiresAt(at int64) *int64 { return &at }

func TestReadingsKeepTheirResetCredits(t *testing.T) {
	store := newTestStore(t)
	listed := &ResetCredits{AvailableCount: 2, Credits: []ResetCredit{
		{ID: "first", ResetType: "codexRateLimits", Status: "available", GrantedAt: 10, ExpiresAt: expiresAt(20), Title: "Full reset", Description: "granted"},
		{ID: "second", ResetType: "codexRateLimits", Status: "redeeming", GrantedAt: 11},
	}}
	if err := store.SaveLimits(codexSnapshot(100, listed), nil); err != nil {
		t.Fatalf("SaveLimits: %v", err)
	}
	latest, err := store.LatestLimits("codex")
	if err != nil {
		t.Fatalf("LatestLimits: %v", err)
	}
	got := latest.ResetCredits
	if got == nil || got.AvailableCount != 2 || len(got.Credits) != 2 {
		t.Fatalf("reset credits = %+v", got)
	}
	if first := got.Credits[0]; first.ID != "first" || first.Title != "Full reset" || first.Description != "granted" ||
		first.ExpiresAt == nil || *first.ExpiresAt != 20 || first.GrantedAt != 10 {
		t.Errorf("first = %+v", first)
	}
	if second := got.Credits[1]; second.ID != "second" || second.Status != "redeeming" || second.ExpiresAt != nil {
		t.Errorf("second = %+v, want the provider's order kept", second)
	}
	if _, ok := latest.AvailableResetCredit("second"); ok {
		t.Error("a credit being redeemed was offered as available")
	}
	if credit, ok := latest.AvailableResetCredit("first"); !ok || credit.ID != "first" {
		t.Errorf("AvailableResetCredit(first) = %+v, %t", credit, ok)
	}
}

// A count alone, an empty list and no word at all are three different answers.
func TestReadingsKeepACountAloneApartFromAnEmptyListAndFromNothing(t *testing.T) {
	store := newTestStore(t)
	for at, credits := range map[int64]*ResetCredits{
		100: {AvailableCount: 3},
		200: {AvailableCount: 0, Credits: []ResetCredit{}},
		300: nil,
	} {
		if err := store.SaveLimits(codexSnapshot(at, credits), nil); err != nil {
			t.Fatalf("SaveLimits at %d: %v", at, err)
		}
	}
	countAlone, found, err := store.resetCreditsAt("codex", 100)
	if err != nil || !found || countAlone.AvailableCount != 3 || countAlone.Credits != nil {
		t.Errorf("count alone = %+v, %t, %v", countAlone, found, err)
	}
	empty, found, err := store.resetCreditsAt("codex", 200)
	if err != nil || !found || empty.Credits == nil || len(empty.Credits) != 0 {
		t.Errorf("empty list = %+v, %t, %v", empty, found, err)
	}
	latest, err := store.LatestLimits("codex")
	if err != nil || latest.ResetCredits != nil {
		t.Errorf("latest = %+v, %v; want a reading that said nothing to carry no reset credits", latest, err)
	}
}

func TestASecondReadingInTheSameSecondReplacesTheFirstsCredits(t *testing.T) {
	store := newTestStore(t)
	first := &ResetCredits{AvailableCount: 1, Credits: []ResetCredit{{ID: "a", ResetType: "codexRateLimits", Status: "available", GrantedAt: 1}}}
	second := &ResetCredits{AvailableCount: 0, Credits: []ResetCredit{}}
	for _, credits := range []*ResetCredits{first, second} {
		if err := store.SaveLimits(codexSnapshot(100, credits), nil); err != nil {
			t.Fatalf("SaveLimits: %v", err)
		}
	}
	latest, err := store.LatestLimits("codex")
	if err != nil || latest.ResetCredits.AvailableCount != 0 || len(latest.ResetCredits.Credits) != 0 {
		t.Errorf("latest = %+v, %v; want the second reading's credits", latest.ResetCredits, err)
	}
}

func TestOnlyOneTryRunsAtATimeForAProvider(t *testing.T) {
	store := newTestStore(t)
	first, err := store.BeginResetCreditUse("codex", "a", "Full reset", "principal_000001")
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	if first.State != ResetCreditUseRunning || first.IdempotencyKey == "" || first.RequestedByPrincipalID != "principal_000001" {
		t.Errorf("first = %+v", first)
	}
	if _, err := store.BeginResetCreditUse("codex", "b", "", "principal_000001"); !errors.Is(err, ErrResetCreditUseRunning) {
		t.Fatalf("second Begin while the first runs: err = %v, want ErrResetCreditUseRunning", err)
	}
	answered, err := store.FinishResetCreditUse(first.ID, "reset")
	if err != nil || answered.State != ResetCreditUseAnswered || answered.Outcome != "reset" || answered.FinishedAt == nil {
		t.Fatalf("Finish = %+v, %v", answered, err)
	}
	next, err := store.BeginResetCreditUse("codex", "b", "", "principal_000001")
	if err != nil {
		t.Fatalf("Begin after the first was answered: %v", err)
	}
	if next.IdempotencyKey == first.IdempotencyKey {
		t.Error("a new attempt reused the last attempt's idempotency key")
	}
}

func TestARetryKeepsTheAttemptsKeyAndHappensOnce(t *testing.T) {
	store := newTestStore(t)
	first, err := store.BeginResetCreditUse("codex", "a", "Full reset", "principal_000001")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.RetryResetCreditUse(first.ID, "principal_000001"); !errors.Is(err, ErrResetCreditUseNotRetryable) {
		t.Errorf("retry of a running try: err = %v", err)
	}
	failed, err := store.FailResetCreditUse(first.ID, "codex app-server: timed out")
	if err != nil || failed.State != ResetCreditUseFailed || failed.Error == "" {
		t.Fatalf("Fail = %+v, %v", failed, err)
	}
	retry, err := store.RetryResetCreditUse(first.ID, "principal_000002")
	if err != nil {
		t.Fatalf("Retry: %v", err)
	}
	if retry.IdempotencyKey != first.IdempotencyKey || retry.RetryOfID == nil || *retry.RetryOfID != first.ID ||
		retry.CreditID != "a" || retry.CreditTitle != "Full reset" || retry.RequestedByPrincipalID != "principal_000002" {
		t.Errorf("retry = %+v", retry)
	}
	if _, err := store.FinishResetCreditUse(retry.ID, "alreadyRedeemed"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.RetryResetCreditUse(first.ID, "principal_000001"); !errors.Is(err, ErrResetCreditUseNotRetryable) {
		t.Errorf("second retry of one try: err = %v, want ErrResetCreditUseNotRetryable", err)
	}
	if _, err := store.RetryResetCreditUse(retry.ID, "principal_000001"); !errors.Is(err, ErrResetCreditUseNotRetryable) {
		t.Errorf("retry of an answered try: err = %v, want ErrResetCreditUseNotRetryable", err)
	}
	if _, err := store.RetryResetCreditUse(999999, "principal_000001"); !errors.Is(err, ErrResetCreditUseNotFound) {
		t.Errorf("retry of no try: err = %v, want ErrResetCreditUseNotFound", err)
	}
	uses, err := store.ResetCreditUses("codex", 10)
	if err != nil || len(uses) != 2 || uses[0].ID != retry.ID || uses[1].ID != first.ID {
		t.Errorf("uses = %+v, %v; want newest first", uses, err)
	}
}

func TestATryRunningAtStartIsMarkedInterruptedAndCanBeRetried(t *testing.T) {
	store := newTestStore(t)
	running, err := store.BeginResetCreditUse("codex", "a", "", "principal_000001")
	if err != nil {
		t.Fatal(err)
	}
	marked, err := store.InterruptRunningResetCreditUses()
	if err != nil || marked != 1 {
		t.Fatalf("InterruptRunningResetCreditUses = %d, %v", marked, err)
	}
	uses, err := store.ResetCreditUses("codex", 1)
	if err != nil || uses[0].State != ResetCreditUseInterrupted || uses[0].Error == "" {
		t.Fatalf("uses = %+v, %v", uses, err)
	}
	retry, err := store.RetryResetCreditUse(running.ID, "principal_000001")
	if err != nil || retry.IdempotencyKey != running.IdempotencyKey {
		t.Errorf("retry = %+v, %v", retry, err)
	}
}

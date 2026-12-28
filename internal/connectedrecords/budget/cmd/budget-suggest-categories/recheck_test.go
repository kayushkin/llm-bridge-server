package main

import (
	"strings"
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/budget"
)

func TestCombineReadingsChangesOnlyWhatBothModelsGiveAnotherCategory(t *testing.T) {
	const has, other, third = "category_000001", "category_000002", "category_000003"
	paths := map[string]string{has: "Food", other: "Home", third: "Travel"}
	cases := []struct {
		name, first, second string
		wantCategory        string
		wantReview          bool
		wantTotals          recheckTotals
	}{
		{"both agree with the books", has, has, has, false, recheckTotals{Confirmed: 1}},
		{"one agrees with the books", other, has, has, false, recheckTotals{Confirmed: 1}},
		{"both give another", other, other, other, false, recheckTotals{BothGiveAnother: 1}},
		{"two different others", other, third, "", true, recheckTotals{ReadersDiffer: 1}},
		{"one names another, one cannot tell", other, "", "", true, recheckTotals{ReadersDiffer: 1}},
		{"both say only a person knows", "", "", "", false, recheckTotals{NeitherCanTell: 1}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			batch := []budget.RecheckCandidate{{SuggestionCandidate: budget.SuggestionCandidate{TransactionID: "transaction_000001"}, CategoryID: has}}
			readings := [2]reading{
				{operationID: "operation_a", model: "model-a", suggestions: []budget.SuggestionInput{{TransactionID: "transaction_000001", CategoryID: c.first, Confidence: 0.9}}},
				{operationID: "operation_b", model: "model-b", suggestions: []budget.SuggestionInput{{TransactionID: "transaction_000001", CategoryID: c.second, Confidence: 0.6}}},
			}
			got, totals := combineReadings(batch, readings, paths)
			if totals != c.wantTotals {
				t.Errorf("totals = %+v, want %+v", totals, c.wantTotals)
			}
			if got.Model != "model-a,model-b" || got.OperationID != "operation_a,operation_b" || len(got.Suggestions) != 1 {
				t.Fatalf("batch = %+v", got)
			}
			s := got.Suggestions[0]
			if s.CategoryID != c.wantCategory || s.NeedsReview != c.wantReview || s.ReplacesCategoryID != has {
				t.Errorf("suggestion = %+v, want category %q, review %v", s, c.wantCategory, c.wantReview)
			}
			if !strings.Contains(s.Rationale, "model-a: ") || !strings.Contains(s.Rationale, "model-b: ") {
				t.Errorf("rationale %q does not say what each model said", s.Rationale)
			}
		})
	}
}

func TestCombineReadingsLeavesOutWhatOneModelDidNotAnswer(t *testing.T) {
	batch := []budget.RecheckCandidate{{SuggestionCandidate: budget.SuggestionCandidate{TransactionID: "transaction_000001"}, CategoryID: "category_000001"}}
	got, totals := combineReadings(batch, [2]reading{{suggestions: []budget.SuggestionInput{{TransactionID: "transaction_000001", CategoryID: "category_000002"}}}, {}}, nil)
	if len(got.Suggestions) != 0 || totals.Unanswered != 1 {
		t.Errorf("suggestions = %+v, totals = %+v", got.Suggestions, totals)
	}
}

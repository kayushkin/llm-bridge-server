package classificationlearning_test

import (
	"slices"
	"testing"

	issuesmodel "github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/model"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/supportlearning/classificationlearning"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/supportlearning/model"
	"github.com/kayushkin/llm-bridge/msg"
)

var taxonomy = msg.ClassificationTaxonomy{Name: "support", Axes: []msg.ClassificationAxis{
	{ID: "axis_category", Name: "category", Values: []msg.ClassificationValue{
		{ID: "value_billing", Name: "billing"}, {ID: "value_outage", Name: "outage"}, {ID: "value_old", Name: "old", Archived: true}}},
	{ID: "axis_product", Name: "product", AllowMultiple: true, Values: []msg.ClassificationValue{
		{ID: "value_web", Name: "web"}, {ID: "value_mobile", Name: "mobile"}}},
}}

func item(id, decisionID, axisID string, expected ...string) model.ClassificationDatasetItem {
	return model.ClassificationDatasetItem{ID: id, DecisionID: decisionID, CardID: "card_" + decisionID, AxisID: axisID, ExpectedValueIDs: expected}
}

func TestScoreCountsEachOutcomeOnTheRightAxis(t *testing.T) {
	items := []model.ClassificationDatasetItem{
		item("item_1", "decision_1", "axis_category", "value_billing"),
		item("item_2", "decision_2", "axis_category", "value_billing"),
		item("item_3", "decision_3", "axis_category", "value_outage"),
		item("item_4", "decision_4", "axis_category", "value_outage"),
		// Value order in the answer does not matter.
		item("item_5", "decision_1", "axis_product", "value_web", "value_mobile"),
	}
	sources := map[string]msg.ClassificationSourceSnapshot{
		"decision_1": {Subject: "a"}, "decision_2": {Subject: "b"}, "decision_3": {Subject: "c"},
		// decision_4's card is gone.
	}
	result := &msg.ClassificationRunResult{Items: []msg.ClassificationItemResult{
		{ID: "decision_1", Values: map[string][]string{"category": {"billing"}, "product": {"mobile", "web"}}},
		{ID: "decision_2", Values: map[string][]string{"category": {"outage"}}},
		// decision_3 got no answer.
	}}
	rows, metrics, err := classificationlearning.Score(taxonomy, []string{"axis_category", "axis_product"}, items, sources, result)
	if err != nil {
		t.Fatal(err)
	}
	outcomes := map[string]model.ClassificationEvaluationOutcome{}
	for _, row := range rows {
		outcomes[row.ItemID] = row.Outcome
	}
	want := map[string]model.ClassificationEvaluationOutcome{
		"item_1": model.ClassificationEvaluationAgreed,
		"item_2": model.ClassificationEvaluationDisagreed,
		"item_3": model.ClassificationEvaluationUnanswered,
		"item_4": model.ClassificationEvaluationSourceRemoved,
		"item_5": model.ClassificationEvaluationAgreed,
	}
	for id, outcome := range want {
		if outcomes[id] != outcome {
			t.Errorf("%s: outcome %q, want %q", id, outcomes[id], outcome)
		}
	}
	category := metrics.Axes[0]
	if category.AxisID != "axis_category" || category.Items != 4 || category.Agreed != 1 || category.Disagreed != 1 || category.Unanswered != 1 || category.SourceRemoved != 1 {
		t.Fatalf("category tally = %+v", category)
	}
	if len(category.Confusions) != 1 {
		t.Fatalf("confusions = %+v, want the one billing/outage disagreement", category.Confusions)
	}
	if product := metrics.Axes[1]; product.Items != 1 || product.Agreed != 1 {
		t.Fatalf("product tally = %+v", product)
	}
}

func TestScoreRefusesAnAnswerAboutWhatWasNotAsked(t *testing.T) {
	items := []model.ClassificationDatasetItem{item("item_1", "decision_1", "axis_category", "value_billing")}
	sources := map[string]msg.ClassificationSourceSnapshot{"decision_1": {Subject: "a"}}
	for _, values := range []map[string][]string{{"category": {"refund"}}, {"region": {"west"}}} {
		result := &msg.ClassificationRunResult{Items: []msg.ClassificationItemResult{{ID: "decision_1", Values: values}}}
		if _, _, err := classificationlearning.Score(taxonomy, []string{"axis_category"}, items, sources, result); err == nil {
			t.Errorf("an answer of %v was scored instead of refused", values)
		}
	}
}

func TestTheEvaluationShowsOnlySelectableValuesOfTheDatasetsAxes(t *testing.T) {
	shown := classificationlearning.EvaluationTaxonomy(taxonomy, []string{"axis_category"})
	if len(shown.Axes) != 1 || shown.Axes[0].ID != "axis_category" {
		t.Fatalf("axes = %+v", shown.Axes)
	}
	for _, value := range shown.Axes[0].Values {
		if value.Archived {
			t.Fatalf("an archived value was shown: %+v", value)
		}
	}
}

func TestEachDecisionIsShownOnceAndARemovedSourceNotAtAll(t *testing.T) {
	items := []model.ClassificationDatasetItem{
		item("item_1", "decision_1", "axis_category", "value_billing"),
		item("item_2", "decision_1", "axis_product", "value_web"),
		item("item_3", "decision_2", "axis_category", "value_outage"),
	}
	input, err := classificationlearning.EvaluationInput(taxonomy, items, map[string]msg.ClassificationSourceSnapshot{"decision_1": {Subject: "a"}}, "a-model")
	if err != nil {
		t.Fatal(err)
	}
	ids := []string{}
	for _, shown := range input.Items {
		ids = append(ids, shown.ID)
	}
	if !slices.Equal(ids, []string{"decision_1"}) {
		t.Fatalf("items shown = %v", ids)
	}
}

func TestStaleReasonNamesWhatMoved(t *testing.T) {
	version := classificationlearning.BoardClassificationVersion{TaxonomyRevision: 3, PolicyRevision: 2}
	decision := func(taxonomyRevision, policyRevision int64, digest string) *issuesmodel.ClassificationDecision {
		return &issuesmodel.ClassificationDecision{TaxonomyRevision: taxonomyRevision, PolicyRevision: policyRevision, SourceDigest: digest}
	}
	cases := []struct {
		name   string
		newest *issuesmodel.ClassificationDecision
		want   model.ClassificationStaleCardReason
		stale  bool
	}{
		{"no decision", nil, model.ClassificationStaleNoDecision, true},
		{"older taxonomy", decision(2, 2, "digest_now"), model.ClassificationStaleOlderTaxonomy, true},
		{"older policy", decision(3, 1, "digest_now"), model.ClassificationStaleOlderPolicy, true},
		{"text changed", decision(3, 2, "digest_before"), model.ClassificationStaleContentChanged, true},
		{"current", decision(3, 2, "digest_now"), "", false},
	}
	for _, c := range cases {
		reason, stale := classificationlearning.StaleReason(c.newest, version, "digest_now")
		if reason != c.want || stale != c.stale {
			t.Errorf("%s: (%q, %v), want (%q, %v)", c.name, reason, stale, c.want, c.stale)
		}
	}
}

func TestTheReplayVersionKeyChangesWithEachPartOfTheQuestion(t *testing.T) {
	version := classificationlearning.BoardClassificationVersion{TaxonomyRevision: 3, TaxonomyDigest: "taxonomy_digest", PolicyRevision: 2}
	base, err := classificationlearning.ReplayVersionKey("board_1", "card_1", "digest", version, "a-model")
	if err != nil {
		t.Fatal(err)
	}
	newerPolicy := version
	newerPolicy.PolicyRevision = 3
	variants := map[string]func() (string, error){
		"card": func() (string, error) {
			return classificationlearning.ReplayVersionKey("board_1", "card_2", "digest", version, "a-model")
		},
		"text": func() (string, error) {
			return classificationlearning.ReplayVersionKey("board_1", "card_1", "digest_2", version, "a-model")
		},
		"policy": func() (string, error) {
			return classificationlearning.ReplayVersionKey("board_1", "card_1", "digest", newerPolicy, "a-model")
		},
		"model": func() (string, error) {
			return classificationlearning.ReplayVersionKey("board_1", "card_1", "digest", version, "another-model")
		},
	}
	for name, key := range variants {
		got, err := key()
		if err != nil {
			t.Fatal(err)
		}
		if got == base {
			t.Errorf("another %s kept the same replay key", name)
		}
	}
	again, err := classificationlearning.ReplayVersionKey("board_1", "card_1", "digest", version, "a-model")
	if err != nil {
		t.Fatal(err)
	}
	if again != base {
		t.Fatal("the same question made another key")
	}
}

func TestTheRequestDigestIgnoresCardOrder(t *testing.T) {
	first, err := classificationlearning.RequestDigest(model.CreateClassificationReplayRequest{CardIDs: []string{"card_1", "card_2"}})
	if err != nil {
		t.Fatal(err)
	}
	second, err := classificationlearning.RequestDigest(model.CreateClassificationReplayRequest{CardIDs: []string{"card_2", "card_1"}})
	if err != nil {
		t.Fatal(err)
	}
	if first != second {
		t.Fatal("the same cards in another order made another request digest")
	}
}

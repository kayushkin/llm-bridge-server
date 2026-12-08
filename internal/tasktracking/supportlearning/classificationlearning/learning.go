// Package classificationlearning holds the rules of classification learning
// that read records and decide nothing in storage: what an evaluation shows a
// candidate and how its answers are scored against people's labels, how the
// disagreement and drift reports count, when a card's newest decision is
// stale, and what names one version of a card for a replay.
//
// Every number here is a count over records. None is a probability, and none
// is turned into one.
package classificationlearning

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	issuesmodel "github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/model"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/supportlearning/db"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/supportlearning/model"
	"github.com/kayushkin/llm-bridge/msg"
)

// EvaluationTaxonomy is what an evaluation shows the candidate: the dataset
// revision's taxonomy without archived entries, holding only the dataset's
// axes, in the taxonomy's order.
func EvaluationTaxonomy(taxonomy msg.ClassificationTaxonomy, axisIDs []string) msg.ClassificationTaxonomy {
	selectable := taxonomy.Selectable()
	axes := []msg.ClassificationAxis{}
	for _, axis := range selectable.Axes {
		if slices.Contains(axisIDs, axis.ID) {
			axes = append(axes, axis)
		}
	}
	selectable.Axes = axes
	return selectable
}

// EvaluationInput is the classification.run an evaluation submits: one item
// per judged decision whose source is still kept, the item's id the decision's
// and its text the source as the board classifier shows a card. No item means
// there is nothing to show a model.
func EvaluationInput(taxonomy msg.ClassificationTaxonomy, items []model.ClassificationDatasetItem, sources map[string]msg.ClassificationSourceSnapshot, modelName string) (msg.ClassificationRunInput, error) {
	input := msg.ClassificationRunInput{Taxonomy: &taxonomy, Model: modelName, Items: []msg.ClassificationItem{}}
	shown := map[string]bool{}
	for _, item := range items {
		source, kept := sources[item.DecisionID]
		if !kept || shown[item.DecisionID] {
			continue
		}
		shown[item.DecisionID] = true
		text, err := json.Marshal(source)
		if err != nil {
			return input, err
		}
		input.Items = append(input.Items, msg.ClassificationItem{ID: item.DecisionID, Text: string(text),
			Reference: &msg.OperationReference{EntityType: "card", EntityID: item.CardID}})
	}
	return input, nil
}

// answeredValueIDs turns the classifier's answer, axis names to value names,
// into axis ids to value ids under taxonomy. A name the taxonomy does not
// hold is an error: the answer is not about what was asked.
func answeredValueIDs(taxonomy msg.ClassificationTaxonomy, values map[string][]string) (map[string][]string, error) {
	byAxis := map[string][]string{}
	for axisName, valueNames := range values {
		axis, found := axisNamed(taxonomy, axisName)
		if !found {
			return nil, fmt.Errorf("the answer names axis %q, which the evaluation did not ask about", axisName)
		}
		ids := []string{}
		for _, valueName := range valueNames {
			valueID, found := valueNamed(axis, valueName)
			if !found {
				return nil, fmt.Errorf("the answer gives value %q on axis %q, which the axis does not hold", valueName, axisName)
			}
			ids = append(ids, valueID)
		}
		byAxis[axis.ID] = sortedCopy(ids)
	}
	return byAxis, nil
}

func axisNamed(taxonomy msg.ClassificationTaxonomy, name string) (msg.ClassificationAxis, bool) {
	for _, axis := range taxonomy.Axes {
		if axis.Name == name {
			return axis, true
		}
	}
	return msg.ClassificationAxis{}, false
}

func valueNamed(axis msg.ClassificationAxis, name string) (string, bool) {
	for _, value := range axis.Values {
		if value.Name == name {
			return value.ID, true
		}
	}
	return "", false
}

func sortedCopy(values []string) []string {
	copied := append([]string{}, values...)
	slices.Sort(copied)
	return copied
}

// Score compares the candidate's answers with each item's label. result is
// nil when no item had a source to show. The metrics count the outcomes on
// each of axisIDs, in that order.
func Score(taxonomy msg.ClassificationTaxonomy, axisIDs []string, items []model.ClassificationDatasetItem, sources map[string]msg.ClassificationSourceSnapshot, result *msg.ClassificationRunResult) ([]db.ClassificationEvaluationResultRow, model.ClassificationEvaluationMetrics, error) {
	answers := map[string]map[string][]string{}
	if result != nil {
		for _, answer := range result.Items {
			values, err := answeredValueIDs(taxonomy, answer.Values)
			if err != nil {
				return nil, model.ClassificationEvaluationMetrics{}, fmt.Errorf("item %s: %w", answer.ID, err)
			}
			answers[answer.ID] = values
		}
	}
	rows := make([]db.ClassificationEvaluationResultRow, 0, len(items))
	tally := newAgreementTally(axisIDs)
	for _, item := range items {
		predicted, answered := answers[item.DecisionID][item.AxisID]
		outcome := outcomeOf(item, predicted, answered, sources)
		if predicted == nil {
			predicted = []string{}
		}
		rows = append(rows, db.ClassificationEvaluationResultRow{ItemID: item.ID, PredictedValueIDs: predicted, Outcome: outcome})
		tally.count(item, predicted, outcome)
	}
	return rows, model.ClassificationEvaluationMetrics{Items: len(items), Axes: tally.agreements()}, nil
}

func outcomeOf(item model.ClassificationDatasetItem, predicted []string, answered bool, sources map[string]msg.ClassificationSourceSnapshot) model.ClassificationEvaluationOutcome {
	expected := sortedCopy(item.ExpectedValueIDs)
	switch _, kept := sources[item.DecisionID]; {
	case !kept:
		return model.ClassificationEvaluationSourceRemoved
	case !answered, len(predicted) == 0 && len(expected) > 0:
		return model.ClassificationEvaluationUnanswered
	case slices.Equal(predicted, expected):
		return model.ClassificationEvaluationAgreed
	}
	return model.ClassificationEvaluationDisagreed
}

// agreementTally counts outcomes and confusions axis by axis.
type agreementTally struct {
	axisIDs    []string
	byAxis     map[string]*model.ClassificationAxisAgreement
	confusions map[string]*valueSetCounter
}

func newAgreementTally(axisIDs []string) *agreementTally {
	tally := &agreementTally{axisIDs: axisIDs, byAxis: map[string]*model.ClassificationAxisAgreement{}, confusions: map[string]*valueSetCounter{}}
	for _, axisID := range axisIDs {
		tally.byAxis[axisID] = &model.ClassificationAxisAgreement{AxisID: axisID}
		tally.confusions[axisID] = newValueSetCounter()
	}
	return tally
}

func (tally *agreementTally) count(item model.ClassificationDatasetItem, predicted []string, outcome model.ClassificationEvaluationOutcome) {
	agreement, known := tally.byAxis[item.AxisID]
	if !known {
		return
	}
	agreement.Items++
	switch outcome {
	case model.ClassificationEvaluationAgreed:
		agreement.Agreed++
	case model.ClassificationEvaluationDisagreed:
		agreement.Disagreed++
		tally.confusions[item.AxisID].add(sortedCopy(item.ExpectedValueIDs), predicted)
	case model.ClassificationEvaluationUnanswered:
		agreement.Unanswered++
	case model.ClassificationEvaluationSourceRemoved:
		agreement.SourceRemoved++
	}
}

func (tally *agreementTally) agreements() []model.ClassificationAxisAgreement {
	out := make([]model.ClassificationAxisAgreement, 0, len(tally.axisIDs))
	for _, axisID := range tally.axisIDs {
		agreement := *tally.byAxis[axisID]
		agreement.Confusions = tally.confusions[axisID].mostFrequent()
		out = append(out, agreement)
	}
	return out
}

// valueSetCounter counts pairs of value sets.
type valueSetCounter struct {
	counts map[string]*model.ClassificationValueSetCount
}

func newValueSetCounter() *valueSetCounter {
	return &valueSetCounter{counts: map[string]*model.ClassificationValueSetCount{}}
}

func (counter *valueSetCounter) add(expected, given []string) {
	key := strings.Join(expected, "\x00") + "\x01" + strings.Join(given, "\x00")
	if counter.counts[key] == nil {
		counter.counts[key] = &model.ClassificationValueSetCount{ExpectedValueIDs: expected, GivenValueIDs: given}
	}
	counter.counts[key].Count++
}

// mostFrequent is at most model.MaximumReportedConfusions pairs, most frequent
// first, ties in value order so the answer repeats.
func (counter *valueSetCounter) mostFrequent() []model.ClassificationValueSetCount {
	out := make([]model.ClassificationValueSetCount, 0, len(counter.counts))
	for _, count := range counter.counts {
		out = append(out, *count)
	}
	slices.SortFunc(out, func(a, b model.ClassificationValueSetCount) int {
		if a.Count != b.Count {
			return b.Count - a.Count
		}
		return cmp.Or(slices.Compare(a.ExpectedValueIDs, b.ExpectedValueIDs), slices.Compare(a.GivenValueIDs, b.GivenValueIDs))
	})
	if len(out) > model.MaximumReportedConfusions {
		out = out[:model.MaximumReportedConfusions]
	}
	return out
}

// ============================ Reports ============================

// reportGroupKey is what a report group counts under.
type reportGroupKey struct {
	periodStart      time.Time
	taxonomyRevision int64
	policyRevision   int64
	promptRevision   string
	resolvedModelID  string
	axisID           string
}

type reportGroupTally struct {
	group       model.ClassificationReportGroup
	proposed    *valueSetCounter
	corrections *valueSetCounter
}

// Report counts what people did with each decision on each axis it answered,
// grouped by the taxonomy, policy and prompt revisions and the model that
// answered; reviews holds each decision's reviews, oldest first, by decision
// id. periodDays above 0 also splits the decisions into periods of that many
// days from `from`, which makes the drift report.
func Report(boardID string, from, to time.Time, periodDays int, decisions []*issuesmodel.ClassificationDecision,
	reviews map[string][]issuesmodel.ClassificationReview) model.ClassificationReport {
	tallies := map[reportGroupKey]*reportGroupTally{}
	for _, decision := range decisions {
		for axisID, selected := range decision.Selections {
			key := reportGroupKey{taxonomyRevision: decision.TaxonomyRevision, policyRevision: decision.PolicyRevision,
				promptRevision: decision.PromptRevision, resolvedModelID: decision.Model.ResolvedModelID, axisID: axisID}
			if periodDays > 0 {
				key.periodStart = periodStartOf(from, decision.PublishedAt, periodDays)
			}
			if tallies[key] == nil {
				tallies[key] = newReportGroupTally(key, periodDays > 0)
			}
			tallies[key].count(sortedCopy(selected), newestReviewOnAxis(reviews[decision.ID], axisID))
		}
	}
	report := model.ClassificationReport{BoardID: boardID, From: from, To: to, PeriodDays: periodDays, Decisions: len(decisions), Groups: []model.ClassificationReportGroup{}}
	for _, tally := range tallies {
		group := tally.group
		group.Proposed = tally.proposed.mostFrequent()
		group.Corrections = tally.corrections.mostFrequent()
		report.Groups = append(report.Groups, group)
	}
	slices.SortFunc(report.Groups, compareReportGroups)
	return report
}

func newReportGroupTally(key reportGroupKey, periodic bool) *reportGroupTally {
	group := model.ClassificationReportGroup{TaxonomyRevision: key.taxonomyRevision, PolicyRevision: key.policyRevision,
		PromptRevision: key.promptRevision, ResolvedModelID: key.resolvedModelID, AxisID: key.axisID}
	if periodic {
		start := key.periodStart
		group.PeriodStart = &start
	}
	return &reportGroupTally{group: group, proposed: newValueSetCounter(), corrections: newValueSetCounter()}
}

func (tally *reportGroupTally) count(selected []string, review *issuesmodel.ClassificationReview) {
	tally.group.Decisions++
	tally.proposed.add(selected, selected)
	switch {
	case review == nil:
		tally.group.Unreviewed++
	case review.Action == issuesmodel.ClassificationReviewActionAccept:
		tally.group.Accepted++
	case review.Action == issuesmodel.ClassificationReviewActionCorrect:
		tally.group.Corrected++
		tally.corrections.add(selected, sortedCopy(review.Corrections[tally.group.AxisID]))
	case review.Action == issuesmodel.ClassificationReviewActionReject:
		tally.group.Rejected++
	}
}

// newestReviewOnAxis is the last review, of reviews oldest first, that names
// the axis; a later review stands over an earlier one.
func newestReviewOnAxis(reviews []issuesmodel.ClassificationReview, axisID string) *issuesmodel.ClassificationReview {
	for i := len(reviews) - 1; i >= 0; i-- {
		if slices.Contains(reviews[i].AxisIDs, axisID) {
			return &reviews[i]
		}
	}
	return nil
}

func periodStartOf(from, at time.Time, periodDays int) time.Time {
	period := time.Duration(periodDays) * 24 * time.Hour
	return from.Add(at.Sub(from) / period * period)
}

func compareReportGroups(a, b model.ClassificationReportGroup) int {
	if a.PeriodStart != nil && b.PeriodStart != nil && !a.PeriodStart.Equal(*b.PeriodStart) {
		return a.PeriodStart.Compare(*b.PeriodStart)
	}
	return cmp.Or(cmp.Compare(a.AxisID, b.AxisID), cmp.Compare(a.TaxonomyRevision, b.TaxonomyRevision),
		cmp.Compare(a.PolicyRevision, b.PolicyRevision), cmp.Compare(a.PromptRevision, b.PromptRevision),
		cmp.Compare(a.ResolvedModelID, b.ResolvedModelID))
}

// ============================ Replay ============================

// CardSource is a card's text as the board classifier reads it, and its
// digest, which a decision made from that text carries.
func CardSource(title, body string) (msg.ClassificationSourceSnapshot, string, error) {
	source := msg.ClassificationSourceSnapshot{Subject: title, Body: body}
	digest, err := source.Digest()
	return source, digest, err
}

// BoardClassificationVersion is what a board's decisions are made under now.
type BoardClassificationVersion struct {
	TaxonomyRevision int64
	TaxonomyDigest   string
	PolicyRevision   int64
}

// StaleReason says why a card's newest decision is not one made under the
// board's classification now from the card's text now; false when it is.
// The model is not part of it: a decision made by another model under the
// same revisions is current, and a replay is how a person asks for the
// promoted model's.
func StaleReason(newest *issuesmodel.ClassificationDecision, version BoardClassificationVersion, sourceDigest string) (model.ClassificationStaleCardReason, bool) {
	switch {
	case newest == nil:
		return model.ClassificationStaleNoDecision, true
	case newest.TaxonomyRevision != version.TaxonomyRevision:
		return model.ClassificationStaleOlderTaxonomy, true
	case newest.PolicyRevision != version.PolicyRevision:
		return model.ClassificationStaleOlderPolicy, true
	case newest.SourceDigest != sourceDigest:
		return model.ClassificationStaleContentChanged, true
	}
	return "", false
}

// IsCurrentFor says whether the card's newest decision was made from the same
// text, under the same revisions, by asking for the same model: replaying it
// would ask the same question again.
func IsCurrentFor(newest *issuesmodel.ClassificationDecision, version BoardClassificationVersion, sourceDigest, requestedModel string) bool {
	_, stale := StaleReason(newest, version, sourceDigest)
	return !stale && newest.Model.RequestedModel == requestedModel
}

// ReplayVersionKey names one version of a card for replay: the board, the
// card, its text, the taxonomy and policy revisions and the model asked for.
// Two replays with the same key would ask the same question.
func ReplayVersionKey(boardID, cardID, sourceDigest string, version BoardClassificationVersion, requestedModel string) (string, error) {
	encoded, err := json.Marshal(struct {
		BoardID          string `json:"board_id"`
		CardID           string `json:"card_id"`
		SourceDigest     string `json:"source_digest"`
		TaxonomyRevision int64  `json:"taxonomy_revision"`
		TaxonomyDigest   string `json:"taxonomy_digest"`
		PolicyRevision   int64  `json:"policy_revision"`
		Model            string `json:"model"`
	}{boardID, cardID, sourceDigest, version.TaxonomyRevision, version.TaxonomyDigest, version.PolicyRevision, requestedModel})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(encoded)
	return "classification-replay-version-v1:" + hex.EncodeToString(sum[:]), nil
}

// RequestDigest names what a replay request asked for, so the same
// idempotency key with another request is told apart from a repeat.
func RequestDigest(request model.CreateClassificationReplayRequest) (string, error) {
	request.CardIDs = sortedCopy(request.CardIDs)
	encoded, err := json.Marshal(request)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(encoded)
	return "classification-replay-request-v1:" + hex.EncodeToString(sum[:]), nil
}

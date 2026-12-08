package api_test

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/api"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/model"
	supportlearningapi "github.com/kayushkin/llm-bridge-server/internal/tasktracking/supportlearning/api"
	supportlearningdb "github.com/kayushkin/llm-bridge-server/internal/tasktracking/supportlearning/db"
	learningmodel "github.com/kayushkin/llm-bridge-server/internal/tasktracking/supportlearning/model"
	"github.com/kayushkin/llm-bridge-server/postgresstorage/postgrestest"
	"github.com/kayushkin/llm-bridge/msg"
)

// Every name, id and body here is made up for the test.

// These tests drive the support learning store
// (internal/tasktracking/supportlearning) beside issues, as the server mounts
// them: the store's routes under /support-learning/, everything else at
// issues' own paths. They live here because the store learns from issues'
// boards, cards, decisions and reviews, which this package's fixtures make.

// learningFixture is the classification fixture on issues and the support
// learning store, with model operations, a content store the test can edit,
// and the store's three switches, which start on.
type learningFixture struct {
	*classificationFixture
	content      *fakeNoteboard
	operations   *fakeSuggestionOperations
	pool         *sql.DB
	learning     atomic.Bool
	promotion    atomic.Bool
	intelligence atomic.Bool
	operationSeq int
}

const learningAdministrator = "principal_000005"

func newLearningFixture(t *testing.T) *learningFixture {
	t.Helper()
	lf := &learningFixture{}
	var issues *api.API
	h, grants, content, operations, pool := newSuggestionHandlerWith(t, func(a *api.API) { issues = a })
	module, err := supportlearningdb.Module()
	if err != nil {
		t.Fatal(err)
	}
	learning := supportlearningapi.New(supportlearningdb.New(postgrestest.NewDatabase(t, module).Open(module)), issues.SupportLearningReads(), operations,
		supportlearningapi.Switches{
			Learning:     supportlearningapi.Switch{Enabled: lf.learning.Load, SettingName: "support_learning.classification.enabled"},
			Promotion:    supportlearningapi.Switch{Enabled: lf.promotion.Load, SettingName: "support_learning.classification_promotion.enabled"},
			Intelligence: supportlearningapi.Switch{Enabled: lf.intelligence.Load, SettingName: "support_learning.intelligence.enabled"},
		})
	// The server hands the store each request under its prefix with the
	// prefix stripped and the caller in its context, as this does.
	both := http.NewServeMux()
	both.Handle(supportlearningapi.MountPrefix+"/", callerFromTestHeaders(http.StripPrefix(supportlearningapi.MountPrefix, learning.Handler())))
	both.Handle("/", h)
	lf.learning.Store(true)
	lf.promotion.Store(true)
	lf.intelligence.Store(true)
	lf.content, lf.operations, lf.pool = content, operations, pool
	lf.classificationFixture = newClassificationFixtureOn(t, both, grants)
	grants.give(learningAdministrator, "can_administer", lf.boardID)
	return lf
}

// cardWithBody makes a card whose content has a body, as a ticket does.
func (lf *learningFixture) cardWithBody(title, body string) string {
	lf.t.Helper()
	cardID := lf.card(title)
	lf.setBody(cardID, body)
	return cardID
}

func (lf *learningFixture) setBody(cardID, body string) {
	lf.content.mu.Lock()
	defer lf.content.mu.Unlock()
	lf.content.items[cardID]["body"] = body
	lf.content.items[cardID]["updated_at"] = lf.content.nextVersion()
}

func (lf *learningFixture) nextOperation() string {
	lf.operationSeq++
	return fmt.Sprintf("classifier-op-%d", lf.operationSeq)
}

// publishFromCard publishes a decision made from the card's own content, as
// the board classifier would, asking for requestedModel.
func (lf *learningFixture) publishFromCard(cardID, requestedModel string, category []string) model.ClassificationDecision {
	lf.t.Helper()
	lf.content.mu.Lock()
	title, _ := lf.content.items[cardID]["title"].(string)
	body, _ := lf.content.items[cardID]["body"].(string)
	lf.content.mu.Unlock()
	publication := lf.publication(cardID, lf.nextOperation(), category, []string{})
	publication.Source = msg.ClassificationSourceSnapshot{Subject: title, Body: body}
	digest, err := publication.Source.Digest()
	if err != nil {
		lf.t.Fatal(err)
	}
	publication.SourceDigest, publication.Model.RequestedModel = digest, requestedModel
	return lf.publish(publication, 201)
}

// label has the classifier propose one category for the card and a person
// accept or correct it to another; it answers the judged decision and the
// review.
func (lf *learningFixture) label(cardID, proposed, labeled string) (model.ClassificationDecision, model.ClassificationReview) {
	lf.t.Helper()
	decision := lf.publish(lf.publication(cardID, lf.nextOperation(), []string{lf.value("category", proposed)}, []string{}), 201)
	return decision, lf.reviewOnCategory(decision, labeled)
}

func (lf *learningFixture) reviewOnCategory(decision model.ClassificationDecision, labeled string) model.ClassificationReview {
	lf.t.Helper()
	category := lf.axis("category").ID
	request := model.ClassificationReviewRequest{IdempotencyKey: "review-" + decision.ID, Action: model.ClassificationReviewActionAccept,
		AxisIDs: []string{category}, ExpectedLabelsRevision: lf.labels(decision.CardID).Revision}
	if labeled != "" && decision.Selections[category][0] != lf.value("category", labeled) {
		request.Action, request.Corrections = model.ClassificationReviewActionCorrect, map[string][]string{category: {lf.value("category", labeled)}}
	}
	result, _ := lf.review(asPrincipal(activePrincipal), decision.ID, request, 201)
	return result.Review
}

func (lf *learningFixture) learningPath(rest string) string {
	return "/support-learning/boards/" + lf.boardID + "/classification" + rest
}

func (lf *learningFixture) createDataset(name string, axes ...string) learningmodel.ClassificationDataset {
	lf.t.Helper()
	axisIDs := []string{}
	for _, axis := range axes {
		axisIDs = append(axisIDs, lf.axis(axis).ID)
	}
	var dataset learningmodel.ClassificationDataset
	decodeSuccessfulResponse(lf.t, lf.send(asService, "POST", lf.learningPath("/datasets"), "", learningmodel.CreateClassificationDatasetRequest{Name: name, AxisIDs: axisIDs}), &dataset)
	return dataset
}

func (lf *learningFixture) freeze(datasetID string, taxonomyRevision int64, want int) learningmodel.FreezeClassificationDatasetRevisionResult {
	lf.t.Helper()
	w := lf.send(asService, "POST", "/support-learning/classification-datasets/"+datasetID+"/revisions", "", learningmodel.FreezeClassificationDatasetRevisionRequest{TaxonomyRevision: taxonomyRevision})
	mustStatus(lf.t, w, want, "freeze a dataset revision")
	var result learningmodel.FreezeClassificationDatasetRevisionResult
	if want < 300 {
		decodeSuccessfulResponse(lf.t, w, &result)
	}
	return result
}

func (lf *learningFixture) items(revisionID string) []learningmodel.ClassificationDatasetItem {
	lf.t.Helper()
	var page learningmodel.ClassificationDatasetItemPage
	decodeSuccessfulResponse(lf.t, lf.send(asService, "GET", "/support-learning/classification-dataset-revisions/"+revisionID+"/items?limit=200", "", nil), &page)
	return page.Items
}

func (lf *learningFixture) candidate(modelName string) learningmodel.ClassificationCandidate {
	lf.t.Helper()
	var candidate learningmodel.ClassificationCandidate
	decodeSuccessfulResponse(lf.t, lf.send(asService, "POST", lf.learningPath("/candidates"), "", learningmodel.CreateClassificationCandidateRequest{Model: modelName}), &candidate)
	return candidate
}

func (lf *learningFixture) evaluate(request learningmodel.CreateClassificationEvaluationRequest, want int) learningmodel.ClassificationEvaluation {
	lf.t.Helper()
	w := lf.send(asPrincipal(learningAdministrator), "POST", lf.learningPath("/evaluations"), "", request)
	mustStatus(lf.t, w, want, "ask for an evaluation")
	var evaluation learningmodel.ClassificationEvaluation
	if want < 300 {
		decodeSuccessfulResponse(lf.t, w, &evaluation)
	}
	return evaluation
}

func (lf *learningFixture) readEvaluation(id string) learningmodel.ClassificationEvaluation {
	lf.t.Helper()
	var evaluation learningmodel.ClassificationEvaluation
	decodeSuccessfulResponse(lf.t, lf.send(asService, "GET", "/support-learning/classification-evaluations/"+id, "", nil), &evaluation)
	return evaluation
}

// answerEvaluation ends the evaluation's operation with the categories the
// candidate gave, by judged decision id.
func (lf *learningFixture) answerEvaluation(operationID string, categoryByDecision map[string]string) {
	lf.t.Helper()
	result := msg.ClassificationRunResult{Items: []msg.ClassificationItemResult{}}
	for decisionID, category := range categoryByDecision {
		values := map[string][]string{"category": {}}
		if category != "" {
			values["category"] = []string{category}
		}
		result.Items = append(result.Items, msg.ClassificationItemResult{ID: decisionID, Values: values})
	}
	lf.operations.succeed(lf.t, operationID, result)
}

// succeededEvaluation is a candidate evaluated, and succeeded, on a dataset
// of one accepted label.
func (lf *learningFixture) succeededEvaluation(modelName string) (learningmodel.ClassificationCandidate, learningmodel.ClassificationEvaluation) {
	lf.t.Helper()
	decision, _ := lf.label(lf.card("Invoice 88 charged twice"), "billing", "billing")
	revision := lf.freeze(lf.createDataset("billing-"+modelName, "category").ID, lf.currentTaxonomyRevision(), 201).Revision
	candidate := lf.candidate(modelName)
	evaluation := lf.evaluate(learningmodel.CreateClassificationEvaluationRequest{CandidateID: candidate.ID, DatasetRevisionID: revision.ID}, 201)
	lf.answerEvaluation(evaluation.OperationID, map[string]string{decision.ID: "billing"})
	if settled := lf.readEvaluation(evaluation.ID); settled.State != learningmodel.ClassificationEvaluationSucceeded {
		lf.t.Fatalf("the evaluation did not succeed: %+v", settled)
	}
	return candidate, evaluation
}

func (lf *learningFixture) promotionState(headers map[string]string) (learningmodel.BoardClassificationPromotion, string) {
	lf.t.Helper()
	w := lf.send(headers, "GET", lf.learningPath("/promotion"), "", nil)
	var state learningmodel.BoardClassificationPromotion
	decodeSuccessfulResponse(lf.t, w, &state)
	return state, w.Header().Get("ETag")
}

func (lf *learningFixture) promote(headers map[string]string, ifMatch string, request learningmodel.PromoteClassificationCandidateRequest, want int) *httptest.ResponseRecorder {
	lf.t.Helper()
	w := lf.send(headers, "POST", lf.learningPath("/promotion/promote"), ifMatch, request)
	mustStatus(lf.t, w, want, "promote")
	return w
}

func (lf *learningFixture) replay(request learningmodel.CreateClassificationReplayRequest, want int) learningmodel.ClassificationReplay {
	lf.t.Helper()
	w := lf.send(asPrincipal(learningAdministrator), "POST", lf.learningPath("/replays"), "", request)
	mustStatus(lf.t, w, want, "ask for a replay")
	var replay learningmodel.ClassificationReplay
	if want < 300 {
		decodeSuccessfulResponse(lf.t, w, &replay)
	}
	return replay
}

func (lf *learningFixture) readReplay(id string) learningmodel.ClassificationReplay {
	lf.t.Helper()
	var replay learningmodel.ClassificationReplay
	decodeSuccessfulResponse(lf.t, lf.send(asService, "GET", "/support-learning/classification-replays/"+id, "", nil), &replay)
	return replay
}

func itemOfCard(t *testing.T, replay learningmodel.ClassificationReplay, cardID string) learningmodel.ClassificationReplayItem {
	t.Helper()
	for _, item := range replay.Items {
		if item.CardID == cardID {
			return item
		}
	}
	t.Fatalf("replay %s has no item for %s: %+v", replay.ID, cardID, replay.Items)
	return learningmodel.ClassificationReplayItem{}
}

// ============================ Switches ============================

func TestClassificationLearningAnswersOffUntilEachSwitchIsOn(t *testing.T) {
	lf := newLearningFixture(t)
	lf.learning.Store(false)
	lf.promotion.Store(false)
	lf.intelligence.Store(false)

	var vocabulary learningmodel.ClassificationLearningVocabulary
	decodeSuccessfulResponse(t, lf.send(asService, "GET", "/support-learning/classification-learning-vocabulary", "", nil), &vocabulary)
	if len(vocabulary.Switches) != 3 || vocabulary.Switches[0].On || vocabulary.Switches[0].Setting != "support_learning.classification.enabled" {
		t.Fatalf("the vocabulary does not say which switches are off: %+v", vocabulary.Switches)
	}
	w := lf.send(asService, "GET", lf.learningPath("/datasets"), "", nil)
	if mustStatus(t, w, 503, "datasets while learning is off"); errorCode(t, w) != "classification_learning_off" {
		t.Fatalf("code %q", errorCode(t, w))
	}
	lf.learning.Store(true)
	w = lf.send(asPrincipal(learningAdministrator), "POST", lf.learningPath("/promotion/promote"), `"classification-promotion-0"`, learningmodel.PromoteClassificationCandidateRequest{})
	if mustStatus(t, w, 503, "promotion while it is off"); errorCode(t, w) != "classification_promotion_off" {
		t.Fatalf("code %q", errorCode(t, w))
	}
	w = lf.send(asPrincipal(learningAdministrator), "POST", lf.learningPath("/replays"), "", learningmodel.CreateClassificationReplayRequest{})
	mustStatus(t, w, 503, "replay while promotion is off")
	w = lf.send(asPrincipal(activePrincipal), "GET", "/support-learning/boards/"+lf.boardID+"/intelligence/next-work", "", nil)
	if mustStatus(t, w, 503, "next work while intelligence is off"); errorCode(t, w) != "support_intelligence_off" {
		t.Fatalf("code %q", errorCode(t, w))
	}
	state, _ := lf.promotionState(asService)
	if state.Enabled || state.InForce != nil {
		t.Fatalf("promotion state with its switch off: %+v", state)
	}
}

// ============================ Datasets ============================

func TestADatasetHoldsOnlyLabelsAPersonSetNeverAnUnreviewedProposal(t *testing.T) {
	lf := newLearningFixture(t)
	accepted, acceptReview := lf.label(lf.card("Refund for order 12"), "billing", "billing")
	corrected, correctReview := lf.label(lf.card("Parcel 3 never came"), "billing", "delivery")
	unreviewed := lf.publish(lf.publication(lf.card("Card declined"), lf.nextOperation(), []string{lf.value("category", "billing")}, []string{}), 201)
	rejected := lf.publish(lf.publication(lf.card("Box arrived crushed"), lf.nextOperation(), []string{lf.value("category", "billing")}, []string{}), 201)
	lf.review(asPrincipal(activePrincipal), rejected.ID, model.ClassificationReviewRequest{IdempotencyKey: "reject", Action: model.ClassificationReviewActionReject,
		AxisIDs: []string{lf.axis("category").ID}}, 201)

	dataset := lf.createDataset("support-categories", "category")
	mustStatus(t, lf.send(asService, "POST", lf.learningPath("/datasets"), "", learningmodel.CreateClassificationDatasetRequest{Name: dataset.Name,
		AxisIDs: []string{lf.axis("category").ID}}), 409, "a second dataset with the same name")
	result := lf.freeze(dataset.ID, lf.currentTaxonomyRevision(), 201)
	if !result.Created || result.Revision.Revision != 1 || result.Revision.ItemCount != 2 {
		t.Fatalf("frozen revision: %+v", result)
	}
	items := lf.items(result.Revision.ID)
	byCard := map[string]learningmodel.ClassificationDatasetItem{}
	for _, item := range items {
		byCard[item.CardID] = item
	}
	if _, leaked := byCard[unreviewed.CardID]; leaked {
		t.Fatal("an unreviewed proposal became training data")
	}
	if _, leaked := byCard[rejected.CardID]; leaked {
		t.Fatal("a rejected proposal became training data")
	}
	if got := byCard[accepted.CardID]; got.ReviewID != acceptReview.ID || got.DecisionID != accepted.ID || got.ExpectedValueIDs[0] != lf.value("category", "billing") {
		t.Fatalf("accepted item: %+v", got)
	}
	if got := byCard[corrected.CardID]; got.ReviewID != correctReview.ID || got.ReviewAction != model.ClassificationReviewActionCorrect ||
		got.ExpectedValueIDs[0] != lf.value("category", "delivery") || got.ReviewerPrincipalID != activePrincipal {
		t.Fatalf("the correction is not the expected answer: %+v", got)
	}

	if again := lf.freeze(dataset.ID, lf.currentTaxonomyRevision(), 200); again.Created || again.Revision.ID != result.Revision.ID {
		t.Fatalf("freezing unchanged labels made a new revision: %+v", again)
	}
	w := lf.send(asService, "POST", "/support-learning/classification-datasets/"+dataset.ID+"/revisions", "", learningmodel.FreezeClassificationDatasetRevisionRequest{TaxonomyRevision: 99})
	if mustStatus(t, w, 409, "freeze against a taxonomy revision the board is not at"); errorCode(t, w) != "taxonomy_revision_moved" {
		t.Fatalf("code %q", errorCode(t, w))
	}
	lf.reviewOnCategory(unreviewed, "billing")
	if next := lf.freeze(dataset.ID, lf.currentTaxonomyRevision(), 201); next.Revision.Revision != 2 || next.Revision.ItemCount != 3 || len(lf.items(result.Revision.ID)) != 2 {
		t.Fatalf("a new review should make revision 2 and leave revision 1 as it was: %+v", next)
	}
}

func TestATaxonomyChangeLeavesArchivedValuesOutAndCountsThem(t *testing.T) {
	lf := newLearningFixture(t)
	lf.label(lf.card("Refund for order 12"), "billing", "billing")
	lf.label(lf.card("Parcel 3 never came"), "billing", "delivery")
	dataset := lf.createDataset("categories", "category")
	first := lf.freeze(dataset.ID, lf.currentTaxonomyRevision(), 201).Revision

	archived := lf.taxonomy
	archived.Axes = append([]msg.ClassificationAxis{}, lf.taxonomy.Axes...)
	archived.Axes[0].Values = append([]msg.ClassificationValue{}, lf.taxonomy.Axes[0].Values...)
	archived.Axes[0].Values[0].Archived = true
	lf.putTaxonomy(asService, lf.currentTaxonomyRevision(), &archived, 200)

	second := lf.freeze(dataset.ID, lf.currentTaxonomyRevision(), 201).Revision
	if second.TaxonomyRevision == first.TaxonomyRevision || second.ItemCount != 1 {
		t.Fatalf("the revision under the new taxonomy: %+v", second)
	}
	if len(second.Exclusions) != 1 || second.Exclusions[0].Reason != learningmodel.ClassificationDatasetExclusionArchivedValue || second.Exclusions[0].Count != 1 {
		t.Fatalf("the archived value's label was not counted out: %+v", second.Exclusions)
	}
	if lf.items(second.ID)[0].ExpectedValueIDs[0] != lf.value("category", "delivery") {
		t.Fatal("the remaining item is not the delivery label")
	}
	if first.ItemCount != 2 || len(lf.items(first.ID)) != 2 {
		t.Fatal("the change rewrote an older revision")
	}
}

// ============================ Isolation ============================

func TestLearningRecordsStayOnTheirBoardAndGoWithTheGrant(t *testing.T) {
	lf := newLearningFixture(t)
	decision, _ := lf.label(lf.card("Refund for order 12"), "billing", "billing")
	dataset := lf.createDataset("categories", "category")
	revision := lf.freeze(dataset.ID, lf.currentTaxonomyRevision(), 201).Revision

	otherBoard := mkBoard(t, lf.h, "Other team")
	otherColumn := mkColumn(t, lf.h, otherBoard, "Inbox", "")
	mustStatus(t, do(t, lf.h, "PUT", "/boards/"+otherBoard+"/cards/"+decision.CardID, model.AttachCardRequest{ColumnID: otherColumn}), 201, "the same card on another board")
	outsider := "principal_000003"
	lf.grants.revoke(outsider, lf.boardID)
	lf.grants.give(outsider, "can_administer", otherBoard)

	for _, path := range []string{"/support-learning/classification-datasets/" + dataset.ID, "/support-learning/classification-dataset-revisions/" + revision.ID + "/items"} {
		if w := lf.send(asPrincipal(outsider), "GET", path, "", nil); w.Code != 404 {
			t.Fatalf("%s from another board's administrator: %d %s", path, w.Code, w.Body.String())
		}
	}
	candidate := lf.candidate("candidate-model")
	w := lf.send(asPrincipal(outsider), "POST", "/support-learning/boards/"+otherBoard+"/classification/evaluations", "", learningmodel.CreateClassificationEvaluationRequest{
		CandidateID: candidate.ID, DatasetRevisionID: revision.ID})
	if mustStatus(t, w, 404, "evaluating another board's candidate"); errorCode(t, w) != "candidate_not_on_board" {
		t.Fatalf("code %q", errorCode(t, w))
	}

	viewer := "principal_000004"
	mustStatus(t, lf.send(asPrincipal(viewer), "GET", "/support-learning/classification-datasets/"+dataset.ID, "", nil), 200, "a viewer reads the dataset")
	mustStatus(t, lf.send(asPrincipal(viewer), "POST", "/support-learning/classification-datasets/"+dataset.ID+"/revisions", "",
		learningmodel.FreezeClassificationDatasetRevisionRequest{TaxonomyRevision: lf.currentTaxonomyRevision()}), 403, "a viewer freezes")
	lf.grants.revoke(viewer, lf.boardID)
	mustStatus(t, lf.send(asPrincipal(viewer), "GET", "/support-learning/classification-datasets/"+dataset.ID, "", nil), 404, "after the grant is revoked")
	mustStatus(t, lf.send(asPrincipal(viewer), "GET", "/support-learning/classification-dataset-revisions/"+revision.ID+"/items", "", nil), 404, "items after the grant is revoked")
}

// ============================ Evaluations ============================

func TestAnEvaluationScoresTheCandidateAgainstPeoplesLabels(t *testing.T) {
	lf := newLearningFixture(t)
	agreed, _ := lf.label(lf.card("Refund for order 12"), "billing", "billing")
	disagreed, _ := lf.label(lf.card("Parcel 3 never came"), "billing", "delivery")
	unanswered, _ := lf.label(lf.card("Where is my parcel"), "delivery", "delivery")
	revision := lf.freeze(lf.createDataset("categories", "category").ID, lf.currentTaxonomyRevision(), 201).Revision
	candidate := lf.candidate("candidate-model")

	evaluation := lf.evaluate(learningmodel.CreateClassificationEvaluationRequest{CandidateID: candidate.ID, DatasetRevisionID: revision.ID}, 201)
	if evaluation.State != learningmodel.ClassificationEvaluationRunning || evaluation.Attempt != 1 || evaluation.OperationID == "" {
		t.Fatalf("a new evaluation: %+v", evaluation)
	}
	submitted := lf.operations.lastSubmitted(t)
	var input msg.ClassificationRunInput
	decodeJSON(t, submitted.intent.Input, &input)
	if submitted.intent.Type != msg.OperationTypeClassificationRun || submitted.principalID != learningAdministrator || input.Model != "candidate-model" ||
		len(input.Items) != 3 || len(input.Taxonomy.Axes) != 1 || input.Taxonomy.Axes[0].Name != "category" {
		t.Fatalf("the operation submitted: %+v %+v", submitted, input)
	}
	if again := lf.evaluate(learningmodel.CreateClassificationEvaluationRequest{CandidateID: candidate.ID, DatasetRevisionID: revision.ID}, 200); again.ID != evaluation.ID ||
		lf.operations.submittedCount() != 1 {
		t.Fatal("asking again while one runs started a second evaluation")
	}

	lf.answerEvaluation(evaluation.OperationID, map[string]string{agreed.ID: "billing", disagreed.ID: "billing", unanswered.ID: ""})
	settled := lf.readEvaluation(evaluation.ID)
	if settled.State != learningmodel.ClassificationEvaluationSucceeded || settled.Metrics == nil || settled.Metrics.Items != 3 {
		t.Fatalf("settled: %+v", settled)
	}
	axis := settled.Metrics.Axes[0]
	if axis.Agreed != 1 || axis.Disagreed != 1 || axis.Unanswered != 1 || len(axis.Confusions) != 1 ||
		axis.Confusions[0].ExpectedValueIDs[0] != lf.value("category", "delivery") || axis.Confusions[0].GivenValueIDs[0] != lf.value("category", "billing") {
		t.Fatalf("metrics: %+v", axis)
	}
	var page learningmodel.ClassificationEvaluationResultPage
	decodeSuccessfulResponse(t, lf.send(asService, "GET", "/support-learning/classification-evaluations/"+evaluation.ID+"/results?outcome=disagreed", "", nil), &page)
	if len(page.Results) != 1 || page.Results[0].CardID != disagreed.CardID {
		t.Fatalf("disagreements: %+v", page)
	}
	if labels := lf.labels(disagreed.CardID); labels.Labels[0].ValueIDs[0] != lf.value("category", "delivery") {
		t.Fatal("an evaluation changed a label")
	}
}

func TestAFailedEvaluationIsTriedAgainOnlyByNameAndOnlyThreeTimes(t *testing.T) {
	lf := newLearningFixture(t)
	lf.label(lf.card("Refund for order 12"), "billing", "billing")
	revision := lf.freeze(lf.createDataset("categories", "category").ID, lf.currentTaxonomyRevision(), 201).Revision
	candidate := lf.candidate("candidate-model")
	request := learningmodel.CreateClassificationEvaluationRequest{CandidateID: candidate.ID, DatasetRevisionID: revision.ID}

	previous := lf.evaluate(request, 201)
	for attempt := 1; attempt <= 3; attempt++ {
		lf.operations.fail(previous.OperationID, "model_unavailable", "every model failed")
		if failed := lf.readEvaluation(previous.ID); failed.State != learningmodel.ClassificationEvaluationFailed || failed.ErrorCode != "model_unavailable" {
			t.Fatalf("attempt %d: %+v", attempt, failed)
		}
		w := lf.send(asPrincipal(learningAdministrator), "POST", lf.learningPath("/evaluations"), "", request)
		if mustStatus(t, w, 409, "asking again without naming the failure"); errorCode(t, w) != "evaluation_failed" {
			t.Fatalf("code %q", errorCode(t, w))
		}
		retry := request
		retry.RetryOf = previous.ID
		if attempt == 3 {
			w := lf.send(asPrincipal(learningAdministrator), "POST", lf.learningPath("/evaluations"), "", retry)
			if mustStatus(t, w, 409, "a fourth attempt"); errorCode(t, w) != "evaluation_attempts_exhausted" {
				t.Fatalf("code %q", errorCode(t, w))
			}
			break
		}
		next := lf.evaluate(retry, 201)
		if next.Attempt != attempt+1 || next.RetryOf != previous.ID {
			t.Fatalf("retry: %+v", next)
		}
		previous = next
	}
	if lf.operations.submittedCount() != 3 {
		t.Fatalf("%d operations submitted, want 3", lf.operations.submittedCount())
	}
}

// ============================ Promotion ============================

func TestPromotionNeedsAPersonASucceededEvaluationAndThePromotionTheyRead(t *testing.T) {
	lf := newLearningFixture(t)
	candidate, evaluation := lf.succeededEvaluation("candidate-model")
	state, etag := lf.promotionState(asService)
	if !state.Enabled || state.InForce != nil || etag != `"classification-promotion-0"` {
		t.Fatalf("before any promotion: %+v %s", state, etag)
	}
	request := learningmodel.PromoteClassificationCandidateRequest{CandidateID: candidate.ID, EvaluationID: evaluation.ID, Note: "agrees on the sample"}
	if w := lf.promote(asService, etag, request, 403); errorCode(t, w) != "person_required" {
		t.Fatalf("the internal service promoted: %s", w.Body.String())
	}
	lf.promote(asPrincipal(activePrincipal), etag, request, 403)
	mustStatus(t, lf.send(asPrincipal(learningAdministrator), "POST", lf.learningPath("/promotion/promote"), "", request), 428, "promotion without If-Match")

	other := lf.candidate("other-model")
	running := lf.evaluate(learningmodel.CreateClassificationEvaluationRequest{CandidateID: other.ID, DatasetRevisionID: evaluation.DatasetRevisionID}, 201)
	if w := lf.promote(asPrincipal(learningAdministrator), etag, learningmodel.PromoteClassificationCandidateRequest{CandidateID: other.ID, EvaluationID: running.ID}, 409); errorCode(t, w) != "evaluation_not_succeeded" {
		t.Fatalf("code %q", errorCode(t, w))
	}
	if w := lf.promote(asPrincipal(learningAdministrator), etag, learningmodel.PromoteClassificationCandidateRequest{CandidateID: other.ID, EvaluationID: evaluation.ID}, 404); errorCode(t, w) != "evaluation_not_of_candidate" {
		t.Fatalf("code %q", errorCode(t, w))
	}

	w := lf.promote(asPrincipal(learningAdministrator), etag, request, 200)
	var promoted learningmodel.BoardClassificationPromotion
	decodeSuccessfulResponse(t, w, &promoted)
	if promoted.InForce == nil || promoted.InForce.CandidateID != candidate.ID || promoted.InForce.PromotedBy != learningAdministrator ||
		w.Header().Get("ETag") != `"classification-promotion-1"` {
		t.Fatalf("promoted: %+v %s", promoted, w.Header().Get("ETag"))
	}
	if w := lf.promote(asPrincipal(learningAdministrator), etag, request, 412); errorCode(t, w) != "promotion_moved" {
		t.Fatalf("code %q", errorCode(t, w))
	}
	withdraw := lf.send(asPrincipal(learningAdministrator), "POST", lf.learningPath("/promotion/withdraw"), `"classification-promotion-1"`, learningmodel.WithdrawClassificationPromotionRequest{Note: "checking drift"})
	mustStatus(t, withdraw, 200, "withdraw")
	var history struct {
		Promotions []learningmodel.ClassificationPromotion `json:"promotions"`
	}
	decodeSuccessfulResponse(t, lf.send(asService, "GET", lf.learningPath("/promotion/history"), "", nil), &history)
	if len(history.Promotions) != 2 || history.Promotions[0].CandidateID != "" || history.Promotions[1].CandidateID != candidate.ID {
		t.Fatalf("history: %+v", history.Promotions)
	}

	changed := lf.taxonomy
	changed.Axes = append([]msg.ClassificationAxis{}, lf.taxonomy.Axes...)
	changed.Axes[0].Values = append(append([]msg.ClassificationValue{}, lf.taxonomy.Axes[0].Values...), msg.ClassificationValue{Name: "customs"})
	lf.putTaxonomy(asService, lf.currentTaxonomyRevision(), &changed, 200)
	if w := lf.promote(asPrincipal(learningAdministrator), `"classification-promotion-2"`, request, 409); errorCode(t, w) != "evaluation_under_older_taxonomy" {
		t.Fatalf("code %q", errorCode(t, w))
	}
}

// ============================ Replay ============================

func TestAReplayClassifiesCardsAgainOnceAndNeverTouchesALabel(t *testing.T) {
	lf := newLearningFixture(t)
	candidate, evaluation := lf.succeededEvaluation("candidate-model")
	_, etag := lf.promotionState(asService)
	lf.promote(asPrincipal(learningAdministrator), etag, learningmodel.PromoteClassificationCandidateRequest{CandidateID: candidate.ID, EvaluationID: evaluation.ID}, 200)

	corrected := lf.cardWithBody("Parcel 3 never came", "The parcel was due on Monday.")
	lf.reviewOnCategory(lf.publishFromCard(corrected, "efficient", []string{lf.value("category", "billing")}), "delivery")
	labelsBefore := lf.labels(corrected)
	noBody := lf.card("Empty ticket")
	otherBoard := mkBoard(t, lf.h, "Other team")
	elsewhere := createCard(t, lf.h, otherBoard, mkColumn(t, lf.h, otherBoard, "Inbox", ""), "Elsewhere").Placement.CardID

	request := learningmodel.CreateClassificationReplayRequest{IdempotencyKey: "replay-1", CandidateID: candidate.ID, CardIDs: []string{corrected, noBody, elsewhere},
		ReviewedCards: learningmodel.ClassificationReplayIncludeReviewedCards}
	if w := lf.send(asService, "POST", lf.learningPath("/replays"), "", request); w.Code != 403 || errorCode(t, w) != "person_required" {
		t.Fatalf("the internal service asked for a replay: %d %s", w.Code, w.Body.String())
	}
	submittedBefore := lf.operations.submittedCount()
	replay := lf.replay(request, 201)
	if item := itemOfCard(t, replay, corrected); item.State != learningmodel.ClassificationReplaySubmitted || item.OperationID == "" {
		t.Fatalf("the corrected card: %+v", item)
	}
	if item := itemOfCard(t, replay, noBody); item.State != learningmodel.ClassificationReplaySkippedNoSource {
		t.Fatalf("the card with no body: %+v", item)
	}
	if item := itemOfCard(t, replay, elsewhere); item.State != learningmodel.ClassificationReplaySkippedNotOnBoard {
		t.Fatalf("another board's card: %+v", item)
	}
	submitted := lf.operations.lastSubmitted(t)
	var input msg.BoardClassificationRunInput
	decodeJSON(t, submitted.intent.Input, &input)
	if submitted.intent.Type != msg.OperationTypeBoardClassificationRun || input.CardID != corrected || input.Model != "candidate-model" || input.BoardID != lf.boardID ||
		lf.operations.submittedCount() != submittedBefore+1 {
		t.Fatalf("the replay's operation: %+v %+v", submitted.intent, input)
	}

	if again := lf.replay(request, 200); again.ID != replay.ID || lf.operations.submittedCount() != submittedBefore+1 {
		t.Fatal("the same request with the same key started more work")
	}
	changed := request
	changed.CardIDs = []string{corrected}
	if w := lf.send(asPrincipal(learningAdministrator), "POST", lf.learningPath("/replays"), "", changed); w.Code != 409 || errorCode(t, w) != "idempotency_key_reused" {
		t.Fatalf("another request under the same key: %d %s", w.Code, w.Body.String())
	}
	second := request
	second.IdempotencyKey = "replay-2"
	if item := itemOfCard(t, lf.replay(second, 201), corrected); item.State != learningmodel.ClassificationReplaySkippedAlreadyReplayed {
		t.Fatalf("a second replay of the same version: %+v", item)
	}

	published := lf.publishFromCard(corrected, "candidate-model", []string{lf.value("category", "billing")})
	lf.operations.succeed(t, itemOfCard(t, replay, corrected).OperationID, map[string]string{"id": published.ID})
	if item := itemOfCard(t, lf.readReplay(replay.ID), corrected); item.State != learningmodel.ClassificationReplayPublished || item.DecisionID != published.ID {
		t.Fatalf("after the operation published: %+v", item)
	}
	if after := lf.labels(corrected); after.Revision != labelsBefore.Revision || after.Labels[0].ValueIDs[0] != lf.value("category", "delivery") {
		t.Fatalf("the replay changed the person's correction: %+v", after)
	}
	third := request
	third.IdempotencyKey, third.CardIDs = "replay-3", []string{corrected}
	if item := itemOfCard(t, lf.replay(third, 201), corrected); item.State != learningmodel.ClassificationReplaySkippedCurrent {
		t.Fatalf("a card whose newest decision is the promoted model's: %+v", item)
	}
	skip := third
	skip.IdempotencyKey, skip.ReviewedCards = "replay-4", learningmodel.ClassificationReplaySkipReviewedCards
	if item := itemOfCard(t, lf.replay(skip, 201), corrected); item.State != learningmodel.ClassificationReplaySkippedReviewed {
		t.Fatalf("skip reviewed cards: %+v", item)
	}

	other := lf.candidate("other-model")
	notPromoted := third
	notPromoted.IdempotencyKey, notPromoted.CandidateID = "replay-5", other.ID
	if w := lf.send(asPrincipal(learningAdministrator), "POST", lf.learningPath("/replays"), "", notPromoted); w.Code != 409 || errorCode(t, w) != "candidate_not_promoted" {
		t.Fatalf("replay with a candidate nobody promoted: %d %s", w.Code, w.Body.String())
	}
}

func TestAReplayStopsTryingAVersionThatFailedThreeTimes(t *testing.T) {
	lf := newLearningFixture(t)
	candidate, evaluation := lf.succeededEvaluation("candidate-model")
	_, etag := lf.promotionState(asService)
	lf.promote(asPrincipal(learningAdministrator), etag, learningmodel.PromoteClassificationCandidateRequest{CandidateID: candidate.ID, EvaluationID: evaluation.ID}, 200)
	cardID := lf.cardWithBody("Parcel 3 never came", "The parcel was due on Monday.")

	for attempt := 1; attempt <= 4; attempt++ {
		replay := lf.replay(learningmodel.CreateClassificationReplayRequest{IdempotencyKey: fmt.Sprintf("attempt-%d", attempt), CandidateID: candidate.ID,
			CardIDs: []string{cardID}, ReviewedCards: learningmodel.ClassificationReplaySkipReviewedCards}, 201)
		item := itemOfCard(t, replay, cardID)
		if attempt == 4 {
			if item.State != learningmodel.ClassificationReplaySkippedFailedTooOften {
				t.Fatalf("the fourth replay of a version that failed three times: %+v", item)
			}
			break
		}
		lf.operations.fail(item.OperationID, "model_unavailable", "every model failed")
		if failed := itemOfCard(t, lf.readReplay(replay.ID), cardID); failed.State != learningmodel.ClassificationReplayFailed || failed.ErrorCode != "model_unavailable" {
			t.Fatalf("attempt %d: %+v", attempt, failed)
		}
	}
	lf.setBody(cardID, "The parcel was due on Monday. It is now Friday.")
	replay := lf.replay(learningmodel.CreateClassificationReplayRequest{IdempotencyKey: "after-an-edit", CandidateID: candidate.ID, CardIDs: []string{cardID},
		ReviewedCards: learningmodel.ClassificationReplaySkipReviewedCards}, 201)
	if item := itemOfCard(t, replay, cardID); item.State != learningmodel.ClassificationReplaySubmitted {
		t.Fatalf("an edited card is a new version and is tried again: %+v", item)
	}
}

// ============================ Stale cards ============================

func TestStaleCardsSayWhyEachIsOffered(t *testing.T) {
	lf := newLearningFixture(t)
	never := lf.cardWithBody("Refund for order 12", "Charged twice.")
	current := lf.cardWithBody("Parcel 3 never came", "Due on Monday.")
	edited := lf.cardWithBody("Box arrived crushed", "The corner is broken.")
	lf.publishFromCard(current, "efficient", []string{lf.value("category", "delivery")})
	lf.reviewOnCategory(lf.publishFromCard(edited, "efficient", []string{lf.value("category", "delivery")}), "delivery")
	lf.setBody(edited, "The corner is broken and the glass inside too.")

	var page learningmodel.ClassificationStaleCardPage
	decodeSuccessfulResponse(t, lf.send(asPrincipal("principal_000004"), "GET", lf.learningPath("/stale-cards"), "", nil), &page)
	reasons := map[string]learningmodel.ClassificationStaleCard{}
	for _, card := range page.Cards {
		reasons[card.CardID] = card
	}
	if reasons[never].Reason != learningmodel.ClassificationStaleNoDecision || reasons[edited].Reason != learningmodel.ClassificationStaleContentChanged || !reasons[edited].Labeled {
		t.Fatalf("stale cards: %+v", page.Cards)
	}
	if _, listed := reasons[current]; listed {
		t.Fatal("a card classified from its text now, under the revisions now, was offered")
	}
	if _, listed := reasons[lf.cardID]; listed {
		t.Fatal("a card with no body was offered; the classifier refuses it")
	}
}

// ============================ Reports ============================

func TestTheReportsCountWhatPeopleDidWithEachDecision(t *testing.T) {
	lf := newLearningFixture(t)
	lf.label(lf.card("Refund for order 12"), "billing", "billing")
	lf.label(lf.card("Parcel 3 never came"), "billing", "delivery")
	lf.publish(lf.publication(lf.card("Card declined"), lf.nextOperation(), []string{lf.value("category", "billing")}, []string{}), 201)
	from, to := time.Now().Add(-time.Hour).UTC(), time.Now().Add(time.Hour).UTC()
	window := "?from=" + url.QueryEscape(from.Format(time.RFC3339Nano)) + "&to=" + url.QueryEscape(to.Format(time.RFC3339Nano))

	var report learningmodel.ClassificationReport
	decodeSuccessfulResponse(t, lf.send(asPrincipal("principal_000004"), "GET", lf.learningPath("/reports/disagreement"+window), "", nil), &report)
	var category *learningmodel.ClassificationReportGroup
	for i := range report.Groups {
		if report.Groups[i].AxisID == lf.axis("category").ID {
			category = &report.Groups[i]
		}
	}
	if report.Decisions != 3 || category == nil || category.Decisions != 3 || category.Accepted != 1 || category.Corrected != 1 || category.Unreviewed != 1 ||
		category.ResolvedModelID != "test-model" || category.PolicyRevision != lf.policy || len(category.Corrections) != 1 ||
		category.Corrections[0].GivenValueIDs[0] != lf.value("category", "delivery") {
		t.Fatalf("disagreement report: %+v", report)
	}
	decodeSuccessfulResponse(t, lf.send(asService, "GET", lf.learningPath("/reports/drift"+window+"&period_days=1"), "", nil), &report)
	if len(report.Groups) == 0 || report.Groups[0].PeriodStart == nil || !report.Groups[0].PeriodStart.Equal(from) {
		t.Fatalf("drift report: %+v", report.Groups)
	}
	mustStatus(t, lf.send(asService, "GET", lf.learningPath("/reports/drift"+window), "", nil), 400, "drift without a period")
	mustStatus(t, lf.send(asService, "GET", lf.learningPath("/reports/disagreement?from=2020-01-01T00:00:00Z&to=2026-01-01T00:00:00Z"), "", nil), 400, "a window over a year")
}

func decodeJSON(t *testing.T, raw []byte, into any) {
	t.Helper()
	if err := json.Unmarshal(raw, into); err != nil {
		t.Fatal(err)
	}
}

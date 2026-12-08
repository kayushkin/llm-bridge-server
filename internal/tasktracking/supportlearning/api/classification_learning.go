package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	issuesapi "github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/api"
	issuesmodel "github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/model"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/modeloperations"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/supportlearning/classificationlearning"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/supportlearning/db"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/supportlearning/model"
	"github.com/kayushkin/llm-bridge/msg"
)

// Classification learning: datasets frozen from people's reviews, candidates,
// evaluations, promotion and replay. The rules are in the README's
// *Classification learning*; the scoring and counting are in
// classificationlearning.

const (
	defaultClassificationLearningListLimit = 50
	maximumClassificationLearningListLimit = 200
	// operationRecordGrace is how long a record may wait for the operation
	// that serves it to be recorded before a read calls it cut off.
	operationRecordGrace           = time.Minute
	classificationPromotionETag    = "classification-promotion-"
	maximumClassificationStaleScan = 5000
)

// evaluationRefusal is a refusal that carries the evaluation it is about.
type evaluationRefusal struct {
	Code       string                          `json:"code"`
	Error      string                          `json:"error"`
	Evaluation *model.ClassificationEvaluation `json:"evaluation"`
}

// replayRefusal is a refusal that carries the replay it is about.
type replayRefusal struct {
	Code   string                      `json:"code"`
	Error  string                      `json:"error"`
	Replay *model.ClassificationReplay `json:"replay"`
}

// principalOf is who a person-made write is by: the caller's principal, or
// empty for the internal service.
func principalOf(r *http.Request) string {
	caller, _ := issuesapi.CallerFrom(r.Context())
	if caller.InternalService {
		return ""
	}
	return caller.PrincipalID
}

// personActing is the caller when it is a person acting under their own
// sign-in, or empty once it has answered issues' refusal. rule is the
// sentence that says only a person may do this.
func (a *API) personActing(w http.ResponseWriter, r *http.Request, rule string) string {
	caller, _ := issuesapi.CallerFrom(r.Context())
	person, err := a.issues.PersonActingUnderTheirOwnSignIn(caller, rule)
	if err != nil {
		writeRefusal(w, err)
		return ""
	}
	return person
}

// classificationNow reads a board's taxonomy and policy from issues when a
// write calls it, under the write's lock.
func (a *API) classificationNow(boardID string) db.ClassificationNow {
	return func() (*msg.BoardClassification, error) { return a.issues.BoardClassification(boardID) }
}

// reviewedLabelsNow reads a board's taxonomy and the labels people set on
// some of its axes from issues, from one snapshot, as the items a dataset
// revision keeps.
func (a *API) reviewedLabelsNow(boardID string, axisIDs []string) (*db.ReviewedLabels, error) {
	read, err := a.issues.ReviewedClassificationLabels(boardID, axisIDs)
	if err != nil {
		return nil, err
	}
	labels := &db.ReviewedLabels{TaxonomyRevision: read.TaxonomyRevision, Taxonomy: read.Taxonomy, TaxonomyDigest: read.TaxonomyDigest,
		Labels: make([]db.ReviewedLabel, len(read.Labels))}
	for i, label := range read.Labels {
		labels.Labels[i] = db.ReviewedLabel{SourceRemoved: label.SourceRemoved, Item: model.ClassificationDatasetItem{CardID: label.CardID,
			AxisID: label.AxisID, ExpectedValueIDs: label.ValueIDs, ReviewID: label.ReviewID, ReviewAction: label.ReviewAction,
			ReviewerPrincipalID: label.ReviewerPrincipalID, ReviewedAt: label.ReviewedAt, DecisionID: label.DecisionID, SourceDigest: label.SourceDigest}}
	}
	return labels, nil
}

// listLimit reads ?limit=, defaultLimit when absent, at most maximum.
func listLimit(w http.ResponseWriter, r *http.Request, defaultLimit, maximum int) (int, bool) {
	raw := r.URL.Query().Get("limit")
	if raw == "" {
		return defaultLimit, true
	}
	limit, err := strconv.Atoi(raw)
	if err != nil || limit < 1 || limit > maximum {
		writeCoded(w, http.StatusBadRequest, "limit_invalid", fmt.Sprintf("limit must be a whole number from 1 to %d", maximum))
		return 0, false
	}
	return limit, true
}

func switchState(part Switch, covers string) model.FeatureSwitchState {
	return model.FeatureSwitchState{Setting: part.SettingName, Covers: covers, On: part.Enabled()}
}

func (a *API) classificationLearningVocabulary(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, model.ClassificationLearningVocabulary{
		ExclusionReasons: []model.ClassificationDatasetExclusionReason{model.ClassificationDatasetExclusionArchivedAxis, model.ClassificationDatasetExclusionArchivedValue,
			model.ClassificationDatasetExclusionSourceRemoved, model.ClassificationDatasetExclusionOverLimit},
		EvaluationStates: []model.ClassificationEvaluationState{model.ClassificationEvaluationSubmitting, model.ClassificationEvaluationRunning,
			model.ClassificationEvaluationSucceeded, model.ClassificationEvaluationFailed},
		EvaluationOutcomes: model.ClassificationEvaluationOutcomes,
		ReplayItemStates: []model.ClassificationReplayItemState{model.ClassificationReplaySubmitting, model.ClassificationReplaySubmitted,
			model.ClassificationReplayPublished, model.ClassificationReplayFailed, model.ClassificationReplaySkippedReviewed, model.ClassificationReplaySkippedCurrent,
			model.ClassificationReplaySkippedAlreadyReplayed, model.ClassificationReplaySkippedFailedTooOften, model.ClassificationReplaySkippedNotOnBoard,
			model.ClassificationReplaySkippedNoSource},
		ReplayReviewedCards: []model.ClassificationReplayReviewedCards{model.ClassificationReplaySkipReviewedCards, model.ClassificationReplayIncludeReviewedCards},
		StaleCardReasons: []model.ClassificationStaleCardReason{model.ClassificationStaleNoDecision, model.ClassificationStaleOlderTaxonomy,
			model.ClassificationStaleOlderPolicy, model.ClassificationStaleContentChanged},
		MaximumDatasetItems: db.MaximumClassificationDatasetItems, MaximumEvaluationAttempts: model.MaximumClassificationEvaluationAttempts,
		MaximumReplayCards: model.MaximumClassificationReplayCards, MaximumReplayFailures: model.MaximumClassificationReplayFailures,
		MaximumReportDays: model.MaximumClassificationReportDays, MaximumReportDecisions: model.MaximumClassificationReportDecisions,
		Switches: []model.FeatureSwitchState{
			switchState(a.switches.Learning, "datasets, candidates, evaluations, stale cards and the reports"),
			switchState(a.switches.Promotion, "promoting a candidate, and replay"),
			switchState(a.switches.Intelligence, "incident candidates, next work and their feedback"),
		},
	})
}

// ============================ Datasets ============================

func (a *API) listClassificationDatasets(w http.ResponseWriter, r *http.Request) {
	datasets, err := a.store.ListClassificationDatasets(r.PathValue("board"))
	if err != nil {
		writeRefusal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string][]model.ClassificationDataset{"datasets": datasets})
}

func (a *API) createClassificationDataset(w http.ResponseWriter, r *http.Request) {
	var request model.CreateClassificationDatasetRequest
	if !decodedValidJSON(w, r, &request) {
		return
	}
	dataset, err := a.store.CreateClassificationDataset(r.PathValue("board"), request, principalOf(r), a.classificationNow(r.PathValue("board")))
	if err != nil {
		writeRefusal(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, dataset)
}

func (a *API) classificationDataset(w http.ResponseWriter, r *http.Request) {
	dataset, err := a.store.GetClassificationDataset(r.PathValue("dataset"))
	if err != nil {
		writeRefusal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, dataset)
}

func (a *API) listClassificationDatasetRevisions(w http.ResponseWriter, r *http.Request) {
	revisions, err := a.store.ListClassificationDatasetRevisions(r.PathValue("dataset"))
	if err != nil {
		writeRefusal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string][]model.ClassificationDatasetRevision{"revisions": revisions})
}

func (a *API) freezeClassificationDatasetRevision(w http.ResponseWriter, r *http.Request) {
	var request model.FreezeClassificationDatasetRevisionRequest
	if !decodedValidJSON(w, r, &request) {
		return
	}
	result, err := a.store.FreezeClassificationDatasetRevision(r.PathValue("dataset"), request.TaxonomyRevision, principalOf(r), a.reviewedLabelsNow)
	if err != nil {
		writeRefusal(w, err)
		return
	}
	status := http.StatusOK
	if result.Created {
		status = http.StatusCreated
	}
	writeJSON(w, status, result)
}

func (a *API) classificationDatasetRevision(w http.ResponseWriter, r *http.Request) {
	revision, err := a.store.GetClassificationDatasetRevision(r.PathValue("revision"))
	if err != nil {
		writeRefusal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, revision)
}

func (a *API) listClassificationDatasetItems(w http.ResponseWriter, r *http.Request) {
	limit, ok := listLimit(w, r, defaultClassificationLearningListLimit, maximumClassificationLearningListLimit)
	if !ok {
		return
	}
	page, err := a.store.ListClassificationDatasetItems(r.PathValue("revision"), r.URL.Query().Get("cursor"), limit)
	if err != nil {
		writeRefusal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

// ============================ Candidates ============================

func (a *API) listClassificationCandidates(w http.ResponseWriter, r *http.Request) {
	candidates, err := a.store.ListClassificationCandidates(r.PathValue("board"))
	if err != nil {
		writeRefusal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string][]model.ClassificationCandidate{"candidates": candidates})
}

func (a *API) createClassificationCandidate(w http.ResponseWriter, r *http.Request) {
	var request model.CreateClassificationCandidateRequest
	if !decodedValidJSON(w, r, &request) {
		return
	}
	candidate, err := a.store.CreateClassificationCandidate(r.PathValue("board"), request, principalOf(r))
	if err != nil {
		writeRefusal(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, candidate)
}

func (a *API) classificationCandidate(w http.ResponseWriter, r *http.Request) {
	candidate, err := a.store.GetClassificationCandidate(r.PathValue("candidate"))
	if err != nil {
		writeRefusal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, candidate)
}

// ============================ Evaluations ============================

// evaluationMaterial is what an evaluation shows the candidate and scores
// against, read again whenever it is needed: all of it is immutable but the
// sources, which a purge removes.
type evaluationMaterial struct {
	axisIDs  []string
	taxonomy msg.ClassificationTaxonomy
	items    []model.ClassificationDatasetItem
	sources  map[string]msg.ClassificationSourceSnapshot
}

func (a *API) evaluationMaterialOf(evaluation *model.ClassificationEvaluation) (evaluationMaterial, error) {
	revision, err := a.store.GetClassificationDatasetRevision(evaluation.DatasetRevisionID)
	if err != nil {
		return evaluationMaterial{}, err
	}
	taxonomy, err := a.issues.ClassificationTaxonomyAtRevision(evaluation.BoardID, revision.TaxonomyRevision)
	if err != nil {
		return evaluationMaterial{}, err
	}
	items, err := a.store.AllClassificationDatasetItems(revision.ID)
	if err != nil {
		return evaluationMaterial{}, err
	}
	decisionIDs := []string{}
	for _, item := range items {
		decisionIDs = append(decisionIDs, item.DecisionID)
	}
	sources, err := a.issues.ClassificationDecisionSources(evaluation.BoardID, decisionIDs)
	return evaluationMaterial{axisIDs: revision.AxisIDs, taxonomy: classificationlearning.EvaluationTaxonomy(*taxonomy, revision.AxisIDs),
		items: items, sources: sources}, err
}

func (a *API) listClassificationEvaluations(w http.ResponseWriter, r *http.Request) {
	limit, ok := listLimit(w, r, defaultClassificationLearningListLimit, maximumClassificationLearningListLimit)
	if !ok {
		return
	}
	evaluations, err := a.store.ListClassificationEvaluations(r.PathValue("board"), limit)
	if err != nil {
		writeRefusal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string][]model.ClassificationEvaluation{"evaluations": evaluations})
}

// createClassificationEvaluation starts an attempt, or answers the one that
// already stands for the pair. The candidate is shown the judged decisions'
// sources under the dataset revision's taxonomy, through classification.run.
func (a *API) createClassificationEvaluation(w http.ResponseWriter, r *http.Request) {
	var request model.CreateClassificationEvaluationRequest
	if !decodedValidJSON(w, r, &request) {
		return
	}
	board, err := a.issues.Board(r.PathValue("board"))
	if err != nil {
		writeRefusal(w, err)
		return
	}
	evaluation, created, err := a.store.CreateClassificationEvaluation(db.NewClassificationEvaluation{BoardID: board.ID, CandidateID: request.CandidateID,
		DatasetRevisionID: request.DatasetRevisionID, RetryOf: request.RetryOf, RequestedBy: principalOf(r)})
	if err != nil {
		writeRefusal(w, err)
		return
	}
	if !created {
		a.answerSettledEvaluation(w, r.Context(), evaluation, http.StatusOK)
		return
	}
	evaluation, err = a.startClassificationEvaluation(r.Context(), board.OrganizationID, evaluation)
	var refused *modeloperations.Refusal
	if errors.As(err, &refused) {
		writeJSON(w, refused.Status, evaluationRefusal{Code: refused.Code, Error: refused.Message, Evaluation: evaluation})
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, evaluation)
}

// startClassificationEvaluation submits the evaluation's operation, or scores
// it at once when no item has a source left to show. A refused submission
// fails the evaluation and is answered as the *modeloperations.Refusal.
func (a *API) startClassificationEvaluation(ctx context.Context, organizationID string, evaluation *model.ClassificationEvaluation) (*model.ClassificationEvaluation, error) {
	material, err := a.evaluationMaterialOf(evaluation)
	if err != nil {
		return evaluation, err
	}
	candidate, err := a.store.GetClassificationCandidate(evaluation.CandidateID)
	if err != nil {
		return evaluation, err
	}
	input, err := classificationlearning.EvaluationInput(material.taxonomy, material.items, material.sources, candidate.Model)
	if err != nil {
		return evaluation, err
	}
	if len(input.Items) == 0 {
		return a.completeClassificationEvaluation(evaluation, material, nil)
	}
	encoded, err := json.Marshal(input)
	if err != nil {
		return evaluation, err
	}
	receipt, err := a.modelOperations.Submit(ctx, evaluation.RequestedBy, msg.OperationIntent{Type: msg.OperationTypeClassificationRun,
		OrganizationID: organizationID, IdempotencyKey: "classification-evaluation:" + evaluation.ID, Input: encoded})
	if err != nil {
		code, message := "operation_not_submitted", err.Error()
		var refused *modeloperations.Refusal
		if !errors.As(err, &refused) {
			refused = &modeloperations.Refusal{Status: http.StatusBadGateway, Code: code, Message: message}
		}
		failed, _, failErr := a.store.FailClassificationEvaluation(evaluation.ID, refused.Code, refused.Message)
		if failErr != nil {
			return evaluation, fmt.Errorf("the operation was not submitted (%s), and recording that failed: %w", message, failErr)
		}
		return failed, refused
	}
	return a.store.SetClassificationEvaluationOperation(evaluation.ID, receipt.ID)
}

func (a *API) completeClassificationEvaluation(evaluation *model.ClassificationEvaluation, material evaluationMaterial, result *msg.ClassificationRunResult) (*model.ClassificationEvaluation, error) {
	if result != nil {
		// An item the candidate answered was shown, even if its source has
		// been purged since.
		for _, answer := range result.Items {
			if _, kept := material.sources[answer.ID]; !kept {
				material.sources[answer.ID] = msg.ClassificationSourceSnapshot{}
			}
		}
	}
	rows, metrics, err := classificationlearning.Score(material.taxonomy, material.axisIDs, material.items, material.sources, result)
	if err != nil {
		failed, _, failErr := a.store.FailClassificationEvaluation(evaluation.ID, "result_unreadable", err.Error())
		return failed, failErr
	}
	completed, _, err := a.store.CompleteClassificationEvaluation(evaluation.ID, rows, metrics)
	return completed, err
}

// settleClassificationEvaluation brings an evaluation up to date with its
// operation: there is no poller, so a read does it.
func (a *API) settleClassificationEvaluation(ctx context.Context, evaluation *model.ClassificationEvaluation) (*model.ClassificationEvaluation, error) {
	switch {
	case evaluation.State == model.ClassificationEvaluationSubmitting && time.Since(evaluation.CreatedAt) > operationRecordGrace:
		failed, _, err := a.store.FailClassificationEvaluation(evaluation.ID, "operation_not_recorded",
			"no operation was recorded for this evaluation: the request that started it was cut off")
		return failed, err
	case evaluation.State != model.ClassificationEvaluationRunning:
		return evaluation, nil
	}
	receipt, err := a.modelOperations.Read(ctx, evaluation.OperationID)
	if err != nil || !receipt.State.IsTerminal() {
		return evaluation, err
	}
	if receipt.State != msg.OperationStateSucceeded {
		code, message := "operation_"+string(receipt.State), fmt.Sprintf("operation %s ended %s", receipt.ID, receipt.State)
		if receipt.Error != nil {
			code, message = receipt.Error.Code, receipt.Error.Message
		}
		failed, _, err := a.store.FailClassificationEvaluation(evaluation.ID, code, message)
		return failed, err
	}
	var result msg.ClassificationRunResult
	if err := json.Unmarshal(receipt.Result, &result); err != nil {
		failed, _, failErr := a.store.FailClassificationEvaluation(evaluation.ID, "result_unreadable", fmt.Sprintf("operation %s succeeded, and its result does not parse: %v", receipt.ID, err))
		return failed, failErr
	}
	material, err := a.evaluationMaterialOf(evaluation)
	if err != nil {
		return evaluation, err
	}
	return a.completeClassificationEvaluation(evaluation, material, &result)
}

func (a *API) answerSettledEvaluation(w http.ResponseWriter, ctx context.Context, evaluation *model.ClassificationEvaluation, status int) {
	if a.modelOperations != nil {
		settled, err := a.settleClassificationEvaluation(ctx, evaluation)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, evaluationRefusal{Code: "operation_unreadable",
				Error: fmt.Sprintf("reading the operation that runs %s: %v", evaluation.ID, err), Evaluation: evaluation})
			return
		}
		evaluation = settled
	}
	writeJSON(w, status, evaluation)
}

func (a *API) classificationEvaluation(w http.ResponseWriter, r *http.Request) {
	evaluation, err := a.store.GetClassificationEvaluation(r.PathValue("evaluation"))
	if err != nil {
		writeRefusal(w, err)
		return
	}
	a.answerSettledEvaluation(w, r.Context(), evaluation, http.StatusOK)
}

func (a *API) listClassificationEvaluationResults(w http.ResponseWriter, r *http.Request) {
	limit, ok := listLimit(w, r, defaultClassificationLearningListLimit, maximumClassificationLearningListLimit)
	if !ok {
		return
	}
	outcome := model.ClassificationEvaluationOutcome(r.URL.Query().Get("outcome"))
	if outcome != "" && !containsOutcome(outcome) {
		writeCoded(w, http.StatusBadRequest, "outcome_unknown", fmt.Sprintf("outcome must be one of %v", model.ClassificationEvaluationOutcomes))
		return
	}
	page, err := a.store.ListClassificationEvaluationResults(r.PathValue("evaluation"), outcome, r.URL.Query().Get("cursor"), limit)
	if err != nil {
		writeRefusal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

func containsOutcome(outcome model.ClassificationEvaluationOutcome) bool {
	for _, known := range model.ClassificationEvaluationOutcomes {
		if known == outcome {
			return true
		}
	}
	return false
}

// ============================ Promotion ============================

func (a *API) boardClassificationPromotion(w http.ResponseWriter, r *http.Request) {
	state, err := a.store.BoardClassificationPromotion(r.PathValue("board"))
	if err != nil {
		writeRefusal(w, err)
		return
	}
	state.Enabled = a.switches.Promotion.Enabled()
	w.Header().Set("ETag", entityTag(classificationPromotionETag, state.PromotionSequence))
	writeJSON(w, http.StatusOK, state)
}

func (a *API) classificationPromotionHistory(w http.ResponseWriter, r *http.Request) {
	promotions, err := a.store.ListClassificationPromotions(r.PathValue("board"))
	if err != nil {
		writeRefusal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string][]model.ClassificationPromotion{"promotions": promotions})
}

func (a *API) promoteClassificationCandidate(w http.ResponseWriter, r *http.Request) {
	a.changeClassificationPromotion(w, r, &model.PromoteClassificationCandidateRequest{})
}

func (a *API) withdrawClassificationPromotion(w http.ResponseWriter, r *http.Request) {
	a.changeClassificationPromotion(w, r, &model.WithdrawClassificationPromotionRequest{})
}

// changeClassificationPromotion is a person promoting or withdrawing, against
// the promotion they read (If-Match).
func (a *API) changeClassificationPromotion(w http.ResponseWriter, r *http.Request, change interface {
	model.ClassificationPromotionChange
	Validate() error
}) {
	person := a.personActing(w, r, "a classification candidate is promoted or withdrawn by a person, under their own sign-in")
	if person == "" {
		return
	}
	expected, ok := revisionFromIfMatch(w, r, classificationPromotionETag)
	if !ok || !decodedValidJSON(w, r, change) {
		return
	}
	if err := a.store.ChangeClassificationPromotion(r.PathValue("board"), change, expected, person, a.classificationNow(r.PathValue("board"))); err != nil {
		writeRefusal(w, err)
		return
	}
	a.boardClassificationPromotion(w, r)
}

// ============================ Replays ============================

func (a *API) listClassificationReplays(w http.ResponseWriter, r *http.Request) {
	limit, ok := listLimit(w, r, 20, 50)
	if !ok {
		return
	}
	replays, err := a.store.ListClassificationReplays(r.PathValue("board"), limit)
	if err != nil {
		writeRefusal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string][]model.ClassificationReplay{"replays": replays})
}

// replayBoardState is what a replay is planned from.
type replayBoardState struct {
	board     *issuesmodel.Board
	version   classificationlearning.BoardClassificationVersion
	candidate *model.ClassificationCandidate
}

func (a *API) replayBoardStateFor(boardID, candidateID string) (replayBoardState, error) {
	board, err := a.issues.Board(boardID)
	if err != nil {
		return replayBoardState{}, err
	}
	classification, err := a.issues.BoardClassification(boardID)
	if err != nil {
		return replayBoardState{}, err
	}
	if classification.Taxonomy == nil || classification.Policy == nil {
		return replayBoardState{}, &db.ClassificationRefusal{Kind: db.ClassificationRefusalConflict, Code: "classification_not_configured",
			Message: fmt.Sprintf("board %s needs a taxonomy and a policy before a replay", boardID)}
	}
	promotion, err := a.store.BoardClassificationPromotion(boardID)
	if err != nil {
		return replayBoardState{}, err
	}
	if promotion.InForce == nil || promotion.Candidate == nil || promotion.Candidate.ID != candidateID {
		return replayBoardState{}, &db.ClassificationRefusal{Kind: db.ClassificationRefusalConflict, Code: "candidate_not_promoted",
			Message: fmt.Sprintf("%s is not the candidate promoted for board %s; a replay runs only the promoted one", candidateID, boardID), Current: promotion}
	}
	return replayBoardState{board: board, candidate: promotion.Candidate, version: classificationlearning.BoardClassificationVersion{
		TaxonomyRevision: classification.TaxonomyRevision, TaxonomyDigest: classification.TaxonomyDigest, PolicyRevision: classification.Policy.Revision}}, nil
}

// planReplay decides for each card whether to submit it or why it is skipped.
func (a *API) planReplay(state replayBoardState, request model.CreateClassificationReplayRequest) ([]db.PlannedReplayItem, error) {
	onBoard, err := a.cardsOnBoard(state.board.ID)
	if err != nil {
		return nil, err
	}
	sources, err := a.cardSources(request.CardIDs, onBoard)
	if err != nil {
		return nil, err
	}
	newest, err := a.issues.NewestClassificationDecisions(state.board.ID)
	if err != nil {
		return nil, err
	}
	labeled, err := a.issues.LabeledCardsOnBoard(state.board.ID)
	if err != nil {
		return nil, err
	}
	planned := make([]db.PlannedReplayItem, 0, len(request.CardIDs))
	for _, cardID := range request.CardIDs {
		item := db.PlannedReplayItem{CardID: cardID, State: model.ClassificationReplaySubmitting}
		digest, hasSource := sources[cardID]
		switch {
		case onBoard[cardID] == nil:
			item.State = model.ClassificationReplaySkippedNotOnBoard
		case !hasSource:
			item.State = model.ClassificationReplaySkippedNoSource
		case labeled[cardID] && request.ReviewedCards == model.ClassificationReplaySkipReviewedCards:
			item.State, item.SourceDigest = model.ClassificationReplaySkippedReviewed, digest
		case classificationlearning.IsCurrentFor(newest[cardID], state.version, digest, state.candidate.Model):
			item.State, item.SourceDigest = model.ClassificationReplaySkippedCurrent, digest
		default:
			item.SourceDigest = digest
			if item.VersionKey, err = classificationlearning.ReplayVersionKey(state.board.ID, cardID, digest, state.version, state.candidate.Model); err != nil {
				return nil, err
			}
		}
		planned = append(planned, item)
	}
	return planned, nil
}

// cardsOnBoard is each card placed on the board, by card id.
func (a *API) cardsOnBoard(boardID string) (map[string]*issuesmodel.Placement, error) {
	placements, err := a.issues.PlacementsOnBoard(boardID)
	if err != nil {
		return nil, err
	}
	byCard := map[string]*issuesmodel.Placement{}
	for _, placement := range placements {
		byCard[placement.CardID] = placement
	}
	return byCard, nil
}

// cardSources is the source digest of each of the cards on the board that
// has text the classifier takes (a body), by card id.
func (a *API) cardSources(cardIDs []string, onBoard map[string]*issuesmodel.Placement) (map[string]string, error) {
	wanted := []string{}
	for _, cardID := range cardIDs {
		if onBoard[cardID] != nil {
			wanted = append(wanted, cardID)
		}
	}
	digests := map[string]string{}
	if len(wanted) == 0 {
		return digests, nil
	}
	items, err := a.issues.CardContent(wanted)
	if err != nil {
		return nil, fmt.Errorf("reading the cards' content: %w", err)
	}
	for _, item := range items {
		id, _ := item["id"].(string)
		title, _ := item["title"].(string)
		body, _ := item["body"].(string)
		if body == "" {
			continue
		}
		_, digest, err := classificationlearning.CardSource(title, body)
		if err != nil {
			return nil, err
		}
		digests[id] = digest
	}
	return digests, nil
}

// createClassificationReplay is a person asking for cards to be classified
// again with the promoted candidate. Each card to submit gets its own
// board_classification.run; nothing retries a failure.
func (a *API) createClassificationReplay(w http.ResponseWriter, r *http.Request) {
	person := a.personActing(w, r, "a replay is asked for by a person, under their own sign-in")
	if person == "" {
		return
	}
	var request model.CreateClassificationReplayRequest
	if !decodedValidJSON(w, r, &request) {
		return
	}
	state, err := a.replayBoardStateFor(r.PathValue("board"), request.CandidateID)
	if err != nil {
		writeRefusal(w, err)
		return
	}
	planned, err := a.planReplay(state, request)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	requestDigest, err := classificationlearning.RequestDigest(request)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	replay, created, err := a.store.CreateClassificationReplay(db.NewClassificationReplay{BoardID: state.board.ID, Request: request, RequestDigest: requestDigest,
		RequestedBy: person, TaxonomyRevision: state.version.TaxonomyRevision, PolicyRevision: state.version.PolicyRevision, Items: planned},
		a.classificationNow(state.board.ID))
	if err != nil {
		writeRefusal(w, err)
		return
	}
	if !created {
		a.answerSettledReplay(w, r.Context(), replay, http.StatusOK)
		return
	}
	if err := a.submitReplayItems(r.Context(), state, replay); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	a.answerSettledReplay(w, r.Context(), replay, http.StatusCreated)
}

func (a *API) submitReplayItems(ctx context.Context, state replayBoardState, replay *model.ClassificationReplay) error {
	for _, item := range replay.Items {
		if item.State != model.ClassificationReplaySubmitting {
			continue
		}
		input, err := json.Marshal(msg.BoardClassificationRunInput{BoardID: state.board.ID, CardID: item.CardID, Model: state.candidate.Model})
		if err != nil {
			return err
		}
		receipt, err := a.modelOperations.Submit(ctx, replay.RequestedBy, msg.OperationIntent{Type: msg.OperationTypeBoardClassificationRun,
			OrganizationID: state.board.OrganizationID, IdempotencyKey: "classification-replay-item:" + item.ID, Input: input,
			Scope: []msg.OperationReference{{EntityType: "card", EntityID: item.CardID, Version: item.SourceDigest}}})
		if err != nil {
			code, message := "operation_not_submitted", err.Error()
			var refused *modeloperations.Refusal
			if errors.As(err, &refused) {
				code, message = refused.Code, refused.Message
			}
			if err := a.store.FailClassificationReplayItem(item.ID, code, message); err != nil {
				return err
			}
			continue
		}
		if err := a.store.SetClassificationReplayItemOperation(item.ID, receipt.ID); err != nil {
			return err
		}
	}
	return nil
}

// settleReplayItem brings one item up to date with its operation.
func (a *API) settleReplayItem(ctx context.Context, item model.ClassificationReplayItem) error {
	switch {
	case item.State == model.ClassificationReplaySubmitting && time.Since(item.CreatedAt) > operationRecordGrace:
		return a.store.FailClassificationReplayItem(item.ID, "operation_not_recorded", "no operation was recorded for this card: the request that asked for it was cut off")
	case item.State != model.ClassificationReplaySubmitted:
		return nil
	}
	receipt, err := a.modelOperations.Read(ctx, item.OperationID)
	if err != nil || !receipt.State.IsTerminal() {
		return err
	}
	if receipt.State != msg.OperationStateSucceeded {
		code, message := "operation_"+string(receipt.State), fmt.Sprintf("operation %s ended %s", receipt.ID, receipt.State)
		if receipt.Error != nil {
			code, message = receipt.Error.Code, receipt.Error.Message
		}
		return a.store.FailClassificationReplayItem(item.ID, code, message)
	}
	var decision struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(receipt.Result, &decision); err != nil || decision.ID == "" {
		return a.store.FailClassificationReplayItem(item.ID, "decision_unreadable", fmt.Sprintf("operation %s succeeded, and its result names no decision", receipt.ID))
	}
	return a.store.PublishClassificationReplayItem(item.ID, decision.ID)
}

func (a *API) answerSettledReplay(w http.ResponseWriter, ctx context.Context, replay *model.ClassificationReplay, status int) {
	if a.modelOperations != nil {
		for _, item := range replay.Items {
			if err := a.settleReplayItem(ctx, item); err != nil {
				writeJSON(w, http.StatusBadGateway, replayRefusal{Code: "operation_unreadable",
					Error: fmt.Sprintf("reading the operation for %s: %v", item.ID, err), Replay: replay})
				return
			}
		}
	}
	settled, err := a.store.GetClassificationReplay(replay.ID)
	if err != nil {
		writeRefusal(w, err)
		return
	}
	writeJSON(w, status, settled)
}

func (a *API) classificationReplay(w http.ResponseWriter, r *http.Request) {
	replay, err := a.store.GetClassificationReplay(r.PathValue("replay"))
	if err != nil {
		writeRefusal(w, err)
		return
	}
	a.answerSettledReplay(w, r.Context(), replay, http.StatusOK)
}

// ============================ Stale cards ============================

// classificationStaleCards is the board's cards whose newest decision was
// not made under its taxonomy and policy now, from the card's text now,
// oldest placement first. A card with no body is left out: the classifier
// refuses it.
func (a *API) classificationStaleCards(w http.ResponseWriter, r *http.Request) {
	limit, ok := listLimit(w, r, defaultClassificationLearningListLimit, maximumClassificationLearningListLimit)
	if !ok {
		return
	}
	boardID := r.PathValue("board")
	classification, err := a.issues.BoardClassification(boardID)
	if err != nil {
		writeRefusal(w, err)
		return
	}
	if classification.Taxonomy == nil || classification.Policy == nil {
		writeCoded(w, http.StatusConflict, "classification_not_configured", "the board has no taxonomy and policy to be stale against")
		return
	}
	page, err := a.staleCardsOf(boardID, classificationlearning.BoardClassificationVersion{TaxonomyRevision: classification.TaxonomyRevision,
		TaxonomyDigest: classification.TaxonomyDigest, PolicyRevision: classification.Policy.Revision}, limit)
	if err != nil {
		writeRefusal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

func (a *API) staleCardsOf(boardID string, version classificationlearning.BoardClassificationVersion, limit int) (*model.ClassificationStaleCardPage, error) {
	placements, err := a.issues.PlacementsOnBoard(boardID)
	if err != nil {
		return nil, err
	}
	if len(placements) > maximumClassificationStaleScan {
		return nil, &refusal{status: http.StatusConflict, message: fmt.Sprintf("the board holds %d cards; stale cards are found on boards of at most %d", len(placements), maximumClassificationStaleScan)}
	}
	onBoard, cardIDs := map[string]*issuesmodel.Placement{}, []string{}
	for _, placement := range placements {
		onBoard[placement.CardID] = placement
		cardIDs = append(cardIDs, placement.CardID)
	}
	sources, err := a.cardSources(cardIDs, onBoard)
	if err != nil {
		return nil, &refusal{status: http.StatusBadGateway, message: err.Error()}
	}
	newest, err := a.issues.NewestClassificationDecisions(boardID)
	if err != nil {
		return nil, err
	}
	labeled, err := a.issues.LabeledCardsOnBoard(boardID)
	if err != nil {
		return nil, err
	}
	page := &model.ClassificationStaleCardPage{TaxonomyRevision: version.TaxonomyRevision, PolicyRevision: version.PolicyRevision,
		Cards: []model.ClassificationStaleCard{}, Limit: limit}
	for _, placement := range placements {
		digest, hasSource := sources[placement.CardID]
		reason, stale := classificationlearning.StaleReason(newest[placement.CardID], version, digest)
		if !hasSource || !stale {
			continue
		}
		page.Total++
		if len(page.Cards) < limit {
			card := model.ClassificationStaleCard{CardID: placement.CardID, Reason: reason, Labeled: labeled[placement.CardID]}
			if decision := newest[placement.CardID]; decision != nil {
				card.NewestDecisionID = decision.ID
			}
			page.Cards = append(page.Cards, card)
		}
	}
	return page, nil
}

// ============================ Reports ============================

func reportWindow(w http.ResponseWriter, r *http.Request) (time.Time, time.Time, bool) {
	from, fromErr := time.Parse(time.RFC3339Nano, r.URL.Query().Get("from"))
	to, toErr := time.Parse(time.RFC3339Nano, r.URL.Query().Get("to"))
	switch {
	case fromErr != nil || toErr != nil || !from.Before(to):
		writeCoded(w, http.StatusBadRequest, "report_window_invalid", "from and to are required RFC 3339 times, from before to")
		return from, to, false
	case to.Sub(from) > model.MaximumClassificationReportDays*24*time.Hour:
		writeCoded(w, http.StatusBadRequest, "report_window_invalid", fmt.Sprintf("from and to may be at most %d days apart", model.MaximumClassificationReportDays))
		return from, to, false
	}
	return from.UTC(), to.UTC(), true
}

func (a *API) classificationDisagreementReport(w http.ResponseWriter, r *http.Request) {
	from, to, ok := reportWindow(w, r)
	if ok {
		a.answerClassificationReport(w, r.PathValue("board"), from, to, 0)
	}
}

func (a *API) classificationDriftReport(w http.ResponseWriter, r *http.Request) {
	from, to, ok := reportWindow(w, r)
	if !ok {
		return
	}
	periodDays, err := strconv.Atoi(r.URL.Query().Get("period_days"))
	if err != nil || periodDays < 1 || periodDays > model.MaximumClassificationReportDays {
		writeCoded(w, http.StatusBadRequest, "period_days_invalid", fmt.Sprintf("period_days is required, from 1 to %d", model.MaximumClassificationReportDays))
		return
	}
	a.answerClassificationReport(w, r.PathValue("board"), from, to, periodDays)
}

// answerClassificationReport counts first, and refuses a window holding more
// decisions than a report reads rather than cutting it short.
func (a *API) answerClassificationReport(w http.ResponseWriter, boardID string, from, to time.Time, periodDays int) {
	count, err := a.issues.CountClassificationDecisionsPublished(boardID, from, to)
	if err != nil {
		writeRefusal(w, err)
		return
	}
	if count > model.MaximumClassificationReportDecisions {
		writeCoded(w, http.StatusBadRequest, "report_window_too_large",
			fmt.Sprintf("the window holds %d decisions; a report reads at most %d, so narrow it", count, model.MaximumClassificationReportDecisions))
		return
	}
	decisions, reviews, err := a.issues.ClassificationDecisionsPublished(boardID, from, to)
	if err != nil {
		writeRefusal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, classificationlearning.Report(boardID, from, to, periodDays, decisions, reviews))
}

package model

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	issuesmodel "github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/model"
)

// Classification learning: data for judging a board's classifier drawn only
// from people's reviews, the classifiers that could be judged, the judging,
// the classifier a person promotes for a board, and classifying a board's
// cards again with it. The rules are in the README's *Classification
// learning*.

// ============================ Datasets ============================

// ClassificationDataset names a set of axes on one board whose reviewed
// labels make evaluation data. It holds nothing itself: each revision is a
// frozen copy of the labels.
type ClassificationDataset struct {
	ID      string   `json:"id"`
	BoardID string   `json:"board_id"`
	Name    string   `json:"name"`
	AxisIDs []string `json:"axis_ids"`
	// LatestRevision is 0 until the first revision is frozen.
	LatestRevision int64     `json:"latest_revision"`
	CreatedBy      string    `json:"created_by"`
	CreatedAt      time.Time `json:"created_at"`
}

// CreateClassificationDatasetRequest is POST /boards/{id}/classification/datasets.
type CreateClassificationDatasetRequest struct {
	Name string `json:"name"`
	// AxisIDs are axes of the board's current taxonomy, none archived.
	AxisIDs []string `json:"axis_ids"`
}

const (
	maximumClassificationLearningNameRunes = 200
	maximumClassificationDatasetAxes       = 20
	maximumClassificationLearningNoteRunes = 2000
)

func (r *CreateClassificationDatasetRequest) Validate() error {
	if err := validateLearningText("name", r.Name, maximumClassificationLearningNameRunes, true); err != nil {
		return err
	}
	return validateDistinctIDs("axis_ids", r.AxisIDs, maximumClassificationDatasetAxes)
}

// FreezeClassificationDatasetRevisionRequest is
// POST /classification-datasets/{id}/revisions: freeze the dataset's reviewed
// labels as they are now.
type FreezeClassificationDatasetRevisionRequest struct {
	// TaxonomyRevision is the board's taxonomy revision the caller read. Any
	// other is a conflict, so a revision is never frozen under a taxonomy the
	// person did not see.
	TaxonomyRevision int64 `json:"taxonomy_revision"`
}

func (r *FreezeClassificationDatasetRevisionRequest) Validate() error {
	if r.TaxonomyRevision < 1 {
		return errors.New("taxonomy_revision is required: the board's taxonomy revision you read")
	}
	return nil
}

// ClassificationDatasetExclusionReason is why a reviewed label was left out
// of a revision.
type ClassificationDatasetExclusionReason string

const (
	// The label names an axis the taxonomy now archives.
	ClassificationDatasetExclusionArchivedAxis ClassificationDatasetExclusionReason = "archived_axis"
	// The label names a value the taxonomy now archives.
	ClassificationDatasetExclusionArchivedValue ClassificationDatasetExclusionReason = "archived_value"
	// The decision the label's review judged no longer has its source text:
	// the card was purged.
	ClassificationDatasetExclusionSourceRemoved ClassificationDatasetExclusionReason = "source_removed"
	// More labels qualified than a revision holds; the ones reviewed longest
	// ago were left out.
	ClassificationDatasetExclusionOverLimit ClassificationDatasetExclusionReason = "over_limit"
)

// ClassificationDatasetExclusion counts the labels left out for one reason.
type ClassificationDatasetExclusion struct {
	Reason ClassificationDatasetExclusionReason `json:"reason"`
	Count  int                                  `json:"count"`
}

// ClassificationDatasetRevision is one frozen copy of a dataset. It never
// changes.
type ClassificationDatasetRevision struct {
	ID        string `json:"id"`
	DatasetID string `json:"dataset_id"`
	BoardID   string `json:"board_id"`
	Revision  int64  `json:"revision"`
	// TaxonomyRevision and TaxonomyDigest are the board's taxonomy when the
	// revision was frozen. An evaluation shows a candidate this taxonomy.
	TaxonomyRevision int64    `json:"taxonomy_revision"`
	TaxonomyDigest   string   `json:"taxonomy_digest"`
	AxisIDs          []string `json:"axis_ids"`
	ItemCount        int      `json:"item_count"`
	// ItemsDigest identifies the items: two revisions with the same digest
	// hold the same labels.
	ItemsDigest string                           `json:"items_digest"`
	Exclusions  []ClassificationDatasetExclusion `json:"exclusions"`
	CreatedBy   string                           `json:"created_by"`
	CreatedAt   time.Time                        `json:"created_at"`
}

// FreezeClassificationDatasetRevisionResult is what freezing answers.
// Created is false when the labels were the same as the latest revision's,
// which is then answered instead of a new one.
type FreezeClassificationDatasetRevisionResult struct {
	Revision ClassificationDatasetRevision `json:"revision"`
	Created  bool                          `json:"created"`
}

// ClassificationDatasetItem is one card's reviewed label on one axis, with
// the review that set it and the decision that review judged. The expected
// values are a person's: a model's answer alone never becomes an item.
type ClassificationDatasetItem struct {
	ID                string                                 `json:"id"`
	DatasetRevisionID string                                 `json:"dataset_revision_id"`
	CardID            string                                 `json:"card_id"`
	AxisID            string                                 `json:"axis_id"`
	ExpectedValueIDs  []string                               `json:"expected_value_ids"`
	ReviewID          string                                 `json:"review_id"`
	ReviewAction      issuesmodel.ClassificationReviewAction `json:"review_action"`
	// ReviewerPrincipalID is a principal-store id.
	ReviewerPrincipalID string    `json:"reviewer_principal_id"`
	ReviewedAt          time.Time `json:"reviewed_at"`
	// DecisionID is the decision the review judged; its source is the text an
	// evaluation shows a candidate.
	DecisionID   string `json:"decision_id"`
	SourceDigest string `json:"source_digest"`
}

// ClassificationDatasetItemPage is one page of a revision's items, in id order.
type ClassificationDatasetItemPage struct {
	Items      []ClassificationDatasetItem `json:"items"`
	NextCursor string                      `json:"next_cursor,omitempty"`
}

// ============================ Candidates ============================

// ClassificationCandidate is a classifier that could classify a board: a
// model-store model or role, asked with the board classifier's prompt. It
// never changes.
type ClassificationCandidate struct {
	ID      string `json:"id"`
	BoardID string `json:"board_id"`
	// Model is what the classification operation is asked for: a model-store
	// model id, alias or role. An unknown one fails the operation, not this
	// record.
	Model     string    `json:"model"`
	Note      string    `json:"note,omitempty"`
	CreatedBy string    `json:"created_by"`
	CreatedAt time.Time `json:"created_at"`
}

// CreateClassificationCandidateRequest is POST /boards/{id}/classification/candidates.
type CreateClassificationCandidateRequest struct {
	Model string `json:"model"`
	Note  string `json:"note,omitempty"`
}

func (r *CreateClassificationCandidateRequest) Validate() error {
	if err := validateLearningText("model", r.Model, maximumClassificationLearningNameRunes, true); err != nil {
		return err
	}
	if strings.ContainsFunc(r.Model, unicode.IsSpace) {
		return fmt.Errorf("model %q holds a space; name a model-store model id, alias or role", r.Model)
	}
	return validateLearningText("note", r.Note, maximumClassificationLearningNoteRunes, false)
}

// ============================ Evaluations ============================

// ClassificationEvaluationState is where an evaluation stands. It only moves
// forward: submitting → running → succeeded | failed, or submitting → failed.
type ClassificationEvaluationState string

const (
	// The row is written and its operation not yet recorded.
	ClassificationEvaluationSubmitting ClassificationEvaluationState = "submitting"
	ClassificationEvaluationRunning    ClassificationEvaluationState = "running"
	ClassificationEvaluationSucceeded  ClassificationEvaluationState = "succeeded"
	ClassificationEvaluationFailed     ClassificationEvaluationState = "failed"
)

// MaximumClassificationEvaluationAttempts is how many attempts one candidate
// gets on one dataset revision. Each after the first is asked for by naming
// the failed one, and nothing retries by itself.
const MaximumClassificationEvaluationAttempts = 3

// ClassificationEvaluation is one attempt at running a candidate over a
// dataset revision. It writes no decision, label or card: its results are
// its own.
type ClassificationEvaluation struct {
	ID                string                        `json:"id"`
	BoardID           string                        `json:"board_id"`
	CandidateID       string                        `json:"candidate_id"`
	DatasetRevisionID string                        `json:"dataset_revision_id"`
	Attempt           int                           `json:"attempt"`
	RetryOf           string                        `json:"retry_of,omitempty"`
	State             ClassificationEvaluationState `json:"state"`
	// OperationID is the operation that ran the candidate; its model, cost and
	// trace are kept there.
	OperationID  string     `json:"operation_id,omitempty"`
	RequestedBy  string     `json:"requested_by"`
	CreatedAt    time.Time  `json:"created_at"`
	FinishedAt   *time.Time `json:"finished_at,omitempty"`
	ErrorCode    string     `json:"error_code,omitempty"`
	ErrorMessage string     `json:"error_message,omitempty"`
	// Metrics is set once the evaluation succeeded.
	Metrics *ClassificationEvaluationMetrics `json:"metrics,omitempty"`
}

// CreateClassificationEvaluationRequest is POST /boards/{id}/classification/evaluations.
type CreateClassificationEvaluationRequest struct {
	CandidateID       string `json:"candidate_id"`
	DatasetRevisionID string `json:"dataset_revision_id"`
	// RetryOf names the failed attempt this one follows. It is required when
	// the pair's latest attempt failed and refused otherwise.
	RetryOf string `json:"retry_of,omitempty"`
}

func (r *CreateClassificationEvaluationRequest) Validate() error {
	if strings.TrimSpace(r.CandidateID) == "" || strings.TrimSpace(r.DatasetRevisionID) == "" {
		return errors.New("candidate_id and dataset_revision_id are required")
	}
	return nil
}

// ClassificationEvaluationOutcome is how a candidate's answer for one item
// compared with the person's label.
type ClassificationEvaluationOutcome string

const (
	// The candidate chose exactly the values the person did.
	ClassificationEvaluationAgreed ClassificationEvaluationOutcome = "agreed"
	// The candidate chose values, and not the person's.
	ClassificationEvaluationDisagreed ClassificationEvaluationOutcome = "disagreed"
	// The candidate chose nothing where the person chose something, or gave
	// no answer for the item.
	ClassificationEvaluationUnanswered ClassificationEvaluationOutcome = "unanswered"
	// The judged decision's source was removed before the evaluation ran, so
	// the item was not shown.
	ClassificationEvaluationSourceRemoved ClassificationEvaluationOutcome = "source_removed"
)

// ClassificationEvaluationOutcomes is the whole vocabulary.
var ClassificationEvaluationOutcomes = []ClassificationEvaluationOutcome{ClassificationEvaluationAgreed,
	ClassificationEvaluationDisagreed, ClassificationEvaluationUnanswered, ClassificationEvaluationSourceRemoved}

// ClassificationValueSetCount counts one pair of value sets: what was
// expected and what was given.
type ClassificationValueSetCount struct {
	ExpectedValueIDs []string `json:"expected_value_ids"`
	GivenValueIDs    []string `json:"given_value_ids"`
	Count            int      `json:"count"`
}

// ClassificationAxisAgreement counts the outcomes on one axis. These are
// counts over the dataset, not a probability of being right on new cards.
type ClassificationAxisAgreement struct {
	AxisID        string `json:"axis_id"`
	Items         int    `json:"items"`
	Agreed        int    `json:"agreed"`
	Disagreed     int    `json:"disagreed"`
	Unanswered    int    `json:"unanswered"`
	SourceRemoved int    `json:"source_removed"`
	// Confusions are the most common disagreements, most frequent first, at
	// most MaximumReportedConfusions.
	Confusions []ClassificationValueSetCount `json:"confusions"`
}

// MaximumReportedConfusions bounds every confusion list.
const MaximumReportedConfusions = 10

// ClassificationEvaluationMetrics is what a succeeded evaluation found.
type ClassificationEvaluationMetrics struct {
	Items int                           `json:"items"`
	Axes  []ClassificationAxisAgreement `json:"axes"`
}

// ClassificationEvaluationResult is the candidate's answer for one item.
type ClassificationEvaluationResult struct {
	ItemID            string                          `json:"item_id"`
	CardID            string                          `json:"card_id"`
	AxisID            string                          `json:"axis_id"`
	ExpectedValueIDs  []string                        `json:"expected_value_ids"`
	PredictedValueIDs []string                        `json:"predicted_value_ids"`
	Outcome           ClassificationEvaluationOutcome `json:"outcome"`
}

// ClassificationEvaluationResultPage is one page of an evaluation's results.
type ClassificationEvaluationResultPage struct {
	Results    []ClassificationEvaluationResult `json:"results"`
	NextCursor string                           `json:"next_cursor,omitempty"`
}

// ============================ Promotion ============================

// ClassificationPromotion is a person promoting a candidate for a board, or
// withdrawing the promotion (no candidate). It never changes; the newest is
// in force.
type ClassificationPromotion struct {
	ID       string `json:"id"`
	Sequence int64  `json:"sequence"`
	BoardID  string `json:"board_id"`
	// CandidateID and EvaluationID are empty on a withdrawal.
	CandidateID  string    `json:"candidate_id,omitempty"`
	EvaluationID string    `json:"evaluation_id,omitempty"`
	PromotedBy   string    `json:"promoted_by"`
	Note         string    `json:"note,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
}

// BoardClassificationPromotion is the board's promotion now.
type BoardClassificationPromotion struct {
	BoardID string `json:"board_id"`
	// PromotionSequence is what a promotion or withdrawal sends back in
	// If-Match: "classification-promotion-<sequence>"; 0 for a board never
	// promoted.
	PromotionSequence int64 `json:"promotion_sequence"`
	// InForce is the newest promotion, absent when there is none or it was
	// withdrawn; Candidate is its candidate.
	InForce   *ClassificationPromotion `json:"in_force,omitempty"`
	Candidate *ClassificationCandidate `json:"candidate,omitempty"`
	// Enabled is whether promotion is switched on for this server.
	Enabled bool `json:"enabled"`
}

// ClassificationPromotionChange is a person promoting a candidate or
// withdrawing the promotion: what POST .../promotion/promote or /withdraw
// asks for.
//
//sumtype:decl
type ClassificationPromotionChange interface {
	Validate() error
	classificationPromotionChange()
}

// PromoteClassificationCandidateRequest is POST /boards/{id}/classification/promotion/promote.
type PromoteClassificationCandidateRequest struct {
	CandidateID string `json:"candidate_id"`
	// EvaluationID is the succeeded evaluation the promotion rests on: of
	// this candidate, on a dataset revision frozen under the board's
	// taxonomy revision now.
	EvaluationID string `json:"evaluation_id"`
	Note         string `json:"note,omitempty"`
}

// WithdrawClassificationPromotionRequest is POST /boards/{id}/classification/promotion/withdraw.
type WithdrawClassificationPromotionRequest struct {
	Note string `json:"note,omitempty"`
}

func (*PromoteClassificationCandidateRequest) classificationPromotionChange()  {}
func (*WithdrawClassificationPromotionRequest) classificationPromotionChange() {}

func (r *PromoteClassificationCandidateRequest) Validate() error {
	if strings.TrimSpace(r.CandidateID) == "" || strings.TrimSpace(r.EvaluationID) == "" {
		return errors.New("candidate_id and evaluation_id are required: a promotion names the evaluation it rests on")
	}
	return validateLearningText("note", r.Note, maximumClassificationLearningNoteRunes, false)
}

func (r *WithdrawClassificationPromotionRequest) Validate() error {
	return validateLearningText("note", r.Note, maximumClassificationLearningNoteRunes, false)
}

// ============================ Replay ============================

// ClassificationReplayReviewedCards says what a replay does with a card that
// already carries a label on the board. There is no default.
type ClassificationReplayReviewedCards string

const (
	// Leave the card out.
	ClassificationReplaySkipReviewedCards ClassificationReplayReviewedCards = "skip"
	// Classify it too. The new decision is one more to review; the card's
	// labels stay as people set them.
	ClassificationReplayIncludeReviewedCards ClassificationReplayReviewedCards = "include"
)

// MaximumClassificationReplayCards bounds one replay.
const MaximumClassificationReplayCards = 100

// MaximumClassificationReplayFailures is how many failed replays of one
// version of a card are kept before the card is left out of every later
// replay of that version.
const MaximumClassificationReplayFailures = 3

// CreateClassificationReplayRequest is POST /boards/{id}/classification/replays.
type CreateClassificationReplayRequest struct {
	// IdempotencyKey is the requester's own key: the same key and body answer
	// the first replay, the same key with another body is a conflict.
	IdempotencyKey string `json:"idempotency_key"`
	// CandidateID must be the candidate promoted for the board now.
	CandidateID   string                            `json:"candidate_id"`
	CardIDs       []string                          `json:"card_ids"`
	ReviewedCards ClassificationReplayReviewedCards `json:"reviewed_cards"`
}

func (r *CreateClassificationReplayRequest) Validate() error {
	if err := validateLearningText("idempotency_key", r.IdempotencyKey, maximumClassificationLearningNameRunes, true); err != nil {
		return err
	}
	if strings.TrimSpace(r.CandidateID) == "" {
		return errors.New("candidate_id is required: the candidate promoted for the board")
	}
	if r.ReviewedCards != ClassificationReplaySkipReviewedCards && r.ReviewedCards != ClassificationReplayIncludeReviewedCards {
		return fmt.Errorf("reviewed_cards must be %q or %q: say what a replay does with a card people already labeled", ClassificationReplaySkipReviewedCards, ClassificationReplayIncludeReviewedCards)
	}
	return validateDistinctIDs("card_ids", r.CardIDs, MaximumClassificationReplayCards)
}

// ClassificationReplayItemState is where one card of a replay stands.
type ClassificationReplayItemState string

const (
	// The row is written and its operation not yet recorded.
	ClassificationReplaySubmitting ClassificationReplayItemState = "submitting"
	ClassificationReplaySubmitted  ClassificationReplayItemState = "submitted"
	// The operation published a decision; DecisionID names it.
	ClassificationReplayPublished ClassificationReplayItemState = "published"
	ClassificationReplayFailed    ClassificationReplayItemState = "failed"
	// The card already carries a label and the replay said to skip those.
	ClassificationReplaySkippedReviewed ClassificationReplayItemState = "skipped_reviewed"
	// The card's newest decision was made from the same source, taxonomy,
	// policy and model: nothing would differ.
	ClassificationReplaySkippedCurrent ClassificationReplayItemState = "skipped_current"
	// Another replay is classifying, or has classified, this version of the
	// card.
	ClassificationReplaySkippedAlreadyReplayed ClassificationReplayItemState = "skipped_already_replayed"
	// This version of the card failed MaximumClassificationReplayFailures
	// times; it waits for its content, the taxonomy, the policy or the
	// promoted model to change.
	ClassificationReplaySkippedFailedTooOften ClassificationReplayItemState = "skipped_failed_too_often"
	ClassificationReplaySkippedNotOnBoard     ClassificationReplayItemState = "skipped_not_on_board"
	// The card has no body, which the classifier refuses.
	ClassificationReplaySkippedNoSource ClassificationReplayItemState = "skipped_no_source"
)

// ClassificationReplayItem is one card of a replay.
type ClassificationReplayItem struct {
	ID           string                        `json:"id"`
	CardID       string                        `json:"card_id"`
	State        ClassificationReplayItemState `json:"state"`
	SourceDigest string                        `json:"source_digest,omitempty"`
	OperationID  string                        `json:"operation_id,omitempty"`
	DecisionID   string                        `json:"decision_id,omitempty"`
	ErrorCode    string                        `json:"error_code,omitempty"`
	ErrorMessage string                        `json:"error_message,omitempty"`
	CreatedAt    time.Time                     `json:"created_at"`
	SettledAt    *time.Time                    `json:"settled_at,omitempty"`
}

// ClassificationReplay is a person asking for cards to be classified again
// with the promoted candidate. It never changes a label.
type ClassificationReplay struct {
	ID          string `json:"id"`
	BoardID     string `json:"board_id"`
	CandidateID string `json:"candidate_id"`
	PromotionID string `json:"promotion_id"`
	Model       string `json:"model"`
	// TaxonomyRevision and PolicyRevision are the board's when it was asked.
	TaxonomyRevision int64                             `json:"taxonomy_revision"`
	PolicyRevision   int64                             `json:"policy_revision"`
	ReviewedCards    ClassificationReplayReviewedCards `json:"reviewed_cards"`
	RequestedBy      string                            `json:"requested_by"`
	IdempotencyKey   string                            `json:"idempotency_key"`
	CreatedAt        time.Time                         `json:"created_at"`
	Items            []ClassificationReplayItem        `json:"items"`
}

// ClassificationStaleCardReason is why a card is offered for replay.
type ClassificationStaleCardReason string

const (
	ClassificationStaleNoDecision     ClassificationStaleCardReason = "no_decision"
	ClassificationStaleOlderTaxonomy  ClassificationStaleCardReason = "older_taxonomy"
	ClassificationStaleOlderPolicy    ClassificationStaleCardReason = "older_policy"
	ClassificationStaleContentChanged ClassificationStaleCardReason = "content_changed"
)

// ClassificationStaleCard is a card on the board whose newest decision was
// not made under the board's taxonomy and policy now, from its content now.
type ClassificationStaleCard struct {
	CardID           string                        `json:"card_id"`
	Reason           ClassificationStaleCardReason `json:"reason"`
	NewestDecisionID string                        `json:"newest_decision_id,omitempty"`
	// Labeled is whether the card carries a label on the board.
	Labeled bool `json:"labeled"`
}

// ClassificationStaleCardPage is the stale cards of a board, oldest placement
// first, at most Limit.
type ClassificationStaleCardPage struct {
	TaxonomyRevision int64                     `json:"taxonomy_revision"`
	PolicyRevision   int64                     `json:"policy_revision"`
	Cards            []ClassificationStaleCard `json:"cards"`
	// Total counts every stale card, not only this page.
	Total int `json:"total"`
	Limit int `json:"limit"`
}

// ============================ Reports ============================

// ClassificationReportGroup counts what people did with a board's decisions
// on one axis, for decisions made under one taxonomy revision, policy
// revision, prompt revision and answering model, and for the drift report in
// one period.
type ClassificationReportGroup struct {
	// PeriodStart is set on the drift report only.
	PeriodStart      *time.Time `json:"period_start,omitempty"`
	TaxonomyRevision int64      `json:"taxonomy_revision"`
	PolicyRevision   int64      `json:"policy_revision"`
	PromptRevision   string     `json:"prompt_revision"`
	ResolvedModelID  string     `json:"resolved_model_id"`
	AxisID           string     `json:"axis_id"`
	Decisions        int        `json:"decisions"`
	Accepted         int        `json:"accepted"`
	Corrected        int        `json:"corrected"`
	Rejected         int        `json:"rejected"`
	Unreviewed       int        `json:"unreviewed"`
	// Proposed counts the value sets the decisions chose, most frequent
	// first, at most MaximumReportedConfusions; given and expected are the
	// same set.
	Proposed []ClassificationValueSetCount `json:"proposed"`
	// Corrections are the most common corrections: what the decision chose
	// (expected_value_ids) and what the reviewer set (given_value_ids).
	Corrections []ClassificationValueSetCount `json:"corrections"`
}

// ClassificationReport is a disagreement or drift report over the decisions a
// board published in [From, To).
type ClassificationReport struct {
	BoardID string    `json:"board_id"`
	From    time.Time `json:"from"`
	To      time.Time `json:"to"`
	// PeriodDays is the drift report's period; 0 on the disagreement report.
	PeriodDays int                         `json:"period_days,omitempty"`
	Decisions  int                         `json:"decisions"`
	Groups     []ClassificationReportGroup `json:"groups"`
}

// MaximumClassificationReportDecisions bounds a report: a window holding more
// decisions is refused, never cut short.
const MaximumClassificationReportDecisions = 20000

// MaximumClassificationReportDays bounds a report's window.
const MaximumClassificationReportDays = 366

// ============================ Validation ============================

func validateLearningText(field, value string, maximumRunes int, required bool) error {
	if required && strings.TrimSpace(value) == "" {
		return fmt.Errorf("%s is required", field)
	}
	if count := len([]rune(value)); count > maximumRunes {
		return fmt.Errorf("%s is %d characters; at most %d", field, count, maximumRunes)
	}
	if strings.ContainsFunc(value, unicode.IsControl) {
		return fmt.Errorf("%s holds a control character", field)
	}
	return nil
}

func validateDistinctIDs(field string, ids []string, maximum int) error {
	if len(ids) == 0 {
		return fmt.Errorf("%s is required: at least one", field)
	}
	if len(ids) > maximum {
		return fmt.Errorf("%s names %d; at most %d", field, len(ids), maximum)
	}
	seen := map[string]bool{}
	for _, id := range ids {
		if strings.TrimSpace(id) == "" {
			return fmt.Errorf("%s holds an empty id", field)
		}
		if seen[id] {
			return fmt.Errorf("%s names %s twice", field, id)
		}
		seen[id] = true
	}
	return nil
}

// ============================ Vocabulary ============================

// ClassificationLearningVocabulary is GET /classification-learning-vocabulary:
// every value the learning records carry, every bound, and the switches.
type ClassificationLearningVocabulary struct {
	ExclusionReasons          []ClassificationDatasetExclusionReason `json:"exclusion_reasons"`
	EvaluationStates          []ClassificationEvaluationState        `json:"evaluation_states"`
	EvaluationOutcomes        []ClassificationEvaluationOutcome      `json:"evaluation_outcomes"`
	ReplayItemStates          []ClassificationReplayItemState        `json:"replay_item_states"`
	ReplayReviewedCards       []ClassificationReplayReviewedCards    `json:"replay_reviewed_cards"`
	StaleCardReasons          []ClassificationStaleCardReason        `json:"stale_card_reasons"`
	MaximumDatasetItems       int                                    `json:"maximum_dataset_items"`
	MaximumEvaluationAttempts int                                    `json:"maximum_evaluation_attempts"`
	MaximumReplayCards        int                                    `json:"maximum_replay_cards"`
	MaximumReplayFailures     int                                    `json:"maximum_replay_failures"`
	MaximumReportDays         int                                    `json:"maximum_report_days"`
	MaximumReportDecisions    int                                    `json:"maximum_report_decisions"`
	// Switches name the stored settings that turn the parts on, and say
	// whether each is on now, so a client can label a part unavailable
	// without guessing.
	Switches []FeatureSwitchState `json:"switches"`
}

// FeatureSwitchState is one stored server setting and whether it is on.
type FeatureSwitchState struct {
	Setting string `json:"setting"`
	Covers  string `json:"covers"`
	On      bool   `json:"on"`
}

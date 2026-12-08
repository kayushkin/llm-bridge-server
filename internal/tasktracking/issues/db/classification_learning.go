package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/model"
	"github.com/kayushkin/llm-bridge-server/postgresstorage"
	"github.com/kayushkin/llm-bridge/msg"
)

// Classification learning: datasets frozen from people's reviews, candidates,
// evaluations and promotions. Replays are in classification_replay.go.
//
// A dataset item is read from a card's label, which only a person's review
// sets, joined to that review and to the decision it judged. Nothing here
// reads a decision nobody reviewed as an answer, and nothing here writes a
// decision, a review or a label.

// The id prefixes of the records here.
const (
	ClassificationDatasetIDPrefix         = "classification_dataset"
	ClassificationDatasetRevisionIDPrefix = "classification_dataset_revision"
	ClassificationDatasetItemIDPrefix     = "classification_dataset_item"
	ClassificationCandidateIDPrefix       = "classification_candidate"
	ClassificationEvaluationIDPrefix      = "classification_evaluation"
	ClassificationPromotionIDPrefix       = "classification_promotion"
)

// MaximumClassificationDatasetItems bounds one dataset revision. Labels past
// it are counted as over_limit, never dropped silently. It is the most items
// one classification.run takes, so an evaluation is one operation.
const MaximumClassificationDatasetItems = 1000

// recordSequence reads a record id's number, or ErrNotFound for an id that
// is not of the type: a malformed id names no record.
func recordSequence(prefix, id string) (int64, error) {
	sequence, err := postgresstorage.ParseRecordID(prefix, id)
	if err != nil {
		return 0, ErrNotFound
	}
	return sequence, nil
}

func marshalText(value any) (string, error) {
	encoded, err := json.Marshal(value)
	return string(encoded), err
}

// ============================ Datasets ============================

const classificationDatasetSelect = `SELECT d.seq, d.board_id, d.name, d.axis_ids, d.created_by, d.created_at,
	COALESCE((SELECT MAX(r.revision) FROM classification_dataset_revisions r WHERE r.dataset_seq = d.seq), 0)
	FROM classification_datasets d`

func scanClassificationDataset(row scanner) (model.ClassificationDataset, error) {
	var dataset model.ClassificationDataset
	var sequence int64
	var axisIDs string
	if err := row.Scan(&sequence, &dataset.BoardID, &dataset.Name, &axisIDs, &dataset.CreatedBy, &dataset.CreatedAt, &dataset.LatestRevision); err != nil {
		return dataset, err
	}
	dataset.ID = postgresstorage.FormatRecordID(ClassificationDatasetIDPrefix, sequence)
	if err := json.Unmarshal([]byte(axisIDs), &dataset.AxisIDs); err != nil {
		return dataset, fmt.Errorf("dataset %s axis_ids does not parse: %w", dataset.ID, err)
	}
	return dataset, nil
}

func classificationDatasetIn(run executor, datasetID string) (*model.ClassificationDataset, int64, error) {
	sequence, err := recordSequence(ClassificationDatasetIDPrefix, datasetID)
	if err != nil {
		return nil, 0, err
	}
	dataset, err := scanClassificationDataset(run.QueryRow(classificationDatasetSelect+` WHERE d.seq = ?`, sequence))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, 0, ErrNotFound
	}
	if err != nil {
		return nil, 0, err
	}
	return &dataset, sequence, nil
}

// GetClassificationDataset reads one dataset; ErrNotFound when there is none.
func (s *Store) GetClassificationDataset(datasetID string) (*model.ClassificationDataset, error) {
	dataset, _, err := classificationDatasetIn(s.db, datasetID)
	return dataset, err
}

// ListClassificationDatasets is a board's datasets, oldest first.
func (s *Store) ListClassificationDatasets(boardID string) ([]model.ClassificationDataset, error) {
	return queryAll(s.db, scanClassificationDataset, classificationDatasetSelect+` WHERE d.board_id = ? ORDER BY d.seq`, boardID)
}

// selectableAxesOf refuses axis ids the board's current taxonomy does not
// have, or archives.
func selectableAxesOf(run executor, boardID string, axisIDs []string) (taxonomyRevisionRecord, error) {
	current, err := currentTaxonomyRevision(run, boardID)
	if err != nil {
		return current, err
	}
	if current.Taxonomy == nil {
		return current, refuse(ClassificationRefusalConflict, "taxonomy_missing", "board %s has no taxonomy; set one before making a dataset", boardID)
	}
	for _, axisID := range axisIDs {
		axis, found := axisOfTaxonomy(*current.Taxonomy, axisID)
		switch {
		case !found:
			return current, refuse(ClassificationRefusalInvalid, "axis_unknown", "axis %s is not in board %s's taxonomy", axisID, boardID)
		case axis.Archived:
			return current, refuse(ClassificationRefusalInvalid, "axis_archived", "axis %s is archived", axisID)
		}
	}
	return current, nil
}

func axisOfTaxonomy(taxonomy msg.ClassificationTaxonomy, axisID string) (msg.ClassificationAxis, bool) {
	for _, axis := range taxonomy.Axes {
		if axis.ID == axisID {
			return axis, true
		}
	}
	return msg.ClassificationAxis{}, false
}

// CreateClassificationDataset names a set of axes on a board. A name the
// board already uses is a conflict.
func (s *Store) CreateClassificationDataset(boardID string, request model.CreateClassificationDatasetRequest, createdBy string) (*model.ClassificationDataset, error) {
	var dataset *model.ClassificationDataset
	err := s.db.writeImmediately(func(run executor) error {
		if _, err := selectableAxesOf(run, boardID, request.AxisIDs); err != nil {
			return err
		}
		var existing int64
		err := run.QueryRow(`SELECT seq FROM classification_datasets WHERE board_id = ? AND name = ?`, boardID, request.Name).Scan(&existing)
		if err == nil {
			return refuse(ClassificationRefusalConflict, "dataset_name_taken", "board %s already has a dataset named %q: %s", boardID, request.Name,
				postgresstorage.FormatRecordID(ClassificationDatasetIDPrefix, existing))
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		axisIDs, err := marshalText(request.AxisIDs)
		if err != nil {
			return err
		}
		var sequence int64
		if err := run.QueryRow(`INSERT INTO classification_datasets (board_id, name, axis_ids, created_by, created_at) VALUES (?, ?, ?, ?, ?) RETURNING seq`,
			boardID, request.Name, axisIDs, createdBy, now()).Scan(&sequence); err != nil {
			return err
		}
		dataset, _, err = classificationDatasetIn(run, postgresstorage.FormatRecordID(ClassificationDatasetIDPrefix, sequence))
		return err
	})
	return dataset, err
}

// reviewedLabel is one card's label joined to the review that set it and the
// decision that review judged.
type reviewedLabel struct {
	item          model.ClassificationDatasetItem
	sourceRemoved bool
}

// reviewedLabelsOn reads the board's labels on the axes, newest review first.
// The joins hold every row to the board: a label, its review and the judged
// decision all name it.
func reviewedLabelsOn(run executor, boardID string, axisIDs []string) ([]reviewedLabel, error) {
	placeholders := strings.TrimSuffix(strings.Repeat("?, ", len(axisIDs)), ", ")
	arguments := []any{boardID}
	for _, axisID := range axisIDs {
		arguments = append(arguments, axisID)
	}
	return queryAll(run, func(row scanner) (reviewedLabel, error) {
		var label reviewedLabel
		var valueIDs string
		if err := row.Scan(&label.item.CardID, &label.item.AxisID, &valueIDs, &label.item.ReviewID, &label.item.ReviewAction,
			&label.item.ReviewerPrincipalID, &label.item.ReviewedAt, &label.item.DecisionID, &label.item.SourceDigest, &label.sourceRemoved); err != nil {
			return label, err
		}
		if err := json.Unmarshal([]byte(valueIDs), &label.item.ExpectedValueIDs); err != nil {
			return label, fmt.Errorf("card %s label on axis %s does not parse: %w", label.item.CardID, label.item.AxisID, err)
		}
		return label, nil
	}, `SELECT l.card_id, l.axis_id, l.value_ids, r.id, r.action, r.reviewer_principal_id, r.created_at, d.id, d.source_digest,
		d.source_removed_at IS NOT NULL
		FROM classification_labels l
		JOIN classification_reviews r ON r.id = l.origin_review_id AND r.board_id = l.board_id
		JOIN classification_decisions d ON d.id = r.decision_id AND d.board_id = l.board_id
		WHERE l.board_id = ? AND r.action IN ('accept', 'correct') AND l.axis_id IN (`+placeholders+`)
		ORDER BY r.created_at DESC, l.card_id, l.axis_id`, arguments...)
}

// datasetItemsFrom sorts labels into the items a revision keeps and the
// count left out for each reason.
func datasetItemsFrom(labels []reviewedLabel, taxonomy msg.ClassificationTaxonomy) ([]model.ClassificationDatasetItem, []model.ClassificationDatasetExclusion) {
	counts := map[model.ClassificationDatasetExclusionReason]int{}
	items := []model.ClassificationDatasetItem{}
	for _, label := range labels {
		reason, excluded := exclusionOf(label, taxonomy)
		switch {
		case excluded:
			counts[reason]++
		case len(items) >= MaximumClassificationDatasetItems:
			counts[model.ClassificationDatasetExclusionOverLimit]++
		default:
			items = append(items, label.item)
		}
	}
	exclusions := []model.ClassificationDatasetExclusion{}
	for _, reason := range []model.ClassificationDatasetExclusionReason{model.ClassificationDatasetExclusionArchivedAxis,
		model.ClassificationDatasetExclusionArchivedValue, model.ClassificationDatasetExclusionSourceRemoved, model.ClassificationDatasetExclusionOverLimit} {
		if counts[reason] > 0 {
			exclusions = append(exclusions, model.ClassificationDatasetExclusion{Reason: reason, Count: counts[reason]})
		}
	}
	slices.SortFunc(items, func(a, b model.ClassificationDatasetItem) int {
		return strings.Compare(a.CardID+"\x00"+a.AxisID, b.CardID+"\x00"+b.AxisID)
	})
	return items, exclusions
}

func exclusionOf(label reviewedLabel, taxonomy msg.ClassificationTaxonomy) (model.ClassificationDatasetExclusionReason, bool) {
	axis, found := axisOfTaxonomy(taxonomy, label.item.AxisID)
	if !found || axis.Archived {
		return model.ClassificationDatasetExclusionArchivedAxis, true
	}
	for _, valueID := range label.item.ExpectedValueIDs {
		archived := true
		for _, value := range axis.Values {
			if value.ID == valueID {
				archived = value.Archived
			}
		}
		if archived {
			return model.ClassificationDatasetExclusionArchivedValue, true
		}
	}
	if label.sourceRemoved {
		return model.ClassificationDatasetExclusionSourceRemoved, true
	}
	return "", false
}

// datasetItemsDigest identifies a revision's items: who said what, about
// which card and axis, judging which decision.
func datasetItemsDigest(items []model.ClassificationDatasetItem) (string, error) {
	type itemIdentity struct {
		CardID, AxisID, ReviewID, DecisionID string
		ExpectedValueIDs                     []string
	}
	identities := make([]itemIdentity, len(items))
	for i, item := range items {
		identities[i] = itemIdentity{CardID: item.CardID, AxisID: item.AxisID, ReviewID: item.ReviewID, DecisionID: item.DecisionID, ExpectedValueIDs: item.ExpectedValueIDs}
	}
	encoded, err := json.Marshal(identities)
	if err != nil {
		return "", err
	}
	return "classification-dataset-items-v1:" + sha256Hex(encoded), nil
}

const classificationDatasetRevisionSelect = `SELECT r.seq, r.dataset_seq, d.board_id, d.axis_ids, r.revision, r.taxonomy_revision, r.taxonomy_digest,
	r.item_count, r.items_digest, r.exclusions, r.created_by, r.created_at
	FROM classification_dataset_revisions r JOIN classification_datasets d ON d.seq = r.dataset_seq`

func scanClassificationDatasetRevision(row scanner) (model.ClassificationDatasetRevision, error) {
	var revision model.ClassificationDatasetRevision
	var sequence, datasetSequence int64
	var axisIDs, exclusions string
	if err := row.Scan(&sequence, &datasetSequence, &revision.BoardID, &axisIDs, &revision.Revision, &revision.TaxonomyRevision, &revision.TaxonomyDigest,
		&revision.ItemCount, &revision.ItemsDigest, &exclusions, &revision.CreatedBy, &revision.CreatedAt); err != nil {
		return revision, err
	}
	revision.ID = postgresstorage.FormatRecordID(ClassificationDatasetRevisionIDPrefix, sequence)
	revision.DatasetID = postgresstorage.FormatRecordID(ClassificationDatasetIDPrefix, datasetSequence)
	if err := json.Unmarshal([]byte(axisIDs), &revision.AxisIDs); err != nil {
		return revision, fmt.Errorf("dataset revision %s axis_ids does not parse: %w", revision.ID, err)
	}
	if err := json.Unmarshal([]byte(exclusions), &revision.Exclusions); err != nil {
		return revision, fmt.Errorf("dataset revision %s exclusions does not parse: %w", revision.ID, err)
	}
	return revision, nil
}

func classificationDatasetRevisionIn(run executor, revisionID string) (*model.ClassificationDatasetRevision, error) {
	sequence, err := recordSequence(ClassificationDatasetRevisionIDPrefix, revisionID)
	if err != nil {
		return nil, err
	}
	revision, err := scanClassificationDatasetRevision(run.QueryRow(classificationDatasetRevisionSelect+` WHERE r.seq = ?`, sequence))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &revision, nil
}

// GetClassificationDatasetRevision reads one revision; ErrNotFound when there
// is none.
func (s *Store) GetClassificationDatasetRevision(revisionID string) (*model.ClassificationDatasetRevision, error) {
	return classificationDatasetRevisionIn(s.db, revisionID)
}

// ListClassificationDatasetRevisions is a dataset's revisions, newest first.
func (s *Store) ListClassificationDatasetRevisions(datasetID string) ([]model.ClassificationDatasetRevision, error) {
	sequence, err := recordSequence(ClassificationDatasetIDPrefix, datasetID)
	if err != nil {
		return nil, err
	}
	return queryAll(s.db, scanClassificationDatasetRevision, classificationDatasetRevisionSelect+` WHERE r.dataset_seq = ? ORDER BY r.revision DESC`, sequence)
}

// FreezeClassificationDatasetRevision freezes the dataset's reviewed labels
// as they are now, under the board's taxonomy revision now, which must be
// expectedTaxonomyRevision. Labels the same as the latest revision's answer
// that revision and write nothing.
func (s *Store) FreezeClassificationDatasetRevision(datasetID string, expectedTaxonomyRevision int64, createdBy string) (*model.FreezeClassificationDatasetRevisionResult, error) {
	var result *model.FreezeClassificationDatasetRevisionResult
	err := s.db.writeImmediately(func(run executor) error {
		dataset, datasetSequence, err := classificationDatasetIn(run, datasetID)
		if err != nil {
			return err
		}
		current, err := currentTaxonomyRevision(run, dataset.BoardID)
		if err != nil {
			return err
		}
		if current.Taxonomy == nil || current.Revision != expectedTaxonomyRevision {
			refusal := refuse(ClassificationRefusalConflict, "taxonomy_revision_moved", "board %s's taxonomy is at revision %d, not %d; read it again",
				dataset.BoardID, current.Revision, expectedTaxonomyRevision)
			refusal.Current = map[string]int64{"taxonomy_revision": current.Revision}
			return refusal
		}
		labels, err := reviewedLabelsOn(run, dataset.BoardID, dataset.AxisIDs)
		if err != nil {
			return err
		}
		items, exclusions := datasetItemsFrom(labels, *current.Taxonomy)
		digest, err := datasetItemsDigest(items)
		if err != nil {
			return err
		}
		if dataset.LatestRevision > 0 {
			latest, err := scanClassificationDatasetRevision(run.QueryRow(classificationDatasetRevisionSelect+` WHERE r.dataset_seq = ? AND r.revision = ?`,
				datasetSequence, dataset.LatestRevision))
			if err != nil {
				return err
			}
			if latest.ItemsDigest == digest && latest.TaxonomyRevision == current.Revision {
				result = &model.FreezeClassificationDatasetRevisionResult{Revision: latest}
				return nil
			}
		}
		revisionID, err := insertDatasetRevision(run, datasetSequence, dataset.LatestRevision+1, current, items, digest, exclusions, createdBy)
		if err != nil {
			return err
		}
		revision, err := classificationDatasetRevisionIn(run, revisionID)
		if err != nil {
			return err
		}
		result = &model.FreezeClassificationDatasetRevisionResult{Revision: *revision, Created: true}
		return nil
	})
	return result, err
}

func insertDatasetRevision(run executor, datasetSequence, number int64, taxonomy taxonomyRevisionRecord, items []model.ClassificationDatasetItem,
	digest string, exclusions []model.ClassificationDatasetExclusion, createdBy string) (string, error) {
	encodedExclusions, err := marshalText(exclusions)
	if err != nil {
		return "", err
	}
	var sequence int64
	if err := run.QueryRow(`INSERT INTO classification_dataset_revisions (dataset_seq, revision, taxonomy_revision, taxonomy_digest, item_count,
		items_digest, exclusions, created_by, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING seq`,
		datasetSequence, number, taxonomy.Revision, taxonomy.Digest, len(items), digest, encodedExclusions, createdBy, now()).Scan(&sequence); err != nil {
		return "", err
	}
	for _, item := range items {
		values, err := marshalText(item.ExpectedValueIDs)
		if err != nil {
			return "", err
		}
		if _, err := run.Exec(`INSERT INTO classification_dataset_items (revision_seq, card_id, axis_id, expected_value_ids, review_id, review_action,
			reviewer_principal_id, reviewed_at, decision_id, source_digest) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			sequence, item.CardID, item.AxisID, values, item.ReviewID, item.ReviewAction, item.ReviewerPrincipalID, item.ReviewedAt,
			item.DecisionID, item.SourceDigest); err != nil {
			return "", err
		}
	}
	return postgresstorage.FormatRecordID(ClassificationDatasetRevisionIDPrefix, sequence), nil
}

const classificationDatasetItemSelect = `SELECT seq, revision_seq, card_id, axis_id, expected_value_ids, review_id, review_action,
	reviewer_principal_id, reviewed_at, decision_id, source_digest FROM classification_dataset_items`

func scanClassificationDatasetItem(row scanner) (model.ClassificationDatasetItem, error) {
	var item model.ClassificationDatasetItem
	var sequence, revisionSequence int64
	var values string
	if err := row.Scan(&sequence, &revisionSequence, &item.CardID, &item.AxisID, &values, &item.ReviewID, &item.ReviewAction,
		&item.ReviewerPrincipalID, &item.ReviewedAt, &item.DecisionID, &item.SourceDigest); err != nil {
		return item, err
	}
	item.ID = postgresstorage.FormatRecordID(ClassificationDatasetItemIDPrefix, sequence)
	item.DatasetRevisionID = postgresstorage.FormatRecordID(ClassificationDatasetRevisionIDPrefix, revisionSequence)
	if err := json.Unmarshal([]byte(values), &item.ExpectedValueIDs); err != nil {
		return item, fmt.Errorf("dataset item %s expected_value_ids does not parse: %w", item.ID, err)
	}
	return item, nil
}

// AllClassificationDatasetItems is every item of a revision, in id order. A
// revision holds at most MaximumClassificationDatasetItems.
func (s *Store) AllClassificationDatasetItems(revisionID string) ([]model.ClassificationDatasetItem, error) {
	sequence, err := recordSequence(ClassificationDatasetRevisionIDPrefix, revisionID)
	if err != nil {
		return nil, err
	}
	return queryAll(s.db, scanClassificationDatasetItem, classificationDatasetItemSelect+` WHERE revision_seq = ? ORDER BY seq`, sequence)
}

// ListClassificationDatasetItems is one page of a revision's items, after the
// item the cursor names.
func (s *Store) ListClassificationDatasetItems(revisionID, cursor string, limit int) (*model.ClassificationDatasetItemPage, error) {
	sequence, err := recordSequence(ClassificationDatasetRevisionIDPrefix, revisionID)
	if err != nil {
		return nil, err
	}
	after, err := pageCursor(ClassificationDatasetItemIDPrefix, cursor)
	if err != nil {
		return nil, err
	}
	items, err := queryAll(s.db, scanClassificationDatasetItem, classificationDatasetItemSelect+` WHERE revision_seq = ? AND seq > ? ORDER BY seq LIMIT ?`,
		sequence, after, limit+1)
	if err != nil {
		return nil, err
	}
	page := &model.ClassificationDatasetItemPage{Items: items}
	if len(items) > limit {
		page.Items = items[:limit]
		page.NextCursor = items[limit-1].ID
	}
	return page, nil
}

// pageCursor reads a cursor that is the last record id of the page before;
// empty is the start.
func pageCursor(prefix, cursor string) (int64, error) {
	if cursor == "" {
		return 0, nil
	}
	sequence, err := postgresstorage.ParseRecordID(prefix, cursor)
	if err != nil {
		return 0, ErrBadCursor
	}
	return sequence, nil
}

// ClassificationDecisionSources is the source of each named decision on the
// board, by decision id. A decision whose source was removed, or that is not
// on the board, is absent.
func (s *Store) ClassificationDecisionSources(boardID string, decisionIDs []string) (map[string]msg.ClassificationSourceSnapshot, error) {
	sources := map[string]msg.ClassificationSourceSnapshot{}
	for _, decisionID := range decisionIDs {
		var encoded sql.NullString
		err := s.db.QueryRow(`SELECT source_snapshot FROM classification_decisions WHERE board_id = ? AND id = ? AND source_removed_at IS NULL`,
			boardID, decisionID).Scan(&encoded)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !encoded.Valid {
			continue
		}
		var source msg.ClassificationSourceSnapshot
		if err := json.Unmarshal([]byte(encoded.String), &source); err != nil {
			return nil, fmt.Errorf("decision %s source does not parse: %w", decisionID, err)
		}
		sources[decisionID] = source
	}
	return sources, nil
}

// ClassificationTaxonomyAtRevision is the board's taxonomy as it was at one
// revision; ErrNotFound when the board never had that revision.
func (s *Store) ClassificationTaxonomyAtRevision(boardID string, revision int64) (*msg.ClassificationTaxonomy, error) {
	record, err := taxonomyRevisionNumbered(s.db, boardID, revision)
	if err != nil {
		return nil, err
	}
	if record.Taxonomy == nil {
		return nil, ErrNotFound
	}
	return record.Taxonomy, nil
}

// ============================ Candidates ============================

const classificationCandidateSelect = `SELECT seq, board_id, model, note, created_by, created_at FROM classification_candidates`

func scanClassificationCandidate(row scanner) (model.ClassificationCandidate, error) {
	var candidate model.ClassificationCandidate
	var sequence int64
	if err := row.Scan(&sequence, &candidate.BoardID, &candidate.Model, &candidate.Note, &candidate.CreatedBy, &candidate.CreatedAt); err != nil {
		return candidate, err
	}
	candidate.ID = postgresstorage.FormatRecordID(ClassificationCandidateIDPrefix, sequence)
	return candidate, nil
}

func classificationCandidateIn(run executor, candidateID string) (*model.ClassificationCandidate, int64, error) {
	sequence, err := recordSequence(ClassificationCandidateIDPrefix, candidateID)
	if err != nil {
		return nil, 0, err
	}
	candidate, err := scanClassificationCandidate(run.QueryRow(classificationCandidateSelect+` WHERE seq = ?`, sequence))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, 0, ErrNotFound
	}
	if err != nil {
		return nil, 0, err
	}
	return &candidate, sequence, nil
}

// CreateClassificationCandidate records a candidate for a board.
func (s *Store) CreateClassificationCandidate(boardID string, request model.CreateClassificationCandidateRequest, createdBy string) (*model.ClassificationCandidate, error) {
	var sequence int64
	if err := s.db.QueryRow(`INSERT INTO classification_candidates (board_id, model, note, created_by, created_at) VALUES (?, ?, ?, ?, ?) RETURNING seq`,
		boardID, request.Model, request.Note, createdBy, now()).Scan(&sequence); err != nil {
		return nil, err
	}
	candidate, _, err := classificationCandidateIn(s.db, postgresstorage.FormatRecordID(ClassificationCandidateIDPrefix, sequence))
	return candidate, err
}

// GetClassificationCandidate reads one candidate; ErrNotFound when there is none.
func (s *Store) GetClassificationCandidate(candidateID string) (*model.ClassificationCandidate, error) {
	candidate, _, err := classificationCandidateIn(s.db, candidateID)
	return candidate, err
}

// ListClassificationCandidates is a board's candidates, oldest first.
func (s *Store) ListClassificationCandidates(boardID string) ([]model.ClassificationCandidate, error) {
	return queryAll(s.db, scanClassificationCandidate, classificationCandidateSelect+` WHERE board_id = ? ORDER BY seq`, boardID)
}

// ============================ Evaluations ============================

const classificationEvaluationSelect = `SELECT seq, board_id, candidate_seq, dataset_revision_seq, attempt, retry_of_seq, state, operation_id,
	requested_by, created_at, finished_at, error_code, error_message, metrics FROM classification_evaluations`

func scanClassificationEvaluation(row scanner) (model.ClassificationEvaluation, error) {
	var evaluation model.ClassificationEvaluation
	var sequence, candidateSequence, revisionSequence int64
	var retryOf sql.NullInt64
	var finishedAt sql.NullTime
	var metrics sql.NullString
	if err := row.Scan(&sequence, &evaluation.BoardID, &candidateSequence, &revisionSequence, &evaluation.Attempt, &retryOf, &evaluation.State,
		&evaluation.OperationID, &evaluation.RequestedBy, &evaluation.CreatedAt, &finishedAt, &evaluation.ErrorCode, &evaluation.ErrorMessage, &metrics); err != nil {
		return evaluation, err
	}
	evaluation.ID = postgresstorage.FormatRecordID(ClassificationEvaluationIDPrefix, sequence)
	evaluation.CandidateID = postgresstorage.FormatRecordID(ClassificationCandidateIDPrefix, candidateSequence)
	evaluation.DatasetRevisionID = postgresstorage.FormatRecordID(ClassificationDatasetRevisionIDPrefix, revisionSequence)
	if retryOf.Valid {
		evaluation.RetryOf = postgresstorage.FormatRecordID(ClassificationEvaluationIDPrefix, retryOf.Int64)
	}
	if finishedAt.Valid {
		evaluation.FinishedAt = &finishedAt.Time
	}
	if metrics.Valid {
		evaluation.Metrics = &model.ClassificationEvaluationMetrics{}
		if err := json.Unmarshal([]byte(metrics.String), evaluation.Metrics); err != nil {
			return evaluation, fmt.Errorf("evaluation %s metrics does not parse: %w", evaluation.ID, err)
		}
	}
	return evaluation, nil
}

func classificationEvaluationIn(run executor, evaluationID string) (*model.ClassificationEvaluation, error) {
	sequence, err := recordSequence(ClassificationEvaluationIDPrefix, evaluationID)
	if err != nil {
		return nil, err
	}
	evaluation, err := scanClassificationEvaluation(run.QueryRow(classificationEvaluationSelect+` WHERE seq = ?`, sequence))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &evaluation, nil
}

// GetClassificationEvaluation reads one evaluation; ErrNotFound when there is none.
func (s *Store) GetClassificationEvaluation(evaluationID string) (*model.ClassificationEvaluation, error) {
	return classificationEvaluationIn(s.db, evaluationID)
}

// ListClassificationEvaluations is a board's evaluations, newest first, at
// most limit.
func (s *Store) ListClassificationEvaluations(boardID string, limit int) ([]model.ClassificationEvaluation, error) {
	return queryAll(s.db, scanClassificationEvaluation, classificationEvaluationSelect+` WHERE board_id = ? ORDER BY seq DESC LIMIT ?`, boardID, limit)
}

// NewClassificationEvaluation is an evaluation asked for.
type NewClassificationEvaluation struct {
	BoardID           string
	CandidateID       string
	DatasetRevisionID string
	RetryOf           string
	RequestedBy       string
}

// CreateClassificationEvaluation starts an attempt at a candidate on a
// dataset revision, both on the board. When the pair's latest attempt has not
// failed it is answered instead (created false). A failed one is followed
// only by an attempt that names it in RetryOf, up to
// model.MaximumClassificationEvaluationAttempts.
func (s *Store) CreateClassificationEvaluation(request NewClassificationEvaluation) (*model.ClassificationEvaluation, bool, error) {
	var evaluation *model.ClassificationEvaluation
	created := false
	err := s.db.writeImmediately(func(run executor) error {
		candidateSequence, revisionSequence, err := evaluationPairOnBoard(run, request)
		if err != nil {
			return err
		}
		latest, err := queryAll(run, scanClassificationEvaluation, classificationEvaluationSelect+
			` WHERE candidate_seq = ? AND dataset_revision_seq = ? ORDER BY attempt DESC LIMIT 1`, candidateSequence, revisionSequence)
		if err != nil {
			return err
		}
		var previous *model.ClassificationEvaluation
		if len(latest) == 1 {
			previous = &latest[0]
		}
		attempt, retryOf, answer, err := nextEvaluationAttempt(previous, request.RetryOf)
		if err != nil || answer != nil {
			evaluation = answer
			return err
		}
		var sequence int64
		if err := run.QueryRow(`INSERT INTO classification_evaluations (board_id, candidate_seq, dataset_revision_seq, attempt, retry_of_seq, state,
			requested_by, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?) RETURNING seq`, request.BoardID, candidateSequence, revisionSequence, attempt,
			retryOf, model.ClassificationEvaluationSubmitting, request.RequestedBy, now()).Scan(&sequence); err != nil {
			return err
		}
		created = true
		evaluation, err = classificationEvaluationIn(run, postgresstorage.FormatRecordID(ClassificationEvaluationIDPrefix, sequence))
		return err
	})
	return evaluation, created, err
}

func evaluationPairOnBoard(run executor, request NewClassificationEvaluation) (int64, int64, error) {
	candidate, candidateSequence, err := classificationCandidateIn(run, request.CandidateID)
	if errors.Is(err, ErrNotFound) || (err == nil && candidate.BoardID != request.BoardID) {
		return 0, 0, refuse(ClassificationRefusalNotFound, "candidate_not_on_board", "board %s has no candidate %s", request.BoardID, request.CandidateID)
	}
	if err != nil {
		return 0, 0, err
	}
	revision, err := classificationDatasetRevisionIn(run, request.DatasetRevisionID)
	if errors.Is(err, ErrNotFound) || (err == nil && revision.BoardID != request.BoardID) {
		return 0, 0, refuse(ClassificationRefusalNotFound, "dataset_revision_not_on_board", "board %s has no dataset revision %s", request.BoardID, request.DatasetRevisionID)
	}
	if err != nil {
		return 0, 0, err
	}
	if revision.ItemCount == 0 {
		return 0, 0, refuse(ClassificationRefusalConflict, "dataset_revision_empty", "dataset revision %s holds no reviewed label to evaluate against", revision.ID)
	}
	revisionSequence, err := recordSequence(ClassificationDatasetRevisionIDPrefix, revision.ID)
	return candidateSequence, revisionSequence, err
}

// nextEvaluationAttempt decides what a request for an evaluation gets: the
// attempt number to write and what it retries, or an evaluation that already
// answers it, or a refusal.
func nextEvaluationAttempt(previous *model.ClassificationEvaluation, retryOf string) (int, sql.NullInt64, *model.ClassificationEvaluation, error) {
	none := sql.NullInt64{}
	switch {
	case previous == nil && retryOf != "":
		return 0, none, nil, refuse(ClassificationRefusalConflict, "nothing_to_retry", "this candidate was never evaluated on this dataset revision")
	case previous == nil:
		return 1, none, nil, nil
	case previous.State != model.ClassificationEvaluationFailed && retryOf != "":
		return 0, none, nil, &ClassificationRefusal{Kind: ClassificationRefusalConflict, Code: "evaluation_not_failed",
			Message: fmt.Sprintf("%s has not failed; only a failed attempt is retried", previous.ID), Current: previous}
	case previous.State != model.ClassificationEvaluationFailed:
		return 0, none, previous, nil
	case retryOf == "":
		return 0, none, nil, &ClassificationRefusal{Kind: ClassificationRefusalConflict, Code: "evaluation_failed",
			Message: fmt.Sprintf("%s failed (%s); to try again, name it in retry_of", previous.ID, previous.ErrorCode), Current: previous}
	case retryOf != previous.ID:
		return 0, none, nil, &ClassificationRefusal{Kind: ClassificationRefusalConflict, Code: "retry_of_not_latest",
			Message: fmt.Sprintf("the latest attempt is %s, not %s", previous.ID, retryOf), Current: previous}
	case previous.Attempt >= model.MaximumClassificationEvaluationAttempts:
		return 0, none, nil, &ClassificationRefusal{Kind: ClassificationRefusalConflict, Code: "evaluation_attempts_exhausted",
			Message: fmt.Sprintf("this candidate failed %d times on this dataset revision; freeze a new revision or make a new candidate", previous.Attempt), Current: previous}
	}
	sequence, err := recordSequence(ClassificationEvaluationIDPrefix, previous.ID)
	return previous.Attempt + 1, sql.NullInt64{Int64: sequence, Valid: true}, nil, err
}

// moveClassificationEvaluation moves an evaluation in one of the from states,
// with the assignments and arguments given; moved is false when it was in
// none of them, and the evaluation is answered as it is.
func (s *Store) moveClassificationEvaluation(evaluationID string, from []model.ClassificationEvaluationState, assignments string, arguments ...any) (*model.ClassificationEvaluation, bool, error) {
	sequence, err := recordSequence(ClassificationEvaluationIDPrefix, evaluationID)
	if err != nil {
		return nil, false, err
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?, ", len(from)), ", ")
	all := append(arguments, sequence)
	for _, state := range from {
		all = append(all, state)
	}
	result, err := s.db.Exec(`UPDATE classification_evaluations SET `+assignments+` WHERE seq = ? AND state IN (`+placeholders+`)`, all...)
	if err != nil {
		return nil, false, err
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return nil, false, err
	}
	evaluation, err := classificationEvaluationIn(s.db, evaluationID)
	return evaluation, changed == 1, err
}

// SetClassificationEvaluationOperation records the operation that runs a
// submitting evaluation, which is then running.
func (s *Store) SetClassificationEvaluationOperation(evaluationID, operationID string) (*model.ClassificationEvaluation, error) {
	evaluation, moved, err := s.moveClassificationEvaluation(evaluationID, []model.ClassificationEvaluationState{model.ClassificationEvaluationSubmitting},
		`state = ?, operation_id = ?`, model.ClassificationEvaluationRunning, operationID)
	if err == nil && !moved {
		err = fmt.Errorf("evaluation %s is %s, not submitting; its operation %s was not recorded", evaluationID, evaluation.State, operationID)
	}
	return evaluation, err
}

// FailClassificationEvaluation ends a submitting or running evaluation as
// failed. moved is false when it had already ended.
func (s *Store) FailClassificationEvaluation(evaluationID, code, message string) (*model.ClassificationEvaluation, bool, error) {
	return s.moveClassificationEvaluation(evaluationID, []model.ClassificationEvaluationState{model.ClassificationEvaluationSubmitting, model.ClassificationEvaluationRunning},
		`state = ?, error_code = ?, error_message = ?, finished_at = ?`, model.ClassificationEvaluationFailed, code, message, now())
}

// ClassificationEvaluationResultRow is one item's result as an evaluation
// writes it.
type ClassificationEvaluationResultRow struct {
	ItemID            string
	PredictedValueIDs []string
	Outcome           model.ClassificationEvaluationOutcome
}

// CompleteClassificationEvaluation ends a submitting or running evaluation as
// succeeded (submitting when no item had a source to show a model),
// with its results and metrics, in one transaction. moved is false when it
// had already ended, and nothing is written.
func (s *Store) CompleteClassificationEvaluation(evaluationID string, results []ClassificationEvaluationResultRow, metrics model.ClassificationEvaluationMetrics) (*model.ClassificationEvaluation, bool, error) {
	sequence, err := recordSequence(ClassificationEvaluationIDPrefix, evaluationID)
	if err != nil {
		return nil, false, err
	}
	encodedMetrics, err := marshalText(metrics)
	if err != nil {
		return nil, false, err
	}
	moved := false
	err = s.db.inTransaction(func(run executor) error {
		result, err := run.Exec(`UPDATE classification_evaluations SET state = ?, metrics = ?, finished_at = ? WHERE seq = ? AND state IN (?, ?)`,
			model.ClassificationEvaluationSucceeded, encodedMetrics, now(), sequence, model.ClassificationEvaluationSubmitting, model.ClassificationEvaluationRunning)
		if err != nil {
			return err
		}
		changed, err := result.RowsAffected()
		if err != nil || changed == 0 {
			return err
		}
		moved = true
		for _, row := range results {
			itemSequence, err := recordSequence(ClassificationDatasetItemIDPrefix, row.ItemID)
			if err != nil {
				return fmt.Errorf("result names %q, which is not a dataset item id", row.ItemID)
			}
			predicted, err := marshalText(row.PredictedValueIDs)
			if err != nil {
				return err
			}
			if _, err := run.Exec(`INSERT INTO classification_evaluation_results (evaluation_seq, item_seq, outcome, predicted_value_ids) VALUES (?, ?, ?, ?)`,
				sequence, itemSequence, row.Outcome, predicted); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	evaluation, err := classificationEvaluationIn(s.db, evaluationID)
	return evaluation, moved, err
}

// ListClassificationEvaluationResults is one page of an evaluation's results,
// after the item the cursor names; outcome, when set, keeps only that one.
func (s *Store) ListClassificationEvaluationResults(evaluationID string, outcome model.ClassificationEvaluationOutcome, cursor string, limit int) (*model.ClassificationEvaluationResultPage, error) {
	sequence, err := recordSequence(ClassificationEvaluationIDPrefix, evaluationID)
	if err != nil {
		return nil, err
	}
	after, err := pageCursor(ClassificationDatasetItemIDPrefix, cursor)
	if err != nil {
		return nil, err
	}
	condition, arguments := "", []any{sequence, after}
	if outcome != "" {
		condition, arguments = " AND e.outcome = ?", append(arguments, outcome)
	}
	results, err := queryAll(s.db, func(row scanner) (model.ClassificationEvaluationResult, error) {
		var result model.ClassificationEvaluationResult
		var itemSequence int64
		var expected, predicted string
		if err := row.Scan(&itemSequence, &result.CardID, &result.AxisID, &expected, &predicted, &result.Outcome); err != nil {
			return result, err
		}
		result.ItemID = postgresstorage.FormatRecordID(ClassificationDatasetItemIDPrefix, itemSequence)
		if err := json.Unmarshal([]byte(expected), &result.ExpectedValueIDs); err != nil {
			return result, err
		}
		return result, json.Unmarshal([]byte(predicted), &result.PredictedValueIDs)
	}, `SELECT i.seq, i.card_id, i.axis_id, i.expected_value_ids, e.predicted_value_ids, e.outcome
		FROM classification_evaluation_results e JOIN classification_dataset_items i ON i.seq = e.item_seq
		WHERE e.evaluation_seq = ? AND i.seq > ?`+condition+` ORDER BY i.seq LIMIT ?`, append(arguments, limit+1)...)
	if err != nil {
		return nil, err
	}
	page := &model.ClassificationEvaluationResultPage{Results: results}
	if len(results) > limit {
		page.Results = results[:limit]
		page.NextCursor = results[limit-1].ItemID
	}
	return page, nil
}

// ============================ Promotion ============================

const classificationPromotionSelect = `SELECT seq, board_id, candidate_seq, evaluation_seq, promoted_by, note, created_at FROM classification_promotions`

func scanClassificationPromotion(row scanner) (model.ClassificationPromotion, error) {
	var promotion model.ClassificationPromotion
	var candidate, evaluation sql.NullInt64
	if err := row.Scan(&promotion.Sequence, &promotion.BoardID, &candidate, &evaluation, &promotion.PromotedBy, &promotion.Note, &promotion.CreatedAt); err != nil {
		return promotion, err
	}
	promotion.ID = postgresstorage.FormatRecordID(ClassificationPromotionIDPrefix, promotion.Sequence)
	if candidate.Valid {
		promotion.CandidateID = postgresstorage.FormatRecordID(ClassificationCandidateIDPrefix, candidate.Int64)
	}
	if evaluation.Valid {
		promotion.EvaluationID = postgresstorage.FormatRecordID(ClassificationEvaluationIDPrefix, evaluation.Int64)
	}
	return promotion, nil
}

func boardClassificationPromotionIn(run executor, boardID string) (*model.BoardClassificationPromotion, error) {
	state := &model.BoardClassificationPromotion{BoardID: boardID}
	newest, err := queryAll(run, scanClassificationPromotion, classificationPromotionSelect+` WHERE board_id = ? ORDER BY seq DESC LIMIT 1`, boardID)
	if err != nil || len(newest) == 0 {
		return state, err
	}
	state.PromotionSequence = newest[0].Sequence
	if newest[0].CandidateID == "" {
		return state, nil
	}
	state.InForce = &newest[0]
	state.Candidate, _, err = classificationCandidateIn(run, newest[0].CandidateID)
	return state, err
}

// BoardClassificationPromotion is the board's promotion now. Enabled is the
// API's to fill in.
func (s *Store) BoardClassificationPromotion(boardID string) (*model.BoardClassificationPromotion, error) {
	return boardClassificationPromotionIn(s.db, boardID)
}

// ListClassificationPromotions is every promotion and withdrawal on the
// board, newest first.
func (s *Store) ListClassificationPromotions(boardID string) ([]model.ClassificationPromotion, error) {
	return queryAll(s.db, scanClassificationPromotion, classificationPromotionSelect+` WHERE board_id = ? ORDER BY seq DESC`, boardID)
}

// ChangeClassificationPromotion promotes a candidate or withdraws the
// promotion, when the board's newest promotion is still expectedSequence (0
// for a board never promoted).
func (s *Store) ChangeClassificationPromotion(boardID string, change model.ClassificationPromotionChange, expectedSequence int64, personID string) error {
	return s.db.writeImmediately(func(run executor) error {
		state, err := boardClassificationPromotionIn(run, boardID)
		if err != nil {
			return err
		}
		if state.PromotionSequence != expectedSequence {
			refusal := refuse(ClassificationRefusalStale, "promotion_moved", "the board's promotion changed since it was read; read it again")
			refusal.Current = state
			return refusal
		}
		var candidateSequence, evaluationSequence sql.NullInt64
		var note string
		switch change := change.(type) {
		case *model.PromoteClassificationCandidateRequest:
			note = change.Note
			if candidateSequence, evaluationSequence, err = promotableCandidate(run, boardID, change, state); err != nil {
				return err
			}
		case *model.WithdrawClassificationPromotionRequest:
			note = change.Note
			if state.InForce == nil {
				return refuse(ClassificationRefusalConflict, "nothing_promoted", "board %s has no promoted candidate to withdraw", boardID)
			}
		}
		_, err = run.Exec(`INSERT INTO classification_promotions (board_id, candidate_seq, evaluation_seq, promoted_by, note, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
			boardID, candidateSequence, evaluationSequence, personID, note, now())
		return err
	})
}

// promotableCandidate holds a promotion to its rules: the candidate is the
// board's and not already promoted, and the evaluation is its, succeeded, on
// a dataset revision frozen under the board's taxonomy revision now.
func promotableCandidate(run executor, boardID string, change *model.PromoteClassificationCandidateRequest, state *model.BoardClassificationPromotion) (sql.NullInt64, sql.NullInt64, error) {
	none := sql.NullInt64{}
	candidate, candidateSequence, err := classificationCandidateIn(run, change.CandidateID)
	if errors.Is(err, ErrNotFound) || (err == nil && candidate.BoardID != boardID) {
		return none, none, refuse(ClassificationRefusalNotFound, "candidate_not_on_board", "board %s has no candidate %s", boardID, change.CandidateID)
	}
	if err != nil {
		return none, none, err
	}
	if state.InForce != nil && state.InForce.CandidateID == candidate.ID {
		return none, none, refuse(ClassificationRefusalConflict, "candidate_already_promoted", "%s is the board's promoted candidate already", candidate.ID)
	}
	evaluation, err := classificationEvaluationIn(run, change.EvaluationID)
	if errors.Is(err, ErrNotFound) || (err == nil && evaluation.CandidateID != candidate.ID) {
		return none, none, refuse(ClassificationRefusalNotFound, "evaluation_not_of_candidate", "%s has no evaluation %s", candidate.ID, change.EvaluationID)
	}
	if err != nil {
		return none, none, err
	}
	if evaluation.State != model.ClassificationEvaluationSucceeded {
		return none, none, refuse(ClassificationRefusalConflict, "evaluation_not_succeeded", "%s is %s; only a succeeded evaluation supports a promotion", evaluation.ID, evaluation.State)
	}
	revision, err := classificationDatasetRevisionIn(run, evaluation.DatasetRevisionID)
	if err != nil {
		return none, none, err
	}
	current, err := currentTaxonomyRevision(run, boardID)
	if err != nil {
		return none, none, err
	}
	if revision.TaxonomyRevision != current.Revision {
		return none, none, refuse(ClassificationRefusalConflict, "evaluation_under_older_taxonomy",
			"%s judged dataset revision %s, frozen under taxonomy revision %d; the board is at %d. Freeze a new revision and evaluate again",
			evaluation.ID, revision.ID, revision.TaxonomyRevision, current.Revision)
	}
	evaluationSequence, err := recordSequence(ClassificationEvaluationIDPrefix, evaluation.ID)
	return sql.NullInt64{Int64: candidateSequence, Valid: true}, sql.NullInt64{Int64: evaluationSequence, Valid: true}, err
}

// ============================ Reads across decisions ============================

// NewestClassificationDecisions is the newest decision on the board for each
// card it has one for, without source text, by card id.
func (s *Store) NewestClassificationDecisions(boardID string) (map[string]*model.ClassificationDecision, error) {
	decisions, err := queryAll(s.db, func(row scanner) (*model.ClassificationDecision, error) { return scanDecision(row, false) },
		`SELECT DISTINCT ON (d.card_id) `+decisionColumns+` FROM classification_decisions d WHERE d.board_id = ? ORDER BY d.card_id, d.sequence DESC`, boardID)
	if err != nil {
		return nil, err
	}
	byCard := map[string]*model.ClassificationDecision{}
	for _, decision := range decisions {
		byCard[decision.CardID] = decision
	}
	return byCard, nil
}

// LabeledCardsOnBoard is every card carrying a label on the board.
func (s *Store) LabeledCardsOnBoard(boardID string) (map[string]bool, error) {
	cards, err := queryAll(s.db, func(row scanner) (string, error) {
		var cardID string
		return cardID, row.Scan(&cardID)
	}, `SELECT DISTINCT card_id FROM classification_labels WHERE board_id = ?`, boardID)
	if err != nil {
		return nil, err
	}
	labeled := map[string]bool{}
	for _, cardID := range cards {
		labeled[cardID] = true
	}
	return labeled, nil
}

// LabelsOnAxis is each card's label on one axis of the board, by card id.
func (s *Store) LabelsOnAxis(boardID, axisID string) (map[string]model.ClassificationLabel, error) {
	type cardLabel struct {
		cardID string
		label  model.ClassificationLabel
	}
	labels, err := queryAll(s.db, func(row scanner) (cardLabel, error) {
		var read cardLabel
		var valueIDs string
		if err := row.Scan(&read.cardID, &read.label.AxisID, &valueIDs, &read.label.OriginDecisionID, &read.label.OriginReviewID, &read.label.UpdatedAt); err != nil {
			return read, err
		}
		return read, json.Unmarshal([]byte(valueIDs), &read.label.ValueIDs)
	}, `SELECT card_id, axis_id, value_ids, origin_decision_id, origin_review_id, updated_at FROM classification_labels WHERE board_id = ? AND axis_id = ?`,
		boardID, axisID)
	if err != nil {
		return nil, err
	}
	byCard := map[string]model.ClassificationLabel{}
	for _, read := range labels {
		byCard[read.cardID] = read.label
	}
	return byCard, nil
}

// ReportDecision is a decision with the reviews of it, for a report.
type ReportDecision struct {
	Decision model.ClassificationDecision
	Reviews  []model.ClassificationReview
}

// CountClassificationDecisionsPublished counts the board's decisions
// published in [from, to).
func (s *Store) CountClassificationDecisionsPublished(boardID string, from, to time.Time) (int, error) {
	var count int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM classification_decisions WHERE board_id = ? AND published_at >= ? AND published_at < ?`, boardID, from, to).Scan(&count)
	return count, err
}

// ClassificationDecisionsPublished is the board's decisions published in
// [from, to), oldest first, each with its reviews oldest first. The caller
// bounds the window by counting first.
func (s *Store) ClassificationDecisionsPublished(boardID string, from, to time.Time) ([]ReportDecision, error) {
	decisions, err := queryAll(s.db, func(row scanner) (*model.ClassificationDecision, error) { return scanDecision(row, false) },
		`SELECT `+decisionColumns+` FROM classification_decisions d WHERE d.board_id = ? AND d.published_at >= ? AND d.published_at < ? ORDER BY d.sequence`,
		boardID, from, to)
	if err != nil {
		return nil, err
	}
	reviews, err := queryAll(s.db, func(row scanner) (*model.ClassificationReview, error) { return scanReview(row) },
		`SELECT `+reviewColumns+` FROM classification_reviews WHERE decision_id IN (SELECT id FROM classification_decisions
			WHERE board_id = ? AND published_at >= ? AND published_at < ?) ORDER BY created_at, id`, boardID, from, to)
	if err != nil {
		return nil, err
	}
	byDecision := map[string][]model.ClassificationReview{}
	for _, review := range reviews {
		byDecision[review.DecisionID] = append(byDecision[review.DecisionID], *review)
	}
	out := make([]ReportDecision, len(decisions))
	for i, decision := range decisions {
		out[i] = ReportDecision{Decision: *decision, Reviews: byDecision[decision.ID]}
	}
	return out, nil
}

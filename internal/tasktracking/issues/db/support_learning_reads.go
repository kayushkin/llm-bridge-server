package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/model"
	"github.com/kayushkin/llm-bridge/msg"
)

// The reads of issues' classification records that the support learning
// store makes (internal/tasktracking/supportlearning). It keeps datasets,
// evaluations, promotions, replays and feedback in a module of its own, and
// reads what issues holds — labels, reviews, decisions and taxonomies — only
// through these, by way of the Go calls in api/support_learning_calls.go.
// Nothing here writes.

// ReviewedClassificationLabel is one card's label on one axis, joined to the
// review that set it and to the decision that review judged.
type ReviewedClassificationLabel struct {
	CardID              string
	AxisID              string
	ValueIDs            []string
	ReviewID            string
	ReviewAction        model.ClassificationReviewAction
	ReviewerPrincipalID string
	ReviewedAt          time.Time
	DecisionID          string
	SourceDigest        string
	// SourceRemoved is whether the judged decision's source was purged.
	SourceRemoved bool
}

// ReviewedClassificationLabels is a board's taxonomy now and its reviewed
// labels on some axes, read from one snapshot, so the labels are the ones
// that stood under that taxonomy revision.
type ReviewedClassificationLabels struct {
	// TaxonomyRevision is 0 and Taxonomy nil for a board that never had a
	// taxonomy.
	TaxonomyRevision int64
	Taxonomy         *msg.ClassificationTaxonomy
	TaxonomyDigest   string
	// Labels are newest review first.
	Labels []ReviewedClassificationLabel
}

// ReviewedClassificationLabels reads the board's taxonomy and its labels on
// the axes in one read-only transaction at repeatable read, so no write
// between the two reads shows in one and not the other. Only labels a
// person's review set (accept or correct) are read, and the joins hold every
// row to the board: a label, its review and the judged decision all name it.
func (s *Store) ReviewedClassificationLabels(boardID string, axisIDs []string) (*ReviewedClassificationLabels, error) {
	var read *ReviewedClassificationLabels
	err := s.db.inTransaction(func(run executor) error {
		if _, err := run.Exec(`SET TRANSACTION ISOLATION LEVEL REPEATABLE READ, READ ONLY`); err != nil {
			return err
		}
		taxonomy, err := currentTaxonomyRevision(run, boardID)
		if err != nil {
			return err
		}
		labels, err := reviewedLabelsOn(run, boardID, axisIDs)
		if err != nil {
			return err
		}
		read = &ReviewedClassificationLabels{TaxonomyRevision: taxonomy.Revision, Taxonomy: taxonomy.Taxonomy, TaxonomyDigest: taxonomy.Digest, Labels: labels}
		return nil
	})
	return read, err
}

func reviewedLabelsOn(run executor, boardID string, axisIDs []string) ([]ReviewedClassificationLabel, error) {
	placeholders := strings.TrimSuffix(strings.Repeat("?, ", len(axisIDs)), ", ")
	arguments := []any{boardID}
	for _, axisID := range axisIDs {
		arguments = append(arguments, axisID)
	}
	return queryAll(run, func(row scanner) (ReviewedClassificationLabel, error) {
		var label ReviewedClassificationLabel
		var valueIDs string
		if err := row.Scan(&label.CardID, &label.AxisID, &valueIDs, &label.ReviewID, &label.ReviewAction,
			&label.ReviewerPrincipalID, &label.ReviewedAt, &label.DecisionID, &label.SourceDigest, &label.SourceRemoved); err != nil {
			return label, err
		}
		if err := json.Unmarshal([]byte(valueIDs), &label.ValueIDs); err != nil {
			return label, fmt.Errorf("card %s label on axis %s does not parse: %w", label.CardID, label.AxisID, err)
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

// CountClassificationDecisionsPublished counts the board's decisions
// published in [from, to).
func (s *Store) CountClassificationDecisionsPublished(boardID string, from, to time.Time) (int, error) {
	var count int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM classification_decisions WHERE board_id = ? AND published_at >= ? AND published_at < ?`, boardID, from, to).Scan(&count)
	return count, err
}

// ClassificationDecisionsPublished is the board's decisions published in
// [from, to), oldest first, and the reviews of each by decision id, oldest
// first. The caller bounds the window by counting first.
func (s *Store) ClassificationDecisionsPublished(boardID string, from, to time.Time) ([]*model.ClassificationDecision, map[string][]model.ClassificationReview, error) {
	decisions, err := queryAll(s.db, func(row scanner) (*model.ClassificationDecision, error) { return scanDecision(row, false) },
		`SELECT `+decisionColumns+` FROM classification_decisions d WHERE d.board_id = ? AND d.published_at >= ? AND d.published_at < ? ORDER BY d.sequence`,
		boardID, from, to)
	if err != nil {
		return nil, nil, err
	}
	reviews, err := queryAll(s.db, func(row scanner) (*model.ClassificationReview, error) { return scanReview(row) },
		`SELECT `+reviewColumns+` FROM classification_reviews WHERE decision_id IN (SELECT id FROM classification_decisions
			WHERE board_id = ? AND published_at >= ? AND published_at < ?) ORDER BY created_at, id`, boardID, from, to)
	if err != nil {
		return nil, nil, err
	}
	byDecision := map[string][]model.ClassificationReview{}
	for _, review := range reviews {
		byDecision[review.DecisionID] = append(byDecision[review.DecisionID], *review)
	}
	return decisions, byDecision, nil
}

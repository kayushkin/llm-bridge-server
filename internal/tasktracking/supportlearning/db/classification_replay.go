package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/supportlearning/model"
	"github.com/kayushkin/llm-bridge-server/postgresstorage"
)

// Replays: a person asking for a board's cards to be classified again with
// the promoted candidate. A replay writes rows of its own and nothing else
// here; the decisions it causes are published by board_classification.run
// like any other, and no label changes.

// The id prefixes of a replay and its items.
const (
	ClassificationReplayIDPrefix     = "classification_replay"
	ClassificationReplayItemIDPrefix = "classification_replay_item"
)

// PlannedReplayItem is one card of a replay as the API planned it from the
// card's text and decisions: to submit, with its version key, or skipped for
// a reason the API found.
type PlannedReplayItem struct {
	CardID       string
	VersionKey   string
	SourceDigest string
	State        model.ClassificationReplayItemState
}

// NewClassificationReplay is a replay asked for, with the board's taxonomy
// and policy revisions its plan was made under.
type NewClassificationReplay struct {
	BoardID          string
	Request          model.CreateClassificationReplayRequest
	RequestDigest    string
	RequestedBy      string
	TaxonomyRevision int64
	PolicyRevision   int64
	Items            []PlannedReplayItem
}

// CreateClassificationReplay records a replay and its items. The same
// requester and idempotency key with the same request answer the first
// replay (created false), with another request a conflict. The candidate
// must be the one promoted now, and the board's revisions, which
// classificationNow reads from issues, still those the plan was made under.
// An item to submit is skipped when another replay is
// classifying or has classified that version of the card, or when that
// version failed model.MaximumClassificationReplayFailures times.
func (s *Store) CreateClassificationReplay(replay NewClassificationReplay, classificationNow ClassificationNow) (*model.ClassificationReplay, bool, error) {
	var answer *model.ClassificationReplay
	created := false
	err := s.db.writeImmediately(func(run executor) error {
		existing, found, err := replayOfIdempotencyKey(run, replay)
		if err != nil || found {
			answer = existing
			return err
		}
		promotion, err := promotionInForceFor(run, replay)
		if err != nil {
			return err
		}
		if err := checkClassificationUnmoved(classificationNow, replay); err != nil {
			return err
		}
		sequence, err := insertReplay(run, replay, promotion)
		if err != nil {
			return err
		}
		for _, item := range replay.Items {
			if err := insertReplayItem(run, sequence, item); err != nil {
				return err
			}
		}
		created = true
		answer, err = classificationReplayIn(run, postgresstorage.FormatRecordID(ClassificationReplayIDPrefix, sequence))
		return err
	})
	return answer, created, err
}

// replayOfIdempotencyKey is the replay the requester's key already names;
// found is false when none does.
func replayOfIdempotencyKey(run executor, replay NewClassificationReplay) (*model.ClassificationReplay, bool, error) {
	var sequence int64
	var digest string
	err := run.QueryRow(`SELECT seq, request_digest FROM classification_replays WHERE board_id = ? AND requested_by = ? AND idempotency_key = ?`,
		replay.BoardID, replay.RequestedBy, replay.Request.IdempotencyKey).Scan(&sequence, &digest)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	existing, err := classificationReplayIn(run, postgresstorage.FormatRecordID(ClassificationReplayIDPrefix, sequence))
	if err != nil {
		return nil, false, err
	}
	if digest != replay.RequestDigest {
		return nil, false, &ClassificationRefusal{Kind: ClassificationRefusalConflict, Code: "idempotency_key_reused",
			Message: fmt.Sprintf("idempotency key %q already named %s, which asked for something else", replay.Request.IdempotencyKey, existing.ID), Current: existing}
	}
	return existing, true, nil
}

func promotionInForceFor(run executor, replay NewClassificationReplay) (*model.ClassificationPromotion, error) {
	state, err := boardClassificationPromotionIn(run, replay.BoardID)
	if err != nil {
		return nil, err
	}
	if state.InForce == nil || state.InForce.CandidateID != replay.Request.CandidateID {
		return nil, &ClassificationRefusal{Kind: ClassificationRefusalConflict, Code: "candidate_not_promoted",
			Message: fmt.Sprintf("%s is not the candidate promoted for board %s; a replay runs only the promoted one", replay.Request.CandidateID, replay.BoardID), Current: state}
	}
	return state.InForce, nil
}

func checkClassificationUnmoved(classificationNow ClassificationNow, replay NewClassificationReplay) error {
	classification, err := classificationNow()
	if err != nil {
		return err
	}
	if classification.Policy == nil || classification.TaxonomyRevision != replay.TaxonomyRevision || classification.Policy.Revision != replay.PolicyRevision {
		return refuse(ClassificationRefusalStale, "classification_moved", "board %s's taxonomy or policy changed while the replay was planned; ask again", replay.BoardID)
	}
	return nil
}

func insertReplay(run executor, replay NewClassificationReplay, promotion *model.ClassificationPromotion) (int64, error) {
	candidate, candidateSequence, err := classificationCandidateIn(run, promotion.CandidateID)
	if err != nil {
		return 0, err
	}
	selection, err := marshalText(replay.Request.CardIDs)
	if err != nil {
		return 0, err
	}
	var sequence int64
	err = run.QueryRow(`INSERT INTO classification_replays (board_id, candidate_seq, promotion_seq, model, taxonomy_revision, policy_revision, selection,
		reviewed_cards, requested_by, idempotency_key, request_digest, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING seq`,
		replay.BoardID, candidateSequence, promotion.Sequence, candidate.Model, replay.TaxonomyRevision, replay.PolicyRevision, selection,
		replay.Request.ReviewedCards, replay.RequestedBy, replay.Request.IdempotencyKey, replay.RequestDigest, now()).Scan(&sequence)
	return sequence, err
}

func insertReplayItem(run executor, replaySequence int64, item PlannedReplayItem) error {
	state := item.State
	if state == model.ClassificationReplaySubmitting {
		var failures, live int
		if err := run.QueryRow(`SELECT COUNT(*) FILTER (WHERE state = ?), COUNT(*) FILTER (WHERE state IN (?, ?, ?))
			FROM classification_replay_items WHERE version_key = ?`, model.ClassificationReplayFailed, model.ClassificationReplaySubmitting,
			model.ClassificationReplaySubmitted, model.ClassificationReplayPublished, item.VersionKey).Scan(&failures, &live); err != nil {
			return err
		}
		switch {
		case live > 0:
			state = model.ClassificationReplaySkippedAlreadyReplayed
		case failures >= model.MaximumClassificationReplayFailures:
			state = model.ClassificationReplaySkippedFailedTooOften
		}
	}
	settledAt := sql.NullTime{}
	if state != model.ClassificationReplaySubmitting {
		settledAt = sql.NullTime{Time: now(), Valid: true}
	}
	_, err := run.Exec(`INSERT INTO classification_replay_items (replay_seq, card_id, version_key, source_digest, state, created_at, settled_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`, replaySequence, item.CardID, item.VersionKey, item.SourceDigest, state, now(), settledAt)
	return err
}

const classificationReplaySelect = `SELECT r.seq, r.board_id, r.candidate_seq, r.promotion_seq, r.model, r.taxonomy_revision, r.policy_revision,
	r.reviewed_cards, r.requested_by, r.idempotency_key, r.created_at FROM classification_replays r`

func scanClassificationReplay(row scanner) (model.ClassificationReplay, error) {
	var replay model.ClassificationReplay
	var sequence, candidateSequence, promotionSequence int64
	if err := row.Scan(&sequence, &replay.BoardID, &candidateSequence, &promotionSequence, &replay.Model, &replay.TaxonomyRevision,
		&replay.PolicyRevision, &replay.ReviewedCards, &replay.RequestedBy, &replay.IdempotencyKey, &replay.CreatedAt); err != nil {
		return replay, err
	}
	replay.ID = postgresstorage.FormatRecordID(ClassificationReplayIDPrefix, sequence)
	replay.CandidateID = postgresstorage.FormatRecordID(ClassificationCandidateIDPrefix, candidateSequence)
	replay.PromotionID = postgresstorage.FormatRecordID(ClassificationPromotionIDPrefix, promotionSequence)
	return replay, nil
}

func scanClassificationReplayItem(row scanner) (model.ClassificationReplayItem, error) {
	var item model.ClassificationReplayItem
	var sequence int64
	var settledAt sql.NullTime
	if err := row.Scan(&sequence, &item.CardID, &item.State, &item.SourceDigest, &item.OperationID, &item.DecisionID, &item.ErrorCode,
		&item.ErrorMessage, &item.CreatedAt, &settledAt); err != nil {
		return item, err
	}
	item.ID = postgresstorage.FormatRecordID(ClassificationReplayItemIDPrefix, sequence)
	if settledAt.Valid {
		item.SettledAt = &settledAt.Time
	}
	return item, nil
}

func classificationReplayIn(run executor, replayID string) (*model.ClassificationReplay, error) {
	sequence, err := recordSequence(ClassificationReplayIDPrefix, replayID)
	if err != nil {
		return nil, err
	}
	replay, err := scanClassificationReplay(run.QueryRow(classificationReplaySelect+` WHERE r.seq = ?`, sequence))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	replay.Items, err = queryAll(run, scanClassificationReplayItem, `SELECT seq, card_id, state, source_digest, operation_id, decision_id, error_code,
		error_message, created_at, settled_at FROM classification_replay_items WHERE replay_seq = ? ORDER BY seq`, sequence)
	return &replay, err
}

// GetClassificationReplay reads one replay with its items; ErrNotFound when
// there is none.
func (s *Store) GetClassificationReplay(replayID string) (*model.ClassificationReplay, error) {
	return classificationReplayIn(s.db, replayID)
}

// ListClassificationReplays is a board's newest replays, with their items, at
// most limit.
func (s *Store) ListClassificationReplays(boardID string, limit int) ([]model.ClassificationReplay, error) {
	replays, err := queryAll(s.db, scanClassificationReplay, classificationReplaySelect+` WHERE r.board_id = ? ORDER BY r.seq DESC LIMIT ?`, boardID, limit)
	if err != nil {
		return nil, err
	}
	for i := range replays {
		withItems, err := classificationReplayIn(s.db, replays[i].ID)
		if err != nil {
			return nil, err
		}
		replays[i] = *withItems
	}
	return replays, nil
}

// moveClassificationReplayItem moves one item in one of the from states;
// false when it was in none of them.
func (s *Store) moveClassificationReplayItem(itemID string, from []model.ClassificationReplayItemState, assignments string, arguments ...any) (bool, error) {
	sequence, err := recordSequence(ClassificationReplayItemIDPrefix, itemID)
	if err != nil {
		return false, err
	}
	all := append(arguments, sequence)
	placeholders := ""
	for i, state := range from {
		if i > 0 {
			placeholders += ", "
		}
		placeholders += "?"
		all = append(all, state)
	}
	result, err := s.db.Exec(`UPDATE classification_replay_items SET `+assignments+` WHERE seq = ? AND state IN (`+placeholders+`)`, all...)
	if err != nil {
		return false, err
	}
	changed, err := result.RowsAffected()
	return changed == 1, err
}

// SetClassificationReplayItemOperation records the operation classifying a
// submitting item, which is then submitted.
func (s *Store) SetClassificationReplayItemOperation(itemID, operationID string) error {
	moved, err := s.moveClassificationReplayItem(itemID, []model.ClassificationReplayItemState{model.ClassificationReplaySubmitting},
		`state = ?, operation_id = ?`, model.ClassificationReplaySubmitted, operationID)
	if err == nil && !moved {
		err = fmt.Errorf("replay item %s is no longer submitting; its operation %s was not recorded", itemID, operationID)
	}
	return err
}

// FailClassificationReplayItem ends a submitting or submitted item as failed.
// Nothing retries it: a later replay of the same version may, up to the
// failure limit.
func (s *Store) FailClassificationReplayItem(itemID, code, message string) error {
	_, err := s.moveClassificationReplayItem(itemID, []model.ClassificationReplayItemState{model.ClassificationReplaySubmitting, model.ClassificationReplaySubmitted},
		`state = ?, error_code = ?, error_message = ?, settled_at = ?`, model.ClassificationReplayFailed, code, message, now())
	return err
}

// PublishClassificationReplayItem ends a submitted item with the decision its
// operation published.
func (s *Store) PublishClassificationReplayItem(itemID, decisionID string) error {
	_, err := s.moveClassificationReplayItem(itemID, []model.ClassificationReplayItemState{model.ClassificationReplaySubmitted},
		`state = ?, decision_id = ?, settled_at = ?`, model.ClassificationReplayPublished, decisionID, now())
	return err
}

// ============================ Feedback ============================

// IncidentGroupFeedbackIDPrefix and NextWorkFeedbackIDPrefix are the id
// prefixes of people's feedback on support intelligence.
const (
	IncidentGroupFeedbackIDPrefix = "incident_group_feedback"
	NextWorkFeedbackIDPrefix      = "next_work_feedback"
)

// RecordIncidentGroupFeedback keeps a person's verdict on one exact group.
func (s *Store) RecordIncidentGroupFeedback(feedback model.IncidentGroupFeedback) (*model.IncidentGroupFeedback, error) {
	cardIDs, err := marshalText(feedback.CardIDs)
	if err != nil {
		return nil, err
	}
	var sequence int64
	feedback.CreatedAt = now()
	if err := s.db.QueryRow(`INSERT INTO incident_group_feedback (board_id, rule, group_key, group_version, card_ids, verdict, note, given_by, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING seq`, feedback.BoardID, feedback.Rule, feedback.GroupKey, feedback.GroupVersion, cardIDs,
		feedback.Verdict, feedback.Note, feedback.GivenBy, feedback.CreatedAt).Scan(&sequence); err != nil {
		return nil, err
	}
	feedback.ID = postgresstorage.FormatRecordID(IncidentGroupFeedbackIDPrefix, sequence)
	return &feedback, nil
}

// IncidentGroupFeedbackOn is every verdict on the board's groups with the
// keys given, newest first, by group key.
func (s *Store) IncidentGroupFeedbackOn(boardID string, groupKeys []string) (map[string][]model.IncidentGroupFeedback, error) {
	byKey := map[string][]model.IncidentGroupFeedback{}
	if len(groupKeys) == 0 {
		return byKey, nil
	}
	encodedKeys, err := marshalText(groupKeys)
	if err != nil {
		return nil, err
	}
	feedback, err := queryAll(s.db, func(row scanner) (model.IncidentGroupFeedback, error) {
		var given model.IncidentGroupFeedback
		var sequence int64
		var cardIDs string
		if err := row.Scan(&sequence, &given.BoardID, &given.Rule, &given.GroupKey, &given.GroupVersion, &cardIDs, &given.Verdict, &given.Note,
			&given.GivenBy, &given.CreatedAt); err != nil {
			return given, err
		}
		given.ID = postgresstorage.FormatRecordID(IncidentGroupFeedbackIDPrefix, sequence)
		return given, json.Unmarshal([]byte(cardIDs), &given.CardIDs)
	}, `SELECT seq, board_id, rule, group_key, group_version, card_ids, verdict, note, given_by, created_at FROM incident_group_feedback
		WHERE board_id = ? AND group_key IN (SELECT jsonb_array_elements_text(?::jsonb)) ORDER BY seq DESC`, boardID, encodedKeys)
	if err != nil {
		return nil, err
	}
	for _, given := range feedback {
		byKey[given.GroupKey] = append(byKey[given.GroupKey], given)
	}
	return byKey, nil
}

// RecordNextWorkFeedback keeps a person's verdict on one recommendation.
func (s *Store) RecordNextWorkFeedback(feedback model.NextWorkFeedback) (*model.NextWorkFeedback, error) {
	var sequence int64
	feedback.CreatedAt = now()
	if err := s.db.QueryRow(`INSERT INTO next_work_feedback (board_id, card_id, rule, recommendation_version, verdict, note, given_by, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?) RETURNING seq`, feedback.BoardID, feedback.CardID, feedback.Rule, feedback.RecommendationVersion,
		feedback.Verdict, feedback.Note, feedback.GivenBy, feedback.CreatedAt).Scan(&sequence); err != nil {
		return nil, err
	}
	feedback.ID = postgresstorage.FormatRecordID(NextWorkFeedbackIDPrefix, sequence)
	return &feedback, nil
}

// NextWorkFeedbackBy is every verdict one person gave on the board's
// recommendations, newest first, by card id.
func (s *Store) NextWorkFeedbackBy(boardID, givenBy string) (map[string][]model.NextWorkFeedback, error) {
	feedback, err := queryAll(s.db, func(row scanner) (model.NextWorkFeedback, error) {
		var given model.NextWorkFeedback
		var sequence int64
		if err := row.Scan(&sequence, &given.BoardID, &given.CardID, &given.Rule, &given.RecommendationVersion, &given.Verdict, &given.Note,
			&given.GivenBy, &given.CreatedAt); err != nil {
			return given, err
		}
		given.ID = postgresstorage.FormatRecordID(NextWorkFeedbackIDPrefix, sequence)
		return given, nil
	}, `SELECT seq, board_id, card_id, rule, recommendation_version, verdict, note, given_by, created_at FROM next_work_feedback
		WHERE board_id = ? AND given_by = ? ORDER BY seq DESC`, boardID, givenBy)
	if err != nil {
		return nil, err
	}
	byCard := map[string][]model.NextWorkFeedback{}
	for _, given := range feedback {
		byCard[given.CardID] = append(byCard[given.CardID], given)
	}
	return byCard, nil
}

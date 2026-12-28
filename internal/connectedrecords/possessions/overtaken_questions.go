package possessions

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

// MergedInto answers the live record an id of table (possessions or outfits)
// means now: the record itself, or the one it was merged into, and so on. A
// record deleted without a merge is not found.
func MergedInto(q Querier, table, recordID string) (string, error) {
	for id, steps := recordID, 0; steps < 100; steps++ {
		var deletedAt int64
		var into sql.NullString
		err := q.QueryRow(`SELECT deleted_at, merged_into_id FROM `+table+` WHERE id = ?`, id).Scan(&deletedAt, &into)
		if errors.Is(err, sql.ErrNoRows) {
			return "", fmt.Errorf("%w: no record %s", ErrNotFound, id)
		}
		if err != nil {
			return "", err
		}
		if deletedAt == 0 {
			return id, nil
		}
		if !into.Valid {
			return "", fmt.Errorf("%w: %s is deleted", ErrNotFound, id)
		}
		id = into.String
	}
	return "", fmt.Errorf("%s's merges run in a loop", recordID)
}

// recordPair is two records a question asks the owner to make one.
type recordPair struct{ table, first, second string }

// overtaken says why the owner has nothing left to decide about the pair, ""
// when they do.
func (pair recordPair) overtaken(q Querier) (why string, areOne bool, err error) {
	live := [2]string{}
	for index, id := range []string{pair.first, pair.second} {
		live[index], err = MergedInto(q, pair.table, id)
		if errors.Is(err, ErrNotFound) {
			return id + " is no longer recorded", false, nil
		}
		if err != nil {
			return "", false, err
		}
	}
	if live[0] == live[1] {
		return fmt.Sprintf("%s and %s are one record now, %s", pair.first, pair.second, live[0]), true, nil
	}
	return "", false, nil
}

// WithdrawOvertakenQuestions withdraws every open question that asks whether
// two records are one and has nothing left to decide: the records of one of
// its choices have become one, or every choice names a record that is gone.
// Whatever merges or deletes a possession or an outfit calls it in the same
// transaction, so the owner is never asked about records that are not there.
func WithdrawOvertakenQuestions(transaction *DatabaseTransaction, actor string, now int64) error {
	questionIDs, err := StringColumn(transaction, `SELECT id FROM owner_questions WHERE answered_at = 0
		AND (strpos(choices, '"into_possession_id"') > 0 OR strpos(choices, '"into_outfit_id"') > 0) ORDER BY seq`)
	if err != nil {
		return err
	}
	for _, questionID := range questionIDs {
		pairs, err := pairsAskedAbout(transaction, questionID)
		if err != nil {
			return err
		}
		reason, undecided := "", false
		for _, pair := range pairs {
			why, areOne, err := pair.overtaken(transaction)
			if err != nil {
				return err
			}
			undecided = undecided || why == ""
			if areOne {
				reason, undecided = why, false
				break
			}
			if reason == "" {
				reason = why
			}
		}
		if undecided || reason == "" {
			continue
		}
		if err := withdrawQuestion(transaction, questionID, reason, actor, now); err != nil {
			return err
		}
	}
	return nil
}

func pairsAskedAbout(q Querier, questionID string) ([]recordPair, error) {
	var encoded string
	if err := q.QueryRow(`SELECT choices FROM owner_questions WHERE id = ?`, questionID).Scan(&encoded); err != nil {
		return nil, err
	}
	var choices []struct {
		Resolution struct {
			PossessionID     string `json:"possession_id"`
			IntoPossessionID string `json:"into_possession_id"`
			OutfitID         string `json:"outfit_id"`
			IntoOutfitID     string `json:"into_outfit_id"`
		} `json:"resolution"`
	}
	if err := json.Unmarshal([]byte(encoded), &choices); err != nil {
		return nil, fmt.Errorf("the choices of %s: %w", questionID, err)
	}
	pairs := []recordPair{}
	for _, choice := range choices {
		if choice.Resolution.PossessionID != "" && choice.Resolution.IntoPossessionID != "" {
			pairs = append(pairs, recordPair{"possessions", choice.Resolution.PossessionID, choice.Resolution.IntoPossessionID})
		}
		if choice.Resolution.OutfitID != "" && choice.Resolution.IntoOutfitID != "" {
			pairs = append(pairs, recordPair{"outfits", choice.Resolution.OutfitID, choice.Resolution.IntoOutfitID})
		}
	}
	return pairs, nil
}

// withdrawQuestion closes a question nobody needs to answer: it is answered
// with the reason, resolution withdrawn, and its review is done when no other
// decision is open.
func withdrawQuestion(transaction *DatabaseTransaction, questionID, reason, actor string, now int64) error {
	// Written as a Resolution with only its action and explanation set
	// would be, since the question is read back as one.
	resolution, err := json.Marshal(struct {
		Action      string `json:"action"`
		Explanation string `json:"explanation,omitempty"`
	}{Action: "withdrawn", Explanation: reason})
	if err != nil {
		return err
	}
	if err := SaveRevision(transaction, "owner_questions", "id", questionID, actor, now); err != nil {
		return err
	}
	if _, err := transaction.Exec(`UPDATE owner_questions SET answer_text = ?, resolution = ?, answered_by = ?, answered_at = ? WHERE id = ?`,
		"withdrawn: "+reason, string(resolution), actor, now, questionID); err != nil {
		return err
	}
	return FinishReviewWithNoOpenDecision(transaction, questionID, now)
}

// FinishReviewWithNoOpenDecision marks the photo review a question hangs on
// done once none of the review's decision questions is open.
func FinishReviewWithNoOpenDecision(transaction *DatabaseTransaction, questionID string, now int64) error {
	_, err := transaction.Exec(`UPDATE photo_reviews SET status = 'done', finished_at = ? WHERE status = 'waiting_for_owner'
		AND id = (SELECT sightings.photo_review_id FROM owner_questions JOIN sightings ON sightings.id = owner_questions.sighting_id WHERE owner_questions.id = ?)
		AND NOT EXISTS (SELECT 1 FROM owner_questions JOIN sightings ON sightings.id = owner_questions.sighting_id
			WHERE sightings.photo_review_id = photo_reviews.id AND owner_questions.answered_at = 0 AND owner_questions.purpose = 'decision')`, now, questionID)
	return err
}

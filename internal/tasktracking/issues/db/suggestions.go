package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/model"
	"github.com/kayushkin/llm-bridge-server/postgresstorage"
	"github.com/kayushkin/llm-bridge/msg"
)

// SuggestionIDPrefix opens a suggestion's id: suggestion_000001.
const SuggestionIDPrefix = "suggestion"

// SuggestionConflict refuses a change a suggestion's state does not allow. It
// carries the suggestion as it is, so the caller can show what happened to it.
type SuggestionConflict struct {
	Code    string
	Message string
	Current *model.Suggestion
}

func (conflict *SuggestionConflict) Error() string { return conflict.Code + ": " + conflict.Message }

// SuggestionStale refuses an acceptance because the card's content is no
// longer the version the model read, or the version the person was shown.
// The suggestion stays proposed.
type SuggestionStale struct {
	Message    string
	Suggestion *model.Suggestion
	// Current is the card's content as it is now.
	Current map[string]any
}

func (stale *SuggestionStale) Error() string { return "card_content_changed: " + stale.Message }

const suggestionColumns = `seq, card_id, board_id, kind, state, requested_by, organization_id, operation_id,
	source_item_updated_at, source_labels_revision, source_taxonomy_revision, proposal, failure_code, failure_message,
	decided_by, decided_at, decision_note, accepted_proposal, effect, superseded_by_seq, created_at, updated_at`

func formatSuggestionID(seq int64) string {
	return postgresstorage.FormatRecordID(SuggestionIDPrefix, seq)
}

// suggestionNumberOf reads the number out of a suggestion id. Only the form
// the store hands out names a suggestion: suggestion_1 does not.
func suggestionNumberOf(id string) (int64, error) {
	seq, err := postgresstorage.ParseRecordID(SuggestionIDPrefix, id)
	if err != nil || formatSuggestionID(seq) != id {
		return 0, ErrNotFound
	}
	return seq, nil
}

func scanSuggestion(row scanner) (*model.Suggestion, error) {
	var (
		suggestion                         model.Suggestion
		seq                                int64
		kind, state                        string
		labelsRevision, taxonomyRevision   sql.NullInt64
		supersededBy                       sql.NullInt64
		decidedAt                          sql.NullTime
		proposal, acceptedProposal, effect string
	)
	err := row.Scan(&seq, &suggestion.CardID, &suggestion.BoardID, &kind, &state, &suggestion.RequestedBy,
		&suggestion.OrganizationID, &suggestion.OperationID, &suggestion.SourceItemUpdatedAt, &labelsRevision, &taxonomyRevision,
		&proposal, &suggestion.FailureCode, &suggestion.FailureMessage, &suggestion.DecidedBy, &decidedAt,
		&suggestion.DecisionNote, &acceptedProposal, &effect, &supersededBy, &suggestion.CreatedAt, &suggestion.UpdatedAt)
	if err != nil {
		return nil, err
	}
	suggestion.ID = formatSuggestionID(seq)
	suggestion.Kind = model.SuggestionKind(kind)
	suggestion.State = model.SuggestionState(state)
	if labelsRevision.Valid {
		suggestion.SourceLabelsRevision = &labelsRevision.Int64
	}
	if taxonomyRevision.Valid {
		suggestion.SourceTaxonomyRevision = &taxonomyRevision.Int64
	}
	if decidedAt.Valid {
		suggestion.DecidedAt = &decidedAt.Time
	}
	if supersededBy.Valid {
		suggestion.SupersededBy = formatSuggestionID(supersededBy.Int64)
	}
	if proposal != "" {
		suggestion.Proposal = json.RawMessage(proposal)
	}
	if acceptedProposal != "" {
		suggestion.AcceptedProposal = json.RawMessage(acceptedProposal)
	}
	if effect != "" {
		suggestion.Effect = json.RawMessage(effect)
	}
	return &suggestion, nil
}

// readSuggestion reads one suggestion on run, locking its row when a
// transaction is about to change it.
func readSuggestion(run executor, seq int64, lock bool) (*model.Suggestion, error) {
	query := `SELECT ` + suggestionColumns + ` FROM suggestions WHERE seq = ?`
	if lock {
		query += ` FOR UPDATE`
	}
	suggestion, err := scanSuggestion(run.QueryRow(query, seq))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return suggestion, err
}

// GetSuggestion reads one suggestion by id.
func (s *Store) GetSuggestion(id string) (*model.Suggestion, error) {
	seq, err := suggestionNumberOf(id)
	if err != nil {
		return nil, err
	}
	return readSuggestion(s.db, seq, false)
}

// CardIDOfSuggestion returns the card a suggestion is for, so a request that
// names only the suggestion can be checked against that card's boards.
func (s *Store) CardIDOfSuggestion(id string) (string, error) {
	seq, err := suggestionNumberOf(id)
	if err != nil {
		return "", err
	}
	var cardID string
	err = s.db.QueryRow(`SELECT card_id FROM suggestions WHERE seq = ?`, seq).Scan(&cardID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return cardID, err
}

// SuggestionFilter narrows a card's suggestions. An empty field narrows
// nothing.
type SuggestionFilter struct {
	Kind  model.SuggestionKind
	State model.SuggestionState
}

// ListSuggestionsForCard lists a card's suggestions, newest first, at most
// limit of them.
func (s *Store) ListSuggestionsForCard(cardID string, filter SuggestionFilter, limit int) ([]*model.Suggestion, error) {
	query := `SELECT ` + suggestionColumns + ` FROM suggestions WHERE card_id = ?`
	arguments := []any{cardID}
	if filter.Kind != "" {
		query += ` AND kind = ?`
		arguments = append(arguments, string(filter.Kind))
	}
	if filter.State != "" {
		query += ` AND state = ?`
		arguments = append(arguments, string(filter.State))
	}
	query += ` ORDER BY seq DESC LIMIT ?`
	arguments = append(arguments, limit)
	rows, err := s.db.Query(query, arguments...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	suggestions := []*model.Suggestion{}
	for rows.Next() {
		suggestion, err := scanSuggestion(rows)
		if err != nil {
			return nil, err
		}
		suggestions = append(suggestions, suggestion)
	}
	return suggestions, rows.Err()
}

// NewSuggestion is what CreateGeneratingSuggestion records.
type NewSuggestion struct {
	CardID, BoardID     string
	Kind                model.SuggestionKind
	RequestedBy         string
	OrganizationID      string
	SourceItemUpdatedAt time.Time
}

// CreateGeneratingSuggestion records that a proposal has been asked for. A
// card has one suggestion of a kind being written at a time: a second is
// refused with the first.
func (s *Store) CreateGeneratingSuggestion(suggestion NewSuggestion) (*model.Suggestion, error) {
	var created *model.Suggestion
	err := s.db.writeImmediately(func(run executor) error {
		existing, err := scanSuggestion(run.QueryRow(`SELECT `+suggestionColumns+` FROM suggestions WHERE card_id = ? AND kind = ? AND state = ?`,
			suggestion.CardID, string(suggestion.Kind), string(model.SuggestionGenerating)))
		if err == nil {
			return &SuggestionConflict{Code: "suggestion_already_generating", Current: existing,
				Message: fmt.Sprintf("%s is already being written for this card; wait for it, or for it to fail, before asking again", existing.ID)}
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		stamp := now()
		var seq int64
		if err := run.QueryRow(`INSERT INTO suggestions (card_id, board_id, kind, state, requested_by, organization_id, source_item_updated_at, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING seq`,
			suggestion.CardID, suggestion.BoardID, string(suggestion.Kind), string(model.SuggestionGenerating), suggestion.RequestedBy,
			suggestion.OrganizationID, storedTime(suggestion.SourceItemUpdatedAt), stamp, stamp).Scan(&seq); err != nil {
			return err
		}
		created, err = readSuggestion(run, seq, false)
		return err
	})
	return created, err
}

// SetSuggestionOperation records the operation that is writing a suggestion's
// proposal. It changes only a suggestion still being written.
func (s *Store) SetSuggestionOperation(id, operationID string) (*model.Suggestion, error) {
	seq, err := suggestionNumberOf(id)
	if err != nil {
		return nil, err
	}
	if _, err := s.db.Exec(`UPDATE suggestions SET operation_id = ?, updated_at = ? WHERE seq = ? AND state = ?`,
		operationID, now(), seq, string(model.SuggestionGenerating)); err != nil {
		return nil, err
	}
	return readSuggestion(s.db, seq, false)
}

// FailSuggestion ends a suggestion still being written with no proposal, and
// says why. One that has already left that state is answered as it is.
func (s *Store) FailSuggestion(id, code, message string) (*model.Suggestion, error) {
	seq, err := suggestionNumberOf(id)
	if err != nil {
		return nil, err
	}
	if _, err := s.db.Exec(`UPDATE suggestions SET state = ?, failure_code = ?, failure_message = ?, updated_at = ? WHERE seq = ? AND state = ?`,
		string(model.SuggestionFailed), code, message, now(), seq, string(model.SuggestionGenerating)); err != nil {
		return nil, err
	}
	return readSuggestion(s.db, seq, false)
}

// ProposeSuggestion stores the proposal the model wrote and makes the
// suggestion the card's open proposal of its kind. proposal must already be
// in its kind's shape (model.NormalizeSuggestionProposal).
//
// A card has one open proposal of a kind, and the newest wins: an older
// proposal still open is marked superseded by this one. No newer one can be
// open already, because a card has one suggestion of a kind being written at
// a time. A suggestion no longer being written is answered as it is.
func (s *Store) ProposeSuggestion(id string, proposal json.RawMessage) (*model.Suggestion, error) {
	return s.proposeSuggestion(id, func(executor, *model.Suggestion) (proposedSuggestion, error) {
		return proposedSuggestion{proposal: proposal}, nil
	})
}

// ProposeLabelsSuggestion is ProposeSuggestion for labels: the proposal is
// the classification decision the board's classifier published, read here
// with the card's labels revision, so an acceptance can be held to both.
// The version of the content the classifier read becomes the suggestion's
// source version.
func (s *Store) ProposeLabelsSuggestion(id, decisionID string) (*model.Suggestion, error) {
	return s.proposeSuggestion(id, func(run executor, suggestion *model.Suggestion) (proposedSuggestion, error) {
		decision, err := readDecision(run, suggestion.BoardID, decisionID, false)
		if errors.Is(err, ErrNotFound) {
			return proposedSuggestion{}, fmt.Errorf("board %s has no classification decision %s", suggestion.BoardID, decisionID)
		}
		if err != nil {
			return proposedSuggestion{}, err
		}
		if decision.CardID != suggestion.CardID {
			return proposedSuggestion{}, fmt.Errorf("classification decision %s is for card %s, not %s", decisionID, decision.CardID, suggestion.CardID)
		}
		sourceVersion, err := time.Parse(time.RFC3339Nano, decision.SourceRevision)
		if err != nil {
			return proposedSuggestion{}, fmt.Errorf("classification decision %s names the content it read as %q, which is not a version of the card: %w", decisionID, decision.SourceRevision, err)
		}
		labels, err := cardLabels(run, suggestion.BoardID, suggestion.CardID)
		if err != nil {
			return proposedSuggestion{}, err
		}
		encoded, err := json.Marshal(model.LabelsProposal{DecisionID: decision.ID, Selections: decision.Selections, Rationale: decision.Rationale})
		if err != nil {
			return proposedSuggestion{}, err
		}
		return proposedSuggestion{proposal: encoded, sourceItemUpdatedAt: &sourceVersion,
			labelsRevision: &labels.Revision, taxonomyRevision: &decision.TaxonomyRevision}, nil
	})
}

// proposedSuggestion is what a suggestion gains when its proposal is stored.
type proposedSuggestion struct {
	proposal            json.RawMessage
	sourceItemUpdatedAt *time.Time
	labelsRevision      *int64
	taxonomyRevision    *int64
}

func (s *Store) proposeSuggestion(id string, read func(run executor, suggestion *model.Suggestion) (proposedSuggestion, error)) (*model.Suggestion, error) {
	seq, err := suggestionNumberOf(id)
	if err != nil {
		return nil, err
	}
	var result *model.Suggestion
	err = s.db.writeImmediately(func(run executor) error {
		suggestion, err := readSuggestion(run, seq, true)
		if err != nil {
			return err
		}
		if suggestion.State != model.SuggestionGenerating {
			result = suggestion
			return nil
		}
		proposed, err := read(run, suggestion)
		if err != nil {
			return err
		}
		stamp := now()
		if _, err := run.Exec(`UPDATE suggestions SET state = ?, superseded_by_seq = ?, updated_at = ? WHERE card_id = ? AND kind = ? AND state = ?`,
			string(model.SuggestionSuperseded), seq, stamp, suggestion.CardID, string(suggestion.Kind), string(model.SuggestionProposed)); err != nil {
			return err
		}
		sourceItemUpdatedAt := suggestion.SourceItemUpdatedAt
		if proposed.sourceItemUpdatedAt != nil {
			sourceItemUpdatedAt = *proposed.sourceItemUpdatedAt
		}
		if _, err := run.Exec(`UPDATE suggestions SET state = ?, proposal = ?, source_item_updated_at = ?,
			source_labels_revision = ?, source_taxonomy_revision = ?, updated_at = ? WHERE seq = ?`,
			string(model.SuggestionProposed), string(proposed.proposal), storedTime(sourceItemUpdatedAt),
			nullableInt64(proposed.labelsRevision), nullableInt64(proposed.taxonomyRevision), stamp, seq); err != nil {
			return err
		}
		result, err = readSuggestion(run, seq, false)
		return err
	})
	return result, err
}

func nullableInt64(value *int64) any {
	if value == nil {
		return nil
	}
	return *value
}

// SuggestionAcceptance is one person's acceptance of one suggestion.
type SuggestionAcceptance struct {
	ID        string
	DecidedBy string
	Note      string
	// ExpectedItemUpdatedAt is the content version the person was shown, when
	// their client sent one.
	ExpectedItemUpdatedAt *time.Time
	// EditedProposal is the person's own version of the proposal, already in
	// its kind's shape; nil to accept the proposal as written.
	EditedProposal json.RawMessage
	// ClockState is the budget clock state the timeline events carry.
	ClockState model.ClockState
	// LockCardContent locks the card's content in the acceptance's own
	// transaction and answers its version and the content itself. Nothing can
	// change the content between this check and the acceptance's writes.
	LockCardContent func(transaction *sql.Tx, cardID string) (updatedAt time.Time, content map[string]any, err error)
}

// AcceptSuggestion applies a proposed suggestion as the person who accepted
// it, in one transaction: the check that the content is still the version the
// model read, the write the acceptance makes (a note, or a classification
// review that sets labels), the timeline events, and the suggestion's own
// change to accepted all commit together or not at all. So a crash leaves
// either nothing or everything, and there is no outcome to reconcile.
//
// It answers the suggestion, the events it recorded (for the caller to hand
// to message triggers), and whether this call made the acceptance. The same
// person accepting again is answered the accepted suggestion and makes no
// second write; anyone accepting a suggestion in another state is refused
// with *SuggestionConflict. Content that has moved on is *SuggestionStale and
// leaves the suggestion proposed. A labels acceptance the classification
// rules refuse comes back as their *ClassificationRefusal, unchanged.
func (s *Store) AcceptSuggestion(acceptance SuggestionAcceptance) (*model.Suggestion, []*model.CardEvent, bool, error) {
	seq, err := suggestionNumberOf(acceptance.ID)
	if err != nil {
		return nil, nil, false, err
	}
	var (
		result  *model.Suggestion
		events  []*model.CardEvent
		created bool
	)
	err = s.db.writeImmediatelyExposingTransaction(func(transaction *sql.Tx, run executor) error {
		suggestion, err := readSuggestion(run, seq, true)
		if err != nil {
			return err
		}
		if suggestion.State == model.SuggestionAccepted && suggestion.DecidedBy == acceptance.DecidedBy {
			result = suggestion
			return nil
		}
		if suggestion.State != model.SuggestionProposed {
			return &SuggestionConflict{Code: "suggestion_not_proposed", Current: suggestion,
				Message: fmt.Sprintf("%s is %s; only a proposed suggestion can be accepted", suggestion.ID, suggestion.State)}
		}
		contentVersion, content, err := acceptance.LockCardContent(transaction, suggestion.CardID)
		if err != nil {
			return err
		}
		if !contentVersion.Equal(suggestion.SourceItemUpdatedAt) {
			return &SuggestionStale{Suggestion: suggestion, Current: content,
				Message: fmt.Sprintf("the card's content changed at %s, after the version of %s this suggestion was written from",
					contentVersion.Format(time.RFC3339Nano), suggestion.SourceItemUpdatedAt.Format(time.RFC3339Nano))}
		}
		if acceptance.ExpectedItemUpdatedAt != nil && !contentVersion.Equal(*acceptance.ExpectedItemUpdatedAt) {
			return &SuggestionStale{Suggestion: suggestion, Current: content,
				Message: fmt.Sprintf("the card's content is at version %s, not the %s this acceptance expected",
					contentVersion.Format(time.RFC3339Nano), acceptance.ExpectedItemUpdatedAt.Format(time.RFC3339Nano))}
		}
		stamp := now()
		var effect []byte
		if suggestion.Kind == model.SuggestionLabels {
			if effect, err = acceptLabelsSuggestionIn(run, suggestion, acceptance); err != nil {
				return err
			}
		} else {
			accepted := suggestion.Proposal
			if acceptance.EditedProposal != nil {
				accepted = acceptance.EditedProposal
			}
			body, err := model.SuggestionNoteBody(suggestion.Kind, accepted)
			if err != nil {
				return err
			}
			note, err := createCardNoteIn(run, suggestion.CardID, &model.CreateCardNoteRequest{
				Body: body, BoardID: suggestion.BoardID, Kind: string(suggestion.Kind), Actor: acceptance.DecidedBy,
				Visibility: model.NoteVisibilityInternal, OccurredAt: &stamp,
			})
			if err != nil {
				return err
			}
			detail, err := json.Marshal(model.NoteAddedEventDetail{Visibility: note.Visibility})
			if err != nil {
				return err
			}
			noteEvent, err := recordCardEventIn(run, &model.CardEvent{
				CardID: suggestion.CardID, BoardID: suggestion.BoardID, Kind: model.EventNoteAdded, ClockState: acceptance.ClockState,
				Actor: acceptance.DecidedBy, Summary: note.Body, NoteID: note.ID, OccurredAt: stamp, Detail: detail,
			})
			if err != nil {
				return err
			}
			events = append(events, noteEvent)
			if effect, err = json.Marshal(note); err != nil {
				return err
			}
		}
		decided, err := recordSuggestionDecisionEventIn(run, suggestion, model.EventSuggestionAccepted, acceptance.DecidedBy, acceptance.ClockState, stamp)
		if err != nil {
			return err
		}
		events = append(events, decided)
		if _, err := run.Exec(`UPDATE suggestions SET state = ?, decided_by = ?, decided_at = ?, decision_note = ?, accepted_proposal = ?, effect = ?, updated_at = ? WHERE seq = ?`,
			string(model.SuggestionAccepted), acceptance.DecidedBy, stamp, acceptance.Note, string(acceptance.EditedProposal), string(effect), stamp, seq); err != nil {
			return err
		}
		created = true
		result, err = readSuggestion(run, seq, false)
		return err
	})
	if err != nil {
		return nil, nil, false, err
	}
	return result, events, created, nil
}

// acceptLabelsSuggestionIn turns an accepted labels suggestion into a
// classification review by the accepting person: an accept of the decision's
// answer on every axis the board's current policy has a person review. The
// review's idempotency key is the suggestion's id, and it expects the labels
// revision the proposal was made against.
func acceptLabelsSuggestionIn(run executor, suggestion *model.Suggestion, acceptance SuggestionAcceptance) ([]byte, error) {
	var proposal model.LabelsProposal
	if err := json.Unmarshal(suggestion.Proposal, &proposal); err != nil {
		return nil, fmt.Errorf("%s holds a labels proposal that does not parse: %w", suggestion.ID, err)
	}
	if suggestion.SourceLabelsRevision == nil {
		return nil, fmt.Errorf("%s has no labels revision to accept against", suggestion.ID)
	}
	policy, err := currentPolicy(run, suggestion.BoardID)
	if err != nil {
		return nil, err
	}
	axisIDs := []string{}
	for axisID := range proposal.Selections {
		if policy.ModeOf(axisID) == msg.ClassificationAxisModeAssisted {
			axisIDs = append(axisIDs, axisID)
		}
	}
	sort.Strings(axisIDs)
	if len(axisIDs) == 0 {
		return nil, refuse(ClassificationRefusalConflict, "no_assisted_axis", "decision %s answers no axis the board's current policy has a person review, so there is nothing to accept", proposal.DecisionID)
	}
	review, _, err := reviewClassificationDecisionIn(run, suggestion.BoardID, proposal.DecisionID, acceptance.DecidedBy, model.ClassificationReviewRequest{
		IdempotencyKey: suggestion.ID, Action: model.ClassificationReviewActionAccept, AxisIDs: axisIDs,
		Explanation: acceptance.Note, ExpectedLabelsRevision: *suggestion.SourceLabelsRevision,
	})
	if err != nil {
		return nil, err
	}
	return json.Marshal(review)
}

func recordSuggestionDecisionEventIn(run executor, suggestion *model.Suggestion, kind model.EventKind, actor string, clockState model.ClockState, occurredAt time.Time) (*model.CardEvent, error) {
	detail, err := json.Marshal(model.SuggestionDecidedEventDetail{SuggestionID: suggestion.ID, Kind: suggestion.Kind})
	if err != nil {
		return nil, err
	}
	return recordCardEventIn(run, &model.CardEvent{
		CardID: suggestion.CardID, BoardID: suggestion.BoardID, Kind: kind, ClockState: clockState, Actor: actor,
		Summary: fmt.Sprintf("%s %s", suggestion.Kind, suggestion.ID), OccurredAt: occurredAt, Detail: detail,
	})
}

// DismissSuggestion records that a person turned a proposed suggestion down.
// The same person dismissing again is answered the dismissed suggestion; a
// suggestion in any other state is refused with *SuggestionConflict.
func (s *Store) DismissSuggestion(id, decidedBy, note string, clockState model.ClockState) (*model.Suggestion, []*model.CardEvent, bool, error) {
	seq, err := suggestionNumberOf(id)
	if err != nil {
		return nil, nil, false, err
	}
	var (
		result  *model.Suggestion
		events  []*model.CardEvent
		created bool
	)
	err = s.db.writeImmediately(func(run executor) error {
		suggestion, err := readSuggestion(run, seq, true)
		if err != nil {
			return err
		}
		if suggestion.State == model.SuggestionDismissed && suggestion.DecidedBy == decidedBy {
			result = suggestion
			return nil
		}
		if suggestion.State != model.SuggestionProposed {
			return &SuggestionConflict{Code: "suggestion_not_proposed", Current: suggestion,
				Message: fmt.Sprintf("%s is %s; only a proposed suggestion can be dismissed", suggestion.ID, suggestion.State)}
		}
		stamp := now()
		decided, err := recordSuggestionDecisionEventIn(run, suggestion, model.EventSuggestionDismissed, decidedBy, clockState, stamp)
		if err != nil {
			return err
		}
		events = append(events, decided)
		if _, err := run.Exec(`UPDATE suggestions SET state = ?, decided_by = ?, decided_at = ?, decision_note = ?, updated_at = ? WHERE seq = ?`,
			string(model.SuggestionDismissed), decidedBy, stamp, note, stamp, seq); err != nil {
			return err
		}
		created = true
		result, err = readSuggestion(run, seq, false)
		return err
	})
	if err != nil {
		return nil, nil, false, err
	}
	return result, events, created, nil
}

package api

import (
	"net/http"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/db"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/issuecontent"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/model"
	"github.com/kayushkin/llm-bridge/msg"
)

// SupportLearningReads is issues as the support learning store
// (internal/tasktracking/supportlearning) reads it, in Go. That store keeps
// its datasets, evaluations, promotions, replays and feedback in a module of
// its own and never runs SQL against this module's schema: everything it
// reads of boards, cards, labels, reviews and decisions comes through these
// calls, and none of them writes.
//
// The store holds a caller to a board itself, with CallerBoardAccess and
// RequireOnBoard, as this store's routes do, and then reads the board's
// records unrestricted. A board, revision or record that does not exist is
// ErrNotFound.
type SupportLearningReads struct{ api *API }

// SupportLearningReads is this API as the support learning store reads it.
func (a *API) SupportLearningReads() SupportLearningReads {
	return SupportLearningReads{api: a}
}

// ErrNotFound is a board, revision or record a read names that does not
// exist.
var ErrNotFound = db.ErrNotFound

// ReviewedClassificationLabels is a board's taxonomy now and its reviewed
// labels on some axes, read from one snapshot.
type ReviewedClassificationLabels = db.ReviewedClassificationLabels

// ReviewedClassificationLabel is one card's label on one axis, with the
// review that set it and the decision that review judged.
type ReviewedClassificationLabel = db.ReviewedClassificationLabel

// WriteRefusal answers err as this store's routes do: a *Refusal with its
// status and body, anything else 500.
func WriteRefusal(w http.ResponseWriter, err error) { writeRefusal(w, err) }

// CallerBoardAccess is what the caller may do on every board, read as the
// principal gate reads it for a request: nil for the internal service and an
// administrator, who are past every board check. An unknown or disabled
// principal is a 401 *Refusal, and an owner that cannot answer a 502.
func (reads SupportLearningReads) CallerBoardAccess(caller Caller) (*PrincipalBoardAccess, error) {
	return reads.api.authorizeCall(caller, nil)
}

// RequireOnBoard holds access to a level on one board, as a route's rule
// does: a board it cannot view is a 404 *Refusal, as if it did not exist,
// and one it views with too little a 403 naming what. A nil access is
// unrestricted.
func (access *PrincipalBoardAccess) RequireOnBoard(boardID string, needed BoardAccessLevel, what string) error {
	if access == nil {
		return nil
	}
	return requireOnBoard(access, boardID, needed, what)
}

// PersonActingUnderTheirOwnSignIn is the caller when it is a person acting
// under their own sign-in: a human principal-store holds, enabled, not the
// internal service and not a session's agent. rule is the sentence that says
// only a person may do this, which opens every refusal. A refusal is a
// *Refusal: 403 person_required, or 502 when principal-store cannot answer.
func (reads SupportLearningReads) PersonActingUnderTheirOwnSignIn(caller Caller, rule string) (string, error) {
	return reads.api.callerAsPerson(caller, rule)
}

// Board is one board.
func (reads SupportLearningReads) Board(boardID string) (*model.Board, error) {
	return reads.api.store.GetBoard(boardID)
}

// BoardClassification is the board's taxonomy and policy now.
func (reads SupportLearningReads) BoardClassification(boardID string) (*msg.BoardClassification, error) {
	return reads.api.store.BoardClassification(boardID)
}

// PlacementsOnBoard is every card's placement on the board.
func (reads SupportLearningReads) PlacementsOnBoard(boardID string) ([]*model.Placement, error) {
	return reads.api.store.ListPlacementsByBoard(boardID)
}

// Columns is the board's columns.
func (reads SupportLearningReads) Columns(boardID string) ([]*model.Column, error) {
	return reads.api.store.ListColumns(boardID)
}

// PriorityLadder is the board's priority levels.
func (reads SupportLearningReads) PriorityLadder(boardID string) (*model.PriorityLadder, error) {
	return reads.api.store.GetPriorityLadder(boardID)
}

// CardContent is the content of each named card that exists.
func (reads SupportLearningReads) CardContent(cardIDs []string) ([]issuecontent.Item, error) {
	return reads.api.issueContent.GetItems(cardIDs)
}

// CardIsHeld reports whether a card's content is held.
func (reads SupportLearningReads) CardIsHeld(item issuecontent.Item) bool {
	return itemIsHeld(item)
}

// AssignmentsOfCards is each named card's assignments, by card id.
func (reads SupportLearningReads) AssignmentsOfCards(cardIDs []string) (map[string][]model.CardAssignment, error) {
	return reads.api.store.ListCardAssignmentsForCards(cardIDs)
}

// ReviewedClassificationLabels reads the board's taxonomy now and the labels
// a person's review set on the axes, from one snapshot.
func (reads SupportLearningReads) ReviewedClassificationLabels(boardID string, axisIDs []string) (*ReviewedClassificationLabels, error) {
	return reads.api.store.ReviewedClassificationLabels(boardID, axisIDs)
}

// ClassificationDecisionSources is the source each named decision on the
// board was made from, by decision id; a removed source is absent.
func (reads SupportLearningReads) ClassificationDecisionSources(boardID string, decisionIDs []string) (map[string]msg.ClassificationSourceSnapshot, error) {
	return reads.api.store.ClassificationDecisionSources(boardID, decisionIDs)
}

// ClassificationTaxonomyAtRevision is the board's taxonomy as it was at one
// revision.
func (reads SupportLearningReads) ClassificationTaxonomyAtRevision(boardID string, revision int64) (*msg.ClassificationTaxonomy, error) {
	return reads.api.store.ClassificationTaxonomyAtRevision(boardID, revision)
}

// NewestClassificationDecisions is the newest decision on the board for each
// card it has one for, by card id.
func (reads SupportLearningReads) NewestClassificationDecisions(boardID string) (map[string]*model.ClassificationDecision, error) {
	return reads.api.store.NewestClassificationDecisions(boardID)
}

// LabeledCardsOnBoard is every card carrying a label on the board.
func (reads SupportLearningReads) LabeledCardsOnBoard(boardID string) (map[string]bool, error) {
	return reads.api.store.LabeledCardsOnBoard(boardID)
}

// LabelsOnAxis is each card's label on one axis of the board, by card id.
func (reads SupportLearningReads) LabelsOnAxis(boardID, axisID string) (map[string]model.ClassificationLabel, error) {
	return reads.api.store.LabelsOnAxis(boardID, axisID)
}

// CountClassificationDecisionsPublished counts the board's decisions
// published in [from, to).
func (reads SupportLearningReads) CountClassificationDecisionsPublished(boardID string, from, to time.Time) (int, error) {
	return reads.api.store.CountClassificationDecisionsPublished(boardID, from, to)
}

// ClassificationDecisionsPublished is the board's decisions published in
// [from, to), oldest first, and the reviews of each by decision id, oldest
// first.
func (reads SupportLearningReads) ClassificationDecisionsPublished(boardID string, from, to time.Time) ([]*model.ClassificationDecision, map[string][]model.ClassificationReview, error) {
	return reads.api.store.ClassificationDecisionsPublished(boardID, from, to)
}

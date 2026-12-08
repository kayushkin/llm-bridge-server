package model

import (
	"errors"
	"fmt"
	"time"

	issuesmodel "github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/model"
)

// Advisory support intelligence: tickets that may be one incident, and the
// next work a person might take. Both are computed at each read from records
// the caller may see, by a named rule, and both are advice: nothing here
// assigns, moves or declares anything. The only writes are people's feedback,
// each naming the exact version of what they saw. The rules are in the
// README's *Support intelligence*.

// ============================ Incident candidates ============================

// IncidentGroupingRule names the rule that made a group. A change to the rule
// gets a new name, so feedback given under one rule is never read as feedback
// on another.
const IncidentGroupingRule = "shared-label-burst-v1"

// IncidentEvidence says which labels may put a card in a group. There is no
// default.
type IncidentEvidence string

const (
	// Only labels people set by a review.
	IncidentEvidenceReviewedLabels IncidentEvidence = "reviewed_labels"
	// People's labels, and for a card with none on the axis, the newest
	// unreviewed decision's choice, marked as such on the member.
	IncidentEvidenceReviewedLabelsAndProposals IncidentEvidence = "reviewed_labels_and_proposals"
)

// IncidentCandidatesQuery is what GET /boards/{id}/intelligence/incident-candidates
// reads from its query string, and what feedback on a group repeats so the
// group can be found again.
type IncidentCandidatesQuery struct {
	// AxisID is the taxonomy axis whose shared value groups tickets.
	AxisID string `json:"axis_id"`
	// From and To bound when the cards were placed on the board, [From, To).
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
	// GapMinutes is the longest time between two cards placed one after the
	// other for both to be in one group.
	GapMinutes int `json:"gap_minutes"`
	// MinimumCards is the smallest group offered.
	MinimumCards int              `json:"minimum_cards"`
	Evidence     IncidentEvidence `json:"evidence"`
}

const (
	maximumIncidentWindowDays     = 31
	minimumIncidentGapMinutes     = 1
	maximumIncidentGapMinutes     = 7 * 24 * 60
	minimumIncidentGroupCards     = 2
	maximumIncidentGroupCards     = 50
	MaximumIncidentCandidateCards = 5000
)

func (q *IncidentCandidatesQuery) Validate() error {
	if q.AxisID == "" {
		return errors.New("axis_id is required: the axis whose shared value groups tickets")
	}
	if q.From.IsZero() || q.To.IsZero() || !q.From.Before(q.To) {
		return errors.New("from and to are required RFC 3339 times, from before to")
	}
	if q.To.Sub(q.From) > maximumIncidentWindowDays*24*time.Hour {
		return fmt.Errorf("from and to may be at most %d days apart", maximumIncidentWindowDays)
	}
	if q.GapMinutes < minimumIncidentGapMinutes || q.GapMinutes > maximumIncidentGapMinutes {
		return fmt.Errorf("gap_minutes is required, from %d to %d", minimumIncidentGapMinutes, maximumIncidentGapMinutes)
	}
	if q.MinimumCards < minimumIncidentGroupCards || q.MinimumCards > maximumIncidentGroupCards {
		return fmt.Errorf("minimum_cards is required, from %d to %d", minimumIncidentGroupCards, maximumIncidentGroupCards)
	}
	if q.Evidence != IncidentEvidenceReviewedLabels && q.Evidence != IncidentEvidenceReviewedLabelsAndProposals {
		return fmt.Errorf("evidence must be %q or %q", IncidentEvidenceReviewedLabels, IncidentEvidenceReviewedLabelsAndProposals)
	}
	return nil
}

// IncidentMemberEvidenceKind is what put a card in a group.
type IncidentMemberEvidenceKind string

const (
	// A label a person set; RecordID is the review.
	IncidentMemberReviewedLabel IncidentMemberEvidenceKind = "reviewed_label"
	// An unreviewed decision; RecordID is the decision.
	IncidentMemberModelProposal IncidentMemberEvidenceKind = "model_proposal"
)

// IncidentCandidateMember is one card of a group and why it is there.
type IncidentCandidateMember struct {
	CardID string `json:"card_id"`
	// PlacedAt is when the card was placed on the board.
	PlacedAt     time.Time                  `json:"placed_at"`
	EvidenceKind IncidentMemberEvidenceKind `json:"evidence_kind"`
	RecordID     string                     `json:"record_id"`
}

// IncidentCandidateGroup is tickets on one board that share one value set on
// the axis and arrived close together. It is offered, never declared.
type IncidentCandidateGroup struct {
	// GroupKey names the group across reads while its first member stays
	// first; GroupVersion names its exact members and their evidence.
	GroupKey     string                    `json:"group_key"`
	GroupVersion string                    `json:"group_version"`
	Rule         string                    `json:"rule"`
	AxisID       string                    `json:"axis_id"`
	ValueIDs     []string                  `json:"value_ids"`
	Members      []IncidentCandidateMember `json:"members"`
	// Feedback is every verdict people gave on this group key, newest first.
	Feedback []IncidentGroupFeedback `json:"feedback"`
}

// IncidentCandidates is the answer: the groups, largest first.
type IncidentCandidates struct {
	BoardID string                  `json:"board_id"`
	Rule    string                  `json:"rule"`
	Query   IncidentCandidatesQuery `json:"query"`
	// CardsConsidered counts the cards placed in the window.
	CardsConsidered int                      `json:"cards_considered"`
	Groups          []IncidentCandidateGroup `json:"groups"`
}

// IncidentGroupVerdict is a person's verdict on a group.
type IncidentGroupVerdict string

const (
	IncidentGroupSameIncident    IncidentGroupVerdict = "same_incident"
	IncidentGroupNotSameIncident IncidentGroupVerdict = "not_same_incident"
)

// IncidentGroupFeedbackRequest is
// POST /boards/{id}/intelligence/incident-candidates/feedback.
type IncidentGroupFeedbackRequest struct {
	Query        IncidentCandidatesQuery `json:"query"`
	GroupKey     string                  `json:"group_key"`
	GroupVersion string                  `json:"group_version"`
	Verdict      IncidentGroupVerdict    `json:"verdict"`
	Note         string                  `json:"note,omitempty"`
}

func (r *IncidentGroupFeedbackRequest) Validate() error {
	if err := r.Query.Validate(); err != nil {
		return fmt.Errorf("query: %w", err)
	}
	if r.GroupKey == "" || r.GroupVersion == "" {
		return errors.New("group_key and group_version are required: the group as you saw it")
	}
	if r.Verdict != IncidentGroupSameIncident && r.Verdict != IncidentGroupNotSameIncident {
		return fmt.Errorf("verdict must be %q or %q", IncidentGroupSameIncident, IncidentGroupNotSameIncident)
	}
	return validateLearningText("note", r.Note, maximumClassificationLearningNoteRunes, false)
}

// IncidentGroupFeedback is a person's verdict on one exact group.
type IncidentGroupFeedback struct {
	ID           string               `json:"id"`
	BoardID      string               `json:"board_id"`
	Rule         string               `json:"rule"`
	GroupKey     string               `json:"group_key"`
	GroupVersion string               `json:"group_version"`
	CardIDs      []string             `json:"card_ids"`
	Verdict      IncidentGroupVerdict `json:"verdict"`
	Note         string               `json:"note,omitempty"`
	GivenBy      string               `json:"given_by"`
	CreatedAt    time.Time            `json:"created_at"`
}

// ============================ Next work ============================

// NextWorkRule names the ordering. A change to it gets a new name.
const NextWorkRule = "next-work-v1"

// NextWorkOrdering is the ordering NextWorkRule applies, first key first. It
// is an order, not a score: no number in a recommendation is a probability.
var NextWorkOrdering = []string{"assigned_to_caller_first", "priority_highest_first", "placed_earliest_first", "card_id"}

// MaximumNextWorkRecommendations bounds one answer.
const MaximumNextWorkRecommendations = 50

// NextWorkRecommendation is one card offered to the caller. Only cards
// nobody holds and cards the caller holds are offered; another person's card
// never is.
type NextWorkRecommendation struct {
	Position int    `json:"position"`
	CardID   string `json:"card_id"`
	// RecommendationVersion names the card's state the offer was made from:
	// its content version, placement and assignments.
	RecommendationVersion string `json:"recommendation_version"`
	AssignedToCaller      bool   `json:"assigned_to_caller"`
	// Priority is the card's stored priority (higher is more urgent; 0 is
	// unranked) and PriorityLabel its rung on the board's ladder, if any.
	Priority       int                               `json:"priority"`
	PriorityLabel  string                            `json:"priority_label,omitempty"`
	PlacedAt       time.Time                         `json:"placed_at"`
	ColumnID       string                            `json:"column_id"`
	LifecycleState *issuesmodel.TicketLifecycleState `json:"lifecycle_state,omitempty"`
	// Feedback is the caller's own verdicts on this card, newest first.
	Feedback []NextWorkFeedback `json:"feedback"`
}

// NextWork is the answer to GET /boards/{id}/intelligence/next-work.
type NextWork struct {
	BoardID         string                   `json:"board_id"`
	Rule            string                   `json:"rule"`
	Ordering        []string                 `json:"ordering"`
	PrincipalID     string                   `json:"principal_id"`
	Recommendations []NextWorkRecommendation `json:"recommendations"`
}

// NextWorkVerdict is a person's verdict on one recommendation.
type NextWorkVerdict string

const (
	NextWorkUseful    NextWorkVerdict = "useful"
	NextWorkNotUseful NextWorkVerdict = "not_useful"
)

// NextWorkFeedbackRequest is POST /boards/{id}/intelligence/next-work/feedback.
type NextWorkFeedbackRequest struct {
	CardID                string          `json:"card_id"`
	RecommendationVersion string          `json:"recommendation_version"`
	Verdict               NextWorkVerdict `json:"verdict"`
	Note                  string          `json:"note,omitempty"`
}

func (r *NextWorkFeedbackRequest) Validate() error {
	if r.CardID == "" || r.RecommendationVersion == "" {
		return errors.New("card_id and recommendation_version are required: the recommendation as you saw it")
	}
	if r.Verdict != NextWorkUseful && r.Verdict != NextWorkNotUseful {
		return fmt.Errorf("verdict must be %q or %q", NextWorkUseful, NextWorkNotUseful)
	}
	return validateLearningText("note", r.Note, maximumClassificationLearningNoteRunes, false)
}

// NextWorkFeedback is a person's verdict on one recommendation they saw.
type NextWorkFeedback struct {
	ID                    string          `json:"id"`
	BoardID               string          `json:"board_id"`
	CardID                string          `json:"card_id"`
	Rule                  string          `json:"rule"`
	RecommendationVersion string          `json:"recommendation_version"`
	Verdict               NextWorkVerdict `json:"verdict"`
	Note                  string          `json:"note,omitempty"`
	GivenBy               string          `json:"given_by"`
	CreatedAt             time.Time       `json:"created_at"`
}

// SupportIntelligenceVocabulary is GET /support-intelligence-vocabulary: the
// rules, their orderings and every enum, so a client hardcodes none.
type SupportIntelligenceVocabulary struct {
	IncidentGroupingRule      string                       `json:"incident_grouping_rule"`
	IncidentEvidence          []IncidentEvidence           `json:"incident_evidence"`
	IncidentMemberEvidence    []IncidentMemberEvidenceKind `json:"incident_member_evidence"`
	IncidentGroupVerdicts     []IncidentGroupVerdict       `json:"incident_group_verdicts"`
	NextWorkRule              string                       `json:"next_work_rule"`
	NextWorkOrdering          []string                     `json:"next_work_ordering"`
	NextWorkVerdicts          []NextWorkVerdict            `json:"next_work_verdicts"`
	MaximumIncidentWindowDays int                          `json:"maximum_incident_window_days"`
}

// TheSupportIntelligenceVocabulary is the one vocabulary.
func TheSupportIntelligenceVocabulary() SupportIntelligenceVocabulary {
	return SupportIntelligenceVocabulary{
		IncidentGroupingRule:      IncidentGroupingRule,
		IncidentEvidence:          []IncidentEvidence{IncidentEvidenceReviewedLabels, IncidentEvidenceReviewedLabelsAndProposals},
		IncidentMemberEvidence:    []IncidentMemberEvidenceKind{IncidentMemberReviewedLabel, IncidentMemberModelProposal},
		IncidentGroupVerdicts:     []IncidentGroupVerdict{IncidentGroupSameIncident, IncidentGroupNotSameIncident},
		NextWorkRule:              NextWorkRule,
		NextWorkOrdering:          NextWorkOrdering,
		NextWorkVerdicts:          []NextWorkVerdict{NextWorkUseful, NextWorkNotUseful},
		MaximumIncidentWindowDays: maximumIncidentWindowDays,
	}
}

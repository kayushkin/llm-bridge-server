// Package supportintelligence holds the two advisory rules: which tickets on
// a board may be one incident (model.IncidentGroupingRule) and which cards a
// person might take next (model.NextWorkRule). Both read records the caller
// may already see and decide nothing: no assignment, move or incident comes
// from here, and no number here is a probability.
//
// A group is made from a shared label value and arrival time alone, never
// from a ticket's subject or text, so tickets that only share a generic
// subject ("Help", "Question") are never grouped by it.
package supportintelligence

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
	"time"

	issuesmodel "github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/model"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/supportlearning/model"
)

func digestOf(prefix string, value any) (string, error) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(encoded)
	return prefix + hex.EncodeToString(sum[:]), nil
}

// ============================ Incident candidates ============================

// IncidentCard is a card placed on the board in the window, with what puts
// it on a value of the axis. ValueIDs empty means nothing does, and the card
// is in no group.
type IncidentCard struct {
	CardID       string
	PlacedAt     time.Time
	ValueIDs     []string
	EvidenceKind model.IncidentMemberEvidenceKind
	RecordID     string
}

// IncidentEvidenceOf is what puts a card on a value of the axis: the
// person's label when it has one, else, when evidence allows proposals, the
// newest decision's choice if nobody reviewed that decision. label and
// newest may be nil.
func IncidentEvidenceOf(card IncidentCard, axisID string, label *issuesmodel.ClassificationLabel, newest *issuesmodel.ClassificationDecision, evidence model.IncidentEvidence) IncidentCard {
	switch {
	case label != nil:
		card.ValueIDs, card.EvidenceKind, card.RecordID = sortedCopy(label.ValueIDs), model.IncidentMemberReviewedLabel, label.OriginReviewID
	case evidence == model.IncidentEvidenceReviewedLabelsAndProposals && newest != nil && newest.ReviewCount == 0:
		card.ValueIDs, card.EvidenceKind, card.RecordID = sortedCopy(newest.Selections[axisID]), model.IncidentMemberModelProposal, newest.ID
	}
	return card
}

func sortedCopy(values []string) []string {
	copied := append([]string{}, values...)
	slices.Sort(copied)
	return copied
}

// GroupIncidents applies model.IncidentGroupingRule: cards sharing exactly
// one value set on the axis, each placed within the query's gap of the one
// before it, at least the query's minimum. Groups come largest first.
func GroupIncidents(boardID string, query model.IncidentCandidatesQuery, cards []IncidentCard) ([]model.IncidentCandidateGroup, error) {
	byValueSet := map[string][]IncidentCard{}
	for _, card := range cards {
		if len(card.ValueIDs) == 0 {
			continue
		}
		key := strings.Join(card.ValueIDs, "\x00")
		byValueSet[key] = append(byValueSet[key], card)
	}
	gap := time.Duration(query.GapMinutes) * time.Minute
	groups := []model.IncidentCandidateGroup{}
	for _, members := range byValueSet {
		slices.SortFunc(members, func(a, b IncidentCard) int {
			return cmp.Or(a.PlacedAt.Compare(b.PlacedAt), cmp.Compare(a.CardID, b.CardID))
		})
		for _, run := range runsWithin(members, gap) {
			if len(run) < query.MinimumCards {
				continue
			}
			group, err := incidentGroup(boardID, query.AxisID, run)
			if err != nil {
				return nil, err
			}
			groups = append(groups, group)
		}
	}
	slices.SortFunc(groups, func(a, b model.IncidentCandidateGroup) int {
		return cmp.Or(cmp.Compare(len(b.Members), len(a.Members)), a.Members[0].PlacedAt.Compare(b.Members[0].PlacedAt), cmp.Compare(a.GroupKey, b.GroupKey))
	})
	return groups, nil
}

// runsWithin splits cards, in placement order, wherever two in a row are
// further apart than gap.
func runsWithin(cards []IncidentCard, gap time.Duration) [][]IncidentCard {
	runs := [][]IncidentCard{}
	start := 0
	for i := 1; i <= len(cards); i++ {
		if i == len(cards) || cards[i].PlacedAt.Sub(cards[i-1].PlacedAt) > gap {
			runs = append(runs, cards[start:i])
			start = i
		}
	}
	return runs
}

func incidentGroup(boardID, axisID string, run []IncidentCard) (model.IncidentCandidateGroup, error) {
	group := model.IncidentCandidateGroup{Rule: model.IncidentGroupingRule, AxisID: axisID, ValueIDs: run[0].ValueIDs,
		Members: make([]model.IncidentCandidateMember, len(run)), Feedback: []model.IncidentGroupFeedback{}}
	for i, card := range run {
		group.Members[i] = model.IncidentCandidateMember{CardID: card.CardID, PlacedAt: card.PlacedAt, EvidenceKind: card.EvidenceKind, RecordID: card.RecordID}
	}
	var err error
	group.GroupKey, err = digestOf("incident-group-v1:", []string{model.IncidentGroupingRule, boardID, axisID, strings.Join(group.ValueIDs, "\x00"), run[0].CardID})
	if err != nil {
		return group, err
	}
	group.GroupVersion, err = digestOf("incident-group-version-v1:", struct {
		GroupKey string                          `json:"group_key"`
		Members  []model.IncidentCandidateMember `json:"members"`
	}{group.GroupKey, group.Members})
	return group, err
}

// GroupWithKey finds a group by its key among groups.
func GroupWithKey(groups []model.IncidentCandidateGroup, groupKey string) (model.IncidentCandidateGroup, bool) {
	for _, group := range groups {
		if group.GroupKey == groupKey {
			return group, true
		}
	}
	return model.IncidentCandidateGroup{}, false
}

// MemberCardIDs is a group's card ids in member order.
func MemberCardIDs(group model.IncidentCandidateGroup) []string {
	cardIDs := make([]string, len(group.Members))
	for i, member := range group.Members {
		cardIDs[i] = member.CardID
	}
	return cardIDs
}

// ============================ Next work ============================

// NextWorkCard is an open card on the board: not done, not held, and in no
// column whose lifecycle state is resolved or closed. The caller decides
// that; this package only orders.
type NextWorkCard struct {
	CardID         string
	ContentVersion string
	ColumnID       string
	PlacedAt       time.Time
	Priority       int
	PriorityLabel  string
	LifecycleState *issuesmodel.TicketLifecycleState
	AssigneeIDs    []string
}

// RecommendationVersion names the card's state an offer was made from: its
// content version, column, priority and who holds it.
func RecommendationVersion(card NextWorkCard) (string, error) {
	return digestOf("next-work-version-v1:", struct {
		Rule           string   `json:"rule"`
		CardID         string   `json:"card_id"`
		ContentVersion string   `json:"content_version"`
		ColumnID       string   `json:"column_id"`
		Priority       int      `json:"priority"`
		AssigneeIDs    []string `json:"assignee_ids"`
	}{model.NextWorkRule, card.CardID, card.ContentVersion, card.ColumnID, card.Priority, sortedCopy(card.AssigneeIDs)})
}

// NextWorkFor applies model.NextWorkRule for principalID: of the open cards,
// those nobody holds and those the principal holds, in
// model.NextWorkOrdering, at most model.MaximumNextWorkRecommendations. A
// card another person holds is never offered.
func NextWorkFor(principalID string, cards []NextWorkCard) ([]model.NextWorkRecommendation, error) {
	type offer struct {
		card    NextWorkCard
		mine    bool
		version string
	}
	offers := []offer{}
	for _, card := range cards {
		mine := slices.Contains(card.AssigneeIDs, principalID)
		if len(card.AssigneeIDs) > 0 && !mine {
			continue
		}
		version, err := RecommendationVersion(card)
		if err != nil {
			return nil, err
		}
		offers = append(offers, offer{card: card, mine: mine, version: version})
	}
	slices.SortFunc(offers, func(a, b offer) int {
		if a.mine != b.mine {
			if a.mine {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(b.card.Priority, a.card.Priority), a.card.PlacedAt.Compare(b.card.PlacedAt), cmp.Compare(a.card.CardID, b.card.CardID))
	})
	if len(offers) > model.MaximumNextWorkRecommendations {
		offers = offers[:model.MaximumNextWorkRecommendations]
	}
	recommendations := make([]model.NextWorkRecommendation, len(offers))
	for i, offered := range offers {
		recommendations[i] = model.NextWorkRecommendation{Position: i + 1, CardID: offered.card.CardID, RecommendationVersion: offered.version,
			AssignedToCaller: offered.mine, Priority: offered.card.Priority, PriorityLabel: offered.card.PriorityLabel, PlacedAt: offered.card.PlacedAt,
			ColumnID: offered.card.ColumnID, LifecycleState: offered.card.LifecycleState, Feedback: []model.NextWorkFeedback{}}
	}
	return recommendations, nil
}

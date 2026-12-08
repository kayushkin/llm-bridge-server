package supportintelligence_test

import (
	"slices"
	"testing"
	"time"

	issuesmodel "github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/model"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/supportlearning/model"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/supportlearning/supportintelligence"
)

var start = time.Date(2026, 1, 5, 9, 0, 0, 0, time.UTC)

func labeled(cardID string, minutes int, valueIDs ...string) supportintelligence.IncidentCard {
	return supportintelligence.IncidentCard{CardID: cardID, PlacedAt: start.Add(time.Duration(minutes) * time.Minute),
		ValueIDs: valueIDs, EvidenceKind: model.IncidentMemberReviewedLabel, RecordID: "review_" + cardID}
}

func TestGroupsSplitWhereTheGapIsTooLongAndDropSmallRuns(t *testing.T) {
	query := model.IncidentCandidatesQuery{AxisID: "axis_1", GapMinutes: 30, MinimumCards: 2}
	cards := []supportintelligence.IncidentCard{
		labeled("card_a", 0, "value_outage"),
		labeled("card_b", 20, "value_outage"),
		labeled("card_c", 45, "value_outage"),
		// Two hours later: too far from card_c to join its run, and alone.
		labeled("card_d", 165, "value_outage"),
		// Another value set never joins the outage group.
		labeled("card_e", 10, "value_billing"),
		// No value: in no group at all.
		labeled("card_f", 15),
	}
	groups, err := supportintelligence.GroupIncidents("board_1", query, cards)
	if err != nil {
		t.Fatal(err)
	}
	if len(groups) != 1 {
		t.Fatalf("groups = %d, want 1: %+v", len(groups), groups)
	}
	if got := supportintelligence.MemberCardIDs(groups[0]); !slices.Equal(got, []string{"card_a", "card_b", "card_c"}) {
		t.Fatalf("members = %v", got)
	}
}

func TestAGroupKeepsItsKeyAndChangesItsVersionWhenACardJoins(t *testing.T) {
	query := model.IncidentCandidatesQuery{AxisID: "axis_1", GapMinutes: 30, MinimumCards: 2}
	before, err := supportintelligence.GroupIncidents("board_1", query, []supportintelligence.IncidentCard{
		labeled("card_a", 0, "value_outage"), labeled("card_b", 10, "value_outage")})
	if err != nil {
		t.Fatal(err)
	}
	after, err := supportintelligence.GroupIncidents("board_1", query, []supportintelligence.IncidentCard{
		labeled("card_a", 0, "value_outage"), labeled("card_b", 10, "value_outage"), labeled("card_c", 20, "value_outage")})
	if err != nil {
		t.Fatal(err)
	}
	if before[0].GroupKey != after[0].GroupKey {
		t.Fatal("the group's key changed when a card joined; feedback could no longer find it")
	}
	if before[0].GroupVersion == after[0].GroupVersion {
		t.Fatal("the group's version did not change when a card joined; stale feedback would be taken")
	}
}

func TestAProposalCountsOnlyWhenAskedForAndNobodyReviewedIt(t *testing.T) {
	card := supportintelligence.IncidentCard{CardID: "card_a", PlacedAt: start}
	unreviewed := &issuesmodel.ClassificationDecision{ID: "decision_1", Selections: map[string][]string{"axis_1": {"value_outage"}}}
	reviewed := &issuesmodel.ClassificationDecision{ID: "decision_2", ReviewCount: 1, Selections: map[string][]string{"axis_1": {"value_outage"}}}

	if got := supportintelligence.IncidentEvidenceOf(card, "axis_1", nil, unreviewed, model.IncidentEvidenceReviewedLabels); len(got.ValueIDs) != 0 {
		t.Fatalf("a proposal grouped a card under reviewed_labels: %+v", got)
	}
	if got := supportintelligence.IncidentEvidenceOf(card, "axis_1", nil, reviewed, model.IncidentEvidenceReviewedLabelsAndProposals); len(got.ValueIDs) != 0 {
		t.Fatalf("a reviewed decision with no label grouped a card: %+v", got)
	}
	got := supportintelligence.IncidentEvidenceOf(card, "axis_1", nil, unreviewed, model.IncidentEvidenceReviewedLabelsAndProposals)
	if got.EvidenceKind != model.IncidentMemberModelProposal || got.RecordID != "decision_1" {
		t.Fatalf("an unreviewed proposal was not marked as one: %+v", got)
	}
	label := &issuesmodel.ClassificationLabel{AxisID: "axis_1", ValueIDs: []string{"value_billing"}, OriginReviewID: "review_1"}
	got = supportintelligence.IncidentEvidenceOf(card, "axis_1", label, unreviewed, model.IncidentEvidenceReviewedLabelsAndProposals)
	if got.EvidenceKind != model.IncidentMemberReviewedLabel || !slices.Equal(got.ValueIDs, []string{"value_billing"}) {
		t.Fatalf("a proposal outranked the person's label: %+v", got)
	}
}

func TestNextWorkOrdersMineFirstThenPriorityThenArrival(t *testing.T) {
	cards := []supportintelligence.NextWorkCard{
		{CardID: "card_old_low", PlacedAt: start, Priority: 1},
		{CardID: "card_new_high", PlacedAt: start.Add(time.Hour), Priority: 3},
		{CardID: "card_old_high", PlacedAt: start.Add(time.Minute), Priority: 3},
		{CardID: "card_mine_low", PlacedAt: start.Add(2 * time.Hour), Priority: 0, AssigneeIDs: []string{"principal_000002"}},
		{CardID: "card_theirs", PlacedAt: start, Priority: 4, AssigneeIDs: []string{"principal_000003"}},
		{CardID: "card_shared", PlacedAt: start, Priority: 4, AssigneeIDs: []string{"principal_000003", "principal_000002"}},
	}
	offers, err := supportintelligence.NextWorkFor("principal_000002", cards)
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, len(offers))
	for i, offer := range offers {
		got[i] = offer.CardID
		if offer.Position != i+1 {
			t.Fatalf("offer %s at position %d, want %d", offer.CardID, offer.Position, i+1)
		}
	}
	want := []string{"card_shared", "card_mine_low", "card_old_high", "card_new_high", "card_old_low"}
	if !slices.Equal(got, want) {
		t.Fatalf("order = %v, want %v", got, want)
	}
}

func TestTheRecommendationVersionIgnoresAssigneeOrder(t *testing.T) {
	first, err := supportintelligence.RecommendationVersion(supportintelligence.NextWorkCard{CardID: "card_a", AssigneeIDs: []string{"principal_000002", "principal_000003"}})
	if err != nil {
		t.Fatal(err)
	}
	second, err := supportintelligence.RecommendationVersion(supportintelligence.NextWorkCard{CardID: "card_a", AssigneeIDs: []string{"principal_000003", "principal_000002"}})
	if err != nil {
		t.Fatal(err)
	}
	if first != second {
		t.Fatal("the same assignees in another order made another version")
	}
	moved, err := supportintelligence.RecommendationVersion(supportintelligence.NextWorkCard{CardID: "card_a", ColumnID: "column_2", AssigneeIDs: []string{"principal_000002", "principal_000003"}})
	if err != nil {
		t.Fatal(err)
	}
	if moved == first {
		t.Fatal("moving the card to another column kept the version")
	}
}

package api_test

import (
	"net/url"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/model"
	learningmodel "github.com/kayushkin/llm-bridge-server/internal/tasktracking/supportlearning/model"
)

// Every name, id and body here is made up for the test.

// placeAt moves the card's placement on the fixture's board to at, as if it
// had arrived then.
func (lf *learningFixture) placeAt(cardID string, at time.Time) {
	lf.t.Helper()
	if _, err := lf.pool.Exec(`UPDATE placements SET created_at = $1 WHERE card_id = $2 AND board_id = $3`, at, cardID, lf.boardID); err != nil {
		lf.t.Fatal(err)
	}
}

func incidentValues(query learningmodel.IncidentCandidatesQuery) string {
	values := url.Values{"axis_id": {query.AxisID}, "from": {query.From.Format(time.RFC3339Nano)}, "to": {query.To.Format(time.RFC3339Nano)},
		"gap_minutes": {strconv.Itoa(query.GapMinutes)}, "minimum_cards": {strconv.Itoa(query.MinimumCards)}, "evidence": {string(query.Evidence)}}
	return values.Encode()
}

func (lf *learningFixture) incidentCandidates(query learningmodel.IncidentCandidatesQuery) learningmodel.IncidentCandidates {
	lf.t.Helper()
	var candidates learningmodel.IncidentCandidates
	decodeSuccessfulResponse(lf.t, lf.send(asPrincipal("principal_000004"), "GET", "/support-learning/boards/"+lf.boardID+"/intelligence/incident-candidates?"+incidentValues(query), "", nil), &candidates)
	return candidates
}

func memberIDs(group learningmodel.IncidentCandidateGroup) []string {
	ids := []string{}
	for _, member := range group.Members {
		ids = append(ids, member.CardID)
	}
	return ids
}

func TestTicketsAreGroupedByASharedLabelAndArrivalNeverByASharedSubject(t *testing.T) {
	lf := newLearningFixture(t)
	start := time.Now().Add(-48 * time.Hour).UTC().Truncate(time.Minute)
	placed := func(offset time.Duration) string {
		cardID := lf.card("Help")
		lf.placeAt(cardID, start.Add(offset))
		return cardID
	}
	first, second := placed(0), placed(10*time.Minute)
	otherValue, late, proposed, unlabeled := placed(5*time.Minute), placed(3*time.Hour), placed(15*time.Minute), placed(time.Minute)
	lf.label(first, "billing", "delivery")
	lf.label(second, "delivery", "delivery")
	lf.label(otherValue, "billing", "billing")
	lf.label(late, "delivery", "delivery")
	proposal := lf.publish(lf.publication(proposed, lf.nextOperation(), []string{lf.value("category", "delivery")}, []string{}), 201)

	query := learningmodel.IncidentCandidatesQuery{AxisID: lf.axis("category").ID, From: start.Add(-time.Hour), To: start.Add(6 * time.Hour), GapMinutes: 30,
		MinimumCards: 2, Evidence: learningmodel.IncidentEvidenceReviewedLabels}
	candidates := lf.incidentCandidates(query)
	if candidates.CardsConsidered != 6 || len(candidates.Groups) != 1 || !slices.Equal(memberIDs(candidates.Groups[0]), []string{first, second}) {
		t.Fatalf("six tickets all titled Help, two sharing a label within the gap; groups: %+v", candidates.Groups)
	}
	group := candidates.Groups[0]
	if group.Rule != learningmodel.IncidentGroupingRule || group.Members[0].EvidenceKind != learningmodel.IncidentMemberReviewedLabel || group.ValueIDs[0] != lf.value("category", "delivery") {
		t.Fatalf("the group's evidence: %+v", group)
	}
	for _, left := range []string{otherValue, late, proposed, unlabeled} {
		if slices.Contains(memberIDs(group), left) {
			t.Fatalf("card %s joined the group", left)
		}
	}

	withProposals := query
	withProposals.Evidence = learningmodel.IncidentEvidenceReviewedLabelsAndProposals
	grouped := lf.incidentCandidates(withProposals).Groups
	if len(grouped) != 1 || !slices.Equal(memberIDs(grouped[0]), []string{first, second, proposed}) {
		t.Fatalf("with proposals: %+v", grouped)
	}
	if member := grouped[0].Members[2]; member.EvidenceKind != learningmodel.IncidentMemberModelProposal || member.RecordID != proposal.ID {
		t.Fatalf("the proposed member does not say it rests on an unreviewed decision: %+v", member)
	}
	if grouped[0].GroupKey != group.GroupKey || grouped[0].GroupVersion == group.GroupVersion {
		t.Fatal("the same first member should keep the key and a new member should change the version")
	}
}

func TestIncidentFeedbackNamesTheExactGroupAPersonSaw(t *testing.T) {
	lf := newLearningFixture(t)
	start := time.Now().Add(-48 * time.Hour).UTC().Truncate(time.Minute)
	cards := []string{}
	for i := 0; i < 2; i++ {
		cardID := lf.card("Help")
		lf.placeAt(cardID, start.Add(time.Duration(i)*5*time.Minute))
		lf.label(cardID, "delivery", "delivery")
		cards = append(cards, cardID)
	}
	query := learningmodel.IncidentCandidatesQuery{AxisID: lf.axis("category").ID, From: start.Add(-time.Hour), To: start.Add(time.Hour), GapMinutes: 30,
		MinimumCards: 2, Evidence: learningmodel.IncidentEvidenceReviewedLabels}
	group := lf.incidentCandidates(query).Groups[0]
	request := learningmodel.IncidentGroupFeedbackRequest{Query: query, GroupKey: group.GroupKey, GroupVersion: group.GroupVersion, Verdict: learningmodel.IncidentGroupSameIncident}
	path := "/support-learning/boards/" + lf.boardID + "/intelligence/incident-candidates/feedback"

	if w := lf.send(asService, "POST", path, "", request); w.Code != 403 || errorCode(t, w) != "person_required" {
		t.Fatalf("the internal service gave feedback: %d %s", w.Code, w.Body.String())
	}
	mustStatus(t, lf.send(asPrincipal("principal_000004"), "POST", path, "", request), 403, "a viewer gives feedback")
	var feedback learningmodel.IncidentGroupFeedback
	decodeSuccessfulResponse(t, lf.send(asPrincipal(activePrincipal), "POST", path, "", request), &feedback)
	if feedback.GivenBy != activePrincipal || !slices.Equal(feedback.CardIDs, cards) || feedback.GroupVersion != group.GroupVersion {
		t.Fatalf("feedback: %+v", feedback)
	}
	if again := lf.incidentCandidates(query).Groups[0]; len(again.Feedback) != 1 || again.Feedback[0].ID != feedback.ID {
		t.Fatalf("the group does not carry its feedback: %+v", again.Feedback)
	}

	joining := lf.card("Help")
	lf.placeAt(joining, start.Add(20*time.Minute))
	lf.label(joining, "delivery", "delivery")
	w := lf.send(asPrincipal(activePrincipal), "POST", path, "", request)
	if mustStatus(t, w, 412, "feedback on a group that has since grown"); errorCode(t, w) != "group_changed" {
		t.Fatalf("code %q", errorCode(t, w))
	}
}

// ============================ Next work ============================

func (lf *learningFixture) setContent(cardID, field string, value any) {
	lf.content.mu.Lock()
	defer lf.content.mu.Unlock()
	lf.content.items[cardID][field] = value
	lf.content.items[cardID]["updated_at"] = lf.content.nextVersion()
}

func (lf *learningFixture) assign(cardID, principalID string) {
	lf.t.Helper()
	mustStatus(lf.t, do(lf.t, lf.h, "PUT", "/cards/"+cardID+"/assignments/"+principalID, nil), 201, "assign "+principalID)
}

func (lf *learningFixture) assignees(cardID string) []string {
	lf.t.Helper()
	var assignments []model.CardAssignment
	decodeSuccessfulResponse(lf.t, do(lf.t, lf.h, "GET", "/cards/"+cardID+"/assignments", nil), &assignments)
	ids := []string{}
	for _, assignment := range assignments {
		ids = append(ids, assignment.PrincipalID)
	}
	return ids
}

func (lf *learningFixture) nextWork(principalID string) learningmodel.NextWork {
	lf.t.Helper()
	var work learningmodel.NextWork
	decodeSuccessfulResponse(lf.t, lf.send(asPrincipal(principalID), "GET", "/support-learning/boards/"+lf.boardID+"/intelligence/next-work", "", nil), &work)
	return work
}

func recommendedCards(work learningmodel.NextWork) []string {
	ids := []string{}
	for _, recommendation := range work.Recommendations {
		ids = append(ids, recommendation.CardID)
	}
	return ids
}

func TestNextWorkNeverOffersAnotherPersonsCardAndChangesNoAssignment(t *testing.T) {
	lf := newLearningFixture(t)
	resolved := "resolved"
	var resolvedColumn model.Column
	decodeSuccessfulResponse(t, do(t, lf.h, "POST", "/boards/"+lf.boardID+"/columns", model.CreateColumnRequest{Name: "Resolved", LifecycleState: &resolved}), &resolvedColumn)

	unassigned, mine, theirs, held := lf.card("Refund for order 12"), lf.card("Parcel 3 never came"), lf.card("Box arrived crushed"), lf.card("Card declined")
	finished := createCard(t, lf.h, lf.boardID, resolvedColumn.ID, "Address changed").Placement.CardID
	lf.setContent(unassigned, "priority", 3.0)
	lf.setContent(mine, "priority", 1.0)
	lf.setContent(theirs, "priority", 5.0)
	lf.setContent(held, "priority", 5.0)
	lf.setContent(held, "held_at", "2026-11-30T00:00:00Z")
	lf.assign(mine, activePrincipal)
	lf.assign(theirs, otherActivePrincipal)

	work := lf.nextWork(activePrincipal)
	if got := recommendedCards(work); !slices.Equal(got, []string{mine, unassigned, lf.cardID}) {
		t.Fatalf("next work for %s: %v; want mine first, then unassigned by priority", activePrincipal, got)
	}
	if work.Rule != learningmodel.NextWorkRule || !work.Recommendations[0].AssignedToCaller || work.Recommendations[1].Position != 2 {
		t.Fatalf("next work: %+v", work)
	}
	for _, never := range []string{theirs, held, finished} {
		if slices.Contains(recommendedCards(work), never) {
			t.Fatalf("card %s was offered", never)
		}
	}
	if got := recommendedCards(lf.nextWork(otherActivePrincipal)); got[0] != theirs || slices.Contains(got, mine) {
		t.Fatalf("next work for %s: %v", otherActivePrincipal, got)
	}
	if !slices.Equal(lf.assignees(theirs), []string{otherActivePrincipal}) || !slices.Equal(lf.assignees(mine), []string{activePrincipal}) || len(lf.assignees(unassigned)) != 0 {
		t.Fatal("reading next work changed an assignment")
	}
	if w := lf.send(asService, "GET", "/support-learning/boards/"+lf.boardID+"/intelligence/next-work", "", nil); w.Code != 403 || errorCode(t, w) != "person_required" {
		t.Fatalf("next work for the internal service: %d %s", w.Code, w.Body.String())
	}
	mustStatus(t, lf.send(asPrincipal("principal_000004"), "GET", "/support-learning/boards/"+lf.boardID+"/intelligence/next-work", "", nil), 403, "next work for a viewer")
}

func TestNextWorkFeedbackIsRefusedOnceTheCardChanged(t *testing.T) {
	lf := newLearningFixture(t)
	cardID := lf.card("Refund for order 12")
	path := "/support-learning/boards/" + lf.boardID + "/intelligence/next-work/feedback"
	offered := lf.nextWork(activePrincipal).Recommendations
	version := offered[slices.IndexFunc(offered, func(r learningmodel.NextWorkRecommendation) bool { return r.CardID == cardID })].RecommendationVersion

	request := learningmodel.NextWorkFeedbackRequest{CardID: cardID, RecommendationVersion: version, Verdict: learningmodel.NextWorkUseful}
	var feedback learningmodel.NextWorkFeedback
	decodeSuccessfulResponse(t, lf.send(asPrincipal(activePrincipal), "POST", path, "", request), &feedback)
	if feedback.GivenBy != activePrincipal || feedback.Rule != learningmodel.NextWorkRule {
		t.Fatalf("feedback: %+v", feedback)
	}
	again := lf.nextWork(activePrincipal).Recommendations
	if mine := again[slices.IndexFunc(again, func(r learningmodel.NextWorkRecommendation) bool { return r.CardID == cardID })]; len(mine.Feedback) != 1 {
		t.Fatalf("the recommendation does not carry the caller's feedback: %+v", mine)
	}
	if other := lf.nextWork(otherActivePrincipal).Recommendations; len(other[0].Feedback) != 0 {
		t.Fatal("another person sees the caller's feedback")
	}

	lf.setContent(cardID, "priority", 4.0)
	w := lf.send(asPrincipal(activePrincipal), "POST", path, "", request)
	if mustStatus(t, w, 412, "feedback on a card that changed"); errorCode(t, w) != "recommendation_changed" {
		t.Fatalf("code %q", errorCode(t, w))
	}
	lf.assign(cardID, otherActivePrincipal)
	request.RecommendationVersion = lf.nextWork(otherActivePrincipal).Recommendations[0].RecommendationVersion
	w = lf.send(asPrincipal(activePrincipal), "POST", path, "", request)
	if mustStatus(t, w, 412, "feedback on a card now another person's"); errorCode(t, w) != "recommendation_changed" {
		t.Fatalf("code %q", errorCode(t, w))
	}
}

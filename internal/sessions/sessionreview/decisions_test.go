package sessionreview

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/access/requestcaller"
	"github.com/kayushkin/llm-bridge/msg"
)

func TestAllowedDecisionsFollowTheRules(t *testing.T) {
	for state, want := range map[ProposalState][]ProposalDecisionKind{
		ProposalDrafting:    {},
		ProposalDraftFailed: {DecisionDismiss},
		ProposalProposed:    {DecisionAccept, DecisionDismiss},
		ProposalAccepted:    {DecisionDismiss, DecisionRecordApplied},
		ProposalDismissed:   {},
		ProposalApplied:     {},
	} {
		if got := allowedDecisions(state); !slices.Equal(got, want) {
			t.Errorf("%s allows %v, want %v", state, got, want)
		}
	}
	if got := decisionRefusalText(DecisionDismiss); got != "dismissed only while proposed, accepted or draft_failed" {
		t.Errorf("dismissal refusal reads %q", got)
	}
}

// proposedProposal runs a review over three chats with one failure kind and
// answers its draft, so change_proposal_000001 waits on a person.
func proposedProposal(t *testing.T, fixture loopFixture) {
	t.Helper()
	for index, sessionID := range []string{"br_1", "br_2", "br_3"} {
		fixture.addChat(sessionID, int64(100*(index+1)))
		fixture.service.ReviewTurnEnd(sessionID, msg.SessionIdle)
		fixture.operations.succeed(t, fmt.Sprintf("session-review:turn:turn_review_%06d", index+1),
			turnReviewVerdict{FollowUp: &turnReviewJudgement{FailureKind: FailureMisreadRequest, Reason: "It answered another question."}, LooseEnds: []looseEndJudgementRow{}})
	}
	if _, err := fixture.service.RunReview(context.Background(), testOperator, DefaultRunWindowDays); err != nil {
		t.Fatal(err)
	}
	fixture.operations.succeed(t, "session-review:proposal:change_proposal_000001",
		proposalDraftAnswer{FixKind: FixCodeCheck, Title: "Check the ask", Target: "the session core", Body: "Compare the reply with the ask."})
}

func TestDismissingAnAcceptedProposalKeepsTheAcceptance(t *testing.T) {
	fixture := newLoopFixture(t)
	proposedProposal(t, fixture)
	handlers := NewHandlers(fixture.service)
	person := requestcaller.Caller{PrincipalID: testOperator}

	accepted := decide(t, handlers.AcceptProposal, "change_proposal_000001", person, `{"note":"worth a try"}`)
	if accepted.Code != http.StatusOK {
		t.Fatalf("accept: %d %s", accepted.Code, accepted.Body)
	}
	var afterAcceptance ChangeProposal
	if err := json.Unmarshal(accepted.Body.Bytes(), &afterAcceptance); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(afterAcceptance.AllowedDecisions, []ProposalDecisionKind{DecisionDismiss, DecisionRecordApplied}) {
		t.Fatalf("an accepted proposal allows %v", afterAcceptance.AllowedDecisions)
	}

	dismissed := decide(t, handlers.DismissProposal, "change_proposal_000001", person, `{"reason":"another chat fixed it first"}`)
	if dismissed.Code != http.StatusOK {
		t.Fatalf("dismiss: %d %s", dismissed.Code, dismissed.Body)
	}
	proposal, err := fixture.service.ReadProposal(context.Background(), "change_proposal_000001")
	if err != nil {
		t.Fatal(err)
	}
	if proposal.State != ProposalDismissed || proposal.Acceptance == nil || proposal.Acceptance.Note != "worth a try" ||
		proposal.Dismissal == nil || proposal.Dismissal.Note != "another chat fixed it first" || len(proposal.AllowedDecisions) != 0 {
		t.Fatalf("after a dismissal the acceptance and the dismissal both stand and nothing more is allowed: %+v", proposal)
	}

	again := decide(t, handlers.AcceptProposal, "change_proposal_000001", person, `{}`)
	var conflict ProposalStateConflict
	if err := json.Unmarshal(again.Body.Bytes(), &conflict); err != nil {
		t.Fatal(err)
	}
	if again.Code != http.StatusConflict || !strings.Contains(conflict.Error.Message, "accepted only while proposed") || conflict.Proposal.State != ProposalDismissed {
		t.Fatalf("accepting a dismissed proposal: %d %s", again.Code, again.Body)
	}
}

func TestTimeTableListsKindsAndReasonsTheVocabularyLacks(t *testing.T) {
	kinds := kindList(map[StepKind]float64{StepTest: 60, "retired_kind": 30, StepBuild: 0})
	if len(kinds) != 2 || kinds[0].Kind != StepTest || kinds[1].Kind != "retired_kind" || kinds[1].Seconds != 30 {
		t.Fatalf("kinds %+v", kinds)
	}
	leftOut := leftOutList(ProfileCounts{ProfileIncluded: 9, ProfileExcludedHarnessSubagent: 2, "retired_reason": 1})
	if len(leftOut) != 2 || leftOut[0].Reason != ProfileExcludedHarnessSubagent || leftOut[1].Reason != "retired_reason" {
		t.Fatalf("left out %+v", leftOut)
	}
}

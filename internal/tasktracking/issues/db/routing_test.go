package db

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/model"
)

var routingTestStart = time.Date(2026, 3, 2, 9, 0, 0, 0, time.UTC)

func yes() *bool { value := true; return &value }
func no() *bool  { value := false; return &value }

// routingTestRevision writes one revision of a policy for the board and
// answers its id. The store never reads the stages; the API evaluates them.
func routingTestRevision(t *testing.T, s *Store, boardID string) string {
	t.Helper()
	revision, err := s.CreateRoutingPolicyRevision(boardID, model.RoutingPolicyDefinition{
		Stages: []model.RoutingStage{{
			Name: "on duty", Candidates: model.RoutingCandidates{Source: model.RoutingSourceDutyClaims},
			RequireDuty: yes(), RequireAvailable: no(), Strategy: model.RoutingStrategyRoundRobin,
		}},
		WhenNoCandidate: model.RoutingWhenNoCandidateHold,
	}, "principal_000001", routingTestStart)
	if err != nil {
		t.Fatal(err)
	}
	return revision.ID
}

func routingTestIntent(revisionID, cardID string, kind model.RoutingTriggerKind, ref string, outcome model.RoutingOutcome, chosen string) RoutingDecisionIntent {
	return RoutingDecisionIntent{
		CardID: cardID, BoardID: "board", PolicyRevisionID: revisionID, TriggerKind: kind, TriggerRef: ref,
		Outcome: outcome, ChosenPrincipalID: chosen, AssignmentsVersion: AssignmentVersion(nil),
		ClockState: model.ClockRunning, At: routingTestStart,
		Evaluation: model.RoutingEvaluation{EvaluatedAt: routingTestStart, CardTags: []string{}, Stages: []model.RoutingStageEvaluation{}},
	}
}

func mustApply(t *testing.T, s *Store, intent RoutingDecisionIntent) *AppliedRoutingDecision {
	t.Helper()
	applied, err := s.ApplyRoutingDecision(intent)
	if err != nil {
		t.Fatal(err)
	}
	return applied
}

// A claim counts by the heartbeat time in force when it is read. Nothing
// sweeps: a shorter time set later makes an old claim expired on the next
// read, and a heartbeat that finds it so ends it.
func TestADutyClaimCountsByTheHeartbeatTimeInForceWhenItIsRead(t *testing.T) {
	s := newTestStore(t)
	if _, err := s.ClaimDuty("board", "principal_000001", routingTestStart); !errors.Is(err, ErrDutyNotEnabled) {
		t.Fatalf("a claim on a board with no duty settings = %v, want ErrDutyNotEnabled", err)
	}
	settings, err := s.SetDutySettings("board", 0, true, 60, "principal_000009", routingTestStart)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetDutySettings("board", 0, true, 30, "principal_000009", routingTestStart); !errors.Is(err, ErrDutySettingsChanged) {
		t.Fatalf("settings written on an old revision = %v, want ErrDutySettingsChanged", err)
	}
	first, err := s.ClaimDuty("board", "principal_000001", routingTestStart)
	if err != nil || !first.Created {
		t.Fatalf("first claim: created=%v err=%v", first != nil && first.Created, err)
	}
	again, err := s.ClaimDuty("board", "principal_000001", routingTestStart.Add(30*time.Second))
	if err != nil || again.Created || again.Claim.ID != first.Claim.ID || !again.Claim.LastHeartbeatAt.Equal(routingTestStart.Add(30*time.Second)) {
		t.Fatalf("a second claim within the heartbeat time must refresh the first, got %+v err=%v", again, err)
	}

	// 45 s after the start the claim is 15 s past its last heartbeat. Under
	// 60 s it counts; under 10 s, set now, the same stored row does not.
	at := routingTestStart.Add(45 * time.Second)
	if again.Claim.ExpiredAt(at, settings.HeartbeatTTLSeconds) {
		t.Fatal("15 s after a heartbeat is within a 60 s heartbeat time")
	}
	shorter, err := s.SetDutySettings("board", settings.Revision, true, 10, "principal_000009", at)
	if err != nil {
		t.Fatal(err)
	}
	stored, err := s.GetDutyClaim(first.Claim.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.EndedAt != nil {
		t.Fatal("changing the settings must not write to any claim")
	}
	if !stored.ExpiredAt(at, shorter.HeartbeatTTLSeconds) {
		t.Fatal("the same claim must read expired under the 10 s heartbeat time now in force")
	}
	beaten, err := s.HeartbeatDutyClaim(first.Claim.ID, at)
	if err != nil {
		t.Fatal(err)
	}
	if beaten.EndedAt == nil || beaten.EndReason != model.DutyClaimEndExpired {
		t.Fatalf("a heartbeat past the heartbeat time must end the claim as expired, got %+v", beaten)
	}
	fresh, err := s.ClaimDuty("board", "principal_000001", at.Add(time.Second))
	if err != nil || !fresh.Created || fresh.Claim.ID == first.Claim.ID {
		t.Fatalf("claiming again after expiry must make a new claim, got %+v err=%v", fresh, err)
	}

	// An open claim past its time is ended by the next claim, not reused.
	late, err := s.ClaimDuty("board", "principal_000001", at.Add(time.Hour))
	if err != nil || !late.Created || late.Expired == nil || late.Expired.ID != fresh.Claim.ID {
		t.Fatalf("a claim made after the open one expired must end it and start a new stretch, got %+v err=%v", late, err)
	}

	// Duty switched off: the next heartbeat ends the claim and says why.
	if _, err := s.SetDutySettings("board", shorter.Revision, false, 10, "principal_000009", at.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	off, err := s.HeartbeatDutyClaim(late.Claim.ID, at.Add(time.Hour+time.Second))
	if err != nil || off.EndReason != model.DutyClaimEndDutySwitchedOff {
		t.Fatalf("a heartbeat on a board whose duty is off must end the claim, got %+v err=%v", off, err)
	}
}

// Two routers that both read the card unassigned and both decide to assign
// it write one after the other under the store's lock. The second finds the
// assignments changed and writes nothing.
func TestTwoRoutersDecidingAtOnceAssignACardOnce(t *testing.T) {
	s := newTestStore(t)
	revisionID := routingTestRevision(t, s, "board")
	var wg sync.WaitGroup
	results := make(chan *AppliedRoutingDecision, 2)
	failures := make(chan error, 2)
	for index, principalID := range []string{"principal_000101", "principal_000102"} {
		wg.Add(1)
		go func(ref, principalID string) {
			defer wg.Done()
			applied, err := s.ApplyRoutingDecision(routingTestIntent(revisionID, "card", model.RoutingTriggerManualRequest, ref, model.RoutingOutcomeAssigned, principalID))
			if err != nil {
				failures <- err
				return
			}
			results <- applied
		}([]string{"router-one", "router-two"}[index], principalID)
	}
	wg.Wait()
	close(results)
	close(failures)
	for err := range failures {
		t.Fatal(err)
	}
	outcomes := map[model.RoutingOutcome]int{}
	for applied := range results {
		outcomes[applied.Decision.Outcome]++
	}
	if outcomes[model.RoutingOutcomeAssigned] != 1 || outcomes[model.RoutingOutcomeAssignmentChanged] != 1 {
		t.Fatalf("outcomes = %v, want one assigned and one assignment_changed", outcomes)
	}
	assignments, err := s.ListCardAssignments("card")
	if err != nil {
		t.Fatal(err)
	}
	if len(assignments) != 1 {
		t.Fatalf("the card carries %d assignments, want 1: %+v", len(assignments), assignments)
	}
}

// A person's assignment that lands between the evaluation's read and the
// decision's write wins: the decision records assignment_changed and the
// person's choice stands alone.
func TestAPersonsAssignmentMadeDuringAnEvaluationWins(t *testing.T) {
	s := newTestStore(t)
	revisionID := routingTestRevision(t, s, "board")
	intent := routingTestIntent(revisionID, "card", model.RoutingTriggerCardArrival, "event-1", model.RoutingOutcomeAssigned, "principal_000101")
	if _, _, err := s.AssignPrincipalToCard("card", "principal_000200", "principal_000009"); err != nil {
		t.Fatal(err)
	}
	applied := mustApply(t, s, intent)
	if applied.Decision.Outcome != model.RoutingOutcomeAssignmentChanged || applied.Decision.ChosenPrincipalID != "" || len(applied.Events) != 0 {
		t.Fatalf("decision = %+v, want assignment_changed with nobody chosen and no event", applied.Decision)
	}
	assignments, _ := s.ListCardAssignments("card")
	if len(assignments) != 1 || assignments[0].PrincipalID != "principal_000200" {
		t.Fatalf("assignments = %+v, want only the person's own", assignments)
	}
}

// The same cause under the same revision is decided once: a repeat answers
// the first decision and assigns nobody a second time, whatever it proposes.
func TestTheSameCauseUnderTheSameRevisionIsDecidedOnce(t *testing.T) {
	s := newTestStore(t)
	revisionID := routingTestRevision(t, s, "board")
	first := mustApply(t, s, routingTestIntent(revisionID, "card", model.RoutingTriggerCardArrival, "event-1", model.RoutingOutcomeAssigned, "principal_000101"))
	if first.Replayed || first.Decision.Outcome != model.RoutingOutcomeAssigned || len(first.Events) != 1 || first.Events[0].Kind != model.EventAssigned {
		t.Fatalf("first decision = %+v events=%d", first.Decision, len(first.Events))
	}
	if len(first.Decision.Effect) == 0 {
		t.Fatal("an assigning decision must keep the assignment row it wrote")
	}
	repeat := mustApply(t, s, routingTestIntent(revisionID, "card", model.RoutingTriggerCardArrival, "event-1", model.RoutingOutcomeAssigned, "principal_000102"))
	if !repeat.Replayed || repeat.Decision.ID != first.Decision.ID || repeat.Decision.ChosenPrincipalID != "principal_000101" || len(repeat.Events) != 0 {
		t.Fatalf("repeat = %+v, want the first decision replayed", repeat)
	}
	assignments, _ := s.ListCardAssignments("card")
	if len(assignments) != 1 || assignments[0].AssignedBy != first.Decision.ID {
		t.Fatalf("assignments = %+v, want one, assigned by the decision", assignments)
	}
	counts, err := s.RoutedCountsOfRevision(revisionID)
	if err != nil || counts["principal_000101"] != 1 || len(counts) != 1 {
		t.Fatalf("routed counts = %v err=%v, want principal_000101: 1", counts, err)
	}
}

// A hold is one record: opened by a decision, kept by later looks that find
// nobody, and closed by the one that assigns. Each look is a new decision
// row and the earlier rows are not rewritten.
func TestAHoldIsKeptByALookThatFindsNobodyAndClosedByOneThatAssigns(t *testing.T) {
	s := newTestStore(t)
	revisionID := routingTestRevision(t, s, "board")
	opened := mustApply(t, s, routingTestIntent(revisionID, "card", model.RoutingTriggerCardArrival, "event-1", model.RoutingOutcomeHeld, ""))
	if opened.Decision.Outcome != model.RoutingOutcomeHeld || opened.Decision.HoldID == "" || len(opened.Events) != 1 || opened.Events[0].Kind != model.EventRoutingHeld {
		t.Fatalf("opening decision = %+v", opened.Decision)
	}
	holdID := opened.Decision.HoldID

	still := routingTestIntent(revisionID, "card", model.RoutingTriggerHoldReevaluation, holdID+":duty_claim_000001", model.RoutingOutcomeHeld, "")
	still.HoldID = holdID
	kept := mustApply(t, s, still)
	if kept.Decision.Outcome != model.RoutingOutcomeHeld || kept.Decision.HoldID != holdID || kept.Decision.ReevaluatesDecisionID != opened.Decision.ID || len(kept.Events) != 0 {
		t.Fatalf("a look that finds nobody must keep the same hold and write no event, got %+v", kept.Decision)
	}

	found := routingTestIntent(revisionID, "card", model.RoutingTriggerHoldReevaluation, holdID+":duty_claim_000002", model.RoutingOutcomeAssigned, "principal_000101")
	found.HoldID = holdID
	assigned := mustApply(t, s, found)
	if assigned.Decision.Outcome != model.RoutingOutcomeAssigned || assigned.Decision.HoldID != holdID {
		t.Fatalf("assigning decision = %+v", assigned.Decision)
	}
	hold, err := s.GetRoutingHold(holdID)
	if err != nil {
		t.Fatal(err)
	}
	if hold.ClosedAt == nil || hold.CloseReason != model.RoutingHoldClosedAssigned || hold.ClosedByDecisionID != assigned.Decision.ID || hold.OpenedByDecisionID != opened.Decision.ID {
		t.Fatalf("hold = %+v, want closed as assigned by the assigning decision", hold)
	}
	before, err := s.GetRoutingDecision(opened.Decision.ID)
	if err != nil || before.Outcome != model.RoutingOutcomeHeld {
		t.Fatalf("the decision that opened the hold must still read held, got %+v err=%v", before, err)
	}
	decisions, err := s.ListRoutingDecisions("board", "card", "", 10)
	if err != nil || len(decisions) != 3 {
		t.Fatalf("decisions = %d err=%v, want 3", len(decisions), err)
	}
}

// A person assigning a held card closes its hold in the same transaction, so
// a look woken later finds the hold closed and does nothing: an old hold
// never overrides a person's assignment.
func TestAHoldClosedByAPersonsAssignmentCannotWakeLater(t *testing.T) {
	s := newTestStore(t)
	revisionID := routingTestRevision(t, s, "board")
	opened := mustApply(t, s, routingTestIntent(revisionID, "card", model.RoutingTriggerCardArrival, "event-1", model.RoutingOutcomeHeld, ""))
	holdID := opened.Decision.HoldID

	if _, _, err := s.AssignPrincipalToCardIfVersion("card", "principal_000200", "principal_000009", AssignmentVersion(nil)); err != nil {
		t.Fatal(err)
	}
	hold, err := s.GetRoutingHold(holdID)
	if err != nil {
		t.Fatal(err)
	}
	if hold.ClosedAt == nil || hold.CloseReason != model.RoutingHoldClosedAssignedOutsideRouting || hold.ClosedBy != "principal_000009" {
		t.Fatalf("hold = %+v, want closed by the person's assignment", hold)
	}

	// A look that read the card before the person assigned it, and so still
	// proposes someone on the old version of its assignments.
	stale := routingTestIntent(revisionID, "card", model.RoutingTriggerHoldReevaluation, holdID+":duty_claim_000001", model.RoutingOutcomeAssigned, "principal_000101")
	stale.HoldID = holdID
	woken := mustApply(t, s, stale)
	if woken.Decision.Outcome != model.RoutingOutcomeHoldAlreadyClosed || woken.Decision.ChosenPrincipalID != "" || len(woken.Events) != 0 {
		t.Fatalf("a look at a closed hold = %+v, want hold_already_closed and nothing done", woken.Decision)
	}
	assignments, _ := s.ListCardAssignments("card")
	if len(assignments) != 1 || assignments[0].PrincipalID != "principal_000200" {
		t.Fatalf("assignments = %+v, want only the person's own", assignments)
	}

	// The unconditional assignment path closes holds too.
	second := mustApply(t, s, routingTestIntent(revisionID, "other-card", model.RoutingTriggerCardArrival, "event-2", model.RoutingOutcomeHeld, ""))
	if _, _, err := s.AssignPrincipalToCard("other-card", "principal_000200", "principal_000009"); err != nil {
		t.Fatal(err)
	}
	if hold, _ := s.GetRoutingHold(second.Decision.HoldID); hold.ClosedAt == nil {
		t.Fatal("AssignPrincipalToCard must close the card's open hold")
	}
}

// A policy routes only what its newest activation says, and a switch made on
// an old activation is refused.
func TestARoutingPolicyIsSwitchedOnlyOnTheActivationThatWasRead(t *testing.T) {
	s := newTestStore(t)
	routingTestRevision(t, s, "board")
	policy, err := s.RoutingPolicyOfBoard("board")
	if err != nil || policy == nil || policy.ActiveRevision != nil || policy.LatestRevision != 1 || policy.ActivationSequence != 0 {
		t.Fatalf("a new policy must exist and route nothing, got %+v err=%v", policy, err)
	}
	if _, err := s.SwitchRoutingPolicy("board", 0, 0, "principal_000009", "", routingTestStart); !errors.Is(err, ErrRoutingPolicyNotActive) {
		t.Fatalf("switching off a policy that is off = %v, want ErrRoutingPolicyNotActive", err)
	}
	if _, err := s.SwitchRoutingPolicy("board", 7, 0, "principal_000009", "", routingTestStart); !errors.Is(err, ErrNotFound) {
		t.Fatalf("activating a revision that does not exist = %v, want ErrNotFound", err)
	}
	active, err := s.SwitchRoutingPolicy("board", 1, 0, "principal_000009", "go", routingTestStart)
	if err != nil || active.ActiveRevision == nil || active.ActiveRevision.Revision != 1 || active.LastActivation.ActivatedBy != "principal_000009" {
		t.Fatalf("activation = %+v err=%v", active, err)
	}
	if _, err := s.SwitchRoutingPolicy("board", 0, 0, "principal_000009", "", routingTestStart); !errors.Is(err, ErrRoutingActivationChanged) {
		t.Fatalf("a switch on an old activation = %v, want ErrRoutingActivationChanged", err)
	}
	off, err := s.SwitchRoutingPolicy("board", 0, active.ActivationSequence, "principal_000009", "stop", routingTestStart)
	if err != nil || off.ActiveRevision != nil || off.LastActivation.RevisionID != "" {
		t.Fatalf("deactivation = %+v err=%v", off, err)
	}
}

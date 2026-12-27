package sessionreview

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/access/requestcaller"
	sessionlogstore "github.com/kayushkin/llm-bridge-server/internal/sessionlog/store"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge-server/postgresstorage/postgrestest"
	"github.com/kayushkin/llm-bridge/msg"
)

const testOperator = "principal_000001"

// fakeChats stands in for the bridge's own store.
type fakeChats struct {
	sessions      map[string]*store.Session
	looseEnds     map[string][]msg.LooseEnd
	chatsInWindow int
}

func (chats *fakeChats) GetSession(sessionID string) (*store.Session, error) {
	session, found := chats.sessions[sessionID]
	if !found {
		return nil, fmt.Errorf("no session %s: %w", sessionID, sql.ErrNoRows)
	}
	return session, nil
}

func (chats *fakeChats) GetSessionBriefView(sessionID string) (msg.SessionBriefView, error) {
	return msg.SessionBriefView{LooseEnds: chats.looseEnds[sessionID]}, nil
}

func (chats *fakeChats) CountChatsWithBriefRevisionsBetween(time.Time, time.Time) (int, error) {
	return chats.chatsInWindow, nil
}

// fakeTurns stands in for the session log.
type fakeTurns map[string]store.FinishedTurn

func (turns fakeTurns) LastFinishedTurn(sessionID, principalID string) (store.FinishedTurn, bool, error) {
	turn, found := turns[sessionID]
	if principalID != testOperator {
		turn.FollowUp = nil
	}
	return turn, found, nil
}

// fakeOperations records each intent and answers receipts the test sets.
type fakeOperations struct {
	intents  []msg.OperationIntent
	receipts map[string]msg.OperationReceipt
}

func (operations *fakeOperations) Submit(_ context.Context, intent msg.OperationIntent) (msg.OperationReceipt, error) {
	operations.intents = append(operations.intents, intent)
	receipt := msg.OperationReceipt{ID: fmt.Sprintf("operation_%02d", len(operations.intents)), State: msg.OperationStateQueued, IdempotencyKey: intent.IdempotencyKey}
	operations.receipts[receipt.ID] = receipt
	return receipt, nil
}

func (operations *fakeOperations) Read(_ context.Context, operationID string) (msg.OperationReceipt, error) {
	receipt, found := operations.receipts[operationID]
	if !found {
		return msg.OperationReceipt{}, errors.New("no operation " + operationID)
	}
	return receipt, nil
}

// succeed ends the operation submitted under idempotencyKey with parsed as
// the model's schema-conformant answer.
func (operations *fakeOperations) succeed(t *testing.T, idempotencyKey string, parsed any) {
	t.Helper()
	for id, receipt := range operations.receipts {
		if receipt.IdempotencyKey != idempotencyKey {
			continue
		}
		answer, err := json.Marshal(parsed)
		if err != nil {
			t.Fatal(err)
		}
		result, err := json.Marshal(msg.LLMCompletionResult{Parsed: answer})
		if err != nil {
			t.Fatal(err)
		}
		receipt.State, receipt.Result = msg.OperationStateSucceeded, result
		operations.receipts[id] = receipt
		return
	}
	t.Fatalf("no operation was submitted under %s", idempotencyKey)
}

type fakePeople map[string]PersonFacts

func (people fakePeople) Person(_ context.Context, principalID string) (PersonFacts, error) {
	facts, found := people[principalID]
	if !found {
		return PersonFacts{}, ErrPrincipalUnknown
	}
	return facts, nil
}

type fakeSettings struct{ turnRole, proposalRole, organizationID string }

func (settings fakeSettings) TurnModelRole() string     { return settings.turnRole }
func (settings fakeSettings) ProposalModelRole() string { return settings.proposalRole }
func (settings fakeSettings) OrganizationID() string    { return settings.organizationID }
func (settings fakeSettings) TimeProfilesEnabled() bool { return true }

type loopFixture struct {
	service    *Service
	chats      *fakeChats
	turns      fakeTurns
	operations *fakeOperations
	timings    *fakeTimings
	sources    *fakeSources
}

func newLoopFixture(t *testing.T) loopFixture {
	t.Helper()
	module, err := Module()
	if err != nil {
		t.Fatalf("module: %v", err)
	}
	database := postgrestest.NewDatabase(t, module)
	fixture := loopFixture{
		chats:      &fakeChats{sessions: map[string]*store.Session{}, looseEnds: map[string][]msg.LooseEnd{}, chatsInWindow: 40},
		turns:      fakeTurns{},
		operations: &fakeOperations{receipts: map[string]msg.OperationReceipt{}},
		timings:    &fakeTimings{events: map[string][]sessionlogstore.TimingEvent{}},
		sources:    newFakeSources(),
	}
	fixture.service = &Service{
		Store:    NewStore(database.Open(module)),
		Chats:    fixture.chats,
		Turns:    func() FinishedTurns { return fixture.turns },
		Models:   fixture.operations,
		Timings:  func() SessionTimings { return fixture.timings },
		Sources:  fixture.sources,
		People:   fakePeople{testOperator: {IsHuman: true}, "principal_000002": {IsHuman: false}, "principal_000003": {IsHuman: true, Disabled: true}},
		Settings: fakeSettings{turnRole: "turn-end-signal", proposalRole: "balanced", organizationID: "principal_000100"},
		Now:      time.Now,
	}
	return fixture
}

// addChat records a chat whose last turn the operator began by answering the
// reply before it.
func (fixture loopFixture) addChat(sessionID string, resultEventID int64, looseEnds ...msg.LooseEnd) {
	fixture.chats.sessions[sessionID] = &store.Session{SessionID: sessionID, Type: msg.SessionTypeInteractive, Purpose: "chat", PrincipalID: testOperator}
	fixture.chats.looseEnds[sessionID] = looseEnds
	fixture.turns[sessionID] = store.FinishedTurn{ResultEventID: resultEventID, TurnID: "turn_" + sessionID, EndedAt: time.Now().Add(-time.Hour),
		FollowUp: &store.FollowUp{UserMessageEventID: resultEventID - 1, Text: "That is not live yet.", PreviousReply: "The change is live."}}
}

func droppedProblem(id string) msg.LooseEnd {
	return msg.LooseEnd{ID: id, Kind: msg.LooseEndDroppedProblem, Text: "a test fails on main", State: msg.LooseEndOpen, CreatedAt: time.Now()}
}

func TestTheLoopFromTurnEndToLaterCheck(t *testing.T) {
	fixture := newLoopFixture(t)
	ctx := context.Background()
	fixture.addChat("br_1", 101, droppedProblem("loose_end_1"))
	fixture.addChat("br_2", 201)
	fixture.addChat("br_3", 301)
	fixture.chats.looseEnds["br_1"] = append(fixture.chats.looseEnds["br_1"],
		msg.LooseEnd{ID: "loose_end_question", Kind: msg.LooseEndQuestion, Text: "which port?", State: msg.LooseEndOpen})

	for _, sessionID := range []string{"br_1", "br_2", "br_3"} {
		fixture.service.ReviewTurnEnd(sessionID, msg.SessionIdle)
	}
	fixture.service.ReviewTurnEnd("br_1", msg.SessionIdle)
	if len(fixture.operations.intents) != 3 {
		t.Fatalf("%d operations submitted, want one per finished turn", len(fixture.operations.intents))
	}
	first := fixture.operations.intents[0]
	if first.Type != msg.OperationTypeLLMCompletion || first.OrganizationID != "principal_000100" ||
		first.IdempotencyKey != "session-review:turn:turn_review_000001" || first.CorrelationID != "session-review-turn:turn_review_000001" {
		t.Fatalf("first intent %+v", first)
	}
	var input msg.LLMCompletionInput
	if err := json.Unmarshal(first.Input, &input); err != nil {
		t.Fatal(err)
	}
	if input.Model != "turn-end-signal" || len(input.Schema) == 0 || !strings.Contains(input.Prompt, "id loose_end_1") || strings.Contains(input.Prompt, "which port?") {
		t.Fatalf("input %+v: only dropped problems are judged", input)
	}

	for index, sessionID := range []string{"br_1", "br_2", "br_3"} {
		verdict := turnReviewVerdict{FollowUp: &turnReviewJudgement{FailureKind: FailureClaimedWithoutChecking, Reason: "It said live without checking."},
			LooseEnds: []looseEndJudgementRow{}}
		if sessionID == "br_1" {
			verdict.LooseEnds = []looseEndJudgementRow{{ID: "loose_end_1", FailureKind: FailureLeftFailureUnfiled, Reason: "It left a failing test unrecorded."}}
		}
		fixture.operations.succeed(t, fmt.Sprintf("session-review:turn:turn_review_%06d", index+1), verdict)
	}

	run, err := fixture.service.RunReview(ctx, testOperator, DefaultRunWindowDays)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if run.ChatsInWindow != 40 || run.ReviewsReviewed != 3 || len(run.Groups) != 2 {
		t.Fatalf("run %+v", run)
	}
	claimed := run.Groups[0]
	if claimed.FailureKind != FailureClaimedWithoutChecking || claimed.ChatCount != 3 || len(claimed.Members) != 3 || claimed.ChangeProposalID != "change_proposal_000001" {
		t.Fatalf("first group %+v", claimed)
	}
	if run.Groups[1].ChangeProposalID != "" {
		t.Fatalf("a kind in one chat earns no proposal: %+v", run.Groups[1])
	}
	draftIntent := fixture.operations.intents[len(fixture.operations.intents)-1]
	if draftIntent.CorrelationID != "session-review-proposal:change_proposal_000001" {
		t.Fatalf("draft intent %+v", draftIntent)
	}

	fixture.operations.succeed(t, "session-review:proposal:change_proposal_000001",
		proposalDraftAnswer{FixKind: FixCodeCheck, Title: "Check before saying live", Target: "deploy-gate", Body: "Read the ledger first."})
	proposal, err := fixture.service.ReadProposal(ctx, "change_proposal_000001")
	if err != nil || proposal.State != ProposalProposed || proposal.Draft == nil || proposal.Draft.FixKind != FixCodeCheck {
		t.Fatalf("proposal %+v, %v", proposal, err)
	}

	second, err := fixture.service.RunReview(ctx, testOperator, DefaultRunWindowDays)
	if err != nil {
		t.Fatal(err)
	}
	if second.Groups[0].ChangeProposalID != "change_proposal_000001" || len(fixture.operations.intents) != 4 {
		t.Fatalf("a kind with a standing proposal is pointed at it and drafted again never: %+v, %d intents", second.Groups[0], len(fixture.operations.intents))
	}

	handlers := NewHandlers(fixture.service)
	refused := decide(t, handlers.AcceptProposal, "change_proposal_000001", requestcaller.Caller{PrincipalID: testOperator, SessionAgentTokenOfSessionID: "br_9"}, `{}`)
	if refused.Code != http.StatusForbidden || !strings.Contains(refused.Body.String(), "person_required") {
		t.Fatalf("an agent accepted: %d %s", refused.Code, refused.Body)
	}
	accepted := decide(t, handlers.AcceptProposal, "change_proposal_000001", requestcaller.Caller{PrincipalID: testOperator}, `{"note":"worth a try"}`)
	if accepted.Code != http.StatusOK {
		t.Fatalf("accept: %d %s", accepted.Code, accepted.Body)
	}
	again := decide(t, handlers.AcceptProposal, "change_proposal_000001", requestcaller.Caller{PrincipalID: testOperator}, `{}`)
	if again.Code != http.StatusConflict {
		t.Fatalf("accepting twice: %d %s", again.Code, again.Body)
	}
	applied := decide(t, handlers.RecordApplied, "change_proposal_000001", requestcaller.Caller{PrincipalID: testOperator, SessionAgentTokenOfSessionID: "br_9"},
		`{"change_ref":"llm-bridge-server@0123456"}`)
	if applied.Code != http.StatusOK {
		t.Fatalf("an agent records the change it made: %d %s", applied.Code, applied.Body)
	}
	proposal, err = fixture.service.ReadProposal(ctx, "change_proposal_000001")
	if err != nil {
		t.Fatal(err)
	}
	if proposal.State != ProposalApplied || proposal.Applied.ChangeRef != "llm-bridge-server@0123456" || proposal.LaterCheck == nil || proposal.LaterCheck.Verdict != LaterCheckTooEarly {
		t.Fatalf("applied proposal %+v", proposal)
	}
}

func decide(t *testing.T, handler http.HandlerFunc, id string, caller requestcaller.Caller, body string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/session-review/proposals/"+id+"/x", strings.NewReader(body))
	request.SetPathValue("id", id)
	request = requestcaller.WithCaller(request, caller)
	recorder := httptest.NewRecorder()
	handler(recorder, request)
	return recorder
}

func TestOnlyAPersonDecides(t *testing.T) {
	fixture := newLoopFixture(t)
	handlers := NewHandlers(fixture.service)
	for name, caller := range map[string]requestcaller.Caller{
		"the internal service":     {},
		"a delegating agent":       {PrincipalID: testOperator, DelegatingAgentOfSessionID: "br_9"},
		"a connected server":       {PrincipalID: testOperator, Peer: &requestcaller.Peer{}},
		"a principal not a person": {PrincipalID: "principal_000002"},
		"a disabled person":        {PrincipalID: "principal_000003"},
		"an unknown principal":     {PrincipalID: "principal_000404"},
	} {
		t.Run(name, func(t *testing.T) {
			answer := decide(t, handlers.DismissProposal, "change_proposal_000001", caller, `{"reason":"no"}`)
			if answer.Code != http.StatusForbidden {
				t.Fatalf("%d %s", answer.Code, answer.Body)
			}
		})
	}
	answer := decide(t, handlers.DismissProposal, "change_proposal_000001", requestcaller.Caller{PrincipalID: testOperator}, `{"reason":" "}`)
	if answer.Code != http.StatusBadRequest {
		t.Fatalf("a dismissal without a reason: %d %s", answer.Code, answer.Body)
	}
}

func TestLooseEndsAreJudgedOnceUnlessTheirReviewFailed(t *testing.T) {
	fixture := newLoopFixture(t)
	fixture.addChat("br_1", 101, droppedProblem("loose_end_1"))
	fixture.turns["br_1"] = store.FinishedTurn{ResultEventID: 101, TurnID: "turn_1", EndedAt: time.Now()}

	fixture.service.ReviewTurnEnd("br_1", msg.SessionIdle)
	fixture.turns["br_1"] = store.FinishedTurn{ResultEventID: 102, TurnID: "turn_2", EndedAt: time.Now()}
	fixture.service.ReviewTurnEnd("br_1", msg.SessionIdle)
	if len(fixture.operations.intents) != 1 {
		t.Fatalf("%d operations: a loose end under review is not judged again", len(fixture.operations.intents))
	}

	receipt := fixture.operations.receipts["operation_01"]
	receipt.State, receipt.Error = msg.OperationStateFailed, &msg.OperationError{Message: "every model failed"}
	fixture.operations.receipts["operation_01"] = receipt
	if err := fixture.service.SettleReviewingTurnReviews(context.Background(), 10); err != nil {
		t.Fatal(err)
	}
	review, err := fixture.service.Store.GetTurnReview("turn_review_000001")
	if err != nil || review.State != TurnReviewFailed || review.Failure == nil || review.Failure.Code != "operation_failed" {
		t.Fatalf("review %+v, %v", review, err)
	}

	fixture.turns["br_1"] = store.FinishedTurn{ResultEventID: 103, TurnID: "turn_3", EndedAt: time.Now()}
	fixture.service.ReviewTurnEnd("br_1", msg.SessionIdle)
	if len(fixture.operations.intents) != 2 {
		t.Fatalf("%d operations: a failed review's loose ends are taken again", len(fixture.operations.intents))
	}
}

func TestReviewsNothingWhileSwitchedOff(t *testing.T) {
	fixture := newLoopFixture(t)
	fixture.addChat("br_1", 101)
	fixture.service.Settings = fakeSettings{turnRole: "turn-end-signal"}
	fixture.service.ReviewTurnEnd("br_1", msg.SessionIdle)
	fixture.service.Settings = fakeSettings{organizationID: "principal_000100"}
	fixture.service.ReviewTurnEnd("br_1", msg.SessionIdle)
	if len(fixture.operations.intents) != 0 {
		t.Fatalf("%d operations with the review off", len(fixture.operations.intents))
	}
}

func TestADismissedKindRestsAndItsReasonReachesTheNextDraft(t *testing.T) {
	fixture := newLoopFixture(t)
	ctx := context.Background()
	for index, sessionID := range []string{"br_1", "br_2", "br_3"} {
		fixture.addChat(sessionID, int64(100*(index+1)))
		fixture.service.ReviewTurnEnd(sessionID, msg.SessionIdle)
		fixture.operations.succeed(t, fmt.Sprintf("session-review:turn:turn_review_%06d", index+1),
			turnReviewVerdict{FollowUp: &turnReviewJudgement{FailureKind: FailureMisreadRequest, Reason: "It answered another question."}, LooseEnds: []looseEndJudgementRow{}})
	}
	if _, err := fixture.service.RunReview(ctx, testOperator, DefaultRunWindowDays); err != nil {
		t.Fatal(err)
	}
	fixture.operations.succeed(t, "session-review:proposal:change_proposal_000001",
		proposalDraftAnswer{FixKind: FixPromptEdit, Title: "Restate the ask first", Target: "host prompt", Body: "Say what was asked before acting."})
	dismissed := decide(t, NewHandlers(fixture.service).DismissProposal, "change_proposal_000001", requestcaller.Caller{PrincipalID: testOperator},
		`{"reason":"prose rules are not followed; want a check"}`)
	if dismissed.Code != http.StatusOK {
		t.Fatalf("dismiss: %d %s", dismissed.Code, dismissed.Body)
	}
	intentsBefore := len(fixture.operations.intents)
	run, err := fixture.service.RunReview(ctx, testOperator, DefaultRunWindowDays)
	if err != nil {
		t.Fatal(err)
	}
	if len(fixture.operations.intents) != intentsBefore || run.Groups[0].ChangeProposalID != "change_proposal_000001" {
		t.Fatalf("a dismissed kind was drafted again at once: %d new intents, group %+v", len(fixture.operations.intents)-intentsBefore, run.Groups[0])
	}

	if _, err := fixture.service.Store.db.Exec(`UPDATE change_proposals SET dismissed_at = now() - interval '29 days'`); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.service.RunReview(ctx, testOperator, DefaultRunWindowDays); err != nil {
		t.Fatal(err)
	}
	if len(fixture.operations.intents) != intentsBefore+1 {
		t.Fatalf("after its rest the kind is drafted again: %d new intents", len(fixture.operations.intents)-intentsBefore)
	}
	var input msg.LLMCompletionInput
	if err := json.Unmarshal(fixture.operations.intents[len(fixture.operations.intents)-1].Input, &input); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(input.Prompt, "prose rules are not followed; want a check") {
		t.Fatalf("the new draft is not shown why the last one was dismissed:\n%s", input.Prompt)
	}
}

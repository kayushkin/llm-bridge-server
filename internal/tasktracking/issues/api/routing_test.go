package api_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/api"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/bundlestore"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/db"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/db/dbtest"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/grantstore"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/issuecontent"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/llmbridge"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/model"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/principalstore"
)

// The people of the routing tests. boardAdministrator administers each test
// board by a grant; ann, ben and cat work it (can_edit); viewer only sees it.
const (
	boardAdministrator = "principal_000050"
	ann                = "principal_000051"
	ben                = "principal_000052"
	cat                = "principal_000053"
	viewer             = "principal_000054"
	supportGroup       = "principal_000060"
	secondLineGroup    = "principal_000061"
	servicePrincipal   = "principal_000070"
)

// routingDirectory is principal-store as these tests need it: who exists,
// who is in which group, and who is available, each changeable mid-test, and
// each able to fail the way an owner that cannot answer does.
type routingDirectory struct {
	mu               sync.Mutex
	principals       map[string]principalstore.Principal
	members          map[string][]string
	availability     map[string]principalstore.Availability
	membersFail      error
	availabilityFail error
}

func newRoutingDirectory() *routingDirectory {
	directory := &routingDirectory{principals: map[string]principalstore.Principal{}, members: map[string][]string{}, availability: map[string]principalstore.Availability{}}
	for _, id := range []string{boardAdministrator, ann, ben, cat, viewer} {
		directory.principals[id] = principalstore.Principal{ID: id, Kind: principalstore.KindHuman, DisplayName: "Person"}
		directory.availability[id] = principalstore.Availability{Available: true, Reason: principalstore.AvailabilityReasonInHours}
	}
	for _, id := range []string{supportGroup, secondLineGroup} {
		directory.principals[id] = principalstore.Principal{ID: id, Kind: "group", DisplayName: "Group"}
	}
	directory.principals[servicePrincipal] = principalstore.Principal{ID: servicePrincipal, Kind: "service", DisplayName: "Service"}
	return directory
}

func (d *routingDirectory) Get(id string) (*principalstore.Principal, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	principal, known := d.principals[id]
	if !known {
		return nil, principalstore.ErrNotFound
	}
	return &principal, nil
}

func (d *routingDirectory) ListMembers(groupID string) ([]principalstore.Principal, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.membersFail != nil {
		return nil, d.membersFail
	}
	if _, known := d.principals[groupID]; !known {
		return nil, principalstore.ErrNotFound
	}
	members := []principalstore.Principal{}
	for _, id := range d.members[groupID] {
		if member := d.principals[id]; !member.Disabled() {
			members = append(members, member)
		}
	}
	return members, nil
}

func (d *routingDirectory) ListAvailableMembers(groupID string, at time.Time) ([]principalstore.Principal, error) {
	members, err := d.ListMembers(groupID)
	if err != nil {
		return nil, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	available := []principalstore.Principal{}
	for _, member := range members {
		if d.availability[member.ID].Available {
			available = append(available, member)
		}
	}
	return available, nil
}

func (d *routingDirectory) Availability(id string, at time.Time) (principalstore.Availability, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.availabilityFail != nil {
		return principalstore.Availability{}, d.availabilityFail
	}
	return d.availability[id], nil
}

func (d *routingDirectory) change(change func(*routingDirectory)) {
	d.mu.Lock()
	defer d.mu.Unlock()
	change(d)
}

// routingGrants is grant-store as these tests need it: one relation per
// principal and board, changeable mid-test.
type routingGrants struct {
	mu        sync.Mutex
	relations map[string]map[string]string
	fail      error
}

func (g *routingGrants) EffectiveBoardGrants(principalID string) ([]grantstore.BoardGrant, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.fail != nil {
		return nil, g.fail
	}
	grants := []grantstore.BoardGrant{}
	for boardID, relation := range g.relations[principalID] {
		grants = append(grants, grantstore.BoardGrant{PrincipalID: principalID, Relation: relation, BoardID: boardID})
	}
	return grants, nil
}

func (g *routingGrants) GrantBoardAdministration(principalID, boardID string) error {
	g.give(principalID, grantstore.RelationCanAdminister, boardID)
	return nil
}

// give sets the one relation principalID holds on the board; "" takes it away.
func (g *routingGrants) give(principalID, relation, boardID string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.relations[principalID] == nil {
		g.relations[principalID] = map[string]string{}
	}
	if relation == "" {
		delete(g.relations[principalID], boardID)
		return
	}
	g.relations[principalID][boardID] = relation
}

// routingHarness is the issues API over a database of the test's own, with
// the owners above, a clock the test moves, and the server's switch.
type routingHarness struct {
	t         *testing.T
	handler   http.Handler
	store     *db.Store
	directory *routingDirectory
	grants    *routingGrants
	notes     *fakeNoteboard
	now       time.Time
	enabled   bool
}

func newRoutingHarness(t *testing.T) *routingHarness {
	t.Helper()
	harness := &routingHarness{
		t: t, store: dbtest.NewStore(t), directory: newRoutingDirectory(),
		grants: &routingGrants{relations: map[string]map[string]string{}}, notes: newFakeNoteboard(),
		now: time.Date(2026, 3, 2, 9, 0, 0, 0, time.UTC), enabled: true,
	}
	notes := httptest.NewServer(harness.notes.handler())
	t.Cleanup(notes.Close)
	bridge := httptest.NewServer(newFakeLLMBridgeServer().handler())
	t.Cleanup(bridge.Close)
	bundles := httptest.NewServer(newFakeBundleStore().handler())
	t.Cleanup(bundles.Close)
	issues := api.New(harness.store, issuecontent.New(notes.URL), harness.directory, llmbridge.New(bridge.URL), bundlestore.New(bundles.URL))
	issues.SetReferenceStore(fakeReferenceStore(t))
	t.Cleanup(issues.WaitForMessageTriggers)
	issues.SetPrincipalEnforcement(api.PrincipalEnforcement{Grants: harness.grants})
	issues.SetSupportRouting(api.SupportRouting{Enabled: func() bool { return harness.enabled }, SettingName: "issues.support_routing.enabled"})
	issues.SetClock(func() time.Time { return harness.now })
	harness.handler = callerFromTestHeaders(issues.Handler())
	return harness
}

func (h *routingHarness) advance(by time.Duration) { h.now = h.now.Add(by) }

// send makes one request as caller, with If-Match when ifMatch is set.
func (h *routingHarness) send(caller map[string]string, method, path string, body any, ifMatch string) *httptest.ResponseRecorder {
	h.t.Helper()
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			h.t.Fatal(err)
		}
		reader = bytes.NewReader(encoded)
	}
	request := httptest.NewRequest(method, path, reader)
	for name, value := range caller {
		request.Header.Set(name, value)
	}
	if ifMatch != "" {
		request.Header.Set("If-Match", ifMatch)
	}
	recorder := httptest.NewRecorder()
	h.handler.ServeHTTP(recorder, request)
	return recorder
}

// must sends a request that has to answer want, and decodes the answer into
// into when that is not nil.
func (h *routingHarness) must(want int, caller map[string]string, method, path string, body any, ifMatch string, into any) *httptest.ResponseRecorder {
	h.t.Helper()
	recorder := h.send(caller, method, path, body, ifMatch)
	if recorder.Code != want {
		h.t.Fatalf("%s %s: want %d, got %d: %s", method, path, want, recorder.Code, recorder.Body.String())
	}
	if into != nil {
		if err := json.Unmarshal(recorder.Body.Bytes(), into); err != nil {
			h.t.Fatalf("%s %s: decoding %q: %v", method, path, recorder.Body.String(), err)
		}
	}
	return recorder
}

func codeOf(recorder *httptest.ResponseRecorder) string {
	var body struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(recorder.Body.Bytes(), &body)
	return body.Code
}

// board makes a board with one open column, administered by
// boardAdministrator, worked by ann, ben and cat, and seen by viewer.
func (h *routingHarness) board(name string) (boardID, columnID string) {
	h.t.Helper()
	var board model.Board
	h.must(201, asService, "POST", "/boards", model.CreateBoardRequest{Name: name}, "", &board)
	var column model.Column
	h.must(201, asService, "POST", "/boards/"+board.ID+"/columns", model.CreateColumnRequest{Name: "Open"}, "", &column)
	h.grants.give(boardAdministrator, grantstore.RelationCanAdminister, board.ID)
	for _, person := range []string{ann, ben, cat} {
		h.grants.give(person, grantstore.RelationCanEdit, board.ID)
	}
	h.grants.give(viewer, grantstore.RelationCanView, board.ID)
	return board.ID, column.ID
}

func (h *routingHarness) card(boardID, columnID, title string, tags ...string) string {
	h.t.Helper()
	var view model.CardView
	h.must(201, asService, "POST", "/boards/"+boardID+"/cards", model.CreateCardRequest{Title: title, ColumnID: columnID, Tags: tags}, "", &view)
	return view.Placement.CardID
}

func (h *routingHarness) setDuty(boardID string, enabled bool, heartbeatTTLSeconds int64) model.DutySettings {
	h.t.Helper()
	read := h.must(200, asPrincipal(boardAdministrator), "GET", "/boards/"+boardID+"/duty", nil, "", nil)
	var settings model.DutySettings
	h.must(200, asPrincipal(boardAdministrator), "PUT", "/boards/"+boardID+"/duty/settings",
		map[string]any{"enabled": enabled, "heartbeat_ttl_seconds": heartbeatTTLSeconds}, read.Header().Get("ETag"), &settings)
	return settings
}

func (h *routingHarness) claim(boardID, person string) model.DutyClaimView {
	h.t.Helper()
	var claim model.DutyClaimView
	h.must(201, asPrincipal(person), "POST", "/boards/"+boardID+"/duty/claims", nil, "", &claim)
	return claim
}

func (h *routingHarness) duty(boardID string) map[string]model.DutyClaimView {
	h.t.Helper()
	var duty model.BoardDuty
	h.must(200, asPrincipal(boardAdministrator), "GET", "/boards/"+boardID+"/duty", nil, "", &duty)
	byPerson := map[string]model.DutyClaimView{}
	for _, claim := range duty.Claims {
		byPerson[claim.PrincipalID] = claim
	}
	return byPerson
}

// activate writes definition as the board's next revision and switches it on
// as boardAdministrator.
func (h *routingHarness) activate(boardID string, definition model.RoutingPolicyDefinition) model.RoutingPolicyRevision {
	h.t.Helper()
	var revision model.RoutingPolicyRevision
	h.must(201, asPrincipal(boardAdministrator), "POST", "/boards/"+boardID+"/routing/revisions", model.CreateRoutingPolicyRevisionRequest{Definition: definition}, "", &revision)
	read := h.must(200, asPrincipal(boardAdministrator), "GET", "/boards/"+boardID+"/routing", nil, "", nil)
	var routing model.BoardRouting
	h.must(200, asPrincipal(boardAdministrator), "POST", "/boards/"+boardID+"/routing/activate",
		model.ActivateRoutingPolicyRequest{Revision: revision.Revision}, read.Header().Get("ETag"), &routing)
	if !routing.Routes || routing.Policy.ActiveRevision.ID != revision.ID {
		h.t.Fatalf("after activation the board must route by %s, got %+v", revision.ID, routing)
	}
	return revision
}

func (h *routingHarness) decisions(boardID, cardID string) []model.RoutingDecision {
	h.t.Helper()
	var decisions []model.RoutingDecision
	h.must(200, asPrincipal(boardAdministrator), "GET", "/boards/"+boardID+"/routing/decisions?card_id="+cardID, nil, "", &decisions)
	return decisions
}

// newestDecision is the card's newest decision on the board.
func (h *routingHarness) newestDecision(boardID, cardID string) model.RoutingDecision {
	h.t.Helper()
	decisions := h.decisions(boardID, cardID)
	if len(decisions) == 0 {
		h.t.Fatalf("card %s has no routing decision on board %s", cardID, boardID)
	}
	return decisions[0]
}

func (h *routingHarness) assignees(cardID string) []string {
	h.t.Helper()
	var assignments []model.CardAssignment
	h.must(200, asService, "GET", "/cards/"+cardID+"/assignments", nil, "", &assignments)
	people := []string{}
	for _, assignment := range assignments {
		people = append(people, assignment.PrincipalID)
	}
	return people
}

func (h *routingHarness) evaluate(boardID, cardID, key string) model.RoutingDecisionResult {
	h.t.Helper()
	recorder := h.send(asPrincipal(boardAdministrator), "POST", "/cards/"+cardID+"/routing/evaluate", model.EvaluateCardRoutingRequest{BoardID: boardID, IdempotencyKey: key}, "")
	if recorder.Code != 200 && recorder.Code != 201 {
		h.t.Fatalf("evaluate %s: %d %s", cardID, recorder.Code, recorder.Body.String())
	}
	var result model.RoutingDecisionResult
	if err := json.Unmarshal(recorder.Body.Bytes(), &result); err != nil {
		h.t.Fatal(err)
	}
	return result
}

func truth(value bool) *bool { return &value }

func dutyStage(strategy model.RoutingStrategy) model.RoutingStage {
	return model.RoutingStage{
		Name: "on duty", Candidates: model.RoutingCandidates{Source: model.RoutingSourceDutyClaims},
		RequireDuty: truth(true), RequireAvailable: truth(false), Strategy: strategy,
	}
}

func groupStage(name, groupID string, requireDuty, requireAvailable bool, strategy model.RoutingStrategy) model.RoutingStage {
	return model.RoutingStage{
		Name: name, Candidates: model.RoutingCandidates{Source: model.RoutingSourceGroup, PrincipalID: groupID},
		RequireDuty: truth(requireDuty), RequireAvailable: truth(requireAvailable), Strategy: strategy,
	}
}

func candidateOf(t *testing.T, stage model.RoutingStageEvaluation, principalID string) model.RoutingCandidate {
	t.Helper()
	for _, candidate := range stage.Candidates {
		if candidate.PrincipalID == principalID {
			return candidate
		}
	}
	t.Fatalf("stage %q did not look at %s: %+v", stage.Name, principalID, stage.Candidates)
	return model.RoutingCandidate{}
}

// ============================ The switch and opting in ============================

// With the server's switch off nothing about duty or routing answers, and a
// board whose policy was active keeps its old arrival rule.
func TestSupportRoutingAnswersNothingWhileTheServerSwitchIsOff(t *testing.T) {
	h := newRoutingHarness(t)
	boardID, columnID := h.board("Support")
	h.setDuty(boardID, true, 60)
	h.claim(boardID, ann)
	h.activate(boardID, model.RoutingPolicyDefinition{Stages: []model.RoutingStage{dutyStage(model.RoutingStrategyRoundRobin)}, WhenNoCandidate: model.RoutingWhenNoCandidateHold})
	defaultPrincipal := ben
	h.must(200, asService, "PATCH", "/boards/"+boardID, model.UpdateBoardRequest{DefaultPrincipalID: &defaultPrincipal}, "", nil)

	routedCardID := h.card(boardID, columnID, "arrives while on")
	routedDecision := h.newestDecision(boardID, routedCardID)

	h.enabled = false
	for _, request := range []struct{ method, path string }{
		{"GET", "/boards/" + boardID + "/duty"},
		{"POST", "/boards/" + boardID + "/duty/claims"},
		{"GET", "/boards/" + boardID + "/routing/decisions"},
		{"POST", "/boards/" + boardID + "/routing/holds/reevaluate"},
		{"GET", "/routing-decisions/" + routedDecision.ID},
	} {
		recorder := h.send(asPrincipal(boardAdministrator), request.method, request.path, nil, "")
		if recorder.Code != 503 || codeOf(recorder) != "support_routing_off" {
			t.Errorf("%s %s with the switch off: want 503 support_routing_off, got %d %s", request.method, request.path, recorder.Code, recorder.Body.String())
		}
	}
	var routing model.BoardRouting
	h.must(200, asPrincipal(boardAdministrator), "GET", "/boards/"+boardID+"/routing", nil, "", &routing)
	if routing.Enabled || routing.Routes || routing.Policy == nil || routing.Policy.ActiveRevision == nil {
		t.Fatalf("the board's routing must read as stored but not routing, got %+v", routing)
	}
	cardID := h.card(boardID, columnID, "arrives while off")
	if got := h.assignees(cardID); !slices.Equal(got, []string{ben}) {
		t.Fatalf("with the switch off the card must get the board's default assignee, got %v", got)
	}
	h.enabled = true
	if decisions := h.decisions(boardID, cardID); len(decisions) != 0 {
		t.Fatalf("no routing decision may exist for a card that arrived with the switch off, got %+v", decisions)
	}
}

// A board that never activates a policy behaves exactly as before, with the
// switch on: a draft revision changes nothing.
func TestABoardThatNeverOptsInKeepsItsArrivalRule(t *testing.T) {
	h := newRoutingHarness(t)
	boardID, columnID := h.board("Support")
	defaultPrincipal := ben
	h.must(200, asService, "PATCH", "/boards/"+boardID, model.UpdateBoardRequest{DefaultPrincipalID: &defaultPrincipal}, "", nil)
	h.must(201, asPrincipal(boardAdministrator), "POST", "/boards/"+boardID+"/routing/revisions", model.CreateRoutingPolicyRevisionRequest{Definition: model.RoutingPolicyDefinition{
		Stages: []model.RoutingStage{dutyStage(model.RoutingStrategyRoundRobin)}, WhenNoCandidate: model.RoutingWhenNoCandidateHold,
	}}, "", nil)

	cardID := h.card(boardID, columnID, "plain arrival")
	if got := h.assignees(cardID); !slices.Equal(got, []string{ben}) {
		t.Fatalf("a board with no active policy must assign its default, got %v", got)
	}
	assigned := eventsOfKind(t, h.handler, cardID, model.EventAssigned)
	if len(assigned) != 1 || !strings.Contains(string(assigned[0].Detail), `"source":"board_default"`) {
		t.Fatalf("the assigned event must be the arrival rule's own, got %+v", assigned)
	}
	if decisions := h.decisions(boardID, cardID); len(decisions) != 0 {
		t.Fatalf("a board with no active policy must record no routing decision, got %+v", decisions)
	}
	var holds []model.RoutingHold
	h.must(200, asPrincipal(boardAdministrator), "GET", "/boards/"+boardID+"/routing/holds?state=all", nil, "", &holds)
	if len(holds) != 0 {
		t.Fatalf("no hold may exist, got %+v", holds)
	}
}

// ============================ Duty ============================

// Duty is a person's own claim. The internal service, a session's agent, a
// service principal and someone who cannot edit the board are each refused,
// and so is everyone while the board's duty is off.
func TestOnlyAPersonWhoWorksTheBoardGoesOnDuty(t *testing.T) {
	h := newRoutingHarness(t)
	boardID, _ := h.board("Support")
	path := "/boards/" + boardID + "/duty/claims"

	if recorder := h.send(asPrincipal(ann), "POST", path, nil, ""); recorder.Code != 409 || codeOf(recorder) != "duty_not_enabled" {
		t.Fatalf("a claim on a board whose duty is off: want 409 duty_not_enabled, got %d %s", recorder.Code, recorder.Body.String())
	}
	h.setDuty(boardID, true, 60)

	if recorder := h.send(asService, "POST", path, nil, ""); recorder.Code != 403 || codeOf(recorder) != "person_required" {
		t.Fatalf("the internal service going on duty: want 403 person_required, got %d %s", recorder.Code, recorder.Body.String())
	}
	agent := map[string]string{testPrincipalIDHeader: ann, testSessionAgentHeader: "br_1"}
	if recorder := h.send(agent, "POST", path, nil, ""); recorder.Code != 403 || codeOf(recorder) != "person_required" {
		t.Fatalf("a session's agent going on duty for its person: want 403 person_required, got %d %s", recorder.Code, recorder.Body.String())
	}
	h.grants.give(servicePrincipal, grantstore.RelationCanEdit, boardID)
	if recorder := h.send(asPrincipal(servicePrincipal), "POST", path, nil, ""); recorder.Code != 403 || codeOf(recorder) != "person_required" {
		t.Fatalf("a service principal going on duty: want 403 person_required, got %d %s", recorder.Code, recorder.Body.String())
	}
	if recorder := h.send(asPrincipal(viewer), "POST", path, nil, ""); recorder.Code != 403 {
		t.Fatalf("someone who can only view the board going on duty: want 403, got %d %s", recorder.Code, recorder.Body.String())
	}

	first := h.claim(boardID, ann)
	if first.State != model.DutyClaimOnDuty || first.ExpiresAt == nil || !first.ExpiresAt.Equal(h.now.Add(60*time.Second)) {
		t.Fatalf("claim = %+v, want on duty until the heartbeat time runs out", first)
	}
	h.advance(20 * time.Second)
	var again model.DutyClaimView
	h.must(200, asPrincipal(ann), "POST", path, nil, "", &again)
	if again.ID != first.ID || !again.LastHeartbeatAt.Equal(h.now) {
		t.Fatalf("claiming while on duty must answer the same claim, refreshed, got %+v", again)
	}

	// Another person cannot beat for her, and an administrator can end it.
	if recorder := h.send(asPrincipal(ben), "POST", "/duty-claims/"+first.ID+"/heartbeat", nil, ""); recorder.Code != 403 {
		t.Fatalf("someone else's heartbeat: want 403, got %d %s", recorder.Code, recorder.Body.String())
	}
	if recorder := h.send(asPrincipal(ben), "POST", "/duty-claims/"+first.ID+"/release", nil, ""); recorder.Code != 403 {
		t.Fatalf("a colleague releasing the claim: want 403, got %d %s", recorder.Code, recorder.Body.String())
	}
	var released model.DutyClaimView
	h.must(200, asPrincipal(boardAdministrator), "POST", "/duty-claims/"+first.ID+"/release", nil, "", &released)
	if released.State != model.DutyClaimEnded || released.EndReason != model.DutyClaimEndReleased || released.EndedBy != boardAdministrator {
		t.Fatalf("released claim = %+v", released)
	}
	if recorder := h.send(asPrincipal(ann), "POST", "/duty-claims/"+first.ID+"/heartbeat", nil, ""); recorder.Code != 409 || codeOf(recorder) != "duty_claim_ended" {
		t.Fatalf("a heartbeat on a released claim: want 409 duty_claim_ended, got %d %s", recorder.Code, recorder.Body.String())
	}
}

// Whether a claim counts is worked out when it is read, from the heartbeat
// time in force then. Nothing sweeps: the stored claim is untouched while its
// state goes from on duty to expired and, when the time is lengthened, back.
func TestDutyExpiresByTheHeartbeatTimeInForceWithNoSweeper(t *testing.T) {
	h := newRoutingHarness(t)
	boardID, columnID := h.board("Support")
	h.setDuty(boardID, true, 60)
	claim := h.claim(boardID, ann)
	h.activate(boardID, model.RoutingPolicyDefinition{Stages: []model.RoutingStage{dutyStage(model.RoutingStrategyRoundRobin)}, WhenNoCandidate: model.RoutingWhenNoCandidateLeaveUnassigned})

	h.advance(30 * time.Second)
	if state := h.duty(boardID)[ann].State; state != model.DutyClaimOnDuty {
		t.Fatalf("30 s into a 60 s heartbeat time: want on_duty, got %s", state)
	}
	h.advance(31 * time.Second)
	expired := h.duty(boardID)[ann]
	if expired.State != model.DutyClaimExpired || expired.NotOnDutyReason != model.RoutingExcludedDutyExpired || expired.EndedAt != nil {
		t.Fatalf("61 s after the last heartbeat: want expired and not ended, got %+v", expired)
	}
	// Routing reads the same derivation: an expired claim is nobody on duty.
	cardID := h.card(boardID, columnID, "arrives after expiry")
	decision := h.newestDecision(boardID, cardID)
	if decision.Outcome != model.RoutingOutcomeLeftUnassigned || candidateOf(t, decision.Evaluation.Stages[0], ann).ExcludedReason != model.RoutingExcludedDutyExpired {
		t.Fatalf("decision = %+v, want left_unassigned with ann excluded as duty_expired", decision)
	}
	if got := h.assignees(cardID); len(got) != 0 {
		t.Fatalf("nobody may be assigned from an expired claim, got %v", got)
	}

	// A longer heartbeat time makes the same stored claim count again.
	h.setDuty(boardID, true, 600)
	if state := h.duty(boardID)[ann].State; state != model.DutyClaimOnDuty {
		t.Fatalf("under a 600 s heartbeat time the claim must count again, got %s", state)
	}
	// A shorter one expires it at once, and the heartbeat that finds it so
	// ends it and tells the client.
	h.setDuty(boardID, true, 30)
	if state := h.duty(boardID)[ann].State; state != model.DutyClaimExpired {
		t.Fatalf("under a 30 s heartbeat time the claim must be expired, got %s", state)
	}
	recorder := h.send(asPrincipal(ann), "POST", "/duty-claims/"+claim.ID+"/heartbeat", nil, "")
	if recorder.Code != 409 || codeOf(recorder) != "duty_claim_ended" || !strings.Contains(recorder.Body.String(), `"end_reason":"expired"`) {
		t.Fatalf("a heartbeat past the heartbeat time: want 409 duty_claim_ended (expired), got %d %s", recorder.Code, recorder.Body.String())
	}
	fresh := h.claim(boardID, ann)
	if fresh.ID == claim.ID {
		t.Fatal("going on duty after expiry must make a new claim")
	}
	h.advance(10 * time.Second)
	var beaten model.DutyClaimView
	h.must(200, asPrincipal(ann), "POST", "/duty-claims/"+fresh.ID+"/heartbeat", nil, "", &beaten)
	if beaten.State != model.DutyClaimOnDuty || !beaten.LastHeartbeatAt.Equal(h.now) {
		t.Fatalf("a heartbeat within the heartbeat time must refresh the claim, got %+v", beaten)
	}

	// Settings are written only on the revision that was read.
	if recorder := h.send(asPrincipal(boardAdministrator), "PUT", "/boards/"+boardID+"/duty/settings", map[string]any{"enabled": true, "heartbeat_ttl_seconds": 60}, `"duty-settings-1"`); recorder.Code != 412 {
		t.Fatalf("settings on an old revision: want 412, got %d %s", recorder.Code, recorder.Body.String())
	}
	if recorder := h.send(asPrincipal(boardAdministrator), "PUT", "/boards/"+boardID+"/duty/settings", map[string]any{"enabled": true, "heartbeat_ttl_seconds": 60}, ""); recorder.Code != 428 {
		t.Fatalf("settings with no If-Match: want 428, got %d %s", recorder.Code, recorder.Body.String())
	}
	if recorder := h.send(asPrincipal(boardAdministrator), "PUT", "/boards/"+boardID+"/duty/settings", map[string]any{"enabled": true}, `"duty-settings-4"`); recorder.Code != 400 {
		t.Fatalf("settings with no heartbeat time: want 400, got %d %s", recorder.Code, recorder.Body.String())
	}
}

// A person whose grant was revoked, or whom principal-store disabled, is not
// on duty from the next read on, though their claim row is still open.
func TestRevokedAndDisabledPeopleAreNotOnDuty(t *testing.T) {
	h := newRoutingHarness(t)
	boardID, columnID := h.board("Support")
	h.setDuty(boardID, true, 3600)
	annClaim := h.claim(boardID, ann)
	h.claim(boardID, ben)
	h.activate(boardID, model.RoutingPolicyDefinition{Stages: []model.RoutingStage{dutyStage(model.RoutingStrategyRoundRobin)}, WhenNoCandidate: model.RoutingWhenNoCandidateLeaveUnassigned})

	h.grants.give(ann, grantstore.RelationCanView, boardID)
	h.directory.change(func(d *routingDirectory) {
		disabled := d.principals[ben]
		disabled.DisabledAt = 1_757_000_000
		d.principals[ben] = disabled
	})
	duty := h.duty(boardID)
	if duty[ann].State != model.DutyClaimIneligible || duty[ann].NotOnDutyReason != model.RoutingExcludedNoBoardAccess {
		t.Fatalf("ann without can_edit: want ineligible no_board_access, got %+v", duty[ann])
	}
	if duty[ben].State != model.DutyClaimIneligible || duty[ben].NotOnDutyReason != model.RoutingExcludedPrincipalDisabled {
		t.Fatalf("ben disabled: want ineligible principal_disabled, got %+v", duty[ben])
	}

	cardID := h.card(boardID, columnID, "nobody eligible")
	decision := h.newestDecision(boardID, cardID)
	stage := decision.Evaluation.Stages[0]
	if decision.Outcome != model.RoutingOutcomeLeftUnassigned ||
		candidateOf(t, stage, ann).ExcludedReason != model.RoutingExcludedNoBoardAccess ||
		candidateOf(t, stage, ben).ExcludedReason != model.RoutingExcludedPrincipalDisabled {
		t.Fatalf("decision = %+v, want both claimants excluded with their own reasons", decision)
	}
	if got := h.assignees(cardID); len(got) != 0 {
		t.Fatalf("a revoked or disabled person must not be assigned, got %v", got)
	}

	// Her next heartbeat ends the claim as revoked.
	recorder := h.send(asPrincipal(ann), "POST", "/duty-claims/"+annClaim.ID+"/heartbeat", nil, "")
	if recorder.Code != 409 || !strings.Contains(recorder.Body.String(), `"end_reason":"revoked"`) {
		t.Fatalf("a heartbeat without can_edit: want 409 with end_reason revoked, got %d %s", recorder.Code, recorder.Body.String())
	}
	// With her grant back she is still off duty until she claims again.
	h.grants.give(ann, grantstore.RelationCanEdit, boardID)
	if _, stillThere := h.duty(boardID)[ann]; stillThere {
		t.Fatal("an ended claim must not come back with the grant")
	}
}

// ============================ Staged routing ============================

// Stages run in order and the first that keeps anyone chooses. The decision
// keeps every candidate each stage looked at, why each was dropped, the
// figures the choice was made on and the assignment it wrote.
func TestStagesRunInOrderAndTheDecisionExplainsItself(t *testing.T) {
	h := newRoutingHarness(t)
	boardID, columnID := h.board("Support")
	h.setDuty(boardID, true, 3600)
	h.directory.change(func(d *routingDirectory) {
		d.members[supportGroup] = []string{ann, ben, viewer}
		d.availability[ben] = principalstore.Availability{Reason: principalstore.AvailabilityReasonOffHours}
	})
	revision := h.activate(boardID, model.RoutingPolicyDefinition{
		Stages: []model.RoutingStage{
			dutyStage(model.RoutingStrategyRoundRobin),
			groupStage("support in hours", supportGroup, false, true, model.RoutingStrategyLeastOpenCards),
		},
		WhenNoCandidate: model.RoutingWhenNoCandidateHold,
	})

	cardID := h.card(boardID, columnID, "first ticket", "billing")
	decision := h.newestDecision(boardID, cardID)
	if decision.Outcome != model.RoutingOutcomeAssigned || decision.ChosenPrincipalID != ann || decision.TriggerKind != model.RoutingTriggerCardArrival ||
		decision.PolicyRevisionID != revision.ID || decision.PolicyRevision != 1 || decision.CardEventID == "" || decision.TriggerRef != decision.CardEventID {
		t.Fatalf("decision = %+v, want ann assigned on arrival under revision 1", decision)
	}
	evaluation := decision.Evaluation
	if len(evaluation.Stages) != 2 || len(evaluation.Stages[0].Candidates) != 0 || evaluation.ChosenStageName != "support in hours" {
		t.Fatalf("evaluation = %+v, want the duty stage empty and the group stage choosing", evaluation)
	}
	if !slices.Equal(evaluation.CardTags, []string{"billing"}) || evaluation.Authority == nil || !evaluation.Authority.Holds || evaluation.Authority.PrincipalID != boardAdministrator {
		t.Fatalf("the evaluation must keep the card's tags and whose authority it ran under, got %+v", evaluation)
	}
	group := evaluation.Stages[1]
	chosen := candidateOf(t, group, ann)
	if chosen.Rank != 1 || chosen.ExcludedReason != "" || chosen.OpenCards == nil || *chosen.OpenCards != 0 {
		t.Fatalf("ann = %+v, want kept, rank 1, with her open cards", chosen)
	}
	if candidateOf(t, group, ben).ExcludedReason != model.RoutingExcludedOffHours || candidateOf(t, group, viewer).ExcludedReason != model.RoutingExcludedNoBoardAccess {
		t.Fatalf("group stage = %+v, want ben off_hours and the viewer no_board_access", group.Candidates)
	}
	var effect model.CardAssignment
	if err := json.Unmarshal(decision.Effect, &effect); err != nil || effect.PrincipalID != ann || effect.AssignedBy != decision.ID {
		t.Fatalf("effect = %s, want the assignment row, assigned by the decision", decision.Effect)
	}
	assigned := eventsOfKind(t, h.handler, cardID, model.EventAssigned)
	var detail model.RoutingEventDetail
	if len(assigned) != 1 || json.Unmarshal(assigned[0].Detail, &detail) != nil || detail.Source != model.RoutingEventSource || detail.RoutingDecisionID != decision.ID || detail.PrincipalID != ann {
		t.Fatalf("the assigned event must name routing and the decision, got %+v", assigned)
	}
	var one model.RoutingDecision
	h.must(200, asPrincipal(ann), "GET", "/routing-decisions/"+decision.ID, nil, "", &one)
	if one.ID != decision.ID {
		t.Fatalf("GET /routing-decisions/%s answered %+v", decision.ID, one)
	}

	// Someone on duty is found by the first stage, before the group.
	h.claim(boardID, cat)
	second := h.card(boardID, columnID, "second ticket")
	if got := h.newestDecision(boardID, second); got.ChosenPrincipalID != cat || got.Evaluation.ChosenStageName != "on duty" || len(got.Evaluation.Stages) != 1 {
		t.Fatalf("decision = %+v, want cat from the duty stage and the group stage not run", got)
	}

	// A stage limited to a tag is skipped for a card that lacks it.
	h.activate(boardID, model.RoutingPolicyDefinition{
		Stages: []model.RoutingStage{
			{Name: "billing only", Candidates: model.RoutingCandidates{Source: model.RoutingSourcePrincipal, PrincipalID: ben}, RequireDuty: truth(false), RequireAvailable: truth(false), Strategy: model.RoutingStrategyRoundRobin, RequireTags: []string{"billing"}},
			{Name: "anyone else", Candidates: model.RoutingCandidates{Source: model.RoutingSourcePrincipal, PrincipalID: ann}, RequireDuty: truth(false), RequireAvailable: truth(false), Strategy: model.RoutingStrategyRoundRobin},
		},
		WhenNoCandidate: model.RoutingWhenNoCandidateHold,
	})
	untagged := h.card(boardID, columnID, "no tag")
	if got := h.newestDecision(boardID, untagged); got.ChosenPrincipalID != ann || got.Evaluation.Stages[0].SkippedReason != model.RoutingStageSkipTagsNotMatched {
		t.Fatalf("decision = %+v, want the billing stage skipped and ann chosen", got)
	}
	tagged := h.card(boardID, columnID, "tagged", "billing")
	if got := h.newestDecision(boardID, tagged); got.ChosenPrincipalID != ben {
		t.Fatalf("decision = %+v, want ben from the billing stage", got)
	}
}

// Rotation and weights give the same sequence every time, and asking again
// with the same key answers the first decision and assigns nobody twice.
func TestRotationAndWeightsChooseInAFixedOrderAndReplay(t *testing.T) {
	h := newRoutingHarness(t)
	boardID, columnID := h.board("Support")
	cards := []string{}
	for index := 0; index < 10; index++ {
		cards = append(cards, h.card(boardID, columnID, "ticket "+itoa(index)))
	}
	h.setDuty(boardID, true, 86400)
	h.claim(boardID, ann)
	h.claim(boardID, ben)
	h.activate(boardID, model.RoutingPolicyDefinition{Stages: []model.RoutingStage{dutyStage(model.RoutingStrategyRoundRobin)}, WhenNoCandidate: model.RoutingWhenNoCandidateHold})

	rotation := []string{}
	for index, cardID := range cards[:4] {
		h.advance(time.Second)
		result := h.evaluate(boardID, cardID, "rotation-"+itoa(index))
		if result.Replayed || result.Decision.Outcome != model.RoutingOutcomeAssigned {
			t.Fatalf("card %d: %+v", index, result.Decision)
		}
		rotation = append(rotation, result.Decision.ChosenPrincipalID)
	}
	if !slices.Equal(rotation, []string{ann, ben, ann, ben}) {
		t.Fatalf("round robin = %v, want ann, ben, ann, ben", rotation)
	}
	replay := h.evaluate(boardID, cards[0], "rotation-0")
	if !replay.Replayed || replay.Decision.ChosenPrincipalID != ann {
		t.Fatalf("the same key must answer the first decision, got %+v", replay)
	}
	if got := h.assignees(cards[0]); !slices.Equal(got, []string{ann}) {
		t.Fatalf("a replay must assign nobody a second time, got %v", got)
	}
	// A new key for a card someone is on does nothing either.
	if again := h.evaluate(boardID, cards[0], "rotation-0-again"); again.Decision.Outcome != model.RoutingOutcomeAlreadyAssigned {
		t.Fatalf("routing a card someone is on = %+v, want already_assigned", again.Decision)
	}

	// Weights 2 to 1: of six cards ann takes four and ben two, and cat, who
	// is in the group but carries no weight, takes none.
	h.directory.change(func(d *routingDirectory) { d.members[supportGroup] = []string{ann, ben, cat} })
	weighted := groupStage("weighted", supportGroup, false, false, model.RoutingStrategyWeighted)
	weighted.Weights = map[string]int64{ann: 2, ben: 1}
	h.activate(boardID, model.RoutingPolicyDefinition{Stages: []model.RoutingStage{weighted}, WhenNoCandidate: model.RoutingWhenNoCandidateHold})
	sequence := []string{}
	for index, cardID := range cards[4:10] {
		h.advance(time.Second)
		result := h.evaluate(boardID, cardID, "weighted-"+itoa(index))
		sequence = append(sequence, result.Decision.ChosenPrincipalID)
		if index == 0 && candidateOf(t, result.Decision.Evaluation.Stages[0], cat).ExcludedReason != model.RoutingExcludedNotWeighted {
			t.Fatalf("cat carries no weight and must be excluded as not_weighted, got %+v", result.Decision.Evaluation.Stages[0])
		}
	}
	if !slices.Equal(sequence, []string{ann, ben, ann, ben, ann, ann}) {
		t.Fatalf("weighted 2:1 = %v, want ann, ben, ann, ben, ann, ann", sequence)
	}
	last := h.newestDecision(boardID, cards[9])
	figures := candidateOf(t, last.Evaluation.Stages[0], ann)
	if figures.Weight == nil || *figures.Weight != 2 || figures.RoutedCount == nil || *figures.RoutedCount != 3 {
		t.Fatalf("the decision must keep the weight and count it chose on, got %+v", figures)
	}
}

// ============================ Holds ============================

// A card no stage can place is held or left alone, as the revision says, and
// a held card is looked at again when someone goes on duty and when a
// revision is activated. Each look is a new decision.
func TestACardNobodyCanTakeIsHeldAndWokenByDutyAndByActivation(t *testing.T) {
	h := newRoutingHarness(t)
	boardID, columnID := h.board("Support")
	h.setDuty(boardID, true, 3600)
	h.activate(boardID, model.RoutingPolicyDefinition{Stages: []model.RoutingStage{dutyStage(model.RoutingStrategyRoundRobin)}, WhenNoCandidate: model.RoutingWhenNoCandidateHold})

	first := h.card(boardID, columnID, "first held")
	second := h.card(boardID, columnID, "second held")
	opened := h.newestDecision(boardID, first)
	if opened.Outcome != model.RoutingOutcomeHeld || opened.HoldID == "" {
		t.Fatalf("decision = %+v, want held with a hold", opened)
	}
	var routing model.CardRouting
	h.must(200, asPrincipal(ann), "GET", "/cards/"+first+"/routing?board_id="+boardID, nil, "", &routing)
	if routing.OpenHold == nil || routing.OpenHold.ID != opened.HoldID || routing.OpenHold.OpenedByDecisionID != opened.ID {
		t.Fatalf("card routing = %+v, want the open hold", routing)
	}
	if held := eventsOfKind(t, h.handler, first, model.EventRoutingHeld); len(held) != 1 {
		t.Fatalf("a hold must be on the card's timeline once, got %+v", held)
	}
	if got := h.assignees(first); len(got) != 0 {
		t.Fatalf("a held card has nobody on it, got %v", got)
	}
	if recorder := h.send(asService, "POST", "/cards/"+first+"/events", model.CreateCardEventRequest{BoardID: boardID, Kind: model.EventRoutingHeld, ClockState: model.ClockRunning}, ""); recorder.Code != 400 || !strings.Contains(recorder.Body.String(), "written by routing") {
		t.Fatalf("a routing_held event written by hand: want 400, got %d %s", recorder.Code, recorder.Body.String())
	}

	// Someone goes on duty: both waiting cards are looked at again.
	h.advance(time.Minute)
	claim := h.claim(boardID, ann)
	for _, cardID := range []string{first, second} {
		woken := h.newestDecision(boardID, cardID)
		if woken.Outcome != model.RoutingOutcomeAssigned || woken.ChosenPrincipalID != ann || woken.TriggerKind != model.RoutingTriggerHoldReevaluation ||
			woken.TriggerRef != woken.HoldID+":"+claim.ID {
			t.Fatalf("after the claim, decision = %+v, want ann assigned by a reevaluation woken by %s", woken, claim.ID)
		}
	}
	decisions := h.decisions(boardID, first)
	if len(decisions) != 2 || decisions[1].ID != opened.ID || decisions[1].Outcome != model.RoutingOutcomeHeld || decisions[0].ReevaluatesDecisionID != opened.ID {
		t.Fatalf("the hold's history must be two decisions, the first unchanged, got %+v", decisions)
	}
	var holds []model.RoutingHold
	h.must(200, asPrincipal(boardAdministrator), "GET", "/boards/"+boardID+"/routing/holds?state=all", nil, "", &holds)
	if len(holds) != 2 || holds[0].CloseReason != model.RoutingHoldClosedAssigned || holds[1].CloseReason != model.RoutingHoldClosedAssigned {
		t.Fatalf("holds = %+v, want both closed as assigned", holds)
	}

	// A revision that leaves unplaced cards alone closes a hold it wakes.
	h.must(200, asPrincipal(ann), "POST", "/duty-claims/"+claim.ID+"/release", nil, "", nil)
	third := h.card(boardID, columnID, "third held")
	if got := h.newestDecision(boardID, third); got.Outcome != model.RoutingOutcomeHeld {
		t.Fatalf("decision = %+v, want held", got)
	}
	revision := h.activate(boardID, model.RoutingPolicyDefinition{Stages: []model.RoutingStage{dutyStage(model.RoutingStrategyRoundRobin)}, WhenNoCandidate: model.RoutingWhenNoCandidateLeaveUnassigned})
	left := h.newestDecision(boardID, third)
	if left.Outcome != model.RoutingOutcomeLeftUnassigned || left.TriggerRef != left.HoldID+":"+revision.ID || left.PolicyRevisionID != revision.ID {
		t.Fatalf("after activation, decision = %+v, want left_unassigned by a reevaluation woken by %s", left, revision.ID)
	}
	h.must(200, asPrincipal(boardAdministrator), "GET", "/boards/"+boardID+"/routing/holds", nil, "", &holds)
	if len(holds) != 0 {
		t.Fatalf("no hold may stay open under a revision that leaves cards unassigned, got %+v", holds)
	}
	if closed := eventsOfKind(t, h.handler, third, model.EventRoutingHoldClosed); len(closed) != 1 {
		t.Fatalf("the closed hold must be on the timeline, got %+v", closed)
	}
	fourth := h.card(boardID, columnID, "left alone")
	if got := h.newestDecision(boardID, fourth); got.Outcome != model.RoutingOutcomeLeftUnassigned || got.HoldID != "" {
		t.Fatalf("decision = %+v, want left_unassigned with no hold", got)
	}
}

// A person's assignment during a hold closes the hold. When someone later
// goes on duty the card is not looked at and the person's choice stands.
func TestAPersonsAssignmentDuringAHoldIsNeverOverridden(t *testing.T) {
	h := newRoutingHarness(t)
	boardID, columnID := h.board("Support")
	h.setDuty(boardID, true, 3600)
	h.activate(boardID, model.RoutingPolicyDefinition{Stages: []model.RoutingStage{dutyStage(model.RoutingStrategyRoundRobin)}, WhenNoCandidate: model.RoutingWhenNoCandidateHold})
	cardID := h.card(boardID, columnID, "held, then taken by hand")
	holdID := h.newestDecision(boardID, cardID).HoldID

	h.must(201, asPrincipal(boardAdministrator), "PUT", "/cards/"+cardID+"/assignments/"+ben, nil, "", nil)
	var holds []model.RoutingHold
	h.must(200, asPrincipal(boardAdministrator), "GET", "/boards/"+boardID+"/routing/holds?state=all", nil, "", &holds)
	if len(holds) != 1 || holds[0].ID != holdID || holds[0].CloseReason != model.RoutingHoldClosedAssignedOutsideRouting || holds[0].ClosedBy != boardAdministrator {
		t.Fatalf("holds = %+v, want the hold closed by the person's assignment", holds)
	}

	h.claim(boardID, ann)
	var reevaluation model.RoutingHoldsReevaluation
	h.must(200, asPrincipal(boardAdministrator), "POST", "/boards/"+boardID+"/routing/holds/reevaluate", model.ReevaluateRoutingHoldsRequest{IdempotencyKey: "by-hand"}, "", &reevaluation)
	if len(reevaluation.Decisions) != 0 {
		t.Fatalf("a closed hold must not be looked at again, got %+v", reevaluation.Decisions)
	}
	if got := h.assignees(cardID); !slices.Equal(got, []string{ben}) {
		t.Fatalf("the person's assignment must stand alone, got %v", got)
	}
	if decisions := h.decisions(boardID, cardID); len(decisions) != 1 {
		t.Fatalf("the card must have only the decision that held it, got %+v", decisions)
	}
}

// Looking at the open holds again with the same key decides each hold once.
// An administrator can also cancel a hold, which a later waking leaves alone.
func TestAskingForHoldsToBeLookedAtAgainIsDecidedOncePerKey(t *testing.T) {
	h := newRoutingHarness(t)
	boardID, columnID := h.board("Support")
	h.setDuty(boardID, true, 3600)
	h.activate(boardID, model.RoutingPolicyDefinition{Stages: []model.RoutingStage{dutyStage(model.RoutingStrategyRoundRobin)}, WhenNoCandidate: model.RoutingWhenNoCandidateHold})
	kept := h.card(boardID, columnID, "kept waiting")
	cancelled := h.card(boardID, columnID, "cancelled")
	cancelledHoldID := h.newestDecision(boardID, cancelled).HoldID

	var hold model.RoutingHold
	h.must(200, asPrincipal(boardAdministrator), "POST", "/boards/"+boardID+"/routing/holds/"+cancelledHoldID+"/cancel", model.CloseRoutingHoldRequest{Note: "handled by phone"}, "", &hold)
	if hold.CloseReason != model.RoutingHoldClosedCancelled || hold.ClosedBy != boardAdministrator {
		t.Fatalf("cancelled hold = %+v", hold)
	}

	var first, second model.RoutingHoldsReevaluation
	body := model.ReevaluateRoutingHoldsRequest{IdempotencyKey: "monday-sweep"}
	h.must(200, asPrincipal(boardAdministrator), "POST", "/boards/"+boardID+"/routing/holds/reevaluate", body, "", &first)
	h.must(200, asPrincipal(boardAdministrator), "POST", "/boards/"+boardID+"/routing/holds/reevaluate", body, "", &second)
	if len(first.Decisions) != 1 || first.Decisions[0].Replayed || first.Decisions[0].Decision.CardID != kept || first.Decisions[0].Decision.Outcome != model.RoutingOutcomeHeld {
		t.Fatalf("first look = %+v, want one new held decision for the card still waiting", first)
	}
	if len(second.Decisions) != 1 || !second.Decisions[0].Replayed || second.Decisions[0].Decision.ID != first.Decisions[0].Decision.ID {
		t.Fatalf("the same key must answer the first look's decision, got %+v", second)
	}
	if decisions := h.decisions(boardID, kept); len(decisions) != 2 {
		t.Fatalf("the kept card must have two decisions, got %d", len(decisions))
	}
	if decisions := h.decisions(boardID, cancelled); len(decisions) != 1 {
		t.Fatalf("a cancelled hold must not be looked at again, got %+v", decisions)
	}
	if recorder := h.send(asPrincipal(boardAdministrator), "POST", "/boards/"+boardID+"/routing/holds/reevaluate", map[string]string{}, ""); recorder.Code != 400 {
		t.Fatalf("a look with no idempotency key: want 400, got %d %s", recorder.Code, recorder.Body.String())
	}
}

// ============================ Never widening ============================

// When an owner a stage needs cannot answer, nothing is done and no later
// stage is tried in its place. A stage that requires duty on a board whose
// duty is off keeps nobody; it never keeps everybody.
func TestAnOwnerThatCannotAnswerStopsRoutingAndNothingIsWidened(t *testing.T) {
	h := newRoutingHarness(t)
	boardID, columnID := h.board("Support")
	h.directory.change(func(d *routingDirectory) {
		d.members[supportGroup] = []string{ann}
		d.members[secondLineGroup] = []string{cat}
	})
	h.activate(boardID, model.RoutingPolicyDefinition{
		Stages: []model.RoutingStage{
			groupStage("first line", supportGroup, false, true, model.RoutingStrategyRoundRobin),
			groupStage("second line", secondLineGroup, false, false, model.RoutingStrategyRoundRobin),
		},
		WhenNoCandidate: model.RoutingWhenNoCandidateHold,
	})

	h.directory.change(func(d *routingDirectory) { d.membersFail = errors.New("principal-store is down") })
	unlisted := h.card(boardID, columnID, "group cannot be listed")
	decision := h.newestDecision(boardID, unlisted)
	if decision.Outcome != model.RoutingOutcomeSourceUnavailable || decision.Evaluation.SourceUnavailable == nil || decision.Evaluation.SourceUnavailable.StageName != "first line" ||
		!strings.Contains(decision.Evaluation.SourceUnavailable.Error, "principal-store is down") || len(decision.Evaluation.Stages) != 1 {
		t.Fatalf("decision = %+v, want source_unavailable at the first stage, with the owner's own error, and the second stage not run", decision)
	}
	if got := h.assignees(unlisted); len(got) != 0 {
		t.Fatalf("the second line must not be handed a card because the first could not be listed, got %v", got)
	}
	if decision.HoldID != "" {
		t.Fatalf("an unanswered question is not 'nobody': no hold may be opened, got %s", decision.HoldID)
	}

	h.directory.change(func(d *routingDirectory) {
		d.membersFail = nil
		d.availabilityFail = errors.New("availability timed out")
	})
	unknownHours := h.card(boardID, columnID, "hours cannot be read")
	if got := h.newestDecision(boardID, unknownHours); got.Outcome != model.RoutingOutcomeSourceUnavailable || len(h.assignees(unknownHours)) != 0 {
		t.Fatalf("decision = %+v, want source_unavailable and nobody assigned", got)
	}
	h.grants.mu.Lock()
	h.grants.fail = errors.New("grant-store is down")
	h.grants.mu.Unlock()
	h.directory.change(func(d *routingDirectory) { d.availabilityFail = nil })
	noGrants := h.card(boardID, columnID, "grants cannot be read")
	h.grants.mu.Lock()
	h.grants.fail = nil
	h.grants.mu.Unlock()
	if got := h.newestDecision(boardID, noGrants); got.Outcome != model.RoutingOutcomeSourceUnavailable || len(h.assignees(noGrants)) != 0 {
		t.Fatalf("decision = %+v, want source_unavailable and nobody assigned", got)
	}

	// Once the owners answer, asking again routes the card.
	if result := h.evaluate(boardID, unlisted, "retry-1"); result.Decision.Outcome != model.RoutingOutcomeAssigned || result.Decision.ChosenPrincipalID != ann {
		t.Fatalf("retry = %+v, want ann", result.Decision)
	}

	// A person with no declared hours is unknown, and unknown is not available.
	h.directory.change(func(d *routingDirectory) {
		d.availability[ann] = principalstore.Availability{Reason: principalstore.AvailabilityReasonNoSchedule}
	})
	noSchedule := h.card(boardID, columnID, "no schedule")
	got := h.newestDecision(boardID, noSchedule)
	if candidateOf(t, got.Evaluation.Stages[0], ann).ExcludedReason != model.RoutingExcludedNoSchedule || got.ChosenPrincipalID != cat {
		t.Fatalf("decision = %+v, want ann excluded as no_schedule and the second line's cat chosen", got)
	}

	// Duty required on a board whose duty is off: nobody, not everybody.
	h.activate(boardID, model.RoutingPolicyDefinition{
		Stages:          []model.RoutingStage{groupStage("first line on duty", supportGroup, true, false, model.RoutingStrategyRoundRobin)},
		WhenNoCandidate: model.RoutingWhenNoCandidateLeaveUnassigned,
	})
	dutyOff := h.card(boardID, columnID, "duty is off")
	got = h.newestDecision(boardID, dutyOff)
	if got.Outcome != model.RoutingOutcomeLeftUnassigned || candidateOf(t, got.Evaluation.Stages[0], ann).ExcludedReason != model.RoutingExcludedDutyNotEnabled || len(h.assignees(dutyOff)) != 0 {
		t.Fatalf("decision = %+v, want ann excluded as duty_not_enabled and nobody assigned", got)
	}
}

// Routing runs on the standing of whoever activated the revision. When they
// no longer administer the board, nothing is assigned.
func TestRoutingStopsWhenTheActivatorNoLongerAdministersTheBoard(t *testing.T) {
	h := newRoutingHarness(t)
	boardID, columnID := h.board("Support")
	h.activate(boardID, model.RoutingPolicyDefinition{
		Stages:          []model.RoutingStage{{Name: "ann", Candidates: model.RoutingCandidates{Source: model.RoutingSourcePrincipal, PrincipalID: ann}, RequireDuty: truth(false), RequireAvailable: truth(false), Strategy: model.RoutingStrategyRoundRobin}},
		WhenNoCandidate: model.RoutingWhenNoCandidateHold,
	})
	h.grants.give(boardAdministrator, grantstore.RelationCanEdit, boardID)
	cardID := h.card(boardID, columnID, "after the demotion")
	h.grants.give(boardAdministrator, grantstore.RelationCanAdminister, boardID)
	decision := h.newestDecision(boardID, cardID)
	if decision.Outcome != model.RoutingOutcomeRefusedAuthority || decision.Evaluation.Authority == nil || decision.Evaluation.Authority.Holds || len(decision.Evaluation.Stages) != 0 {
		t.Fatalf("decision = %+v, want refused_authority and no stage run", decision)
	}
	if got := h.assignees(cardID); len(got) != 0 {
		t.Fatalf("nothing may be assigned without the activator's standing, got %v", got)
	}
}

// ============================ Cards routing leaves alone ============================

// A card a person has parked is left alone and routed when they release it;
// a card in a column that stops the clock is finished and not routed.
func TestParkedAndFinishedCardsAreNotRouted(t *testing.T) {
	h := newRoutingHarness(t)
	boardID, columnID := h.board("Support")
	stopped := model.ClockStopped
	var done model.Column
	h.must(201, asService, "POST", "/boards/"+boardID+"/columns", model.CreateColumnRequest{Name: "Done", BudgetClockState: &stopped}, "", &done)
	parked := h.card(boardID, columnID, "parked")
	h.must(200, asService, "POST", "/cards/"+parked+"/hold", map[string]string{"reason": "waiting on the customer"}, "", nil)
	h.activate(boardID, model.RoutingPolicyDefinition{
		Stages:          []model.RoutingStage{{Name: "ann", Candidates: model.RoutingCandidates{Source: model.RoutingSourcePrincipal, PrincipalID: ann}, RequireDuty: truth(false), RequireAvailable: truth(false), Strategy: model.RoutingStrategyRoundRobin}},
		WhenNoCandidate: model.RoutingWhenNoCandidateHold,
	})

	if result := h.evaluate(boardID, parked, "while-parked"); result.Decision.Outcome != model.RoutingOutcomeCardNotRoutable || result.Decision.NotRoutableReason != model.RoutingCardOnHold {
		t.Fatalf("a parked card = %+v, want card_not_routable card_on_hold", result.Decision)
	}
	if got := h.assignees(parked); len(got) != 0 {
		t.Fatalf("a parked card must be left alone, got %v", got)
	}
	h.must(200, asService, "POST", "/cards/"+parked+"/unhold", nil, "", nil)
	released := h.newestDecision(boardID, parked)
	if released.Outcome != model.RoutingOutcomeAssigned || released.TriggerKind != model.RoutingTriggerCardUnheld || released.ChosenPrincipalID != ann {
		t.Fatalf("after release, decision = %+v, want ann assigned by card_unheld", released)
	}

	finished := h.card(boardID, done.ID, "born finished")
	if got := h.newestDecision(boardID, finished); got.Outcome != model.RoutingOutcomeCardNotRoutable || got.NotRoutableReason != model.RoutingCardFinished || len(h.assignees(finished)) != 0 {
		t.Fatalf("a finished card = %+v, want card_not_routable card_finished", got)
	}
	if recorder := h.send(asPrincipal(boardAdministrator), "POST", "/cards/nb-999/routing/evaluate", model.EvaluateCardRoutingRequest{BoardID: boardID, IdempotencyKey: "nowhere"}, ""); recorder.Code != 404 {
		t.Fatalf("routing a card that is not on the board: want 404, got %d %s", recorder.Code, recorder.Body.String())
	}
}

// ============================ Who may do what ============================

// Each route is held to its board: another board's routing is 404, reading
// needs can_edit, the policy and the holds need can_administer, and a switch
// is a person's own, made on the activation that was read.
func TestRoutingRoutesAreHeldToTheirBoardAndTheirCaller(t *testing.T) {
	h := newRoutingHarness(t)
	supportBoardID, supportColumnID := h.board("Support")
	financeBoardID, financeColumnID := h.board("Finance")
	// outsider works Finance only.
	const outsider = "principal_000055"
	h.directory.change(func(d *routingDirectory) {
		d.principals[outsider] = principalstore.Principal{ID: outsider, Kind: principalstore.KindHuman}
	})
	h.grants.give(outsider, grantstore.RelationCanAdminister, financeBoardID)
	definition := model.RoutingPolicyDefinition{
		Stages:          []model.RoutingStage{{Name: "ann", Candidates: model.RoutingCandidates{Source: model.RoutingSourcePrincipal, PrincipalID: ann}, RequireDuty: truth(false), RequireAvailable: truth(false), Strategy: model.RoutingStrategyRoundRobin}},
		WhenNoCandidate: model.RoutingWhenNoCandidateHold,
	}
	h.setDuty(supportBoardID, true, 60)
	claim := h.claim(supportBoardID, ann)
	h.activate(supportBoardID, definition)
	supportCard := h.card(supportBoardID, supportColumnID, "support ticket")
	h.card(financeBoardID, financeColumnID, "finance ticket")
	decision := h.newestDecision(supportBoardID, supportCard)

	for _, request := range []struct {
		method, path string
		body         any
	}{
		{"GET", "/boards/" + supportBoardID + "/duty", nil},
		{"GET", "/boards/" + supportBoardID + "/routing", nil},
		{"GET", "/boards/" + supportBoardID + "/routing/decisions", nil},
		{"POST", "/boards/" + supportBoardID + "/routing/revisions", model.CreateRoutingPolicyRevisionRequest{Definition: definition}},
		{"GET", "/routing-decisions/" + decision.ID, nil},
		{"POST", "/duty-claims/" + claim.ID + "/release", nil},
		{"GET", "/cards/" + supportCard + "/routing?board_id=" + supportBoardID, nil},
		{"POST", "/cards/" + supportCard + "/routing/evaluate", model.EvaluateCardRoutingRequest{BoardID: supportBoardID, IdempotencyKey: "outsider"}},
	} {
		if recorder := h.send(asPrincipal(outsider), request.method, request.path, request.body, ""); recorder.Code != 404 {
			t.Errorf("%s %s as someone with no access to the board: want 404, got %d %s", request.method, request.path, recorder.Code, recorder.Body.String())
		}
	}
	// The other board's decisions list never shows this board's.
	var financeDecisions []model.RoutingDecision
	h.must(200, asPrincipal(outsider), "GET", "/boards/"+financeBoardID+"/routing/decisions", nil, "", &financeDecisions)
	if len(financeDecisions) != 0 {
		t.Fatalf("Finance must list no decision of Support's, got %+v", financeDecisions)
	}
	// A hold of one board cannot be cancelled through another.
	h.must(200, asPrincipal(ann), "POST", "/duty-claims/"+claim.ID+"/release", nil, "", nil)
	h.activate(supportBoardID, model.RoutingPolicyDefinition{Stages: []model.RoutingStage{dutyStage(model.RoutingStrategyRoundRobin)}, WhenNoCandidate: model.RoutingWhenNoCandidateHold})
	heldCard := h.card(supportBoardID, supportColumnID, "held")
	holdID := h.newestDecision(supportBoardID, heldCard).HoldID
	if recorder := h.send(asPrincipal(outsider), "POST", "/boards/"+financeBoardID+"/routing/holds/"+holdID+"/cancel", model.CloseRoutingHoldRequest{}, ""); recorder.Code != 404 {
		t.Fatalf("cancelling Support's hold through Finance: want 404, got %d %s", recorder.Code, recorder.Body.String())
	}

	// Reading needs can_edit; the policy and the holds need can_administer.
	for _, path := range []string{"/boards/" + supportBoardID + "/duty", "/boards/" + supportBoardID + "/routing", "/boards/" + supportBoardID + "/routing/decisions", "/routing-decisions/" + decision.ID, "/cards/" + supportCard + "/routing?board_id=" + supportBoardID} {
		if recorder := h.send(asPrincipal(viewer), "GET", path, nil, ""); recorder.Code != 403 {
			t.Errorf("GET %s as a viewer: want 403, got %d %s", path, recorder.Code, recorder.Body.String())
		}
		h.must(200, asPrincipal(ben), "GET", path, nil, "", nil)
	}
	for _, request := range []struct {
		method, path string
		body         any
	}{
		{"PUT", "/boards/" + supportBoardID + "/duty/settings", map[string]any{"enabled": false, "heartbeat_ttl_seconds": 60}},
		{"POST", "/boards/" + supportBoardID + "/routing/revisions", model.CreateRoutingPolicyRevisionRequest{Definition: definition}},
		{"POST", "/boards/" + supportBoardID + "/routing/activate", model.ActivateRoutingPolicyRequest{Revision: 1}},
		{"POST", "/boards/" + supportBoardID + "/routing/deactivate", model.DeactivateRoutingPolicyRequest{}},
		{"POST", "/boards/" + supportBoardID + "/routing/simulate", model.SimulateRoutingRequest{}},
		{"POST", "/boards/" + supportBoardID + "/routing/holds/reevaluate", model.ReevaluateRoutingHoldsRequest{IdempotencyKey: "ben"}},
		{"POST", "/boards/" + supportBoardID + "/routing/holds/" + holdID + "/cancel", model.CloseRoutingHoldRequest{}},
	} {
		if recorder := h.send(asPrincipal(ben), request.method, request.path, request.body, `"duty-settings-1"`); recorder.Code != 403 {
			t.Errorf("%s %s as someone who only edits the board: want 403, got %d %s", request.method, request.path, recorder.Code, recorder.Body.String())
		}
	}

	// A switch is a person's own act, on the activation that was read.
	read := h.must(200, asPrincipal(boardAdministrator), "GET", "/boards/"+supportBoardID+"/routing", nil, "", nil)
	current := read.Header().Get("ETag")
	activate := model.ActivateRoutingPolicyRequest{Revision: 1}
	if recorder := h.send(asService, "POST", "/boards/"+supportBoardID+"/routing/activate", activate, current); recorder.Code != 403 || codeOf(recorder) != "person_required" {
		t.Fatalf("the internal service switching a policy: want 403 person_required, got %d %s", recorder.Code, recorder.Body.String())
	}
	agent := map[string]string{testPrincipalIDHeader: boardAdministrator, testSessionAgentHeader: "br_1"}
	if recorder := h.send(agent, "POST", "/boards/"+supportBoardID+"/routing/activate", activate, current); recorder.Code != 403 || codeOf(recorder) != "person_required" {
		t.Fatalf("a session's agent switching a policy: want 403 person_required, got %d %s", recorder.Code, recorder.Body.String())
	}
	if recorder := h.send(asPrincipal(boardAdministrator), "POST", "/boards/"+supportBoardID+"/routing/activate", activate, ""); recorder.Code != 428 {
		t.Fatalf("a switch with no If-Match: want 428, got %d %s", recorder.Code, recorder.Body.String())
	}
	if recorder := h.send(asPrincipal(boardAdministrator), "POST", "/boards/"+supportBoardID+"/routing/activate", activate, `"routing-activation-0"`); recorder.Code != 412 {
		t.Fatalf("a switch on an old activation: want 412, got %d %s", recorder.Code, recorder.Body.String())
	}
	if recorder := h.send(asPrincipal(boardAdministrator), "POST", "/boards/"+supportBoardID+"/routing/activate", model.ActivateRoutingPolicyRequest{Revision: 9}, current); recorder.Code != 404 {
		t.Fatalf("activating a revision that does not exist: want 404, got %d %s", recorder.Code, recorder.Body.String())
	}
	var off model.BoardRouting
	h.must(200, asPrincipal(boardAdministrator), "POST", "/boards/"+supportBoardID+"/routing/deactivate", model.DeactivateRoutingPolicyRequest{Note: "pausing"}, current, &off)
	if off.Routes || off.Policy.ActiveRevision != nil {
		t.Fatalf("after deactivation the board must not route, got %+v", off)
	}
	afterOff := h.card(supportBoardID, supportColumnID, "after deactivation")
	if decisions := h.decisions(supportBoardID, afterOff); len(decisions) != 0 {
		t.Fatalf("a deactivated policy must route nothing, got %+v", decisions)
	}
	if recorder := h.send(asPrincipal(boardAdministrator), "POST", "/cards/"+afterOff+"/routing/evaluate", model.EvaluateCardRoutingRequest{BoardID: supportBoardID, IdempotencyKey: "off"}, ""); recorder.Code != 409 || codeOf(recorder) != "routing_not_active" {
		t.Fatalf("routing a card on a board with no active policy: want 409 routing_not_active, got %d %s", recorder.Code, recorder.Body.String())
	}
}

// A revision must say everything: nothing about a stage is assumed, and every
// principal it names is checked with principal-store before it is stored.
func TestARoutingRevisionMustStateItsRequirementsAndNameRealPrincipals(t *testing.T) {
	h := newRoutingHarness(t)
	boardID, _ := h.board("Support")
	post := func(definition any) *httptest.ResponseRecorder {
		return h.send(asPrincipal(boardAdministrator), "POST", "/boards/"+boardID+"/routing/revisions", map[string]any{"definition": definition}, "")
	}
	stage := func(change func(map[string]any)) map[string]any {
		definition := map[string]any{"name": "first", "candidates": map[string]any{"source": "group", "principal_id": supportGroup}, "require_duty": false, "require_available": true, "strategy": "round_robin"}
		change(definition)
		return map[string]any{"stages": []any{definition}, "when_no_candidate": "hold"}
	}
	for name, definition := range map[string]any{
		"no stages":                        map[string]any{"stages": []any{}, "when_no_candidate": "hold"},
		"no when_no_candidate":             map[string]any{"stages": []any{map[string]any{"name": "first", "candidates": map[string]any{"source": "duty_claims"}, "require_duty": true, "require_available": false, "strategy": "round_robin"}}},
		"require_duty not stated":          stage(func(s map[string]any) { delete(s, "require_duty") }),
		"require_available not stated":     stage(func(s map[string]any) { delete(s, "require_available") }),
		"duty_claims without require_duty": stage(func(s map[string]any) { s["candidates"] = map[string]any{"source": "duty_claims"} }),
		"unknown strategy":                 stage(func(s map[string]any) { s["strategy"] = "random" }),
		"weighted with no weights":         stage(func(s map[string]any) { s["strategy"] = "weighted" }),
		"weights on another strategy":      stage(func(s map[string]any) { s["weights"] = map[string]any{ann: 1} }),
		"a group that does not exist": stage(func(s map[string]any) {
			s["candidates"] = map[string]any{"source": "group", "principal_id": "principal_000999"}
		}),
		"a person named as a group": stage(func(s map[string]any) { s["candidates"] = map[string]any{"source": "group", "principal_id": ann} }),
		"a group named as a person": stage(func(s map[string]any) {
			s["candidates"] = map[string]any{"source": "principal", "principal_id": supportGroup}
		}),
		"a field the revision does not have": stage(func(s map[string]any) { s["fallback_to_everyone"] = true }),
	} {
		if recorder := post(definition); recorder.Code != 400 {
			t.Errorf("%s: want 400, got %d %s", name, recorder.Code, recorder.Body.String())
		}
	}
	var routing model.BoardRouting
	h.must(200, asPrincipal(boardAdministrator), "GET", "/boards/"+boardID+"/routing", nil, "", &routing)
	if routing.Policy != nil {
		t.Fatalf("a refused revision must store nothing, got %+v", routing.Policy)
	}

	// Simulation says what a revision would do and changes nothing.
	h.directory.change(func(d *routingDirectory) { d.members[supportGroup] = []string{ann} })
	var revision model.RoutingPolicyRevision
	h.must(201, asPrincipal(boardAdministrator), "POST", "/boards/"+boardID+"/routing/revisions", map[string]any{"definition": stage(func(map[string]any) {})}, "", &revision)
	var simulation model.RoutingSimulation
	h.must(200, asPrincipal(boardAdministrator), "POST", "/boards/"+boardID+"/routing/simulate", model.SimulateRoutingRequest{Revision: revision.Revision, Tags: []string{"billing"}}, "", &simulation)
	if simulation.WouldOutcome != model.RoutingOutcomeAssigned || simulation.Evaluation.ChosenPrincipalID != ann {
		t.Fatalf("simulation = %+v, want ann", simulation)
	}
	var decisions []model.RoutingDecision
	h.must(200, asPrincipal(boardAdministrator), "GET", "/boards/"+boardID+"/routing/decisions", nil, "", &decisions)
	if len(decisions) != 0 {
		t.Fatalf("a simulation must store no decision, got %+v", decisions)
	}
	var vocabulary model.RoutingVocabulary
	h.must(200, asPrincipal(viewer), "GET", "/routing-vocabulary", nil, "", &vocabulary)
	if !slices.Contains(vocabulary.Outcomes, model.RoutingOutcomeSourceUnavailable) || !slices.Contains(vocabulary.ExclusionReasons, model.RoutingExcludedDutyExpired) {
		t.Fatalf("vocabulary = %+v", vocabulary)
	}
}

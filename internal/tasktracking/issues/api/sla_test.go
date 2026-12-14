package api_test

import (
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/api"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/bundlestore"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/db/dbtest"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/grantstore"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/issuecontent"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/llmbridge"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/model"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/principalstore"
)

// The outside person the SLA tests' tickets come from.
const slaRequester = "principal_000080"

// slaHarness is the routing harness with the SLA switch, and a clock that is
// the real one moved by an offset: a ticket, a placement and an event are
// stamped by the store's own clock, so the instant a standing is read at has
// to be on the same line as theirs.
type slaHarness struct {
	*routingHarness
	issues     *api.API
	offset     time.Duration
	slaEnabled bool
}

func newSLAHarness(t *testing.T) *slaHarness {
	t.Helper()
	harness := &slaHarness{slaEnabled: true, routingHarness: &routingHarness{
		t: t, store: dbtest.NewStore(t), directory: newRoutingDirectory(),
		grants: &routingGrants{relations: map[string]map[string]string{}}, notes: newFakeNoteboard(),
	}}
	harness.directory.change(func(d *routingDirectory) {
		d.principals[slaRequester] = principalstore.Principal{ID: slaRequester, Kind: "contact", DisplayName: "Requester"}
	})
	notes := httptest.NewServer(harness.notes.handler())
	t.Cleanup(notes.Close)
	bridge := httptest.NewServer(newFakeLLMBridgeServer().handler())
	t.Cleanup(bridge.Close)
	bundles := httptest.NewServer(newFakeBundleStore().handler())
	t.Cleanup(bundles.Close)
	issues := api.New(harness.store, issuecontent.New(notes.URL), harness.directory, llmbridge.New(bridge.URL), bundlestore.New(bundles.URL))
	issues.SetReferenceStore(fakeReferenceStore(t))
	t.Cleanup(issues.WaitForMessageTriggers)
	t.Cleanup(issues.WaitForSLAExports)
	issues.SetPrincipalEnforcement(api.PrincipalEnforcement{Grants: harness.grants})
	issues.SetSLA(api.Switch{Enabled: func() bool { return harness.slaEnabled }, SettingName: "issues.sla.enabled"})
	issues.SetClock(func() time.Time { return time.Now().Add(harness.offset) })
	harness.issues = issues
	harness.handler = callerFromTestHeaders(issues.Handler())
	return harness
}

// column adds a column classified as a ticket lifecycle state; "" leaves it
// unclassified.
func (h *slaHarness) column(boardID, name string, lifecycle model.TicketLifecycleState) string {
	h.t.Helper()
	request := model.CreateColumnRequest{Name: name}
	if lifecycle != "" {
		state := string(lifecycle)
		request.LifecycleState = &state
	}
	var column model.Column
	h.must(201, asService, "POST", "/boards/"+boardID+"/columns", request, "", &column)
	return column.ID
}

// supportBoard is a board with a column for each lifecycle state a test
// moves a ticket through.
type supportBoard struct{ id, incoming, waiting, resolved, closed string }

func (h *slaHarness) supportBoard(name string) supportBoard {
	h.t.Helper()
	boardID, _ := h.board(name)
	return supportBoard{
		id: boardID, incoming: h.column(boardID, "Incoming", model.TicketLifecycleNew),
		waiting:  h.column(boardID, "Waiting", model.TicketLifecycleWaitingOnRequester),
		resolved: h.column(boardID, "Resolved", model.TicketLifecycleResolved),
		closed:   h.column(boardID, "Closed", model.TicketLifecycleClosed),
	}
}

// ticket makes a card in the column and makes it a ticket. priority 0 leaves
// the card unranked.
func (h *slaHarness) ticket(boardID, columnID, title string, priority int) string {
	h.t.Helper()
	request := model.CreateCardRequest{Title: title, ColumnID: columnID}
	if priority != 0 {
		request.Priority = &priority
	}
	var view model.CardView
	h.must(201, asService, "POST", "/boards/"+boardID+"/cards", request, "", &view)
	cardID := view.Placement.CardID
	h.must(200, asService, "PUT", "/cards/"+cardID+"/ticket", model.TicketWriteRequest{RequesterPrincipalID: slaRequester, Channel: "portal"}, "", nil)
	return cardID
}

func (h *slaHarness) move(cardID, boardID, columnID string) {
	h.t.Helper()
	h.must(200, asPrincipal(ann), "POST", "/cards/"+cardID+"/move", model.MoveCardRequest{BoardID: boardID, ColumnID: columnID, Position: 1}, "", nil)
}

func (h *slaHarness) note(cardID, boardID, person string, visibility model.NoteVisibility) {
	h.t.Helper()
	h.must(201, asPrincipal(person), "POST", "/cards/"+cardID+"/notes", model.CreateCardNoteRequest{Body: "a note", BoardID: boardID, Visibility: visibility}, "", nil)
}

func (h *slaHarness) mailArrives(cardID string) {
	h.t.Helper()
	h.must(201, asService, "POST", "/cards/"+cardID+"/events", model.CreateCardEventRequest{Kind: model.EventEmailReceived}, "", nil)
}

func hoursOf(hours int) *int64 {
	value := int64(hours) * 3600
	return &value
}

// slaDefinition counts every hour of every day in UTC, so a deadline is the
// start plus the target. Priority 1 is promised a first response in one hour
// and a resolution in resolutionHours; priority 2 a resolution in a day and
// no first response. Every pause rule is on and a reopened ticket resumes.
func slaDefinition(resolutionHours int) model.SLAPolicyDefinition {
	calendar := model.SLACalendar{TZID: "UTC"}
	for _, day := range []string{"MO", "TU", "WE", "TH", "FR", "SA", "SU"} {
		calendar.Week = append(calendar.Week, model.SLAWorkingDay{Day: day, Intervals: []model.SLAWorkingInterval{{Start: "00:00", End: "24:00"}}})
	}
	return model.SLAPolicyDefinition{
		Calendar: calendar,
		Targets: []model.SLAPriorityTarget{
			{PriorityValue: 1, FirstResponseSeconds: hoursOf(1), ResolutionSeconds: hoursOf(resolutionHours)},
			{PriorityValue: 2, ResolutionSeconds: hoursOf(24)},
		},
		FirstResponseEvidence: []model.SLAResponseEvidence{{EventKind: model.EventNoteAdded, NoteVisibility: model.NoteVisibilityRequester}},
		Rules: model.SLARules{
			PauseResolutionWhileWaitingOnRequester: truth(true), PauseResolutionWhileCardHeld: truth(true),
			ArrivingMailEndsRequesterWait: truth(true), ArrivingMailReopensResolved: truth(true),
			Reopen: model.SLAReopenResume,
		},
	}
}

func (h *slaHarness) boardSLA(boardID string) (model.BoardSLA, string) {
	h.t.Helper()
	var sla model.BoardSLA
	recorder := h.must(200, asPrincipal(boardAdministrator), "GET", "/boards/"+boardID+"/sla", nil, "", &sla)
	return sla, recorder.Header().Get("ETag")
}

func (h *slaHarness) revision(boardID string, definition model.SLAPolicyDefinition) model.SLAPolicyRevision {
	h.t.Helper()
	var revision model.SLAPolicyRevision
	h.must(201, asPrincipal(boardAdministrator), "POST", "/boards/"+boardID+"/sla/revisions", model.CreateSLAPolicyRevisionRequest{Definition: definition}, "", &revision)
	return revision
}

// publish writes the definition as a new revision and publishes it.
func (h *slaHarness) publish(boardID string, definition model.SLAPolicyDefinition) model.SLAPolicyRevision {
	h.t.Helper()
	revision := h.revision(boardID, definition)
	_, entityTag := h.boardSLA(boardID)
	h.must(200, asPrincipal(boardAdministrator), "POST", "/boards/"+boardID+"/sla/publish", model.PublishSLAPolicyRequest{Revision: revision.Revision}, entityTag, nil)
	return revision
}

func (h *slaHarness) standing(cardID, boardID string) model.TicketSLA {
	h.t.Helper()
	var answer model.CardSLA
	h.must(200, asPrincipal(viewer), "GET", "/cards/"+cardID+"/sla?board_id="+boardID, nil, "", &answer)
	if len(answer.Boards) != 1 || answer.Boards[0].BoardID != boardID || answer.Boards[0].CardID != cardID {
		h.t.Fatalf("the SLA of card %s on board %s: %+v", cardID, boardID, answer)
	}
	return answer.Boards[0]
}

func (h *slaHarness) report(caller map[string]string, boardID, query string) model.SLAReport {
	h.t.Helper()
	var report model.SLAReport
	h.must(200, caller, "GET", "/boards/"+boardID+"/sla/report"+query, nil, "", &report)
	return report
}

func TestImportedResolutionUsesTheCorrectedMailEvent(t *testing.T) {
	h := newSLAHarness(t)
	board := h.supportBoard("Inbox")
	card := h.ticket(board.id, board.incoming, "Request", 1)
	path := "/cards/" + card + "/events"
	start := time.Now().UTC().Truncate(time.Second).Add(-24 * time.Hour)
	wrong, answer := start.Add(-8*time.Hour), start.Add(time.Hour)
	var mail, corrected, reply model.CardEvent
	h.must(201, asService, "POST", path, model.CreateCardEventRequest{Kind: model.EventEmailReceived, OccurredAt: &wrong}, "", &mail)
	correction := model.CreateCardEventRequest{Kind: "correct_email_time", OccurredAt: &start,
		Detail: json.RawMessage(`{"source_event_id":"` + mail.ID + `"}`)}
	h.must(403, asPrincipal(ann), "POST", path, correction, "", nil)
	h.must(201, asService, "POST", path, correction, "", &corrected)
	h.must(409, asService, "POST", path, correction, "", nil)
	if corrected.SupersedesEventID != mail.ID || corrected.Kind != mail.Kind {
		t.Fatalf("correction lost the original email: %+v", corrected)
	}
	h.must(201, asService, "POST", path, model.CreateCardEventRequest{Kind: model.EventEmailSent, OccurredAt: &answer}, "", &reply)
	h.move(card, board.id, board.resolved)
	var events []model.CardEvent
	h.must(200, asService, "GET", path, nil, "", &events)
	detail, err := json.Marshal(model.ResolutionEvidence{MoveEventID: events[len(events)-1].ID, SourceEventID: reply.ID})
	if err != nil {
		t.Fatal(err)
	}
	evidence := model.CreateCardEventRequest{Kind: model.EventResolutionEvidence, BoardID: board.id, Detail: detail, OccurredAt: &wrong}
	h.must(400, asService, "POST", path, evidence, "", nil)
	evidence.OccurredAt = &answer
	h.must(201, asService, "POST", path, evidence, "", nil)
	h.must(409, asService, "POST", path, evidence, "", nil)
	standing := h.standing(card, board.id)
	if standing.Operational.ClockState != model.ClockStopped || standing.Operational.ElapsedSeconds != 3600 {
		t.Fatalf("wrong operational time: %+v", standing.Operational)
	}
	h.move(card, board.id, board.incoming)
	if h.standing(card, board.id).Operational.ClockState != model.ClockRunning {
		t.Fatal("reopening did not restart the clock")
	}
}

func TestSLAAnswersNothingWhileTheServerSwitchIsOff(t *testing.T) {
	h := newSLAHarness(t)
	board := h.supportBoard("support")
	cardID := h.ticket(board.id, board.incoming, "printer", 1)
	h.slaEnabled = false

	// What the board's SLA is stays readable: it is how a client learns the
	// switch is off.
	sla, _ := h.boardSLA(board.id)
	if sla.Enabled || sla.GovernsNewTickets || sla.Policy != nil {
		t.Fatalf("a board on a server with SLA off: %+v", sla)
	}
	h.must(200, asPrincipal(viewer), "GET", "/sla-vocabulary", nil, "", nil)
	for _, call := range []struct {
		method, path string
		body         any
	}{
		{"GET", "/boards/" + board.id + "/sla/revisions", nil},
		{"POST", "/boards/" + board.id + "/sla/revisions", model.CreateSLAPolicyRevisionRequest{Definition: slaDefinition(8)}},
		{"POST", "/boards/" + board.id + "/sla/publish", model.PublishSLAPolicyRequest{Revision: 1}},
		{"POST", "/boards/" + board.id + "/sla/withdraw", model.WithdrawSLAPolicyRequest{}},
		{"GET", "/boards/" + board.id + "/sla/publications", nil},
		{"POST", "/boards/" + board.id + "/sla/preview", model.PreviewSLARequest{Revision: 1, StartsAt: time.Now()}},
		{"GET", "/boards/" + board.id + "/sla/report", nil},
		{"GET", "/boards/" + board.id + "/sla/exports", nil},
		{"POST", "/boards/" + board.id + "/sla/exports", model.CreateSLAExportRequest{OpenedFrom: time.Now().Add(-time.Hour), OpenedTo: time.Now(), Format: model.SLAExportFormatCSV}},
		{"GET", "/cards/" + cardID + "/sla", nil},
	} {
		recorder := h.must(503, asPrincipal(boardAdministrator), call.method, call.path, call.body, `"sla-publication-0"`, nil)
		if codeOf(recorder) != "sla_off" || !strings.Contains(recorder.Body.String(), "issues.sla.enabled") {
			t.Errorf("%s %s with the switch off: %s", call.method, call.path, recorder.Body.String())
		}
	}
	if policy, err := h.store.SLAPolicyOfBoard(board.id); err != nil || policy != nil {
		t.Fatalf("a refused write left a policy behind: %+v, %v", policy, err)
	}
}

func TestATicketOpenedBeforeAnyPublicationIsNeverGoverned(t *testing.T) {
	h := newSLAHarness(t)
	board := h.supportBoard("support")
	before := h.ticket(board.id, board.incoming, "opened before the policy", 1)

	// A revision that is written and not published promises nothing.
	h.revision(board.id, slaDefinition(8))
	if sla, _ := h.boardSLA(board.id); sla.GovernsNewTickets || sla.Policy == nil || sla.Policy.LatestRevision != 1 || sla.Policy.PublishedRevision != nil {
		t.Fatalf("a board with an unpublished revision: %+v", sla)
	}
	unpublished := h.ticket(board.id, board.incoming, "opened before the publication", 1)
	eventsBefore, err := h.store.ListCardEvents(before, "")
	if err != nil {
		t.Fatal(err)
	}

	revision := h.publish(board.id, slaDefinition(8))
	after := h.ticket(board.id, board.incoming, "opened after the publication", 1)

	for _, cardID := range []string{before, unpublished} {
		standing := h.standing(cardID, board.id)
		if standing.Governed || standing.NotGovernedReason != model.SLANotGovernedNoPolicyPublished ||
			standing.FirstResponse != nil || standing.Resolution != nil || standing.PolicyRevisionID != "" || standing.StartedAt != nil {
			t.Errorf("a ticket opened before the publication was given a deadline: %+v", standing)
		}
		if standing.Operational == nil {
			t.Errorf("the board's own timing is missing from an ungoverned ticket: %+v", standing)
		}
	}
	standing := h.standing(after, board.id)
	if !standing.Governed || standing.PolicyRevisionID != revision.ID || standing.PolicyRevision != revision.Revision || revision.Revision != 2 || standing.PublicationID == "" {
		t.Fatalf("a ticket opened after the publication: %+v", standing)
	}
	if standing.StartEvidence != model.SLAStartFromTicketOpened || !standing.StartedAt.Equal(standing.OpenedAt) {
		t.Errorf("the start: %+v", standing)
	}
	first, resolution := standing.FirstResponse, standing.Resolution
	if first.State != model.SLAMilestoneRunning || !first.DueAt.Equal(standing.StartedAt.Add(time.Hour)) ||
		resolution.State != model.SLAMilestoneRunning || !resolution.DueAt.Equal(standing.StartedAt.Add(8*time.Hour)) {
		t.Errorf("the deadlines: first response %+v, resolution %+v", first, resolution)
	}

	// Publishing wrote nothing to any card: no event, no assignment.
	eventsAfter, err := h.store.ListCardEvents(before, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(eventsAfter) != len(eventsBefore) {
		t.Errorf("publishing wrote %d events to a card", len(eventsAfter)-len(eventsBefore))
	}
	if assignees := h.assignees(after); len(assignees) != 0 {
		t.Errorf("a governed ticket was assigned to %v", assignees)
	}
}

func TestANewPublicationMovesNoDeadlineThatExists(t *testing.T) {
	h := newSLAHarness(t)
	board := h.supportBoard("support")
	first := h.publish(board.id, slaDefinition(8))
	underFirst := h.ticket(board.id, board.incoming, "under the first revision", 1)
	firstStanding := h.standing(underFirst, board.id)

	second := h.publish(board.id, slaDefinition(2))
	underSecond := h.ticket(board.id, board.incoming, "under the second revision", 1)

	_, entityTag := h.boardSLA(board.id)
	var withdrawn model.BoardSLA
	h.must(200, asPrincipal(boardAdministrator), "POST", "/boards/"+board.id+"/sla/withdraw", model.WithdrawSLAPolicyRequest{Note: "renegotiating"}, entityTag, &withdrawn)
	if withdrawn.GovernsNewTickets || withdrawn.Policy.PublishedRevision != nil || !withdrawn.Policy.LastPublication.Withdrawn() {
		t.Fatalf("a withdrawn policy: %+v", withdrawn)
	}
	whileWithdrawn := h.ticket(board.id, board.incoming, "while withdrawn", 1)

	// The first revision again, after the withdrawal.
	_, entityTag = h.boardSLA(board.id)
	h.must(200, asPrincipal(boardAdministrator), "POST", "/boards/"+board.id+"/sla/publish", model.PublishSLAPolicyRequest{Revision: 1}, entityTag, nil)
	underFirstAgain := h.ticket(board.id, board.incoming, "under the first revision again", 1)

	again := h.standing(underFirst, board.id)
	if again.PolicyRevisionID != first.ID || again.PublicationID != firstStanding.PublicationID ||
		!again.Resolution.DueAt.Equal(*firstStanding.Resolution.DueAt) || !again.FirstResponse.DueAt.Equal(*firstStanding.FirstResponse.DueAt) {
		t.Errorf("a later publication moved an existing ticket: was %+v, is %+v", firstStanding.Resolution, again.Resolution)
	}
	if standing := h.standing(underSecond, board.id); standing.PolicyRevisionID != second.ID || !standing.Resolution.DueAt.Equal(standing.StartedAt.Add(2*time.Hour)) {
		t.Errorf("a ticket opened under the second revision: %+v", standing)
	}
	if standing := h.standing(whileWithdrawn, board.id); standing.Governed {
		t.Errorf("a ticket opened while the policy was withdrawn is governed: %+v", standing)
	}
	if standing := h.standing(underFirstAgain, board.id); standing.PolicyRevisionID != first.ID || standing.PublicationID == firstStanding.PublicationID {
		t.Errorf("a ticket opened after the first revision was published again: %+v", standing)
	}

	var publications []model.SLAPolicyPublication
	h.must(200, asPrincipal(viewer), "GET", "/boards/"+board.id+"/sla/publications", nil, "", &publications)
	if len(publications) != 4 || publications[0].Revision != 1 || !publications[1].Withdrawn() || publications[1].Note != "renegotiating" ||
		publications[2].Revision != 2 || publications[3].Revision != 1 || publications[0].PublishedBy != boardAdministrator {
		t.Errorf("the publication history, newest first: %+v", publications)
	}
	var revisions []model.SLAPolicyRevision
	h.must(200, asPrincipal(viewer), "GET", "/boards/"+board.id+"/sla/revisions", nil, "", &revisions)
	if len(revisions) != 2 || revisions[0].Revision != 2 || *revisions[1].Definition.Targets[0].ResolutionSeconds != 8*3600 {
		t.Errorf("the revisions, newest first: %+v", revisions)
	}

	report := h.report(asPrincipal(viewer), board.id, "")
	if report.Totals.Tickets != 4 || report.Totals.Governed != 3 || report.Totals.NotGoverned != 1 ||
		len(report.Provenance.PolicyRevisionIDs) != 2 || report.Provenance.PolicyID != first.PolicyID {
		t.Errorf("the report over both revisions: totals %+v, provenance %+v", report.Totals, report.Provenance)
	}
}

func TestPublishingIsAPersonsDecisionOnThePolicyAsTheyReadIt(t *testing.T) {
	h := newSLAHarness(t)
	board := h.supportBoard("support")
	h.revision(board.id, slaDefinition(8))
	publish := model.PublishSLAPolicyRequest{Revision: 1}
	path := "/boards/" + board.id + "/sla/publish"

	if recorder := h.must(428, asPrincipal(boardAdministrator), "POST", path, publish, "", nil); codeOf(recorder) != "if_match_required" {
		t.Errorf("no If-Match: %s", recorder.Body.String())
	}
	h.must(412, asPrincipal(boardAdministrator), "POST", path, publish, `"sla-publication-7"`, nil)
	if recorder := h.must(403, asService, "POST", path, publish, `"sla-publication-0"`, nil); codeOf(recorder) != "person_required" {
		t.Errorf("the internal service publishing: %s", recorder.Body.String())
	}
	agent := asPrincipal(boardAdministrator)
	agent[testSessionAgentHeader] = "br_1"
	if recorder := h.must(403, agent, "POST", path, publish, `"sla-publication-0"`, nil); codeOf(recorder) != "person_required" {
		t.Errorf("a session's agent publishing: %s", recorder.Body.String())
	}
	h.must(403, asPrincipal(ann), "POST", path, publish, `"sla-publication-0"`, nil)
	h.must(403, asPrincipal(viewer), "POST", path, publish, `"sla-publication-0"`, nil)
	h.must(403, asPrincipal(ann), "POST", "/boards/"+board.id+"/sla/revisions", model.CreateSLAPolicyRevisionRequest{Definition: slaDefinition(8)}, "", nil)
	h.must(404, asPrincipal(boardAdministrator), "POST", path, model.PublishSLAPolicyRequest{Revision: 9}, `"sla-publication-0"`, nil)
	h.must(400, asPrincipal(boardAdministrator), "POST", path, model.PublishSLAPolicyRequest{}, `"sla-publication-0"`, nil)
	if recorder := h.must(409, asPrincipal(boardAdministrator), "POST", "/boards/"+board.id+"/sla/withdraw", model.WithdrawSLAPolicyRequest{}, `"sla-publication-0"`, nil); codeOf(recorder) != "sla_not_published" {
		t.Errorf("withdrawing a policy never published: %s", recorder.Body.String())
	}
	if sla, _ := h.boardSLA(board.id); sla.GovernsNewTickets || sla.Policy.PublicationSequence != 0 {
		t.Fatalf("a refused publication took effect: %+v", sla)
	}

	var published model.BoardSLA
	recorder := h.must(200, asPrincipal(boardAdministrator), "POST", path, publish, `"sla-publication-0"`, &published)
	if !published.GovernsNewTickets || published.Policy.PublishedRevision.Revision != 1 || recorder.Header().Get("ETag") != `"sla-publication-1"` {
		t.Fatalf("a publication: %+v, ETag %s", published, recorder.Header().Get("ETag"))
	}
	// The version read before that publication is stale now.
	h.must(412, asPrincipal(boardAdministrator), "POST", "/boards/"+board.id+"/sla/withdraw", model.WithdrawSLAPolicyRequest{}, `"sla-publication-0"`, nil)
	if recorder := h.must(409, asPrincipal(boardAdministrator), "POST", path, publish, `"sla-publication-1"`, nil); codeOf(recorder) != "sla_revision_already_in_force" {
		t.Errorf("publishing the revision in force: %s", recorder.Body.String())
	}
}

func TestARevisionMustStateEverythingItPromises(t *testing.T) {
	h := newSLAHarness(t)
	board := h.supportBoard("support")
	asBody := func(definition model.SLAPolicyDefinition) map[string]any {
		encoded, _ := json.Marshal(model.CreateSLAPolicyRevisionRequest{Definition: definition})
		var body map[string]any
		_ = json.Unmarshal(encoded, &body)
		return body
	}
	change := func(change func(definition map[string]any)) map[string]any {
		body := asBody(slaDefinition(8))
		change(body["definition"].(map[string]any))
		return body
	}
	for name, body := range map[string]map[string]any{
		"no zone":              change(func(d map[string]any) { d["calendar"].(map[string]any)["tzid"] = "" }),
		"an offset for a zone": change(func(d map[string]any) { d["calendar"].(map[string]any)["tzid"] = "+02:00" }),
		"no working day":       change(func(d map[string]any) { d["calendar"].(map[string]any)["week"] = []any{} }),
		"no target":            change(func(d map[string]any) { d["targets"] = []any{} }),
		"a target for unranked": change(func(d map[string]any) {
			d["targets"] = []any{map[string]any{"priority_value": 0, "resolution_seconds": 60}}
		}),
		"a target of nothing": change(func(d map[string]any) { d["targets"] = []any{map[string]any{"priority_value": 1}} }),
		"a target of zero seconds": change(func(d map[string]any) {
			d["targets"] = []any{map[string]any{"priority_value": 1, "resolution_seconds": 0}}
		}),
		"no response evidence": change(func(d map[string]any) { delete(d, "first_response_evidence") }),
		"an arrival as a response": change(func(d map[string]any) {
			d["first_response_evidence"] = []any{map[string]any{"event_kind": "email_received"}}
		}),
		"a pause rule left unstated": change(func(d map[string]any) { delete(d["rules"].(map[string]any), "pause_resolution_while_card_held") }),
		"no reopen rule":             change(func(d map[string]any) { d["rules"].(map[string]any)["reopen"] = "" }),
		"a field nobody reads":       change(func(d map[string]any) { d["grace_minutes"] = 5 }),
		"mail ending a wait that never pauses": change(func(d map[string]any) {
			d["rules"].(map[string]any)["pause_resolution_while_waiting_on_requester"] = false
		}),
	} {
		if recorder := h.send(asPrincipal(boardAdministrator), "POST", "/boards/"+board.id+"/sla/revisions", body, ""); recorder.Code != 400 {
			t.Errorf("%s: want 400, got %d %s", name, recorder.Code, recorder.Body.String())
		}
	}
	if policy, err := h.store.SLAPolicyOfBoard(board.id); err != nil || policy != nil {
		t.Fatalf("a refused revision left a policy behind: %+v, %v", policy, err)
	}
	h.must(201, asPrincipal(boardAdministrator), "POST", "/boards/"+board.id+"/sla/revisions", asBody(slaDefinition(8)), "", nil)
}

func TestAStandingFollowsWhatTheCardsEventsSay(t *testing.T) {
	h := newSLAHarness(t)
	board := h.supportBoard("support")
	h.publish(board.id, slaDefinition(8))
	cardID := h.ticket(board.id, board.incoming, "printer", 1)

	// An internal note and the requester's own are not a response.
	h.note(cardID, board.id, ann, model.NoteVisibilityInternal)
	if standing := h.standing(cardID, board.id); standing.FirstResponse.ReachedAt != nil {
		t.Fatalf("an internal note answered the requester: %+v", standing.FirstResponse)
	}
	h.note(cardID, board.id, ann, model.NoteVisibilityRequester)
	standing := h.standing(cardID, board.id)
	if standing.FirstResponse.State != model.SLAMilestoneMet || standing.FirstResponse.ReachedByEventID == "" || standing.Resolution.State != model.SLAMilestoneRunning {
		t.Fatalf("after a note for the requester: %+v / %+v", standing.FirstResponse, standing.Resolution)
	}

	// Each move is stamped with what its column meant when it was made.
	h.move(cardID, board.id, board.waiting)
	events, err := h.store.ListCardEvents(cardID, board.id)
	if err != nil {
		t.Fatal(err)
	}
	if first, last := events[0], events[len(events)-1]; first.LifecycleState != model.TicketLifecycleNew || last.LifecycleState != model.TicketLifecycleWaitingOnRequester || last.ToColumnID != board.waiting {
		t.Fatalf("the lifecycle stamps: first %+v, last %+v", first, last)
	}
	standing = h.standing(cardID, board.id)
	if standing.Resolution.State != model.SLAMilestonePaused || standing.Resolution.DueAt != nil || len(standing.Resolution.PauseReasons) != 1 ||
		standing.Resolution.PauseReasons[0] != model.SLAPausedWaitingOnRequester {
		t.Fatalf("waiting on the requester: %+v", standing.Resolution)
	}
	h.mailArrives(cardID)
	if standing = h.standing(cardID, board.id); standing.Resolution.State != model.SLAMilestoneRunning || standing.Resolution.DueAt == nil {
		t.Fatalf("after the requester wrote back: %+v", standing.Resolution)
	}

	// A person's hold pauses; a routing hold is another record and is not read.
	h.must(200, asPrincipal(ann), "POST", "/cards/"+cardID+"/hold", map[string]string{"reason": "waiting for a part"}, "", nil)
	if standing = h.standing(cardID, board.id); standing.Resolution.State != model.SLAMilestonePaused || standing.Resolution.PauseReasons[0] != model.SLAPausedCardHeld {
		t.Fatalf("held: %+v", standing.Resolution)
	}
	h.must(200, asPrincipal(ann), "POST", "/cards/"+cardID+"/unhold", nil, "", nil)

	h.move(cardID, board.id, board.resolved)
	if standing = h.standing(cardID, board.id); standing.Resolution.State != model.SLAMilestoneMet || standing.ReopenCount != 0 {
		t.Fatalf("resolved: %+v", standing)
	}
	h.mailArrives(cardID)
	if standing = h.standing(cardID, board.id); standing.Resolution.State != model.SLAMilestoneRunning || standing.ReopenCount != 1 || standing.Resolution.ReachedAt != nil {
		t.Fatalf("reopened by mail: %+v", standing)
	}
	// Nine hours on with nobody resolving it, the deadline has passed.
	h.offset = 9 * time.Hour
	if standing = h.standing(cardID, board.id); standing.Resolution.State != model.SLAMilestoneOverdue || standing.FirstResponse.State != model.SLAMilestoneMet {
		t.Fatalf("nine hours later: %+v", standing)
	}
	h.offset = 0
	h.move(cardID, board.id, board.closed)
	h.mailArrives(cardID)
	if standing = h.standing(cardID, board.id); standing.Resolution.State != model.SLAMilestoneMet || standing.ReopenCount != 1 || len(standing.EvidenceGaps) != 0 {
		t.Fatalf("closed, with mail after: %+v", standing)
	}
	if standing.EventsRecordedThrough == nil || standing.Operational == nil || standing.Operational.ElapsedSeconds < 0 {
		t.Errorf("what the answer was computed from: %+v", standing)
	}

	// A column reclassified later does not rewrite what earlier moves said.
	unclassified := h.column(board.id, "Parking", "")
	other := h.ticket(board.id, unclassified, "parked", 1)
	resolved := string(model.TicketLifecycleResolved)
	h.must(200, asPrincipal(boardAdministrator), "PATCH", "/columns/"+unclassified, map[string]any{"lifecycle_state": resolved}, "", nil)
	standing = h.standing(other, board.id)
	if standing.Resolution.State != model.SLAMilestoneRunning || len(standing.EvidenceGaps) != 1 || standing.EvidenceGaps[0].Kind != model.SLAGapLifecycleNeverStated {
		t.Fatalf("a ticket in a column classified after it arrived: %+v", standing)
	}
}

func TestATicketThePolicyPromisesNothingGetsNoDeadline(t *testing.T) {
	h := newSLAHarness(t)
	board := h.supportBoard("support")
	h.publish(board.id, slaDefinition(8))
	unranked := h.ticket(board.id, board.incoming, "nobody ranked it", 0)
	unlisted := h.ticket(board.id, board.incoming, "a priority the policy does not list", 3)
	resolutionOnly := h.ticket(board.id, board.incoming, "promised a resolution only", 2)

	for cardID, want := range map[string]model.SLANoTargetReason{unranked: model.SLANoTargetCardUnranked, unlisted: model.SLANoTargetPriorityNotInPolicy} {
		standing := h.standing(cardID, board.id)
		for _, milestone := range []*model.SLAMilestone{standing.FirstResponse, standing.Resolution} {
			if !standing.Governed || milestone.State != model.SLAMilestoneNoTarget || milestone.NoTargetReason != want || milestone.DueAt != nil || milestone.TargetSeconds != nil {
				t.Errorf("a ticket with no target (%s): %+v", want, milestone)
			}
		}
	}
	standing := h.standing(resolutionOnly, board.id)
	if standing.FirstResponse.State != model.SLAMilestoneNoTarget || standing.FirstResponse.NoTargetReason != model.SLANoTargetMilestoneNotPromised ||
		standing.Resolution.State != model.SLAMilestoneRunning || !standing.Resolution.DueAt.Equal(standing.StartedAt.Add(24*time.Hour)) {
		t.Errorf("a ticket promised a resolution only: %+v / %+v", standing.FirstResponse, standing.Resolution)
	}
	report := h.report(asPrincipal(viewer), board.id, "")
	if report.Totals.FirstResponse[model.SLAMilestoneNoTarget] != 3 || report.Totals.Resolution[model.SLAMilestoneNoTarget] != 2 ||
		report.Totals.Resolution[model.SLAMilestoneRunning] != 1 || len(report.Totals.Resolution) != len(model.SLAMilestoneStates) {
		t.Errorf("the totals: %+v", report.Totals)
	}

	// When the owner of the card's priority cannot answer, nothing is
	// answered in its place.
	h.notes.mu.Lock()
	h.notes.failStatus = 500
	h.notes.mu.Unlock()
	for _, path := range []string{"/cards/" + unranked + "/sla", "/boards/" + board.id + "/sla/report"} {
		if recorder := h.must(502, asPrincipal(viewer), "GET", path, nil, "", nil); codeOf(recorder) != "sla_source_unavailable" {
			t.Errorf("GET %s with the card content failing: %s", path, recorder.Body.String())
		}
	}
}

func TestSLARoutesAreHeldToTheirBoardAndTheirCaller(t *testing.T) {
	h := newSLAHarness(t)
	board := h.supportBoard("support")
	other := h.supportBoard("another team")
	for _, person := range []string{ann, ben, cat, viewer} {
		h.grants.give(person, "", other.id)
	}
	h.publish(board.id, slaDefinition(8))
	h.publish(other.id, slaDefinition(8))
	mine := h.ticket(board.id, board.incoming, "ours", 1)
	theirs := h.ticket(other.id, other.incoming, "another team's", 1)

	// A viewer reads the policy, a ticket and a report, and writes nothing.
	h.must(200, asPrincipal(viewer), "GET", "/boards/"+board.id+"/sla", nil, "", nil)
	h.must(200, asPrincipal(viewer), "GET", "/boards/"+board.id+"/sla/revisions/1", nil, "", nil)
	h.must(403, asPrincipal(viewer), "POST", "/boards/"+board.id+"/sla/revisions", model.CreateSLAPolicyRevisionRequest{Definition: slaDefinition(8)}, "", nil)
	h.must(403, asPrincipal(ann), "POST", "/boards/"+board.id+"/sla/preview", model.PreviewSLARequest{Revision: 1, StartsAt: time.Now()}, "", nil)
	h.must(403, asPrincipal(viewer), "POST", "/boards/"+board.id+"/sla/withdraw", model.WithdrawSLAPolicyRequest{}, `"sla-publication-1"`, nil)

	// A board the caller cannot see is the same 404 as one that is not there.
	for _, call := range []struct {
		method, path string
		body         any
	}{
		{"GET", "/boards/" + other.id + "/sla", nil},
		{"GET", "/boards/" + other.id + "/sla/revisions", nil},
		{"GET", "/boards/" + other.id + "/sla/publications", nil},
		{"GET", "/boards/" + other.id + "/sla/report", nil},
		{"GET", "/boards/" + other.id + "/sla/exports", nil},
		{"POST", "/boards/" + other.id + "/sla/exports", model.CreateSLAExportRequest{OpenedFrom: time.Now().Add(-time.Hour), OpenedTo: time.Now(), Format: model.SLAExportFormatCSV}},
		{"POST", "/boards/" + other.id + "/sla/revisions", model.CreateSLAPolicyRevisionRequest{Definition: slaDefinition(8)}},
		{"GET", "/cards/" + theirs + "/sla", nil},
		{"GET", "/cards/" + mine + "/sla?board_id=" + other.id, nil},
		{"GET", "/boards/no-such-board/sla", nil},
	} {
		h.must(404, asPrincipal(viewer), call.method, call.path, call.body, "", nil)
	}

	// A report is of its own board's tickets and no other's.
	report := h.report(asPrincipal(viewer), board.id, "")
	if report.Totals.Tickets != 1 || len(report.Tickets) != 1 || report.Tickets[0].CardID != mine || report.Provenance.BoardID != board.id {
		t.Fatalf("the report of one board: %+v", report)
	}

	// A card on two boards answers only the boards its caller may view.
	h.must(201, asService, "PUT", "/boards/"+other.id+"/cards/"+mine, map[string]any{"column_id": other.incoming}, "", nil)
	var answer model.CardSLA
	h.must(200, asPrincipal(viewer), "GET", "/cards/"+mine+"/sla", nil, "", &answer)
	if len(answer.Boards) != 1 || answer.Boards[0].BoardID != board.id {
		t.Errorf("a viewer of one board read the card on another: %+v", answer.Boards)
	}
	h.must(200, asService, "GET", "/cards/"+mine+"/sla", nil, "", &answer)
	if len(answer.Boards) != 2 {
		t.Errorf("the internal service reads the card on both boards: %+v", answer.Boards)
	}

	// A card that is no ticket has no SLA.
	plain := h.card(board.id, board.incoming, "not a ticket")
	if recorder := h.must(404, asPrincipal(viewer), "GET", "/cards/"+plain+"/sla", nil, "", nil); codeOf(recorder) != "not_a_ticket_on_a_board" {
		t.Errorf("a card that is no ticket: %s", recorder.Body.String())
	}
}

func TestAReportIsBoundedAndSaysWhatItWasComputedFrom(t *testing.T) {
	h := newSLAHarness(t)
	board := h.supportBoard("support")
	revision := h.publish(board.id, slaDefinition(8))
	var cards []string
	for _, title := range []string{"first secret title", "second secret title", "third secret title"} {
		cards = append(cards, h.ticket(board.id, board.incoming, title, 1))
	}
	h.note(cards[0], board.id, ann, model.NoteVisibilityRequester)
	h.move(cards[1], board.id, board.resolved)

	recorder := h.must(200, asPrincipal(viewer), "GET", "/boards/"+board.id+"/sla/report?limit=2", nil, "", nil)
	var page model.SLAReport
	if err := json.Unmarshal(recorder.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if page.Totals.Tickets != 3 || len(page.Tickets) != 2 || page.NextOffset == nil || *page.NextOffset != 2 || page.Tickets[0].CardID != cards[2] {
		t.Fatalf("the first page, newest opened first: totals %+v, %d rows, next %v", page.Totals, len(page.Tickets), page.NextOffset)
	}
	if page.Totals.FirstResponse[model.SLAMilestoneMet] != 1 || page.Totals.FirstResponse[model.SLAMilestoneRunning] != 2 ||
		page.Totals.Resolution[model.SLAMilestoneMet] != 1 || page.Totals.Resolution[model.SLAMilestoneRunning] != 2 {
		t.Errorf("the totals are of the whole window: %+v", page.Totals)
	}
	provenance := page.Provenance
	if provenance.BoardID != board.id || provenance.AsOf.IsZero() || provenance.Window.To.Sub(provenance.Window.From) != 30*24*time.Hour ||
		len(provenance.PolicyRevisionIDs) != 1 || provenance.PolicyRevisionIDs[0] != revision.ID || provenance.EventsRecordedThrough == nil {
		t.Errorf("the provenance: %+v", provenance)
	}
	// A row is ids, states and times: no card's title is in a report.
	if strings.Contains(recorder.Body.String(), "secret title") {
		t.Errorf("a report carries a card's title: %s", recorder.Body.String())
	}
	if last := h.report(asPrincipal(viewer), board.id, "?limit=2&offset=2"); len(last.Tickets) != 1 || last.NextOffset != nil || last.Tickets[0].CardID != cards[0] {
		t.Errorf("the last page: %+v", last.Tickets)
	}
	past := "?opened_from=" + time.Now().Add(-48*time.Hour).UTC().Format(time.RFC3339) + "&opened_to=" + time.Now().Add(-24*time.Hour).UTC().Format(time.RFC3339)
	if empty := h.report(asPrincipal(viewer), board.id, past); empty.Totals.Tickets != 0 || len(empty.Tickets) != 0 || empty.Tickets == nil {
		t.Errorf("a window with no ticket in it: %+v", empty)
	}
	for name, query := range map[string]string{
		"a window that ends before it starts": "?opened_from=2026-06-02T00:00:00Z&opened_to=2026-06-01T00:00:00Z",
		"a window over a year":                "?opened_from=2024-01-01T00:00:00Z&opened_to=2026-06-01T00:00:00Z",
		"a time that is not one":              "?opened_from=yesterday",
		"a page over the most":                "?limit=201",
		"a negative offset":                   "?offset=-1",
	} {
		if recorder := h.send(asPrincipal(viewer), "GET", "/boards/"+board.id+"/sla/report"+query, nil, ""); recorder.Code != 400 {
			t.Errorf("%s: want 400, got %d %s", name, recorder.Code, recorder.Body.String())
		}
	}
}

func TestAPreviewShowsWhatADefinitionWouldPromiseAndStoresNothing(t *testing.T) {
	h := newSLAHarness(t)
	board := h.supportBoard("support")
	definition := slaDefinition(8)
	definition.Calendar = model.SLACalendar{TZID: "America/Chicago"}
	for _, day := range []string{"MO", "TU", "WE", "TH", "FR"} {
		definition.Calendar.Week = append(definition.Calendar.Week, model.SLAWorkingDay{Day: day, Intervals: []model.SLAWorkingInterval{{Start: "09:00", End: "17:00"}}})
	}
	chicago, err := time.LoadLocation("America/Chicago")
	if err != nil {
		t.Fatal(err)
	}
	// Friday afternoon before clocks go forward: eight working hours end at
	// 15:00 on the Monday, by the wall clock of the new offset.
	var preview model.SLAPreview
	h.must(200, asPrincipal(boardAdministrator), "POST", "/boards/"+board.id+"/sla/preview",
		model.PreviewSLARequest{Definition: &definition, StartsAt: time.Date(2026, 3, 6, 15, 0, 0, 0, chicago)}, "", &preview)
	if len(preview.Targets) != 2 || preview.TZID != "America/Chicago" ||
		!preview.Targets[0].FirstResponseDueAt.Equal(time.Date(2026, 3, 6, 16, 0, 0, 0, chicago)) ||
		!preview.Targets[0].ResolutionDueAt.Equal(time.Date(2026, 3, 9, 15, 0, 0, 0, chicago)) ||
		preview.Targets[1].FirstResponseDueAt != nil {
		t.Fatalf("the preview: %+v", preview)
	}
	if policy, err := h.store.SLAPolicyOfBoard(board.id); err != nil || policy != nil {
		t.Fatalf("a preview stored a policy: %+v, %v", policy, err)
	}
	h.must(400, asPrincipal(boardAdministrator), "POST", "/boards/"+board.id+"/sla/preview", model.PreviewSLARequest{StartsAt: time.Now()}, "", nil)
	h.must(400, asPrincipal(boardAdministrator), "POST", "/boards/"+board.id+"/sla/preview", model.PreviewSLARequest{Revision: 1, Definition: &definition, StartsAt: time.Now()}, "", nil)
	h.must(400, asPrincipal(boardAdministrator), "POST", "/boards/"+board.id+"/sla/preview", model.PreviewSLARequest{Definition: &definition}, "", nil)
	h.must(404, asPrincipal(boardAdministrator), "POST", "/boards/"+board.id+"/sla/preview", model.PreviewSLARequest{Revision: 4, StartsAt: time.Now()}, "", nil)
}

func (h *slaHarness) exportRequest(format model.SLAExportFormat) model.CreateSLAExportRequest {
	return model.CreateSLAExportRequest{OpenedFrom: time.Now().Add(-time.Hour).UTC(), OpenedTo: time.Now().Add(time.Hour).UTC(), Format: format}
}

func (h *slaHarness) exportJob(caller map[string]string, exportID string) model.SLAExport {
	h.t.Helper()
	var export model.SLAExport
	h.must(200, caller, "GET", "/sla-exports/"+exportID, nil, "", &export)
	return export
}

func TestAnExportIsCollectedAndHandedBackUnderItsRequestersAuthority(t *testing.T) {
	h := newSLAHarness(t)
	board := h.supportBoard("support")
	revision := h.publish(board.id, slaDefinition(8))
	first := h.ticket(board.id, board.incoming, "first secret title", 1)
	second := h.ticket(board.id, board.incoming, "second secret title", 2)
	h.note(first, board.id, ann, model.NoteVisibilityRequester)
	exportsPath := "/boards/" + board.id + "/sla/exports"

	// Somebody has to be asking, for a window and a format the store takes.
	if recorder := h.must(403, asService, "POST", exportsPath, h.exportRequest(model.SLAExportFormatCSV), "", nil); codeOf(recorder) != "principal_required" {
		t.Errorf("the internal service asking for an export: %s", recorder.Body.String())
	}
	h.must(400, asPrincipal(viewer), "POST", exportsPath, model.CreateSLAExportRequest{OpenedFrom: time.Now().Add(-400 * 24 * time.Hour), OpenedTo: time.Now(), Format: model.SLAExportFormatCSV}, "", nil)
	h.must(400, asPrincipal(viewer), "POST", exportsPath, h.exportRequest("xlsx"), "", nil)
	h.must(400, asPrincipal(viewer), "POST", exportsPath, model.CreateSLAExportRequest{Format: model.SLAExportFormatCSV}, "", nil)

	var accepted model.SLAExport
	recorder := h.must(202, asPrincipal(viewer), "POST", exportsPath, h.exportRequest(model.SLAExportFormatCSV), "", &accepted)
	if accepted.State != model.SLAExportQueued || accepted.RequestedBy != viewer || accepted.BoardID != board.id || recorder.Header().Get("Location") != "/sla-exports/"+accepted.ID {
		t.Fatalf("an accepted export: %+v", accepted)
	}
	h.issues.WaitForSLAExports()
	completed := h.exportJob(asPrincipal(viewer), accepted.ID)
	if completed.State != model.SLAExportCompleted || completed.TicketCount != 2 || completed.ContentBytes == 0 || completed.StartedAt == nil || completed.FinishedAt == nil ||
		completed.Provenance == nil || completed.Provenance.BoardID != board.id || len(completed.Provenance.PolicyRevisionIDs) != 1 ||
		completed.Provenance.PolicyRevisionIDs[0] != revision.ID || completed.Provenance.AsOf.IsZero() || completed.ErrorCode != "" {
		t.Fatalf("a completed export: %+v", completed)
	}

	content := h.must(200, asPrincipal(viewer), "GET", "/sla-exports/"+accepted.ID+"/content", nil, "", nil)
	digest := sha256.Sum256(content.Body.Bytes())
	if hex.EncodeToString(digest[:]) != completed.ContentSHA256 || int64(content.Body.Len()) != completed.ContentBytes ||
		!strings.HasPrefix(content.Header().Get("Content-Type"), "text/csv") || !strings.Contains(content.Header().Get("Content-Disposition"), accepted.ID+".csv") {
		t.Fatalf("the content does not match its record: %v", content.Header())
	}
	rows, err := csv.NewReader(strings.NewReader(content.Body.String())).ReadAll()
	if err != nil || len(rows) != 3 {
		t.Fatalf("the content as CSV: %d rows, %v", len(rows), err)
	}
	column := func(name string) int {
		for index, header := range rows[0] {
			if header == name {
				return index
			}
		}
		t.Fatalf("the export has no column %s: %v", name, rows[0])
		return -1
	}
	byCard := map[string][]string{}
	for _, row := range rows[1:] {
		byCard[row[column("card_id")]] = row
	}
	if row := byCard[first]; row == nil || row[column("first_response_state")] != "met" || row[column("resolution_state")] != "running" ||
		row[column("policy_revision_id")] != revision.ID || row[column("requester_principal_id")] != slaRequester || row[column("governed")] != "true" ||
		row[column("resolution_due_at")] == "" || row[column("operational_clock_state")] == "" {
		t.Errorf("the row of the first ticket: %v", row)
	}
	if row := byCard[second]; row == nil || row[column("first_response_state")] != "no_target" || row[column("first_response_no_target_reason")] != "milestone_not_promised" ||
		row[column("first_response_due_at")] != "" || row[column("priority_value")] != "2" {
		t.Errorf("the row of the second ticket: %v", row)
	}
	if strings.Contains(content.Body.String(), "secret title") {
		t.Errorf("an export carries a card's title")
	}

	// The same window as JSON is a report.
	var asJSON model.SLAExport
	h.must(202, asPrincipal(viewer), "POST", exportsPath, h.exportRequest(model.SLAExportFormatJSON), "", &asJSON)
	h.issues.WaitForSLAExports()
	var report model.SLAReport
	h.must(200, asPrincipal(viewer), "GET", "/sla-exports/"+asJSON.ID+"/content", nil, "", &report)
	if report.Totals.Tickets != 2 || len(report.Tickets) != 2 || report.Provenance.BoardID != board.id {
		t.Errorf("the JSON export: %+v", report.Totals)
	}

	// Another person, whatever they hold on the board, is not shown it.
	for _, person := range []string{ann, boardAdministrator} {
		h.must(404, asPrincipal(person), "GET", "/sla-exports/"+accepted.ID, nil, "", nil)
		h.must(404, asPrincipal(person), "GET", "/sla-exports/"+accepted.ID+"/content", nil, "", nil)
		var theirs []model.SLAExport
		h.must(200, asPrincipal(person), "GET", exportsPath, nil, "", &theirs)
		if len(theirs) != 0 {
			t.Errorf("%s was listed another person's exports: %+v", person, theirs)
		}
	}
	var mine []model.SLAExport
	h.must(200, asPrincipal(viewer), "GET", exportsPath, nil, "", &mine)
	if len(mine) != 2 || mine[0].ID != asJSON.ID {
		t.Errorf("the requester's own exports, newest first: %+v", mine)
	}
	// The internal service, whom nothing narrows, is listed the board's.
	var boards []model.SLAExport
	h.must(200, asService, "GET", exportsPath, nil, "", &boards)
	if len(boards) != 2 || boards[0].ID != asJSON.ID {
		t.Errorf("the board's exports, as the internal service: %+v", boards)
	}
	h.must(404, asPrincipal(viewer), "GET", "/sla-exports/sla_export_999999", nil, "", nil)
	h.must(404, asPrincipal(viewer), "GET", "/sla-exports/"+accepted.ID+"/rows", nil, "", nil)
	h.must(405, asPrincipal(viewer), "DELETE", "/sla-exports/"+accepted.ID, nil, "", nil)

	// The grant is read again at the download: taken away, the finished
	// export is no longer handed over, to the person who asked either.
	h.grants.give(viewer, "", board.id)
	h.must(404, asPrincipal(viewer), "GET", "/sla-exports/"+accepted.ID+"/content", nil, "", nil)
	h.must(404, asPrincipal(viewer), "GET", "/sla-exports/"+accepted.ID, nil, "", nil)
	h.grants.give(viewer, grantstore.RelationCanView, board.id)
	h.must(200, asPrincipal(viewer), "GET", "/sla-exports/"+accepted.ID+"/content", nil, "", nil)
}

func TestAnExportThatCannotBeCollectedSaysWhy(t *testing.T) {
	h := newSLAHarness(t)
	board := h.supportBoard("support")
	h.publish(board.id, slaDefinition(8))
	h.ticket(board.id, board.incoming, "printer", 1)
	window := model.SLAWindow{From: time.Now().Add(-time.Hour), To: time.Now().Add(time.Hour)}
	queued := func() string {
		t.Helper()
		export, err := h.store.CreateSLAExport(board.id, viewer, window, model.SLAExportFormatCSV)
		if err != nil {
			t.Fatal(err)
		}
		return export.ID
	}
	wantFailed := func(what, exportID string, code model.SLAExportErrorCode) {
		t.Helper()
		export := h.exportJob(asService, exportID)
		if export.State != model.SLAExportFailed || export.ErrorCode != code || export.ErrorDetail == "" || export.Provenance != nil || export.ContentBytes != 0 || export.FinishedAt == nil {
			t.Errorf("%s: %+v", what, export)
		}
		if recorder := h.must(409, asService, "GET", "/sla-exports/"+exportID+"/content", nil, "", nil); codeOf(recorder) != "sla_export_not_completed" {
			t.Errorf("%s: the content of a failed export: %s", what, recorder.Body.String())
		}
		if content, err := h.store.SLAExportContent(exportID); content != nil || err == nil {
			t.Errorf("%s: a failed export holds content", what)
		}
	}

	// The requester's grant was taken away after the job was accepted and
	// before its rows were collected.
	revoked := queued()
	h.grants.give(viewer, "", board.id)
	h.issues.RunSLAExportNow(revoked)
	wantFailed("the grant revoked before collection", revoked, model.SLAExportRefusedAuthority)
	h.grants.give(viewer, grantstore.RelationCanView, board.id)

	// The requester was disabled.
	disabled := queued()
	h.directory.change(func(d *routingDirectory) {
		principal := d.principals[viewer]
		principal.DisabledAt = 1
		d.principals[viewer] = principal
	})
	h.issues.RunSLAExportNow(disabled)
	wantFailed("the requester disabled before collection", disabled, model.SLAExportRefusedAuthority)
	h.directory.change(func(d *routingDirectory) {
		principal := d.principals[viewer]
		principal.DisabledAt = 0
		d.principals[viewer] = principal
	})

	// Who may view the board could not be read: nothing is collected on a
	// guess.
	unknown := queued()
	h.grants.mu.Lock()
	h.grants.fail = errors.New("grant-store is not answering")
	h.grants.mu.Unlock()
	h.issues.RunSLAExportNow(unknown)
	h.grants.mu.Lock()
	h.grants.fail = nil
	h.grants.mu.Unlock()
	wantFailed("the grants unreadable at collection", unknown, model.SLAExportAuthorityUnknown)

	// The card content could not be read: the owner's failure is the job's.
	unavailable := queued()
	h.notes.mu.Lock()
	h.notes.failStatus = 500
	h.notes.mu.Unlock()
	h.issues.RunSLAExportNow(unavailable)
	h.notes.mu.Lock()
	h.notes.failStatus = 0
	h.notes.mu.Unlock()
	wantFailed("the card content unreadable at collection", unavailable, model.SLAExportSourceUnavailable)

	// The switch was turned off.
	switchedOff := queued()
	h.slaEnabled = false
	h.issues.RunSLAExportNow(switchedOff)
	h.slaEnabled = true
	wantFailed("the switch off at collection", switchedOff, model.SLAExportSwitchedOff)

	// A job nothing ever ran, as after a restart: past the time a job may
	// take it reads as interrupted, and running it afterwards changes
	// nothing.
	lost := queued()
	if export := h.exportJob(asService, lost); export.State != model.SLAExportQueued {
		t.Fatalf("a job just queued: %+v", export)
	}
	h.offset = 16 * time.Minute
	wantFailed("a job that never ran", lost, model.SLAExportInterrupted)
	h.offset = 0
	h.issues.RunSLAExportNow(lost)
	wantFailed("a job that never ran, run late", lost, model.SLAExportInterrupted)

	// With everything back, the same request completes.
	good := queued()
	h.issues.RunSLAExportNow(good)
	if export := h.exportJob(asPrincipal(viewer), good); export.State != model.SLAExportCompleted || export.TicketCount != 1 {
		t.Errorf("an export with nothing in its way: %+v", export)
	}
}

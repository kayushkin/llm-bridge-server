package server

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/access/principals"
	"github.com/kayushkin/llm-bridge-server/internal/agents"
	"github.com/kayushkin/llm-bridge-server/internal/automation/operations"
	"github.com/kayushkin/llm-bridge-server/internal/automation/operations/executors"
	"github.com/kayushkin/llm-bridge-server/internal/automation/operations/operationstore/operationstoretest"
	"github.com/kayushkin/llm-bridge-server/internal/config"
	"github.com/kayushkin/llm-bridge-server/internal/mail/ticketmail"
	"github.com/kayushkin/llm-bridge-server/internal/references"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/model"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/workrequests"
	"github.com/kayushkin/llm-bridge/msg"
)

type reviewOperations struct {
	queue        *operations.Coordinator
	agent        agents.Agent
	prompt, text string
	calls        int
}

func (ops *reviewOperations) answer(t *testing.T, text string) {
	t.Helper()
	ops.text = text
	if ran, err := ops.queue.RunNext(t.Context()); err != nil || !ran {
		t.Fatalf("run: %t %v", ran, err)
	}
}

func agentFixture(t *testing.T) (*mailstackTestServer, *reviewOperations) {
	t.Helper()
	test := newMailstackTestServer(t)
	enableTestWorkRequests(t, test.server)
	test.server.referenceResolver.Store(&references.Resolver{Types: references.Types})
	organization, err := test.stores.Principals.Create(t.Context(), &principals.Principal{Kind: principals.KindGroup, DisplayName: "Support"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := test.kanban.UpdateBoard(test.seenBoardID, &model.UpdateBoardRequest{OrganizationID: &organization.ID}); err != nil {
		t.Fatal(err)
	}
	server := test.server
	server.agentStore = openTestAgentStore(t)
	ops := &reviewOperations{agent: agents.Agent{Slug: "support", DisplayName: "Support", Role: "Review tickets", Enabled: true}}
	if err := server.agentStore.UpsertAgent(&ops.agent); err != nil {
		t.Fatal(err)
	}
	instance, err := server.harnessStore.GetInstance(test.instanceID)
	if err != nil {
		t.Fatal(err)
	}
	instance.HarnessType = msg.HarnessDevin
	if err := server.harnessStore.UpdateInstance(instance); err != nil {
		t.Fatal(err)
	}
	server.oneShotRouter = routerAnsweringEveryCall(t, server, instance.ID, func(request msg.OneShotRequest) (msg.OneShotResponse, error) {
		ops.prompt = request.Prompt
		ops.calls++
		return msg.OneShotResponse{Text: ops.text, StopReason: "end_turn", Model: request.Model}, nil
	})
	ops.queue, err = operations.NewCoordinator(operationstoretest.NewStore(t), operations.Config{WorkerCount: 1, LeaseDuration: 3 * time.Second, LeaseOwner: "test"}, executors.LLMCompletion{Caller: server.oneShot})
	if err != nil {
		t.Fatal(err)
	}
	server.EnableOperations(ops.queue)
	return test, ops
}

func (test *mailstackTestServer) startReview(t *testing.T, issueID string, options workrequests.AgentOptions) (string, workrequests.Revision) {
	t.Helper()
	admin := callerAdministratorWithLoginCookie
	var current workrequests.Revision
	body := fmt.Sprintf(`{"title":"Review","instructions":"Check the thread","assignee_id":%q,"issue_id":%q}`, accessTestAdministratorID, issueID)
	test.mustDecode(t, test.call(t, admin, "POST", "/work-requests", body), 201, &current)
	path := "/work-requests/" + current.ID
	test.mustDecode(t, test.call(t, admin, "PATCH", path, `{"expected_revision":1,"status":"accepted"}`), 200, &current)
	path += "/run-agent"
	data, err := json.Marshal(options)
	if err != nil {
		t.Fatal(err)
	}
	command := `{"expected_revision":2,"options":` + string(data) + `}`
	test.mustDecode(t, test.call(t, admin, "POST", path, command), 200, &current)
	if current.Status != workrequests.InProgress || current.Action != "agent_started" {
		t.Fatalf("unexpected claim: %+v", current)
	}
	if repeat := test.call(t, admin, "POST", path, command); repeat.Code != 409 {
		t.Fatalf("repeated launch: %d", repeat.Code)
	}
	return path, current
}

func TestWorkRequestAgentRequiresAssignedAdministrator(t *testing.T) {
	test, operations := agentFixture(t)
	admin, member := callerAdministratorWithLoginCookie, callerMemberWithLoginCookie
	var request workrequests.Revision
	body := fmt.Sprintf(`{"title":"Review","instructions":"Check the thread","assignee_id":%q,"issue_id":%q}`, accessTestMemberID, test.seenCardID)
	test.mustDecode(t, test.call(t, admin, "POST", "/work-requests", body), 201, &request)
	path := "/work-requests/" + request.ID
	test.mustDecode(t, test.call(t, member, "PATCH", path, `{"expected_revision":1,"status":"accepted"}`), 200, &request)
	command := fmt.Sprintf(`{"expected_revision":2,"options":{"agent_id":%d,"model_id":"mock-model","board_id":%q}}`, operations.agent.ID, test.seenBoardID)
	for _, caller := range []accessTestCaller{admin, member, callerServiceTokenAlone} {
		response := test.call(t, caller, "POST", path+"/run-agent", command)
		if response.Code != 403 {
			t.Fatalf("%s: %d %s", caller.name, response.Code, response.Body)
		}
	}
	if ran, err := operations.queue.RunNext(t.Context()); err != nil || ran {
		t.Fatalf("refused review queued work: %t %v", ran, err)
	}
}

func TestWorkRequestAgentRejectsRemappedDevinInstance(t *testing.T) {
	test, operations := agentFixture(t)
	test.startReview(t, test.seenCardID, workrequests.AgentOptions{AgentID: operations.agent.ID, ModelID: "mock-model", BoardID: test.seenBoardID})
	other, err := test.server.harnessStore.GetInstance(test.instanceID)
	if err != nil {
		t.Fatal(err)
	}
	other.ID, other.Name = "other-instance", "Other"
	if err := test.server.harnessStore.CreateInstance(other); err != nil {
		t.Fatal(err)
	}
	test.server.oneShotRouter.InstanceByProvider = func() map[string]string {
		return map[string]string{"mock": other.ID}
	}
	operations.answer(t, "")
	if operations.calls != 0 {
		t.Fatal("a different Devin instance received the ticket")
	}
}

func TestWorkRequestAgentInternalNote(t *testing.T) {
	test, ops := agentFixture(t)
	admin := callerAdministratorWithLoginCookie
	if _, err := test.kanban.RecordCardEvent(&model.CardEvent{CardID: test.seenCardID, BoardID: test.seenBoardID, Kind: model.EventCardMoved, ClockState: model.ClockPaused}); err != nil {
		t.Fatal(err)
	}
	path, current := test.startReview(t, test.seenCardID, workrequests.AgentOptions{AgentID: ops.agent.ID, ModelID: "mock-model", BoardID: test.seenBoardID})
	poll := fmt.Sprintf(`{"expected_revision":%d}`, current.Revision)
	test.mustDecode(t, test.call(t, admin, "POST", path, poll), 200, &current)
	if ops.calls != 0 || current.Status != workrequests.InProgress {
		t.Fatal("pending poll started a second call")
	}
	ops.answer(t, `{"findings":"Paper jam","next_action":"Check tray","selections":{}}`)
	if ops.calls != 1 || !strings.Contains(ops.prompt, "please look at this") || strings.Contains(ops.prompt, "Salary review") {
		t.Fatalf("calls: %d, prompt: %s", ops.calls, ops.prompt)
	}
	if ran, err := ops.queue.RunNext(t.Context()); err != nil || ran {
		t.Fatalf("duplicate queued: %t %v", ran, err)
	}
	test.mustDecode(t, test.call(t, admin, "POST", path, poll), 200, &current)
	if current.Status != workrequests.Submitted || !strings.Contains(current.Response, "Check tray") {
		t.Fatalf("response: %+v", current)
	}
	if repeat := test.call(t, admin, "POST", path, poll); repeat.Code != 409 {
		t.Fatalf("repeated poll: %d", repeat.Code)
	}
	notes, err := test.kanban.ListCardNotes(test.seenCardID, "", "")
	if err != nil || len(notes) != 1 || notes[0].Visibility != model.NoteVisibilityInternal || notes[0].Actor != fmt.Sprintf("agent:%d", ops.agent.ID) || notes[0].Body != current.Response {
		t.Fatalf("notes: %+v %v", notes, err)
	}
	events, err := test.kanban.ListCardEvents(test.seenCardID, test.seenBoardID)
	if err != nil || events[len(events)-1].ClockState != model.ClockPaused {
		t.Fatalf("clock changed: %+v %v", events, err)
	}
}

func TestWorkRequestAgentRejectsUnsafeResults(t *testing.T) {
	test, ops := agentFixture(t)
	for _, answer := range []string{
		`{"findings":"Part","next_action":"Check","selections":{},"visibility":"requester"}`,
		`{"findings":"Part","next_action":"Check","selections":{}} {}`,
		`{"findings":"Part","next_action":"Check","selections":{"other":["bad"]}}`,
		`{"findings":"Stale","next_action":"Check","selections":{}}`,
	} {
		path, current := test.startReview(t, test.seenCardID, workrequests.AgentOptions{AgentID: ops.agent.ID, ModelID: "mock-model", BoardID: test.seenBoardID})
		ops.answer(t, answer)
		if strings.Contains(answer, "Stale") {
			if response := test.call(t, callerAdministratorThroughDash, "PATCH", "/issues/cards/"+test.seenCardID, `{"body":"changed meanwhile"}`); response.Code != 200 {
				t.Fatal(response.Body)
			}
		}
		poll := fmt.Sprintf(`{"expected_revision":%d}`, current.Revision)
		response := test.call(t, callerAdministratorWithLoginCookie, "POST", path, poll)
		if response.Code != 400 && response.Code != 409 {
			t.Fatalf("%d: %s", response.Code, response.Body)
		}
		notes, err := test.kanban.ListCardNotes(test.seenCardID, "", "")
		if err != nil || len(notes) != 0 {
			t.Fatalf("unsafe write: %+v %v", notes, err)
		}
	}
}

func TestWorkRequestAgentCannotWriteAfterCancellationOrDisable(t *testing.T) {
	test, ops := agentFixture(t)
	admin := callerAdministratorWithLoginCookie
	options := workrequests.AgentOptions{AgentID: ops.agent.ID, ModelID: "mock-model", BoardID: test.seenBoardID}
	for _, cancel := range []bool{true, false} {
		path, current := test.startReview(t, test.seenCardID, options)
		ops.answer(t, `{"findings":"Paper jam","next_action":"Check tray","selections":{}}`)
		if cancel {
			body := fmt.Sprintf(`{"expected_revision":%d,"status":"cancelled"}`, current.Revision)
			if response := test.call(t, admin, "PATCH", strings.TrimSuffix(path, "/run-agent"), body); response.Code != 200 {
				t.Fatal(response.Body)
			}
		} else {
			ops.agent.Enabled = false
			if err := test.server.agentStore.UpsertAgent(&ops.agent); err != nil {
				t.Fatal(err)
			}
		}
		poll := fmt.Sprintf(`{"expected_revision":%d}`, current.Revision)
		response := test.call(t, admin, "POST", path, poll)
		if cancel && response.Code != 409 || !cancel && !strings.Contains(response.Body.String(), "enabled agent") {
			t.Fatalf("unexpected refusal: %d %s", response.Code, response.Body)
		}
	}
	if notes, err := test.kanban.ListCardNotes(test.seenCardID, "", ""); err != nil || len(notes) != 0 {
		t.Fatalf("unauthorized notes: %+v %v", notes, err)
	}
}

func TestWorkRequestAgentOpensClassifiedTicket(t *testing.T) {
	test, ops := agentFixture(t)
	test.turnOn(t, config.SettingMailTicketIntakeEnabled)
	message := test.push(t, test.ingressCaller(t), "SRC-NEW", "new@demo.invalid", "")
	test.intakePass(t, `{"start_after_seq":0}`)
	row := test.intakeRowOf(t, message)
	taxonomy := msg.ClassificationTaxonomy{Name: "Desk", Axes: []msg.ClassificationAxis{{Name: "Team", Required: true, Values: []msg.ClassificationValue{{Name: "Support"}}}}}
	update, err := test.kanban.SetBoardTaxonomy(test.seenBoardID, 0, &taxonomy, accessTestAdministratorID)
	if err != nil {
		t.Fatal(err)
	}
	axis := update.Classification.Taxonomy.Axes[0]
	if _, err := test.kanban.SetBoardClassificationPolicy(test.seenBoardID, 0, map[string]msg.ClassificationAxisPolicy{axis.ID: {Mode: msg.ClassificationAxisModeAssisted}}, accessTestAdministratorID); err != nil {
		t.Fatal(err)
	}
	options := workrequests.AgentOptions{BoardID: test.seenBoardID, ColumnID: test.seenColumnID, IntakeID: row.ID, AgentID: ops.agent.ID, ModelID: "mock-model", Classify: true}
	badPath, bad := test.startReview(t, "", options)
	ops.answer(t, fmt.Sprintf(`{"findings":"Needs help","next_action":"Check","selections":{%q:["unknown"]}}`, axis.ID))
	if response := test.call(t, callerAdministratorWithLoginCookie, "POST", badPath, fmt.Sprintf(`{"expected_revision":%d}`, bad.Revision)); response.Code != 400 {
		t.Fatalf("invalid selection: %d %s", response.Code, response.Body)
	}
	if pending := test.intakeRowOf(t, message); pending.State != ticketmail.IntakePending {
		t.Fatalf("invalid result changed intake: %+v", pending)
	}
	path, current := test.startReview(t, "", options)
	ops.answer(t, fmt.Sprintf(`{"findings":"Needs help","next_action":"Check","selections":{%q:[%q]}}`, axis.ID, axis.Values[0].ID))
	poll := fmt.Sprintf(`{"expected_revision":%d}`, current.Revision)
	test.mustDecode(t, test.call(t, callerAdministratorWithLoginCookie, "POST", path, poll), 200, &current)
	var applied workrequests.AgentReceipt
	if err := json.Unmarshal([]byte(current.Note), &applied); err != nil {
		t.Fatal(err)
	}
	linked := test.intakeRowOf(t, message)
	if current.IssueID == "" || current.IssueID != linked.CardID || linked.State != ticketmail.IntakeLinked || current.Status != workrequests.Submitted {
		t.Fatalf("request: %+v intake: %+v", current, linked)
	}
	ticket, err := test.kanban.GetTicket(current.IssueID)
	if err != nil || ticket.SourceEntityRef != row.Locator || ticket.Channel != model.TicketChannelEmail {
		t.Fatalf("ticket: %+v %v", ticket, err)
	}
	detail, err := test.kanban.ClassificationDecisionDetail(test.seenBoardID, applied.DecisionID)
	if err != nil || len(detail.Reviews) != 0 || detail.Decision.CardID != current.IssueID || detail.Decision.Selections[axis.ID][0] != axis.Values[0].ID {
		t.Fatalf("decision: %+v %v", detail, err)
	}
	if received, sent, links := test.mailEventsOf(t, current.IssueID); received != 1 || sent != 0 || len(links) != 1 {
		t.Fatalf("mail events %d %d links %v", received, sent, links)
	}
}

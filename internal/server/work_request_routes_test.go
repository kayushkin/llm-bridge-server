package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/access/grants"
	"github.com/kayushkin/llm-bridge-server/internal/access/login"
	"github.com/kayushkin/llm-bridge-server/internal/access/principals"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/projects"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/workrequests"
	"github.com/kayushkin/llm-bridge-server/postgresstorage"
	"github.com/kayushkin/llm-bridge-server/postgresstorage/postgrestest"
	"github.com/kayushkin/llm-bridge/msg"
)

func enableTestWorkRequests(t *testing.T, server *Server) {
	t.Helper()
	module, err := workrequests.Module()
	if err != nil {
		t.Fatal(err)
	}
	server.EnableWorkRequests(postgrestest.NewDatabase(t, module).Open(module, postgresstorage.ScanTimestampsInUTC))
}

func TestWorkRequestHandoffAndReview(t *testing.T) {
	test := newKanbanTestServer(t)
	enableTestWorkRequests(t, test.server)
	manager := callerAdministratorWithLoginCookie
	employee := callerMemberWithLoginCookie
	targetCookie := loginCookieFrom(t, demoLogin(t, test.server, accessTestTargetID))
	target := accessTestCaller{"second employee", func(_ *accessTestServer, request *http.Request) {
		addLoginCookie(request, targetCookie)
	}}
	var current workrequests.Revision
	test.mustDecode(t, test.call(t, manager, "POST", "/work-requests",
		`{"title":"Review","instructions":"Find the cause","assignee_id":"`+accessTestMemberID+`"}`), 201, &current)
	if current.ID == "" || current.Revision != 1 || current.Status != workrequests.Requested || current.RequesterID != accessTestAdministratorID {
		t.Fatalf("created %+v", current)
	}
	path := "/work-requests/" + current.ID
	change := func(caller accessTestCaller, body string, status int) {
		t.Helper()
		response := test.call(t, caller, "PATCH", path, body)
		if response.Code != status {
			t.Fatalf("%s: %s = %d %s, want %d", caller.name, body, response.Code, response.Body, status)
		}
		if status == 200 {
			current = workrequests.Revision{}
			test.mustDecode(t, response, status, &current)
		}
	}
	change(manager, `{"expected_revision":1,"status":"accepted"}`, 403)
	change(employee, `{"expected_revision":1,"status":"submitted","response":"too early"}`, 409)
	change(employee, `{"expected_revision":1,"actor_id":"someone else","status":"accepted"}`, 400)
	change(employee, `{"expected_revision":1,"status":"accepted"}`, 200)
	change(employee, `{"expected_revision":1,"status":"declined"}`, 409)
	change(employee, `{"expected_revision":2,"status":"in_progress"}`, 200)
	change(employee, `{"expected_revision":3,"status":"submitted","response":"Found the cause"}`, 200)
	change(employee, `{"expected_revision":4,"status":"completed"}`, 403)
	change(manager, `{"expected_revision":4,"status":"changes_requested","note":"Check a second case"}`, 200)
	change(employee, `{"expected_revision":5,"assignee_id":"`+accessTestTargetID+`","note":"Handoff"}`, 200)
	if current.Status != workrequests.Requested || current.Response != "" {
		t.Fatalf("reassignment carried approval or a result: %+v", current)
	}
	for _, suffix := range []string{"", "/history"} {
		if response := test.call(t, employee, "GET", path+suffix, ""); response.Code != http.StatusNotFound {
			t.Fatalf("previous assignee can read %s: %d", suffix, response.Code)
		}
	}
	var inbox []workrequests.Revision
	test.mustDecode(t, test.call(t, employee, "GET", "/work-requests?assignee_id="+accessTestMemberID, ""), 200, &inbox)
	if len(inbox) != 0 {
		t.Fatalf("previous assignee sees stale work: %+v", inbox)
	}
	change(employee, `{"expected_revision":6,"status":"accepted"}`, 404)
	change(target, `{"expected_revision":6,"status":"accepted"}`, 200)
	change(manager, `{"expected_revision":7,"instructions":"Check both cases"}`, 200)
	change(target, `{"expected_revision":8,"status":"in_progress"}`, 409)
	change(target, `{"expected_revision":8,"status":"accepted"}`, 200)
	change(target, `{"expected_revision":9,"status":"submitted","response":"Both confirmed"}`, 200)
	change(manager, `{"expected_revision":10,"status":"completed"}`, 200)
	change(target, `{"expected_revision":11,"status":"in_progress"}`, 409)
	var history []workrequests.Revision
	test.mustDecode(t, test.call(t, manager, "GET", path+"/history", ""), 200, &history)
	if len(history) != 11 || history[3].Response != "Found the cause" || history[5].Note != "Handoff" ||
		history[5].ActorID != accessTestMemberID || history[9].ActorID != accessTestTargetID || history[10].Response != "Both confirmed" {
		t.Fatalf("history %+v", history)
	}
	for i, revision := range history {
		if revision.Revision != int64(i+1) || revision.RecordedAt.IsZero() {
			t.Fatalf("revision %d: %+v", i, revision)
		}
	}
}

func workRequestAgentCaller(t *testing.T, server *Server, session store.Session) accessTestCaller {
	t.Helper()
	if err := server.store.CreateSession(&session); err != nil {
		t.Fatal(err)
	}
	token := server.login.HarnessChildTokenSigner().EncodeSessionAgentToken(login.SessionAgentTokenClaims{
		PrincipalID: session.PrincipalID, SessionID: session.SessionID, ExpiresAt: time.Now().Add(time.Hour),
	})
	return accessTestCaller{"session agent", func(_ *accessTestServer, r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+token)
	}}
}

func TestWorkRequestAgentProposalNeedsHumanAcceptance(t *testing.T) {
	test := newKanbanTestServer(t)
	enableTestWorkRequests(t, test.server)
	session := store.Session{SessionID: "br_proposal", PrincipalID: accessTestAdministratorID,
		AgentID: "42", Harness: msg.HarnessDevin, State: string(msg.SessionRunning)}
	agent := workRequestAgentCaller(t, test.server, session)
	admin := callerAdministratorWithLoginCookie
	body := fmt.Sprintf(`{"title":"Review","instructions":"Check the thread","issue_id":%q,"assignee_id":%q}`, test.seenCardID, session.PrincipalID)
	var created workrequests.Revision
	test.mustDecode(t, test.call(t, agent, "POST", "/work-requests", body), 201, &created)
	path := "/work-requests/" + created.ID
	accept := `{"expected_revision":1,"status":"accepted"}`
	run := `{"expected_revision":1,"options":{}}`
	for _, attempt := range []struct{ method, path, body string }{
		{"GET", "/work-requests", ""}, {"GET", path, ""}, {"GET", path + "/history", ""},
		{"PATCH", path, accept}, {"POST", path + "/run-agent", run},
	} {
		if response := test.call(t, agent, attempt.method, attempt.path, attempt.body); response.Code != 403 {
			t.Fatalf("agent %s %s: %d %s", attempt.method, attempt.path, response.Code, response.Body)
		}
	}
	if response := test.call(t, admin, "POST", path+"/run-agent", run); response.Code != 409 {
		t.Fatalf("run before approval: %d %s", response.Code, response.Body)
	}
	var inbox []workrequests.Revision
	test.mustDecode(t, test.call(t, admin, "GET", "/work-requests?issue_id="+test.seenCardID+"&status=requested", ""), 200, &inbox)
	if len(inbox) != 1 || inbox[0].ID != created.ID || inbox[0].RequesterID != session.PrincipalID ||
		inbox[0].AssigneeID != session.PrincipalID || !slices.Equal(inbox[0].SessionIDs, []string{session.SessionID}) {
		t.Fatalf("pending proposal: %+v", inbox)
	}
	var accepted workrequests.Revision
	test.mustDecode(t, test.call(t, admin, "PATCH", path, accept), 200, &accepted)
	if accepted.Status != workrequests.Accepted || accepted.ActorID != session.PrincipalID {
		t.Fatalf("acceptance: %+v", accepted)
	}
	if response := test.call(t, agent, "POST", path+"/run-agent", `{"expected_revision":2,"options":{}}`); response.Code != http.StatusForbidden {
		t.Fatalf("agent ran accepted work: %d %s", response.Code, response.Body)
	}
	var submitted, completed workrequests.Revision
	test.mustDecode(t, test.call(t, admin, "PATCH", path, `{"expected_revision":2,"status":"submitted","response":"Done"}`), 200, &submitted)
	approve := `{"expected_revision":3,"status":"completed"}`
	if response := test.call(t, agent, "PATCH", path, approve); response.Code != http.StatusForbidden {
		t.Fatalf("agent approved submitted work: %d %s", response.Code, response.Body)
	}
	test.mustDecode(t, test.call(t, admin, "PATCH", path, approve), 200, &completed)
	var history []workrequests.Revision
	test.mustDecode(t, test.call(t, admin, "GET", path+"/history", ""), 200, &history)
	if len(history) != 4 || history[0].Action != "agent_proposed" || history[1].Action != "status_changed" || history[3].Status != workrequests.Completed {
		t.Fatalf("history: %+v", history)
	}
	want := workrequests.ProposingAgent{SessionID: session.SessionID, AgentID: session.AgentID, Harness: session.Harness}
	for _, revision := range append(history, created, inbox[0], accepted, submitted, completed) {
		if revision.ProposedBy == nil || *revision.ProposedBy != want {
			t.Fatalf("lost proposing agent: %+v", revision)
		}
	}
}

func TestWorkRequestAgentProposalRequiresLocalSession(t *testing.T) {
	test := newAccessTestServer(t)
	enableTestWorkRequests(t, test.server)
	session := store.Session{SessionID: "br_local", PrincipalID: accessTestAdministratorID,
		Harness: msg.HarnessMock, State: string(msg.SessionRunning)}
	agent := workRequestAgentCaller(t, test.server, session)
	body := fmt.Sprintf(`{"title":"Review","instructions":"Check","assignee_id":%q}`, session.PrincipalID)
	proxied := accessTestCaller{"public proxy", func(test *accessTestServer, request *http.Request) {
		agent.present(test, request)
		request.Header.Set("X-Forwarded-Proto", "https")
	}}
	if response := test.call(t, proxied, "POST", "/work-requests", body); response.Code != http.StatusForbidden {
		t.Fatalf("proposal through public proxy: %d %s", response.Code, response.Body)
	}

	peer, err := test.stores.Principals.Create(t.Context(), &principals.Principal{Kind: principals.KindPeer, DisplayName: "Peer"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := test.stores.Principals.Patch(t.Context(), peer.ID, principals.Patch{IsAdministrator: new(true)}); err != nil {
		t.Fatal(err)
	}
	if err := test.server.store.RecordSessionPeerOrigin(store.SessionPeerOrigin{
		SessionID: session.SessionID, PeerPrincipalID: peer.ID, RemotePrincipalID: "principal_000801",
	}); err != nil {
		t.Fatal(err)
	}
	if response := test.call(t, agent, "POST", "/work-requests", body); response.Code != http.StatusForbidden {
		t.Fatalf("proposal from an administrator peer: %d %s", response.Code, response.Body)
	}
}

func TestWorkRequestAgentProposalScope(t *testing.T) {
	test := newKanbanTestServer(t)
	enableTestWorkRequests(t, test.server)
	session := store.Session{SessionID: "br_member", PrincipalID: accessTestMemberID,
		Harness: msg.HarnessMock, State: string(msg.SessionRunning)}
	agent := workRequestAgentCaller(t, test.server, session)
	body := fmt.Sprintf(`{"title":"Inspect","instructions":"Check","assignee_id":%q`, session.PrincipalID)
	for _, attempt := range []struct {
		body string
		want int
	}{
		{fmt.Sprintf(`{"title":"Inspect","instructions":"Check","assignee_id":%q}`, accessTestTargetID), 403},
		{body + `,"session_id":"br_other"}`, 403},
		{body + `,"parent_request_id":"other"}`, 403},
		{body + `,"status":"accepted"}`, 400},
		{body + `,"proposed_by":{"agent_id":"other"}}`, 400},
		{body + fmt.Sprintf(`,"issue_id":%q}`, test.seenCardID), 403},
		{body + fmt.Sprintf(`,"issue_id":%q}`, test.unseenCardID), 404},
	} {
		if response := test.call(t, agent, "POST", "/work-requests", attempt.body); response.Code != attempt.want {
			t.Fatalf("%s: %d %s", attempt.body, response.Code, response.Body)
		}
	}
	var proposal workrequests.Revision
	test.mustDecode(t, test.call(t, agent, "POST", "/work-requests", body+`}`), 201, &proposal)
	if proposal.ProposedBy == nil || proposal.ProposedBy.AgentID != "" || proposal.ProposedBy.SessionID != session.SessionID {
		t.Fatalf("unnamed agent: %+v", proposal)
	}
	var human workrequests.Revision
	test.mustDecode(t, test.call(t, callerMemberWithLoginCookie, "POST", "/work-requests",
		body+fmt.Sprintf(`,"session_id":%q}`, session.SessionID)), 201, &human)
	if human.ProposedBy != nil || human.Action != "created" {
		t.Fatalf("session link mistaken for a proposal: %+v", human)
	}
}

func TestWorkRequestIssueGrants(t *testing.T) {
	test := newKanbanTestServer(t)
	enableTestWorkRequests(t, test.server)
	create := func(caller accessTestCaller, issue string) *httptest.ResponseRecorder {
		return test.call(t, caller, "POST", "/work-requests",
			fmt.Sprintf(`{"title":"Review","instructions":"Inspect","issue_id":%q,"assignee_id":%q}`, issue, accessTestMemberID))
	}
	if response := create(callerAdministratorThroughDash, test.unseenCardID); response.Code != 400 {
		t.Fatalf("assigned hidden ticket: %d %s", response.Code, response.Body)
	}
	if response := create(callerMemberThroughDash, test.seenCardID); response.Code != 403 {
		t.Fatalf("view-only user created ticket work: %d %s", response.Code, response.Body)
	}
	var created workrequests.Revision
	test.mustDecode(t, create(callerAdministratorThroughDash, test.seenCardID), 201, &created)
	var inbox []workrequests.Revision
	test.mustDecode(t, test.call(t, callerMemberWithLoginCookie, "GET",
		"/work-requests?issue_id="+test.seenCardID+"&status=requested", ""), 200, &inbox)
	if len(inbox) != 1 || inbox[0].ID != created.ID {
		t.Fatalf("inbox %+v", inbox)
	}
	access, err := test.stores.Grants.List(t.Context(), grants.Filter{PrincipalID: accessTestMemberID, ResourceID: test.seenBoardID})
	if err != nil || len(access) != 1 {
		t.Fatalf("board grants: %v, %v", access, err)
	}
	if _, err := test.stores.Grants.Revoke(t.Context(), access[0].ID); err != nil {
		t.Fatal(err)
	}
	if response := test.call(t, callerMemberWithLoginCookie, "GET", "/work-requests/"+created.ID+"/history", ""); response.Code != 404 {
		t.Fatalf("history after grant revoked: %d %s", response.Code, response.Body)
	}
	test.mustDecode(t, test.call(t, callerMemberWithLoginCookie, "GET", "/work-requests", ""), 200, &inbox)
	if len(inbox) != 0 {
		t.Fatalf("after revocation: %+v", inbox)
	}
}

func TestWorkRequestProjectLink(t *testing.T) {
	test := newAccessTestServer(t)
	module, err := projects.Module()
	if err != nil {
		t.Fatal(err)
	}
	store := projects.New(postgrestest.NewDatabase(t, module).Open(module))
	test.server.EnableProjects(&projects.Handlers{Store: store})
	enableTestWorkRequests(t, test.server)
	name := "Example project"
	project, err := store.CreateProject(projects.ProjectFields{Name: &name}, accessTestAdministratorID)
	if err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"project_id":%q,"title":"Follow up","instructions":"Review","assignee_id":%q}`, project.ID, accessTestMemberID)
	if response := test.call(t, callerMemberThroughDash, "POST", "/work-requests", body); response.Code != 403 {
		t.Fatalf("non-admin linked project: %d %s", response.Code, response.Body)
	}
	if response := test.call(t, callerAdministratorThroughDash, "POST", "/work-requests", body); response.Code != 201 {
		t.Fatalf("project link: %d %s", response.Code, response.Body)
	}
	response := test.call(t, callerMemberThroughDash, "GET", "/work-requests?project_id="+project.ID, "")
	var list []workrequests.Revision
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &list) != nil || len(list) != 1 || list[0].ProjectID != project.ID {
		t.Fatalf("project list: %d %s", response.Code, response.Body)
	}
}

func TestWorkRequestSessionAndConcurrentAcceptance(t *testing.T) {
	test := newGatedTestServer(t, nil)
	enableTestWorkRequests(t, test.server)
	requester := test.loginAs(t, firstTestPrincipalID)
	assignee := test.loginAs(t, secondTestPrincipalID)
	session := test.createSessionAs(t, assignee, secondTestPrincipalID)
	body := workrequests.Create{Details: workrequests.Details{
		Title: "Review", Instructions: "Inspect", AssigneeID: secondTestPrincipalID,
	}}
	response := test.requestAs(t, requester, "POST", "/work-requests", body)
	var created workrequests.Revision
	if response.Code != 201 || json.Unmarshal(response.Body.Bytes(), &created) != nil {
		t.Fatalf("create: %d %s", response.Code, response.Body)
	}
	path := "/work-requests/" + created.ID
	link := workrequests.Change{ExpectedRevision: 1, SessionID: session.SessionID}
	if response := test.requestAs(t, requester, "PATCH", path, link); response.Code != 404 {
		t.Fatalf("linked someone else's session: %d %s", response.Code, response.Body)
	}
	if response := test.requestAs(t, assignee, "PATCH", path, link); response.Code != 200 {
		t.Fatalf("link: %d %s", response.Code, response.Body)
	}
	if response := test.requestAs(t, requester, "GET", "/sessions/"+session.SessionID, nil); response.Code != 404 {
		t.Fatalf("link granted session access: %d", response.Code)
	}
	admin := test.createSessionAs(t, test.loginAs(t, administratorTestPrincipalID), administratorTestPrincipalID)
	if response := test.requestWithBearer(t, test.sessionAgentTokenFor(t, admin), "GET", path); response.Code != 403 {
		t.Fatalf("administrator's agent read work: %d %s", response.Code, response.Body)
	}
	results := make(chan int, 2)
	for range 2 {
		go func() {
			results <- test.requestAs(t, assignee, "PATCH", path, workrequests.Change{
				ExpectedRevision: 2, Status: workrequests.Accepted,
			}).Code
		}()
	}
	codes := []int{<-results, <-results}
	slices.Sort(codes)
	if !slices.Equal(codes, []int{200, 409}) {
		t.Fatalf("two approvals: %v", codes)
	}
	body.ParentRequestID = created.ID
	if response := test.requestAs(t, assignee, "POST", "/work-requests", body); response.Code != 201 {
		t.Fatalf("follow-up: %d %s", response.Code, response.Body)
	}
}

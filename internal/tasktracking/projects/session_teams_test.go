package projects

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge/msg"
)

// teamsNow is the time the teams of these tests are read at.
var teamsNow = time.Unix(1_790_000_000, 0)

// teamChat is an open chat, changed some hours ago.
func teamChat(id string, hoursQuiet int) BridgeTeamSession {
	return BridgeTeamSession{SessionID: id, DisplayName: "Chat " + id, Type: bridgeSessionTypeInteractive, Purpose: bridgeSessionPurposeChat, Origin: "frontend", State: "idle",
		CreatedAt: teamsNow.Add(-48 * time.Hour), UpdatedAt: teamsNow.Add(-time.Duration(hoursQuiet) * time.Hour)}
}

// teamWorker is a session an agent of manager runs, at work.
func teamWorker(id, manager string) BridgeTeamSession {
	session := teamChat(id, 0)
	session.Type, session.Purpose, session.Origin, session.ManagerSessionID = bridgeSessionTypeAutonomous, "delegate", "bridge-agent", manager
	session.State, session.Working, session.SpendUSD = "tool_running", true, 1
	return session
}

// teamSubagent is a part of its parent's own turn.
func teamSubagent(id, parent string) BridgeTeamSession {
	session := teamWorker(id, parent)
	session.Type, session.ControlledBy = "system", msg.ControlledByHarness
	return session
}

func linkedReader(records sessionTeamRecords, sessions ...BridgeTeamSession) *sessionTeamsReader {
	records.sessions = map[string]BridgeTeamSession{}
	for _, session := range sessions {
		records.sessions[session.SessionID] = session
	}
	reader := &sessionTeamsReader{records: records, linkFromConfidence: 0.9, now: teamsNow}
	reader.link()
	return reader
}

// managingMessages is what a lead that wrote n managing messages left behind.
func managingMessages(writer string, n int) []sessionMessagesFrom {
	return []sessionMessagesFrom{{WrittenBySessionID: writer, Messages: n, Managing: n, FirstManaging: sessionToSessionMessage{EventID: 7, OpeningWords: "This is the managing session", SentAt: 70}}}
}

func TestEachBasisLinksASessionToItsLeadAndTheStrongestStands(t *testing.T) {
	byButton, fork := teamChat("button", 0), teamChat("fork", 0)
	byButton.StartedByButtonInSessionID = "lead"
	fork.ForkedFromSessionID, fork.StartedByButtonInSessionID = "other", "lead"
	opening := sessionToSessionMessage{EventID: 3, OpeningWords: "Build the search half", SentAt: 30}
	reader := linkedReader(sessionTeamRecords{
		messages: map[string][]sessionMessagesFrom{
			"recruited":     managingMessages("lead", 4),
			"kept_informed": managingMessages("lead", 3),
			"opened":        {{WrittenBySessionID: "lead", Messages: 1, Opening: &opening}},
		},
		decisions: map[string][]SessionTeamDecision{
			"placed":    {{Number: 1, SessionID: "placed", LeadSessionID: "lead", Answer: SessionTeamAnswerPartOf}, {Number: 5, SessionID: "placed", LeadSessionID: "other", Answer: SessionTeamAnswerPartOf, DecidedBy: "principal_000001"}},
			"taken_out": {{Number: 2, SessionID: "taken_out", LeadSessionID: "lead", Answer: SessionTeamAnswerNotPartOf}},
		},
		judgements: map[string]sessionTeamJudgement{
			"judged": {LeadSessionID: "lead", Confidence: 0.9, Why: "It builds one part."},
			"asked":  {LeadSessionID: "lead", Confidence: 0.85},
			"button": {LeadSessionID: "other", Confidence: 1},
		},
	}, teamChat("lead", 0), teamChat("other", 0), teamWorker("worker", "lead"), teamWorker("taken_out", "lead"), byButton, fork, teamChat("recruited", 0),
		teamChat("kept_informed", 0), teamChat("opened", 0), teamChat("placed", 0), teamChat("judged", 0), teamChat("asked", 0), teamWorker("orphan", "long_gone"))

	for sessionID, want := range map[string]SessionTeamLink{
		"worker":        {LeadSessionID: "lead", Basis: SessionTeamLinkRunBy, At: teamsNow.Add(-48 * time.Hour).Unix()},
		"button":        {LeadSessionID: "lead", Basis: SessionTeamLinkStartedByButton, At: teamsNow.Add(-48 * time.Hour).Unix()},
		"fork":          {LeadSessionID: "lead", Basis: SessionTeamLinkStartedByButton, At: teamsNow.Add(-48 * time.Hour).Unix()},
		"recruited":     {LeadSessionID: "lead", Basis: SessionTeamLinkRecruited, EventID: 7, Words: "This is the managing session", At: 70},
		"opened":        {LeadSessionID: "lead", Basis: SessionTeamLinkOpenedBy, EventID: 3, Words: "Build the search half", At: 30},
		"placed":        {LeadSessionID: "other", Basis: SessionTeamLinkByAPerson, DecidedBy: "principal_000001"},
		"judged":        {LeadSessionID: "lead", Basis: SessionTeamLinkJudged, Words: "It builds one part.", Confidence: 0.9},
		"kept_informed": {}, "taken_out": {}, "asked": {}, "orphan": {}, "lead": {},
	} {
		if got := reader.links[sessionID]; got != want {
			t.Errorf("%s: linked %+v, want %+v", sessionID, got, want)
		}
	}
	questions := reader.questions(SessionTeamAskFromConfidence)
	if len(questions) != 1 || questions[0].SessionID != "asked" || questions[0].LeadName != "Chat lead" {
		t.Errorf("questions: %+v", questions)
	}
}

func TestALeadWithATeamOfItsOwnIsNotRecruited(t *testing.T) {
	sessions := []BridgeTeamSession{teamChat("lead", 0), teamChat("second", 0)}
	for number := range sessionsOfItsOwnThatMakeALead {
		sessions = append(sessions, teamWorker(fmt.Sprintf("worker_%d", number), "second"))
	}
	messages := map[string][]sessionMessagesFrom{"second": managingMessages("lead", 30)}
	if link := linkedReader(sessionTeamRecords{messages: messages}, sessions...).links["second"]; link.LeadSessionID != "" {
		t.Errorf("a lead of its own was recruited: %+v", link)
	}
	if link := linkedReader(sessionTeamRecords{messages: messages}, sessions[:len(sessions)-1]...).links["second"]; link.LeadSessionID != "lead" {
		t.Errorf("a chat that ran a few sessions was not recruited: %+v", link)
	}
	placed := map[string][]SessionTeamDecision{"second": {{Number: 1, LeadSessionID: "lead", Answer: SessionTeamAnswerPartOf}}}
	if link := linkedReader(sessionTeamRecords{messages: messages, decisions: placed}, sessions...).links["second"]; link.Basis != SessionTeamLinkByAPerson {
		t.Errorf("a person's word did not stand: %+v", link)
	}
}

func TestOfARingOfClaimsTheWeakestGivesWay(t *testing.T) {
	first, second, third := teamChat("first", 0), teamChat("second", 0), teamChat("third", 0)
	first.ForkedFromSessionID = "third"
	second.StartedByButtonInSessionID = "first"
	third.StartedByButtonInSessionID = "second"
	reader := linkedReader(sessionTeamRecords{}, first, second, third)
	if reader.links["first"].LeadSessionID != "" || reader.links["second"].LeadSessionID != "first" || reader.links["third"].LeadSessionID != "second" {
		t.Errorf("links: %+v", reader.links)
	}
}

func TestATeamHoldsChatsAtEveryDepthAndHelpersUnderWhoRunsThem(t *testing.T) {
	split := teamChat("split", 0)
	split.StartedByButtonInSessionID = "member"
	member := teamChat("member", 0)
	member.ForkedFromSessionID = "lead"
	reader := linkedReader(sessionTeamRecords{judgements: map[string]sessionTeamJudgement{
		"worker": {Title: "Roof kit", Role: SessionTeamRoleSolo, DoingNow: "painting tiles"}, "member": {Title: "Another name", Role: SessionTeamRolePipeline}}},
		teamChat("lead", 0), member, split, teamWorker("worker", "lead"), teamWorker("under_member", "member"), teamWorker("deeper", "under_member"),
		teamSubagent("part_of_lead", "lead"), teamSubagent("part_of_deeper", "deeper"), teamChat("alone", 0))
	teams := reader.teams()
	if len(teams) != 1 || teams[0].Lead.SessionID != "lead" || teams[0].Lead.Role != SessionTeamRoleLead {
		t.Fatalf("teams: %+v", teams)
	}
	got := map[string]SessionTeamMember{"lead": teams[0].Lead}
	for _, member := range teams[0].Members {
		got[member.SessionID] = member
	}
	if len(got) != 4 {
		t.Errorf("members: %+v", teams[0].Members)
	}
	if got["lead"].Helpers != 1 || got["member"].Helpers != 3 || got["member"].HelpersWorking != 3 || got["member"].SpendUSD != 3 || got["split"].Helpers != 0 {
		t.Errorf("helpers: %+v", got)
	}
	// A chat keeps the name a person knows it by; a worker takes the model's.
	if got["member"].Name != "Chat member" || got["member"].Role != SessionTeamRolePipeline {
		t.Errorf("member: %+v", got["member"])
	}
	if got["worker"].Name != "Roof kit" || got["worker"].Role != SessionTeamRoleWorker || got["worker"].DoingNow != "painting tiles" || got["worker"].IsChat {
		t.Errorf("worker: %+v", got["worker"])
	}
}

func TestATeamNeedsTwoAtWorkOrAChatBesideAnother(t *testing.T) {
	putAway := func(session BridgeTeamSession) BridgeTeamSession {
		session.PutAway, session.Working = true, false
		return session
	}
	forkOf := func(id, lead string) BridgeTeamSession {
		session := teamChat(id, 0)
		session.ForkedFromSessionID = lead
		return session
	}
	for name, test := range map[string]struct {
		sessions []BridgeTeamSession
		want     []string
	}{
		"one helper":                     {[]BridgeTeamSession{teamChat("lead", 0), teamWorker("a", "lead")}, nil},
		"one helper, others done":        {[]BridgeTeamSession{teamChat("lead", 0), teamWorker("a", "lead"), putAway(teamWorker("b", "lead"))}, nil},
		"two helpers":                    {[]BridgeTeamSession{teamChat("lead", 0), teamWorker("a", "lead"), teamWorker("b", "lead")}, []string{"lead"}},
		"a harness's own subagents":      {[]BridgeTeamSession{teamChat("lead", 0), teamSubagent("a", "lead"), teamSubagent("b", "lead")}, nil},
		"one fork":                       {[]BridgeTeamSession{teamChat("lead", 0), forkOf("a", "lead")}, nil},
		"a fork beside a finished one":   {[]BridgeTeamSession{teamChat("lead", 0), forkOf("a", "lead"), putAway(forkOf("b", "lead"))}, []string{"lead"}},
		"everyone done":                  {[]BridgeTeamSession{teamChat("lead", 0), putAway(forkOf("a", "lead")), putAway(forkOf("b", "lead"))}, nil},
		"the lead put away":              {[]BridgeTeamSession{putAway(teamChat("lead", 0)), forkOf("a", "lead"), forkOf("b", "lead")}, nil},
		"put away in between, both open": {[]BridgeTeamSession{teamChat("lead", 0), putAway(forkOf("middle", "lead")), forkOf("a", "middle")}, []string{"lead"}},
	} {
		var got []string
		for _, team := range linkedReader(sessionTeamRecords{}, test.sessions...).teams() {
			got = append(got, team.Lead.SessionID)
		}
		if !slices.Equal(got, test.want) {
			t.Errorf("%s: teams under %v, want %v", name, got, test.want)
		}
	}
}

func TestAChatIsFinishedOnlyOnceJudgedQuietAndUnwrittenIn(t *testing.T) {
	judgedAt := teamsNow.Add(-90 * time.Minute).Unix()
	finished := map[string]sessionTeamJudgement{"chat": {Finished: true, JudgedAt: judgedAt, ConfirmedAt: judgedAt}}
	working, asking, awayWithQuestion := teamChat("chat", 2), teamChat("chat", 2), teamChat("chat", 2)
	working.Working = true
	asking.WaitsOnAPerson = true
	awayWithQuestion.WaitsOnAPerson, awayWithQuestion.PutAway = true, true
	ended := teamWorker("chat", "lead")
	ended.Working, ended.Ended = false, true
	away := teamChat("chat", 0)
	away.PutAway = true
	for name, test := range map[string]struct {
		session BridgeTeamSession
		records sessionTeamRecords
		want    string
	}{
		"judged and quiet":       {teamChat("chat", 2), sessionTeamRecords{judgements: finished}, SessionFinishedJudged},
		"not judged":             {teamChat("chat", 2), sessionTeamRecords{}, ""},
		"quiet for too short":    {teamChat("chat", 0), sessionTeamRecords{judgements: finished}, ""},
		"written in since":       {teamChat("chat", 2), sessionTeamRecords{judgements: finished, lastWrittenAt: map[string]int64{"chat": judgedAt + 1}}, ""},
		"at work again":          {working, sessionTeamRecords{judgements: finished}, ""},
		"a question waits":       {asking, sessionTeamRecords{judgements: finished}, ""},
		"put away":               {away, sessionTeamRecords{}, SessionFinishedPutAway},
		"put away with question": {awayWithQuestion, sessionTeamRecords{}, ""},
		"an agent's run ended":   {ended, sessionTeamRecords{}, SessionFinishedEnded},
		"a person said it is not": {teamChat("chat", 2), sessionTeamRecords{judgements: finished,
			decisions: map[string][]SessionTeamDecision{"chat": {{Number: 1, Answer: SessionTeamAnswerNotFinished}}}}, ""},
	} {
		if _, because := linkedReader(test.records, test.session).finished(test.session); because != test.want {
			t.Errorf("%s: finished because %q, want %q", name, because, test.want)
		}
	}
}

func TestWhatSaysTheWriterManagesTheChat(t *testing.T) {
	for text, want := range map[string]bool{
		"This is the managing session (br_1), not the operator. Land it now.":                                        true,
		"Hello. I am your lead agent for the release.":                                                               true,
		"From now on I manage this chat, so report to me.":                                                           true,
		"This is a session, not the operator: the one that manages the night work. A favor, if it costs you little.": false,
		"Fix the session manager": false,
		strings.Repeat("Long preamble. ", 30) + "This is the managing session.": false,
	} {
		if got := saysTheWriterManagesIt(text); got != want {
			t.Errorf("%q: %v, want %v", text, got, want)
		}
	}
}

// teamService is session teams over a store and the memory bridge.
func teamService(t *testing.T, bridge *memoryBridge) *SessionTeamService {
	t.Helper()
	store := newTestStore(t)
	store.now = func() time.Time { return teamsNow }
	return &SessionTeamService{Store: store, Owners: &Owners{Bridge: bridge, Clock: func() time.Time { return teamsNow }},
		ModelRole: func() string { return "balanced" }, LinkFromConfidence: func() float64 { return 0.9 }}
}

// answeringSessionTeams is a model that answers the verdicts for the sessions
// it is shown, and a plain one for any session it has no verdict for.
func answeringSessionTeams(t *testing.T, verdicts map[string]sessionTeamVerdict) func(msg.OneShotRequest) (msg.OneShotResponse, error) {
	return func(request msg.OneShotRequest) (msg.OneShotResponse, error) {
		var answered []sessionTeamVerdict
		for _, line := range strings.Split(request.Prompt, "\n") {
			var shown struct {
				ID string `json:"id"`
			}
			if !strings.HasPrefix(line, "{") {
				continue
			}
			if err := json.Unmarshal([]byte(line), &shown); err != nil {
				t.Errorf("line %q: %v", line, err)
			}
			verdict, known := verdicts[shown.ID]
			if !known {
				verdict = sessionTeamVerdict{Title: "Plain", Role: SessionTeamRoleSolo}
			}
			verdict.ID = shown.ID
			answered = append(answered, verdict)
		}
		parsed, err := json.Marshal(map[string]any{"sessions": answered})
		return msg.OneShotResponse{Model: "made-up-model", Parsed: parsed}, err
	}
}

func TestAPassJudgesTheOpenChatsOnceUntilTheyChange(t *testing.T) {
	away := teamChat("away", 0)
	away.PutAway = true
	bridge := &memoryBridge{briefs: map[string]msg.SessionBriefView{}, teamSessions: []BridgeTeamSession{teamChat("lead", 2), teamChat("part", 2), teamWorker("worker", "lead"), teamSubagent("sub", "lead"), away},
		assistant: []memoryAssistantText{{sessionID: "worker", text: "The tiles are painted."}}}
	bridge.oneShot = answeringSessionTeams(t, map[string]sessionTeamVerdict{
		"part":   {Title: "A title that is far too long to fit", Role: SessionTeamRoleWorker, Finished: true, LeadID: "lead", Confidence: 0.83, Why: "It builds one part."},
		"worker": {Title: "Tiles", Role: SessionTeamRoleWorker, DoingNow: "painting", LeadID: "part", Confidence: 1},
	})
	service := teamService(t, bridge)
	ctx := context.Background()
	pass, looked, err := service.RunWhenChanged(ctx, 15*time.Minute)
	if err != nil || !looked || pass.ChatsShown != 3 || pass.ChatsChanged != 3 || pass.Model != "made-up-model" {
		t.Fatalf("first pass: %+v %v", pass, err)
	}
	if prompt := bridge.calls[0].Prompt; !strings.Contains(prompt, `"works_for":"lead"`) || !strings.Contains(prompt, "The tiles are painted.") || strings.Contains(prompt, `"sub"`) {
		t.Errorf("prompt: %s", prompt)
	}
	judgements, err := service.Store.sessionTeamJudgements(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if part := judgements["part"]; part.Title != "A title that is far too " || part.Confidence != 0.85 || part.LeadSessionID != "lead" || !part.Finished {
		t.Errorf("part: %+v", part)
	}
	// A record places the worker, so the model's word on its lead is not kept.
	if worker := judgements["worker"]; worker.LeadSessionID != "" || worker.Confidence != 0 || worker.DoingNow != "painting" {
		t.Errorf("worker: %+v", worker)
	}

	// Too soon, then unchanged, then changed.
	later := teamsNow
	service.Owners.Clock = func() time.Time { return later }
	later = teamsNow.Add(14 * time.Minute)
	if pass, looked, err := service.RunWhenChanged(ctx, 15*time.Minute); looked || err != nil {
		t.Errorf("a pass ran after 14 minutes: %+v %v", pass, err)
	}
	later = teamsNow.Add(16 * time.Minute)
	if pass, looked, err := service.RunWhenChanged(ctx, 15*time.Minute); looked || err != nil {
		t.Errorf("a pass read an unchanged list: %+v %v", pass, err)
	}
	bridge.assistant = append(bridge.assistant, memoryAssistantText{sessionID: "worker", text: "Now the gutters."})
	pass, looked, err = service.RunWhenChanged(ctx, 15*time.Minute)
	if err != nil || !looked || pass.ChatsChanged != 0 {
		t.Errorf("the pass over a changed list: %+v %v", pass, err)
	}
	if !strings.Contains(bridge.calls[1].Prompt, `"title_last_time":"Tiles"`) {
		t.Errorf("the model was not shown its last answer: %s", bridge.calls[1].Prompt)
	}
	if judgements, err = service.Store.sessionTeamJudgements(ctx); err != nil || judgements["worker"].JudgedAt != teamsNow.Unix() || judgements["worker"].ConfirmedAt != later.Unix() {
		t.Errorf("the same answer again: %+v %v", judgements["worker"], err)
	}
	teams, err := service.Teams(ctx, "")
	if err != nil || len(teams.Questions) != 0 || !slices.Equal(teams.FinishedSessionIDs, []string{"part"}) {
		t.Errorf("a finished chat is asked about no more: %+v %v", teams, err)
	}
}

func TestAPassThatFailsKeepsNothingAndIsTriedAgain(t *testing.T) {
	bridge := &memoryBridge{briefs: map[string]msg.SessionBriefView{}, teamSessions: []BridgeTeamSession{teamChat("one", 2), teamChat("two", 2)}}
	service := teamService(t, bridge)
	ctx := context.Background()
	for name, parsed := range map[string]string{
		"a session left out":      `{"sessions":[{"id":"one","title":"One","role":"solo"}]}`,
		"a session never shown":   `{"sessions":[{"id":"three","title":"Three","role":"solo"}]}`,
		"a session twice":         `{"sessions":[{"id":"one","title":"One","role":"solo"},{"id":"one","title":"One","role":"solo"}]}`,
		"a lead never shown":      `{"sessions":[{"id":"one","title":"One","role":"solo","lead_id":"three"},{"id":"two","title":"Two","role":"solo"}]}`,
		"a role that is not one":  `{"sessions":[{"id":"one","title":"One","role":"boss"},{"id":"two","title":"Two","role":"solo"}]}`,
		"odds that are not odds":  `{"sessions":[{"id":"one","title":"One","role":"solo","confidence":90},{"id":"two","title":"Two","role":"solo"}]}`,
		"an answer of its making": `[]`,
	} {
		bridge.oneShot = func(msg.OneShotRequest) (msg.OneShotResponse, error) {
			return msg.OneShotResponse{Model: "made-up-model", Parsed: json.RawMessage(parsed)}, nil
		}
		if pass, looked, err := service.Run(ctx); err == nil || !looked || pass.Error == "" {
			t.Errorf("%s: %+v %v", name, pass, err)
		}
		if judgements, err := service.Store.sessionTeamJudgements(ctx); err != nil || len(judgements) != 0 {
			t.Errorf("%s: kept %+v %v", name, judgements, err)
		}
	}
	// The same list is read again once the last look at it failed.
	bridge.oneShot = answeringSessionTeams(t, nil)
	service.Owners.Clock = func() time.Time { return teamsNow.Add(time.Hour) }
	if pass, looked, err := service.RunWhenChanged(ctx, time.Minute); err != nil || !looked || pass.Error != "" {
		t.Errorf("after a failure: %+v %v", pass, err)
	}
}

func TestSessionTeamRoutes(t *testing.T) {
	fork := teamChat("br_2", 0)
	fork.ForkedFromSessionID = "br_1"
	second := teamChat("br_3", 0)
	second.StartedByButtonInSessionID = "br_1"
	away := fork
	away.SessionID, away.PutAway = "br_4", true
	away.ForkedFromSessionID = "br_9"
	oldLead := teamChat("br_9", 400)
	oldLead.PutAway = true
	bridge := &memoryBridge{teamSessions: []BridgeTeamSession{teamChat("br_1", 0), fork, second, away, oldLead}, sessions: map[string]BridgeSession{}}
	for _, session := range bridge.teamSessions {
		bridge.sessions[session.SessionID] = BridgeSession{SessionID: session.SessionID, CreatedAt: session.CreatedAt}
	}
	service := teamService(t, bridge)
	mux := http.NewServeMux()
	RegisterHandlers(mux, &Handlers{Store: service.Store, Owners: service.Owners, SessionTeams: service})
	call := func(method, path, body string, wantStatus int, target any) {
		t.Helper()
		recorder := httptest.NewRecorder()
		mux.ServeHTTP(recorder, httptest.NewRequest(method, path, strings.NewReader(body)))
		if recorder.Code != wantStatus {
			t.Fatalf("%s %s %s: %d %s", method, path, body, recorder.Code, recorder.Body)
		}
		if target != nil {
			if err := json.Unmarshal(recorder.Body.Bytes(), target); err != nil {
				t.Fatal(err)
			}
		}
	}
	members := func(path string) []string {
		t.Helper()
		var teams SessionTeams
		call("GET", path, "", http.StatusOK, &teams)
		ids := []string{}
		for _, team := range teams.Teams {
			for _, member := range team.Members {
				ids = append(ids, team.Lead.SessionID+">"+member.SessionID)
			}
		}
		return ids
	}
	if got := members("/session-teams"); !slices.Equal(got, []string{"br_1>br_2", "br_1>br_3"}) {
		t.Errorf("teams: %v", got)
	}
	if got := members("/session-teams?lead_session_id=br_9"); !slices.Equal(got, []string{"br_9>br_4"}) {
		t.Errorf("a team that ended, by its lead: %v", got)
	}
	call("GET", "/session-teams?lead_session_id=br_404", "", http.StatusNotFound, nil)

	var decision SessionTeamDecision
	call("POST", "/session-teams/decisions", `{"session_id":"br_2","lead_session_id":"br_1","answer":"not_part_of","decided_by":"principal_000001"}`, http.StatusCreated, &decision)
	if decision.Number == 0 || decision.DecidedAt != teamsNow.Unix() {
		t.Errorf("decision: %+v", decision)
	}
	if got := members("/session-teams"); len(got) != 0 {
		t.Errorf("after one was taken out, one is no team: %v", got)
	}
	call("POST", "/session-teams/decisions", `{"session_id":"br_2","lead_session_id":"br_1","answer":"withdrawn","decided_by":"principal_000001"}`, http.StatusCreated, nil)
	if got := members("/session-teams"); len(got) != 2 {
		t.Errorf("after the word was taken back: %v", got)
	}
	for body, status := range map[string]int{
		`{"session_id":"br_2","lead_session_id":"br_2","answer":"part_of","decided_by":"principal_000001"}`:   http.StatusBadRequest,
		`{"session_id":"br_2","answer":"part_of","decided_by":"principal_000001"}`:                            http.StatusBadRequest,
		`{"session_id":"br_2","lead_session_id":"br_1","answer":"perhaps","decided_by":"principal_000001"}`:   http.StatusBadRequest,
		`{"session_id":"br_2","lead_session_id":"br_1","answer":"part_of"}`:                                   http.StatusBadRequest,
		`{"session_id":"br_404","lead_session_id":"br_1","answer":"part_of","decided_by":"principal_000001"}`: http.StatusNotFound,
		`{"session_id":"br_2","lead":"br_1","answer":"part_of","decided_by":"principal_000001"}`:              http.StatusBadRequest,
	} {
		call("POST", "/session-teams/decisions", body, status, nil)
	}
}

func TestTheRecorderKeepsWhatSessionsWroteToEachOther(t *testing.T) {
	store := newTestStore(t)
	sent := time.Unix(1_780_000_000, 0)
	chat := BridgeSession{Type: "interactive", Purpose: "chat", Origin: "frontend", PrincipalID: "principal_000001"}
	bridge := &memoryBridge{sessions: map[string]BridgeSession{"opened": chat, "recruited": chat, "writer": chat}, messages: []BridgeUserMessage{
		{EventID: 1, SessionID: "opened", RecordedAt: sent, SenderPrincipalID: "principal_000001", SenderSessionID: "writer", Text: "Build the\nsearch half."},
		{EventID: 2, SessionID: "recruited", RecordedAt: sent, SenderPrincipalID: "principal_000001", Text: "Fix the build"},
		{EventID: 3, SessionID: "recruited", RecordedAt: sent, SenderPrincipalID: "principal_000001", SenderSessionID: "writer", Text: "This is the managing session. Hold the release."},
		{EventID: 4, SessionID: "writer", RecordedAt: sent, SenderPrincipalID: "principal_000001", SenderSessionID: "writer", Text: "A note to itself"},
	}}
	recorder := &PersonResponseRecorder{Store: store, Owners: &Owners{Bridge: bridge}, OwnerOfUnownedHistory: func() string { return "" }, EventIDsPerRead: 100, ReadsPerPass: 5}
	if report, err := recorder.Run(context.Background()); err != nil || report.Recorded != 1 || report.Skipped[skippedWrittenByAnotherSession] != 3 {
		t.Fatalf("pass: %+v %v", report, err)
	}
	messages, err := store.sessionMessagesByReceiver(context.Background())
	if err != nil || len(messages) != 2 {
		t.Fatalf("messages: %+v %v", messages, err)
	}
	if opened := messages["opened"][0]; opened.Opening == nil || opened.Opening.OpeningWords != "Build the search half." || opened.Managing != 0 {
		t.Errorf("opened: %+v", opened)
	}
	if recruited := messages["recruited"][0]; recruited.Opening != nil || recruited.Managing != 1 || recruited.FirstManaging.EventID != 3 {
		t.Errorf("recruited: %+v", recruited)
	}

	// A message found later to be a session's joins them, and leaves again
	// when the mark is taken back.
	responses, err := store.PersonResponses(PersonResponseFilter{SessionID: "recruited"})
	if err != nil || len(responses) != 1 {
		t.Fatalf("responses: %+v %v", responses, err)
	}
	mark := SessionWrittenMark{PersonResponseIDs: []string{responses[0].ID}, SessionWritten: true, Reason: "its opening words", WrittenBySessionID: "writer", MarkedBy: "principal_000001"}
	for range 2 {
		if _, err := store.MarkPersonResponsesSessionWritten(mark); err != nil {
			t.Fatal(err)
		}
		if messages, err = store.sessionMessagesByReceiver(context.Background()); err != nil || messages["recruited"][0].Messages != 2 || messages["recruited"][0].Opening == nil {
			t.Errorf("after the mark: %+v %v", messages["recruited"], err)
		}
	}
	mark.SessionWritten = false
	if _, err := store.MarkPersonResponsesSessionWritten(mark); err != nil {
		t.Fatal(err)
	}
	if messages, err = store.sessionMessagesByReceiver(context.Background()); err != nil || messages["recruited"][0].Messages != 1 {
		t.Errorf("after the mark was taken back: %+v %v", messages["recruited"], err)
	}
}

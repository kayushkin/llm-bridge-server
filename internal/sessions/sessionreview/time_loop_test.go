package sessionreview

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	sessionlogstore "github.com/kayushkin/llm-bridge-server/internal/sessionlog/store"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

// fakeTimings stands in for the session log's timing reads.
type fakeTimings struct {
	active []sessionlogstore.ActiveSession
	events map[string][]sessionlogstore.TimingEvent
	reads  []string
}

func (timings *fakeTimings) SessionsActiveSince(since time.Time) ([]sessionlogstore.ActiveSession, error) {
	listed := []sessionlogstore.ActiveSession{}
	for _, session := range timings.active {
		if !session.LastActive.Before(since) {
			listed = append(listed, session)
		}
	}
	sort.Slice(listed, func(i, j int) bool { return listed[i].LastActive.After(listed[j].LastActive) })
	return listed, nil
}

func (timings *fakeTimings) TimingEvents(sessionID string) ([]sessionlogstore.TimingEvent, error) {
	timings.reads = append(timings.reads, sessionID)
	return timings.events[sessionID], nil
}

// fakeSources stands in for harness-store, the machines' reports and
// repo-store.
type fakeSources struct {
	machineOfInstance   map[string]string
	copies              []RepositoryFolder
	repositoriesFolders map[string]string
	repositoryNames     map[int64]string
	machineNames        map[string]string
}

func newFakeSources() *fakeSources {
	return &fakeSources{
		machineOfInstance: map[string]string{"inst-laptop": "m_laptop", "inst-tower": "m_tower"},
		copies: []RepositoryFolder{
			{MachineID: "m_laptop", Path: "/home/dana/repos/game", RepositoryID: 7},
			{MachineID: "m_laptop", Path: "/home/dana/repos/site", RepositoryID: 9},
		},
		repositoriesFolders: map[string]string{"m_laptop": "/home/dana/repos", "m_tower": "/home/dana/repos"},
		repositoryNames:     map[int64]string{7: "game", 9: "site"},
		machineNames:        map[string]string{"m_laptop": "laptop", "m_tower": "tower"},
	}
}

func (sources *fakeSources) MachineOfInstance(instanceID string) (string, error) {
	return sources.machineOfInstance[instanceID], nil
}

func (sources *fakeSources) RepositoryCopies() ([]RepositoryFolder, map[string]string, error) {
	return sources.copies, sources.repositoriesFolders, nil
}

func (sources *fakeSources) RepositoryNames() (map[int64]string, error) {
	return sources.repositoryNames, nil
}
func (sources *fakeSources) MachineNames() (map[string]string, error) {
	return sources.machineNames, nil
}

// addTimedSession records a session on the laptop whose events the fake
// session log answers, last active at the timeline's last event.
func (fixture loopFixture) addTimedSession(sessionID, workingDirectory string, line *timeline) {
	fixture.chats.sessions[sessionID] = &store.Session{SessionID: sessionID, Harness: msg.HarnessClaudeCode, InstanceID: "inst-laptop",
		WorkingDir: workingDirectory, Type: msg.SessionTypeInteractive}
	for index := range line.events {
		line.events[index].ID = int64(index + 1)
	}
	fixture.timings.events[sessionID] = line.events
	fixture.timings.active = append(fixture.timings.active, sessionlogstore.ActiveSession{SessionID: sessionID, LastActive: line.events[len(line.events)-1].CreatedAt})
}

// minutesAgo is a time the session log would store: to the microsecond.
func minutesAgo(now time.Time, minutes int) time.Time {
	return now.Add(-time.Duration(minutes) * time.Minute).Truncate(time.Microsecond)
}

// waitingSession is a session that sleeps in a loop for minutes in the game
// repository, then runs one test.
func waitingSession(start time.Time, minutes int) *timeline {
	waited := time.Duration(minutes) * time.Minute
	return newTimeline(start).
		status(0, "model_generating", nil).
		call(time.Second, "toolu_wait", "Bash", "cd /home/dana/repos/game && while ! test -f done; do sleep 30; done", "Wait for the build").
		status(2*time.Second, "tool_running", []string{"toolu_wait"}).
		status(waited, "model_generating", nil).
		call(waited+time.Second, "toolu_test", "Bash", "cargo test", "Run the tests").
		status(waited+2*time.Second, "tool_running", []string{"toolu_test"}).
		status(waited+time.Minute, "idle", nil)
}

func TestTimeStoreReplacesAProfileWhole(t *testing.T) {
	fixture := newLoopFixture(t)
	start := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	profile := profileSession(testFacts, waitingSession(start, 40).events, testFolders)
	stored := StoredTimeProfile{SessionTimeProfile: profile, InstanceID: "inst-laptop", SessionLastActive: profile.LastEventAt}
	if err := fixture.service.Store.ReplaceTimeProfile(stored); err != nil {
		t.Fatalf("write: %v", err)
	}
	steps, err := fixture.service.Store.TimeStepsStartedBetween(start, start.Add(day))
	if err != nil || len(steps) != 2 {
		t.Fatalf("steps = %+v, %v; want the wait and the test", steps, err)
	}
	if steps[0].ToolID != "toolu_wait" || steps[0].TimeStep.RepositoryID != 7 || steps[0].MachineID != "m_laptop" || steps[0].Kind != StepWaiting {
		t.Fatalf("first step = %+v; want the wait in game on the laptop", steps[0])
	}
	if steps[1].TimeStep.RepositoryID != 7 {
		t.Fatalf("the test named no folder and ran after the wait named game; its repository = %d, want 7", steps[1].TimeStep.RepositoryID)
	}
	slicesRead, err := fixture.service.Store.TimeSlicesOfDays(start.Truncate(day), start.Truncate(day).Add(day))
	if err != nil || len(slicesRead) != len(profile.Slices) {
		t.Fatalf("slices = %d, %v; want %d", len(slicesRead), err, len(profile.Slices))
	}
	marks, err := fixture.service.Store.ProfileMarksOf([]string{testFacts.SessionID, "br_none"})
	if err != nil || len(marks) != 1 || !marks[testFacts.SessionID].SessionLastActive.Equal(profile.LastEventAt) {
		t.Fatalf("marks = %+v, %v", marks, err)
	}

	stored.ExcludedReason = ProfileExcludedNoStatusEvents
	stored.Slices, stored.Steps, stored.Silences = nil, nil, nil
	if err := fixture.service.Store.ReplaceTimeProfile(stored); err != nil {
		t.Fatalf("replace: %v", err)
	}
	steps, err = fixture.service.Store.TimeStepsStartedBetween(start, start.Add(day))
	if err != nil || len(steps) != 0 {
		t.Fatalf("steps after the replace = %+v, %v; want none", steps, err)
	}
	counts, err := fixture.service.Store.CountProfilesActiveBetween(start, start.Add(day))
	if err != nil || counts[ProfileExcludedNoStatusEvents] != 1 || counts[ProfileIncluded] != 0 {
		t.Fatalf("counts = %+v, %v", counts, err)
	}
}

func TestProfileTimesReadsEachDueSessionOnce(t *testing.T) {
	fixture := newLoopFixture(t)
	now := time.Now().UTC()
	fixture.service.Now = func() time.Time { return now }
	fixture.addTimedSession("br_quiet", "/home/dana/repos/site", waitingSession(minutesAgo(now, 120), 10))
	fixture.addTimedSession("br_busy", "/home/dana/repos/site", waitingSession(minutesAgo(now, 11), 10))
	fixture.chats.sessions["br_subagent"] = &store.Session{SessionID: "br_subagent", Harness: msg.HarnessClaudeCode, ControlledBy: msg.ControlledByHarness}
	fixture.timings.active = append(fixture.timings.active,
		sessionlogstore.ActiveSession{SessionID: "br_subagent", LastActive: minutesAgo(now, 60)},
		sessionlogstore.ActiveSession{SessionID: "br_gone", LastActive: minutesAgo(now, 60)})
	fixture.chats.sessions["br_silent"] = &store.Session{SessionID: "br_silent", Harness: msg.HarnessCodex, InstanceID: "inst-laptop"}
	fixture.timings.events["br_silent"] = newTimeline(minutesAgo(now, 60)).call(0, "call_1", "command_execution", "ls", "").events
	fixture.timings.active = append(fixture.timings.active, sessionlogstore.ActiveSession{SessionID: "br_silent", LastActive: minutesAgo(now, 60)})

	pass, err := fixture.service.ProfileTimes(context.Background(), now.Add(-timeProfileLookBack), time.Minute, true)
	if err != nil {
		t.Fatalf("pass: %v", err)
	}
	if pass.Candidates != 5 || pass.Due != 5 || pass.Profiled != 5 || pass.Failed != 0 || pass.Waiting != 0 {
		t.Fatalf("pass = %+v; want all five profiled", pass)
	}
	counts, err := fixture.service.Store.CountProfilesActiveBetween(now.Add(-day), now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	want := ProfileCounts{ProfileIncluded: 2, ProfileExcludedHarnessSubagent: 1, ProfileExcludedSessionUnknown: 1, ProfileExcludedNoStatusEvents: 1}
	for reason, count := range want {
		if counts[reason] != count {
			t.Fatalf("counts = %+v; want %+v", counts, want)
		}
	}
	if slices.Contains(fixture.timings.reads, "br_subagent") || slices.Contains(fixture.timings.reads, "br_gone") {
		t.Fatalf("read the events of %v; a subagent's and an unknown session's are never read", fixture.timings.reads)
	}

	// Nothing changed: the next pass reads nothing.
	fixture.timings.reads = nil
	pass, err = fixture.service.ProfileTimes(context.Background(), now.Add(-timeProfileLookBack), time.Minute, false)
	if err != nil || pass.Due != 0 || len(fixture.timings.reads) != 0 {
		t.Fatalf("second pass = %+v, %v, read %v; want nothing due", pass, err, fixture.timings.reads)
	}

	// A new event on a quiet session makes it due; one on a session still
	// working waits until it is quiet or its profile is an hour old.
	for index := range fixture.timings.active {
		switch fixture.timings.active[index].SessionID {
		case "br_quiet":
			fixture.timings.active[index].LastActive = minutesAgo(now, 10)
		case "br_busy":
			fixture.timings.active[index].LastActive = minutesAgo(now, 1)
		}
	}
	pass, err = fixture.service.ProfileTimes(context.Background(), now.Add(-timeProfileLookBack), time.Minute, false)
	if err != nil || pass.Due != 1 || pass.Profiled != 1 || !slices.Equal(fixture.timings.reads, []string{"br_quiet"}) {
		t.Fatalf("third pass = %+v, %v, read %v; want only the quiet session", pass, err, fixture.timings.reads)
	}

	// A spent budget leaves the due sessions for the next pass.
	fixture.timings.active = append(fixture.timings.active, sessionlogstore.ActiveSession{SessionID: "br_new", LastActive: minutesAgo(now, 60)})
	pass, err = fixture.service.ProfileTimes(context.Background(), now.Add(-timeProfileLookBack), 0, false)
	if err != nil || pass.Waiting != 1 || pass.Profiled != 0 {
		t.Fatalf("pass with no budget = %+v, %v; want one waiting", pass, err)
	}
}

func TestProfileTimesRemembersFoldersOfRemovedWorktrees(t *testing.T) {
	fixture := newLoopFixture(t)
	now := time.Now().UTC()
	fixture.service.Now = func() time.Time { return now }
	fixture.sources.copies = []RepositoryFolder{{MachineID: "m_laptop", Path: "/home/dana/repos/game-wt-fix", RepositoryID: 7}}
	if _, err := fixture.service.ProfileTimes(context.Background(), now.Add(-time.Hour), time.Minute, true); err != nil {
		t.Fatalf("pass: %v", err)
	}
	fixture.sources.copies = nil
	line := newTimeline(now.Add(-30*time.Minute)).
		status(0, "model_generating", nil).
		call(time.Second, "toolu_build", "Bash", "cd /home/dana/repos/game-wt-fix && cargo build", "Build").
		status(2*time.Second, "tool_running", []string{"toolu_build"}).
		status(3*time.Minute, "idle", nil)
	fixture.addTimedSession("br_worktree", "/home/dana/repos", line)
	if _, err := fixture.service.ProfileTimes(context.Background(), now.Add(-time.Hour), time.Minute, false); err != nil {
		t.Fatalf("pass: %v", err)
	}
	steps, err := fixture.service.Store.TimeStepsStartedBetween(now.Add(-time.Hour), now)
	if err != nil || len(steps) != 1 || steps[0].TimeStep.RepositoryID != 7 {
		t.Fatalf("steps = %+v, %v; want the build in game, its worktree remembered after it was removed", steps, err)
	}
}

// testingSession is a session that runs the game's server tests for minutes,
// then waits as long again, which no proposal is opened for.
func testingSession(start time.Time, minutes int) *timeline {
	tested := time.Duration(minutes) * time.Minute
	return newTimeline(start).
		status(0, "model_generating", nil).
		call(time.Second, "toolu_test", "Bash", "cd /home/dana/repos/game && go test ./server/ 2>&1 | tail -20", "Run the server's tests").
		status(2*time.Second, "tool_running", []string{"toolu_test"}).
		status(tested, "model_generating", nil).
		call(tested+time.Second, "toolu_wait", "Bash", "cd /home/dana/repos/game && while ! test -f done; do sleep 30; done", "Wait for the build").
		status(tested+2*time.Second, "tool_running", []string{"toolu_wait"}).
		status(2*tested, "idle", nil)
}

// openedProposal runs a review over three sessions that each tested the game
// for 45 minutes, and answers the proposal it opened.
func openedProposal(t *testing.T, fixture loopFixture, now time.Time) (ReviewRun, ChangeProposal) {
	t.Helper()
	for index, sessionID := range []string{"br_test_1", "br_test_2", "br_test_3"} {
		fixture.addTimedSession(sessionID, "/home/dana/repos/site", testingSession(now.Add(-time.Duration(3+index)*time.Hour), 45))
	}
	if _, err := fixture.service.ProfileTimes(context.Background(), now.Add(-day), time.Minute, true); err != nil {
		t.Fatalf("profile: %v", err)
	}
	run, err := fixture.service.RunReview(context.Background(), testOperator, DefaultRunWindowDays)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	for _, group := range run.TimeWasteGroups {
		if group.ChangeProposalID == "" {
			continue
		}
		proposal, err := fixture.service.ReadProposal(context.Background(), group.ChangeProposalID)
		if err != nil {
			t.Fatalf("read the proposal: %v", err)
		}
		return run, proposal
	}
	t.Fatalf("time groups = %+v; want one with a proposal", run.TimeWasteGroups)
	return ReviewRun{}, ChangeProposal{}
}

func TestRunOpensOneProposalPerSlowCommand(t *testing.T) {
	fixture := newLoopFixture(t)
	now := time.Now().UTC()
	fixture.service.Now = func() time.Time { return now }
	submitted := len(fixture.operations.intents)
	run, proposal := openedProposal(t, fixture, now)
	var slow, waiting *TimeWasteGroup
	for index, group := range run.TimeWasteGroups {
		switch group.WasteKind {
		case WasteSlowStep:
			slow = &run.TimeWasteGroups[index]
		case WasteWaitingLoop:
			waiting = &run.TimeWasteGroups[index]
		}
	}
	if slow == nil || slow.RepositoryID != 7 || slow.RepositoryName != "game" || slow.CommandName != "go test ./server" || slow.StepKind != StepTest ||
		slow.SessionCount != 3 || !slow.EarnsProposal || slow.ChangeProposalID != proposal.ID {
		t.Fatalf("slow group = %+v; want the game's go test ./server, 3 sessions, with the proposal", slow)
	}
	if slow.Evidence == nil || slow.Evidence.Runs != 3 || !near(slow.Evidence.MedianStepSeconds, 45*60-1) || len(slow.Evidence.Steps) != 3 {
		t.Fatalf("evidence = %+v; want three runs of 45 minutes", slow.Evidence)
	}
	if waiting == nil || waiting.Seconds < 2*3600 || waiting.EarnsProposal || waiting.ChangeProposalID != "" {
		t.Fatalf("waiting group = %+v; want it counted, and no proposal for a count with no command behind it", waiting)
	}
	if proposal.State != ProposalDrafting || proposal.TimeWaste == nil || proposal.TimeWaste.GroupID != slow.ID ||
		proposal.TimeWaste.CommandName != "go test ./server" || proposal.TimeWaste.RepositoryName != "game" || proposal.FailureKind != "" {
		t.Fatalf("proposal = %+v; want one waiting for its draft, for the command", proposal)
	}
	if len(fixture.operations.intents) != submitted {
		t.Fatalf("the run submitted %d model calls; a time proposal is an agent's to draft", len(fixture.operations.intents)-submitted)
	}

	// A second run finds the proposal still standing and opens no other.
	again, err := fixture.service.RunReview(context.Background(), testOperator, DefaultRunWindowDays)
	if err != nil {
		t.Fatalf("second run: %v", err)
	}
	for _, group := range again.TimeWasteGroups {
		if group.WasteKind == WasteSlowStep && group.ChangeProposalID != proposal.ID {
			t.Fatalf("second run's group points at %q; want the standing %s", group.ChangeProposalID, proposal.ID)
		}
	}
	listed, err := fixture.service.ListProposals(context.Background(), ProposalFilter{WasteKind: WasteSlowStep, Limit: 10})
	if err != nil || len(listed) != 1 || listed[0].ID != proposal.ID {
		t.Fatalf("proposals of waste kind slow_step = %+v, %v", listed, err)
	}
}

// fileInvestigation posts body to a proposal's draft or no-change route.
func fileInvestigation(fixture loopFixture, proposalID, route, body string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodPost, "/session-review/proposals/"+proposalID+"/"+route, strings.NewReader(body))
	request.SetPathValue("id", proposalID)
	recorder := httptest.NewRecorder()
	handlers := NewHandlers(fixture.service)
	if route == "draft" {
		handlers.FileDraft(recorder, request)
	} else {
		handlers.FileNoChange(recorder, request)
	}
	return recorder
}

func TestAnInvestigatedDraftNamesItsPlaceAndItsTimes(t *testing.T) {
	fixture := newLoopFixture(t)
	now := time.Now().UTC()
	fixture.service.Now = func() time.Time { return now }
	_, proposal := openedProposal(t, fixture, now)
	const whole = `{"fix_kind":"pipeline_change","title":"Split the server tests in four","target":"scripts/test-server.sh",
		"body":"Run the compiled test binary four times, a quarter of the tests each.",
		"measurement":{"seconds_now":481,"seconds_expected":150,"runs_measured":2,"method":"Ran the four parts side by side."}}`
	for name, replace := range map[string][2]string{
		"no target":               {`"scripts/test-server.sh"`, `" "`},
		"no measured time":        {`"seconds_now":481`, `"seconds_now":0`},
		"no time saved":           {`"seconds_expected":150`, `"seconds_expected":481`},
		"no runs":                 {`"runs_measured":2`, `"runs_measured":0`},
		"no method":               {`"Ran the four parts side by side."`, `""`},
		"a fix kind off the list": {`"pipeline_change"`, `"try_harder"`},
		"a field nobody knows":    {`"runs_measured"`, `"runs"`},
	} {
		if recorder := fileInvestigation(fixture, proposal.ID, "draft", strings.Replace(whole, replace[0], replace[1], 1)); recorder.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400: %s", name, recorder.Code, recorder.Body)
		}
	}
	recorder := fileInvestigation(fixture, proposal.ID, "draft", whole)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status %d: %s", recorder.Code, recorder.Body)
	}
	var filed ChangeProposal
	if err := json.Unmarshal(recorder.Body.Bytes(), &filed); err != nil {
		t.Fatal(err)
	}
	if filed.State != ProposalProposed || filed.Draft == nil || filed.Draft.Target != "scripts/test-server.sh" || filed.Measurement == nil ||
		filed.Measurement.SecondsNow != 481 || filed.Measurement.SecondsExpected != 150 || filed.Measurement.RunsMeasured != 2 || filed.DraftedBy != internalServiceName {
		t.Fatalf("filed = %+v, measurement %+v; want it proposed as sent", filed, filed.Measurement)
	}
	// A draft is filed once: a person may be reading it.
	if recorder := fileInvestigation(fixture, proposal.ID, "draft", whole); recorder.Code != http.StatusConflict {
		t.Fatalf("a second draft: status %d, want 409", recorder.Code)
	}
	if recorder := fileInvestigation(fixture, "change_proposal_999999", "draft", whole); recorder.Code != http.StatusNotFound {
		t.Fatalf("no such proposal: status %d, want 404", recorder.Code)
	}
}

func TestAnInvestigationMayFindNoChange(t *testing.T) {
	fixture := newLoopFixture(t)
	now := time.Now().UTC()
	fixture.service.Now = func() time.Time { return now }
	_, proposal := openedProposal(t, fixture, now)
	if recorder := fileInvestigation(fixture, proposal.ID, "no-change", `{"reason":" "}`); recorder.Code != http.StatusBadRequest {
		t.Fatalf("no reason: status %d, want 400", recorder.Code)
	}
	if recorder := fileInvestigation(fixture, proposal.ID, "no-change", `{"reason":"One test takes all the time, and it must."}`); recorder.Code != http.StatusOK {
		t.Fatalf("status %d: %s", recorder.Code, recorder.Body)
	}
	closed, err := fixture.service.ReadProposal(context.Background(), proposal.ID)
	if err != nil || closed.State != ProposalDraftFailed || closed.Failure == nil || closed.Failure.Code != FailureNoChangeFound {
		t.Fatalf("closed = %+v, %v; want it failed as no_change_found", closed, err)
	}
}

func TestAProposalNobodyInvestigatesFails(t *testing.T) {
	fixture := newLoopFixture(t)
	now := time.Now().UTC()
	fixture.service.Now = func() time.Time { return now }
	_, proposal := openedProposal(t, fixture, now)
	fixture.service.Now = func() time.Time { return now.Add(InvestigationLimit - time.Hour) }
	if waiting, err := fixture.service.ReadProposal(context.Background(), proposal.ID); err != nil || waiting.State != ProposalDrafting {
		t.Fatalf("an hour before the limit: %+v, %v; want it still drafting", waiting, err)
	}
	fixture.service.Now = func() time.Time { return now.Add(InvestigationLimit + time.Hour) }
	if overdue, err := fixture.service.ReadProposal(context.Background(), proposal.ID); err != nil || overdue.State != ProposalDraftFailed || overdue.Failure.Code != "not_investigated" {
		t.Fatalf("past the limit: %+v, %v; want it failed", overdue, err)
	}
}

func TestTimeTableAddsUpTheWindow(t *testing.T) {
	fixture := newLoopFixture(t)
	now := time.Now().UTC()
	fixture.service.Now = func() time.Time { return now }
	fixture.addTimedSession("br_table", "/home/dana/repos/site", waitingSession(now.Add(-3*time.Hour), 20))
	if _, err := fixture.service.ProfileTimes(context.Background(), now.Add(-day), time.Minute, true); err != nil {
		t.Fatalf("profile: %v", err)
	}
	recorder := httptest.NewRecorder()
	NewHandlers(fixture.service).Time(recorder, httptest.NewRequest(http.MethodGet, "/session-review/time?window_days=2", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("status %d: %s", recorder.Code, recorder.Body)
	}
	var table TimeTable
	if err := json.Unmarshal(recorder.Body.Bytes(), &table); err != nil {
		t.Fatal(err)
	}
	if table.Coverage.SessionsWithTime != 1 || len(table.Repositories) != 1 || table.Repositories[0].RepositoryName != "game" {
		t.Fatalf("table = %+v; want one session, all in game", table)
	}
	if table.Repositories[0].Foreground[0].Kind != StepWaiting || !near(table.Repositories[0].Foreground[0].Seconds, 20*60-1) ||
		table.Repositories[0].CutOffSeconds != 0 {
		t.Fatalf("game's foreground = %+v; want the wait first, 20 minutes less the second before the status listed it", table.Repositories[0].Foreground)
	}
	if len(table.Machines) != 1 || table.Machines[0].MachineName != "laptop" || len(table.LongestSteps) != 2 || table.LongestSteps[0].ToolID != "toolu_wait" {
		t.Fatalf("machines = %+v, longest = %+v", table.Machines, table.LongestSteps)
	}

	recorder = httptest.NewRecorder()
	NewHandlers(fixture.service).Time(recorder, httptest.NewRequest(http.MethodGet, "/session-review/time?window_days=0", nil))
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("window_days=0: status %d, want 400", recorder.Code)
	}
}

func windowStep(sessionID, toolID, machineID string, kind StepKind, start time.Time, minutes int) WindowStep {
	return WindowStep{ProfiledSession: ProfiledSession{SessionID: sessionID, MachineID: machineID, Harness: "claude_code"},
		TimeStep: TimeStep{ToolID: toolID, ToolName: "Bash", Kind: kind, StartedAt: start, EndedAt: start.Add(time.Duration(minutes) * time.Minute), EndedAs: StepReturned}}
}

func TestMachineContentionCountsOverlapsBetweenSessionsOnly(t *testing.T) {
	start := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	steps := []WindowStep{
		windowStep("br_one", "a", "m_tower", StepBuild, start, 30),
		windowStep("br_two", "b", "m_tower", StepTest, start.Add(10*time.Minute), 30),
		// The same session's two builds overlap each other, which is no contention.
		windowStep("br_one", "c", "m_tower", StepBuild, start.Add(time.Hour), 20),
		windowStep("br_one", "d", "m_tower", StepBuild, start.Add(time.Hour+5*time.Minute), 20),
		// Waiting is not heavy, and another machine is another machine.
		windowStep("br_three", "e", "m_tower", StepWaiting, start, 60),
		windowStep("br_four", "f", "m_laptop", StepBuild, start, 60),
	}
	measured := measureWaste(wasteWindow{steps: steps})[TimeWasteKey{WasteKind: WasteMachineContention, MachineID: "m_tower"}]
	if measured == nil || !near(measured.groupSeconds, 20*60) {
		t.Fatalf("contention on the tower = %+v; want the 20 minutes the two sessions overlapped", measured)
	}
	if !near(measured.sessions["br_one"].seconds, 20*60) || !near(measured.sessions["br_two"].seconds, 20*60) {
		t.Fatalf("each session lost %v and %v; want 20 minutes each", measured.sessions["br_one"].seconds, measured.sessions["br_two"].seconds)
	}
	if len(measured.steps) != 2 {
		t.Fatalf("evidence steps = %+v; want the two that overlapped", measured.steps)
	}
	if laptop := measureWaste(wasteWindow{steps: steps})[TimeWasteKey{WasteKind: WasteMachineContention, MachineID: "m_laptop"}]; laptop.groupSeconds != 0 {
		t.Fatalf("contention on the laptop = %v; one session alone contends with nobody", laptop.groupSeconds)
	}
}

func TestMannWhitneyTellsAShiftFromNoise(t *testing.T) {
	high := []float64{0.6, 0.7, 0.65, 0.8, 0.75, 0.7, 0.9, 0.6, 0.85, 0.7, 0.72, 0.66}
	low := []float64{0.1, 0.2, 0.15, 0.05, 0.3, 0.1, 0.2, 0.25, 0.1, 0.15, 0.12}
	pCut, pWorse := mannWhitneyOneSided(high, low)
	if pCut > 0.001 || pWorse < 0.99 {
		t.Fatalf("high before, low after: p cut %v, p worse %v; want a clear cut", pCut, pWorse)
	}
	pCut, pWorse = mannWhitneyOneSided(low, high)
	if pWorse > 0.001 || pCut < 0.99 {
		t.Fatalf("low before, high after: p cut %v, p worse %v; want clearly worse", pCut, pWorse)
	}
	same := []float64{0.5, 0.5, 0.5}
	if pCut, pWorse = mannWhitneyOneSided(same, same); pCut != 1 || pWorse != 1 {
		t.Fatalf("all equal: %v, %v; want 1 and 1", pCut, pWorse)
	}
	mixed := []float64{0.2, 0.4, 0.6, 0.8, 0.3, 0.5, 0.7, 0.9, 0.25, 0.55}
	if pCut, pWorse = mannWhitneyOneSided(mixed, slices.Clone(mixed)); pCut < 0.3 || pWorse < 0.3 {
		t.Fatalf("the same samples twice: %v, %v; want no signal", pCut, pWorse)
	}
}

func TestTimeLaterCheckVerdicts(t *testing.T) {
	applied := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	beforeStart, beforeEnd, afterStart, afterEnd := timeLaterCheckWindows(applied)
	if !beforeEnd.Equal(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)) || !afterStart.Equal(time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)) ||
		afterEnd.Sub(afterStart) != LaterCheckWindow || beforeEnd.Sub(beforeStart) != LaterCheckWindow {
		t.Fatalf("windows %v–%v and %v–%v; want the 14 whole days on each side, the day applied left out", beforeStart, beforeEnd, afterStart, afterEnd)
	}
	key := TimeWasteKey{WasteKind: WasteWaitingLoop, RepositoryID: 7}
	high := []float64{0.6, 0.7, 0.65, 0.8, 0.75, 0.7, 0.9, 0.6, 0.85, 0.7}
	low := []float64{0.1, 0.2, 0.15, 0.05, 0.3, 0.1, 0.2, 0.25, 0.1, 0.15}
	inputs := timeLaterCheckInputs{key: key, fixKind: FixPipelineChange, now: afterEnd.Add(time.Hour), earliestCover: beforeStart.Add(-day), coverFound: true,
		before: TimeLaterCheckWindow{Start: beforeStart, End: beforeEnd}, after: TimeLaterCheckWindow{Start: afterStart, End: afterEnd},
		beforeSamples: high, afterSamples: low}
	if check := decideTimeLaterCheck(inputs); check.Verdict != LaterCheckCut || !check.Succeeded || check.Before.Samples != 10 || check.After.Median == nil ||
		check.SampleUnit != SampleUnitShare || !strings.Contains(check.Explanation, "70%") {
		t.Fatalf("check = %+v; want a cut that succeeded, with shares", check)
	}
	slow := inputs
	slow.key = TimeWasteKey{WasteKind: WasteSlowStep, RepositoryID: 7, StepKind: StepTest, CommandName: "go test ./server"}
	slow.beforeSamples, slow.afterSamples = []float64{300, 320, 310, 290, 330, 305, 315, 295, 325, 300}, []float64{60, 70, 65, 55, 80, 75, 60, 70, 65, 60}
	if check := decideTimeLaterCheck(slow); check.SampleUnit != SampleUnitSeconds || !strings.Contains(check.Explanation, "5 min") {
		t.Fatalf("a slow step's check reads seconds: %+v", check)
	}
	early := inputs
	early.now = afterEnd.Add(-time.Hour)
	if check := decideTimeLaterCheck(early); check.Verdict != LaterCheckTooEarly {
		t.Fatalf("before the after window ends: %s", check.Verdict)
	}
	uncovered := inputs
	uncovered.earliestCover = beforeStart.Add(day)
	if check := decideTimeLaterCheck(uncovered); check.Verdict != LaterCheckNoBaseline {
		t.Fatalf("profiles start inside the before window: %s", check.Verdict)
	}
	few := inputs
	few.afterSamples = low[:3]
	if check := decideTimeLaterCheck(few); check.Verdict != LaterCheckTooFewSamples {
		t.Fatalf("three samples after: %s", check.Verdict)
	}
	worse := inputs
	worse.beforeSamples, worse.afterSamples = low, high
	worse.fixKind = FixPromptRemoval
	if check := decideTimeLaterCheck(worse); check.Verdict != LaterCheckWorse || check.Succeeded {
		t.Fatalf("a removal followed by more waste: %+v", check)
	}
}

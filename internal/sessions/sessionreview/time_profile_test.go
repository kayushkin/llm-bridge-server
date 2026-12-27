package sessionreview

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	sessionlogstore "github.com/kayushkin/llm-bridge-server/internal/sessionlog/store"
)

// timeline builds a session's timing events at offsets from a start.
type timeline struct {
	start  time.Time
	events []sessionlogstore.TimingEvent
}

func newTimeline(start time.Time) *timeline { return &timeline{start: start} }

func (line *timeline) add(at time.Duration, event sessionlogstore.TimingEvent) *timeline {
	event.ID = int64(len(line.events) + 1)
	event.CreatedAt = line.start.Add(at)
	line.events = append(line.events, event)
	return line
}

func (line *timeline) status(at time.Duration, state string, tools []string, tasks ...string) *timeline {
	return line.add(at, sessionlogstore.TimingEvent{Type: "session_status", State: state, ToolIDsInFlight: tools, TaskIDsInFlight: tasks})
}

func (line *timeline) call(at time.Duration, toolID, name, command, description string) *timeline {
	return line.add(at, sessionlogstore.TimingEvent{Type: "tool_call", ToolID: toolID, ToolName: name, Command: command, Description: description})
}

func (line *timeline) backgroundCall(at time.Duration, toolID, command, description string) *timeline {
	return line.add(at, sessionlogstore.TimingEvent{Type: "tool_call", ToolID: toolID, ToolName: "Bash", Command: command, Description: description, RunInBackground: true})
}

func (line *timeline) notify(at time.Duration, toolID, taskID, status string) *timeline {
	return line.add(at, sessionlogstore.TimingEvent{Type: "user_message",
		TaskNotifications: fmt.Sprintf("<task-notification>\n<task-id>%s</task-id>\n<tool-use-id>%s</tool-use-id>\n<status>%s</status>\n</task-notification>", taskID, toolID, status)})
}

func (line *timeline) other(at time.Duration, eventType string) *timeline {
	return line.add(at, sessionlogstore.TimingEvent{Type: eventType})
}

var testFolders = newRepositoryFolderIndex([]RepositoryFolder{
	{MachineID: "m_laptop", Path: "/home/dana/repos/game", RepositoryID: 7},
	{MachineID: "m_laptop", Path: "/home/dana/repos/game-wt-menu", RepositoryID: 7},
	{MachineID: "m_laptop", Path: "/home/dana/repos/site", RepositoryID: 9},
	{MachineID: "m_laptop", Path: "/home/dana/repos/scratch", RepositoryID: 0},
}, map[string]string{"m_laptop": "/home/dana/repos"})

var testFacts = ProfileFacts{SessionID: "br_profile", MachineID: "m_laptop", Harness: "claude_code", WorkingDirectory: "/home/dana/repos/site"}

func sliceSeconds(profile SessionTimeProfile, measure SliceMeasure, category string, repositoryID int64) float64 {
	total := 0.0
	for _, slice := range profile.Slices {
		if slice.Measure == measure && slice.Category == category && slice.RepositoryID == repositoryID {
			total += slice.Seconds
		}
	}
	return total
}

func stepByID(t *testing.T, profile SessionTimeProfile, toolID string) TimeStep {
	t.Helper()
	for _, step := range profile.Steps {
		if step.ToolID == toolID {
			return step
		}
	}
	t.Fatalf("no stored step %s among %+v", toolID, profile.Steps)
	return TimeStep{}
}

func near(a, b float64) bool { return math.Abs(a-b) < 0.001 }

func TestProfileTimesEachCallFromItsCallToTheStatusThatNoLongerListsIt(t *testing.T) {
	line := newTimeline(time.Date(2026, 3, 2, 10, 0, 0, 0, time.UTC)).
		status(0, "model_generating", nil).
		call(10*time.Second, "toolu_test", "Bash", "cd /home/dana/repos/game && cargo test --workspace", "Run the game's tests").
		status(10*time.Second, "tool_running", []string{"toolu_test"}).
		status(70*time.Second, "model_generating", nil).
		call(80*time.Second, "toolu_read", "Read", "", "").
		status(80*time.Second, "tool_running", []string{"toolu_read"}).
		status(81*time.Second, "model_generating", nil).
		status(90*time.Second, "idle", nil)
	profile := profileSession(testFacts, line.events, testFolders)

	if profile.StatusEventCount != 6 || profile.ProfiledThroughEventID != 8 || profile.RepositoryID != 9 {
		t.Fatalf("profile %+v", profile)
	}
	test := stepByID(t, profile, "toolu_test")
	if test.Kind != StepTest || test.RepositoryID != 7 || !near(test.Seconds(), 60) || test.EndedAs != StepReturned || test.Label != "Run the game's tests" {
		t.Fatalf("test step %+v: a minute of the game's tests, from the path its command names", test)
	}
	for _, step := range profile.Steps {
		if step.ToolID == "toolu_read" {
			t.Fatalf("a one-second read is counted but not kept as a row: %+v", step)
		}
	}
	if got := sliceSeconds(profile, SliceForegroundStep, string(StepTest), 7); !near(got, 60) {
		t.Fatalf("foreground test seconds %v", got)
	}
	if got := sliceSeconds(profile, SliceForegroundStep, string(StepFileTool), 7); !near(got, 1) {
		t.Fatalf("a call naming no path counts for the repository the last command named: %v", got)
	}
	if got := sliceSeconds(profile, SliceState, "tool_running", 0); !near(got, 61) {
		t.Fatalf("tool_running seconds %v", got)
	}
	if got := sliceSeconds(profile, SliceState, "model_generating", 0); !near(got, 29) {
		t.Fatalf("model_generating seconds %v", got)
	}
	if got := sliceSeconds(profile, SliceState, "idle", 0); got != 0 {
		t.Fatalf("idle is not active time: %v", got)
	}
}

func TestStepRepositoryFallsBackToTheLastNamedThenTheWorkingFolder(t *testing.T) {
	for _, check := range []struct{ named, lastNamed, workingFolder, want int64 }{
		{7, 9, 3, 7},
		{0, 9, 3, 9},
		{0, 0, 3, 3},
		{0, 0, 0, 0},
	} {
		if got := stepRepository(check.named, check.lastNamed, check.workingFolder); got != check.want {
			t.Fatalf("stepRepository(%d, %d, %d) = %d, want %d", check.named, check.lastNamed, check.workingFolder, got, check.want)
		}
	}
}

func TestProfileTimesABackgroundTaskToItsEnd(t *testing.T) {
	line := newTimeline(time.Date(2026, 3, 2, 10, 0, 0, 0, time.UTC)).
		status(0, "model_generating", nil).
		backgroundCall(5*time.Second, "toolu_build", "cargo build --release", "").
		status(5*time.Second, "tool_running", []string{"toolu_build"}).
		status(6*time.Second, "model_generating", nil, "task_build").
		status(20*time.Second, "background_tasks_running", nil, "task_build").
		status(605*time.Second, "idle", nil).
		notify(610*time.Second, "toolu_build", "task_build", "completed").
		backgroundCall(700*time.Second, "toolu_server", "npm run dev", "Start the dev server").
		backgroundCall(800*time.Second, "toolu_unended", "sleep 900", "")
	profile := profileSession(testFacts, line.events, testFolders)

	build := stepByID(t, profile, "toolu_build")
	if !build.InBackground || build.Kind != StepBuild || !near(build.Seconds(), 600) || build.EndedAs != StepCompleted {
		t.Fatalf("build %+v: from the call to the status that dropped its task", build)
	}
	if got := sliceSeconds(profile, SliceBackgroundStep, string(StepBuild), 9); !near(got, 600) {
		t.Fatalf("background build seconds %v", got)
	}
	if got := sliceSeconds(profile, SliceForegroundStep, string(StepBuild), 9); got != 0 {
		t.Fatalf("a background step holds no foreground time: %v", got)
	}
	for _, step := range profile.Steps {
		if step.ToolID == "toolu_server" || step.ToolID == "toolu_unended" {
			t.Fatalf("a background task with no end seen is left out: %+v", step)
		}
	}
	if got := sliceSeconds(profile, SliceState, "background_tasks_running", 0); !near(got, 585) {
		t.Fatalf("background_tasks_running seconds %v", got)
	}
}

func TestProfileCountsEachForegroundMomentOnce(t *testing.T) {
	line := newTimeline(time.Date(2026, 3, 2, 10, 0, 0, 0, time.UTC)).
		call(0, "toolu_a", "Bash", "go build ./...", "").
		call(0, "toolu_b", "Bash", "go test ./...", "").
		status(0, "tool_running", []string{"toolu_a", "toolu_b"}).
		status(30*time.Second, "tool_running", []string{"toolu_b"}).
		status(90*time.Second, "model_generating", nil)
	profile := profileSession(testFacts, line.events, testFolders)

	if got := sliceSeconds(profile, SliceForegroundStep, string(StepTest), 9); !near(got, 90) {
		t.Fatalf("test seconds %v: calls that started together go to the kind listed first", got)
	}
	if got := sliceSeconds(profile, SliceForegroundStep, string(StepBuild), 9); got != 0 {
		t.Fatalf("build seconds %v", got)
	}

	queued := newTimeline(time.Date(2026, 3, 2, 11, 0, 0, 0, time.UTC)).
		call(0, "toolu_build", "Bash", "make", "").
		call(time.Second, "toolu_read", "Read", "", "").
		status(time.Second, "tool_running", []string{"toolu_build", "toolu_read"}).
		status(100*time.Second, "tool_running", []string{"toolu_read"}).
		status(101*time.Second, "model_generating", nil)
	profile = profileSession(testFacts, queued.events, testFolders)
	if got := sliceSeconds(profile, SliceForegroundStep, string(StepBuild), 9); !near(got, 100) {
		t.Fatalf("build seconds %v: a read queued behind the build waits for it", got)
	}
	if got := sliceSeconds(profile, SliceForegroundStep, string(StepFileTool), 9); !near(got, 1) {
		t.Fatalf("read seconds %v", got)
	}
}

func TestProfileMarksRerunsWithNoEditBetween(t *testing.T) {
	line := newTimeline(time.Date(2026, 3, 2, 10, 0, 0, 0, time.UTC))
	run := func(at time.Duration, toolID, command string) {
		line.call(at, toolID, "Bash", command, "").
			status(at, "tool_running", []string{toolID}).
			status(at+40*time.Second, "model_generating", nil)
	}
	run(0, "toolu_first", "cargo test --workspace -- --test-threads=4")
	run(60*time.Second, "toolu_second", "cargo test --workspace -- --test-threads=8")
	line.call(120*time.Second, "toolu_edit", "Edit", "", "").
		status(120*time.Second, "tool_running", []string{"toolu_edit"}).
		status(121*time.Second, "model_generating", nil)
	run(130*time.Second, "toolu_third", "cargo test --workspace -- --test-threads=8")
	line.call(190*time.Second, "toolu_sed", "Bash", "sed -i 's/a/b/' src/lib.rs", "").
		status(190*time.Second, "tool_running", []string{"toolu_sed"}).
		status(191*time.Second, "model_generating", nil)
	run(200*time.Second, "toolu_fourth", "cargo test --workspace -- --test-threads=8")
	run(260*time.Second, "toolu_fifth", "cargo test --workspace -- --test-threads=8")
	profile := profileSession(testFacts, line.events, testFolders)

	if step := stepByID(t, profile, "toolu_second"); step.RepeatsToolID != "toolu_first" {
		t.Fatalf("second run %+v: the same command, numbers aside, with nothing edited between", step)
	}
	if step := stepByID(t, profile, "toolu_third"); step.RepeatsToolID != "" {
		t.Fatalf("third run %+v: an Edit came between", step)
	}
	if step := stepByID(t, profile, "toolu_fourth"); step.RepeatsToolID != "" {
		t.Fatalf("fourth run %+v: a sed -i came between", step)
	}
	if step := stepByID(t, profile, "toolu_fifth"); step.RepeatsToolID != "toolu_fourth" {
		t.Fatalf("fifth run %+v", step)
	}
}

func TestProfileMarksAForegroundCommandThatRanToItsTimeLimit(t *testing.T) {
	line := newTimeline(time.Date(2026, 3, 2, 10, 0, 0, 0, time.UTC)).
		call(0, "toolu_default", "Bash", "cargo test", "").
		status(0, "tool_running", []string{"toolu_default"}).
		status(121*time.Second, "model_generating", nil).
		add(130*time.Second, sessionlogstore.TimingEvent{Type: "tool_call", ToolID: "toolu_named", ToolName: "Bash", Command: "go test ./...", TimeoutMilliseconds: 300_000}).
		status(130*time.Second, "tool_running", []string{"toolu_named"}).
		status(431*time.Second, "model_generating", nil).
		call(440*time.Second, "toolu_short", "Bash", "go test ./internal/...", "").
		status(440*time.Second, "tool_running", []string{"toolu_short"}).
		status(500*time.Second, "model_generating", nil).
		call(510*time.Second, "toolu_codex", "command_execution", "go test ./...", "").
		status(510*time.Second, "tool_running", []string{"toolu_codex"}).
		status(631*time.Second, "model_generating", nil)
	profile := profileSession(testFacts, line.events, testFolders)

	for toolID, want := range map[string]StepEnding{"toolu_default": StepTimeLimit, "toolu_named": StepTimeLimit, "toolu_short": StepReturned, "toolu_codex": StepReturned} {
		if step := stepByID(t, profile, toolID); step.EndedAs != want {
			t.Fatalf("%s ended as %s, want %s", toolID, step.EndedAs, want)
		}
	}
}

func TestProfileFindsSilenceWhileGenerating(t *testing.T) {
	line := newTimeline(time.Date(2026, 3, 2, 10, 0, 0, 0, time.UTC)).
		status(0, "model_generating", nil).
		other(time.Minute, "stream").
		other(13*time.Minute, "stream").
		status(14*time.Minute, "idle", nil).
		other(40*time.Minute, "session_info").
		status(41*time.Minute, "model_generating", nil).
		other(50*time.Minute, "stream")
	profile := profileSession(testFacts, line.events, testFolders)

	if len(profile.Silences) != 1 {
		t.Fatalf("silences %+v: only the 12 minutes while generating", profile.Silences)
	}
	silence := profile.Silences[0]
	if silence.State != "model_generating" || silence.EndedAt.Sub(silence.StartedAt) != 12*time.Minute {
		t.Fatalf("silence %+v", silence)
	}
}

func TestProfileSplitsTimeAtUTCMidnight(t *testing.T) {
	line := newTimeline(time.Date(2026, 3, 2, 23, 59, 0, 0, time.UTC)).
		call(0, "toolu_film", "Bash", "node render.mjs --pieces", "").
		status(0, "tool_running", []string{"toolu_film"}).
		status(3*time.Minute, "model_generating", nil)
	profile := profileSession(testFacts, line.events, testFolders)

	byDay := map[string]float64{}
	for _, slice := range profile.Slices {
		if slice.Measure == SliceForegroundStep {
			byDay[slice.Day.Format("2006-01-02")] += slice.Seconds
		}
	}
	if !near(byDay["2026-03-02"], 60) || !near(byDay["2026-03-03"], 120) {
		t.Fatalf("by day %v", byDay)
	}
}

func TestProfileLeavesOutCallsWithNoEndAndCapsLongOnes(t *testing.T) {
	line := newTimeline(time.Date(2026, 3, 2, 10, 0, 0, 0, time.UTC)).
		call(0, "toolu_stuck", "Bash", "make", "").
		status(0, "tool_running", []string{"toolu_stuck"}).
		status(20*time.Hour, "aborted", nil).
		call(21*time.Hour, "toolu_open", "Bash", "make", "").
		status(21*time.Hour, "tool_running", []string{"toolu_open"})
	profile := profileSession(testFacts, line.events, testFolders)

	if stuck := stepByID(t, profile, "toolu_stuck"); stuck.Seconds() != maximumForegroundStep.Seconds() {
		t.Fatalf("stuck %+v: capped at %s", stuck, maximumForegroundStep)
	}
	for _, step := range profile.Steps {
		if step.ToolID == "toolu_open" {
			t.Fatalf("a call still in flight at the last status is left out: %+v", step)
		}
	}
}

func TestStepRulesSortCalls(t *testing.T) {
	for _, row := range []struct {
		toolName, command, description string
		want                           StepKind
	}{
		{"Bash", "while ! curl -sf localhost:8080/health; do sleep 5; done", "", StepWaiting},
		{"Bash", "sleep 300 && tail -n 20 build.log", "", StepWaiting},
		{"Bash", "sleep 5 && curl -s localhost:8080", "", StepUnsorted},
		{"Bash", "ls", "Wait for the deploy to finish", StepWaiting},
		{"Bash", "cd ~/repos/game && cargo test --workspace", "", StepTest},
		{"Bash", "go test ./... && ./deploy.sh", "", StepTest},
		{"Bash", "./deploy.sh", "", StepDeploy},
		{"Bash", "npx vite build", "", StepBuild},
		{"Bash", "node scripts/film.mjs --scene intro", "", StepRender},
		{"Bash", "bridge-agent -instance inst_1 'look at the screen'", "", StepSubagent},
		{"Bash", "./scripts/x.sh", "Rebuild the wasm bundle", StepBuild},
		{"Bash", "git status", "", StepUnsorted},
		{"command_execution", "/bin/bash -lc 'go test ./...'", "", StepTest},
		{"Read", "", "", StepFileTool},
		{"file_change", "", "", StepFileTool},
		{"Monitor", "", "", StepWaiting},
		{"Agent", "", "", StepSubagent},
		{"WebSearch", "", "", StepOtherTool},
		{"mcp__browser__navigate", "", "", StepOtherTool},
		{"image_generation", "", "", StepRender},
	} {
		if got := sortStep(row.toolName, row.command, row.description); got != row.want {
			t.Errorf("%s %q %q sorts as %s, want %s", row.toolName, row.command, row.description, got, row.want)
		}
	}
}

func TestRepositoryOfPathAndCommand(t *testing.T) {
	for _, row := range []struct {
		machineID, written string
		want               int64
	}{
		{"m_laptop", "/home/dana/repos/game", 7},
		{"m_laptop", "/home/dana/repos/game/src/main.rs", 7},
		{"m_laptop", "/home/dana/repos/game-wt-menu/src", 7},
		{"m_laptop", "/home/dana/repos/gamepad", 0},
		{"m_laptop", "~/repos/site/index.html", 9},
		{"m_laptop", "$HOME/repos/site", 9},
		{"m_laptop", "/home/dana/repos/scratch/x", 0},
		{"m_laptop", "repos/site", 0},
		{"m_other", "/home/dana/repos/game", 0},
		{"m_other", "~/repos/game", 0},
	} {
		if got := testFolders.repositoryOfPath(row.machineID, row.written); got != row.want {
			t.Errorf("%s %s: %d, want %d", row.machineID, row.written, got, row.want)
		}
	}
	for _, row := range []struct {
		command string
		want    int64
	}{
		{"cd /home/dana/repos/game && cargo test", 7},
		{"cargo test --manifest-path=~/repos/game/Cargo.toml", 7},
		{"cp /tmp/x.png /home/dana/repos/site/img/", 9},
		{"cd /tmp && ls; cd \"/home/dana/repos/game-wt-menu\" && make", 7},
		{"git status", 0},
	} {
		if got := testFolders.repositoryOfCommand("m_laptop", row.command); got != row.want {
			t.Errorf("%q: %d, want %d", row.command, got, row.want)
		}
	}
}

func TestStepLabelPrefersTheDescriptionAndBlanksSecrets(t *testing.T) {
	if got := stepLabel("Run the tests", "go test ./..."); got != "Run the tests" {
		t.Fatalf("label %q", got)
	}
	got := stepLabel("", "curl -H 'Authorization: Bearer abc123def456ghi789jkl012mno345pqr678' https://example.test/x --data token=s3cret\nsecond line")
	if strings.Contains(got, "abc123def456") || strings.Contains(got, "s3cret") || strings.Contains(got, "second line") {
		t.Fatalf("label %q keeps a secret or a second line", got)
	}
	if got := stepLabel("", strings.Repeat("echo hi; ", 100)); len([]rune(got)) > stepLabelCharacters+1 {
		t.Fatalf("label of %d characters", len([]rune(got)))
	}
}

func TestCommandDigestSetsAsideNumbersAndScratchPaths(t *testing.T) {
	if commandDigest("PORT=8081 go test ./... > /tmp/run-1/out.txt") != commandDigest("PORT=8090  go test ./... > /tmp/run-2/out.txt") {
		t.Fatal("two runs that differ in a port and a scratch folder are one command")
	}
	if commandDigest("go test ./a") == commandDigest("go test ./b") {
		t.Fatal("two commands on different packages are two commands")
	}
}

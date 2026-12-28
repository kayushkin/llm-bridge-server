package harnesstasks

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/automation/backgroundwork"
	"github.com/kayushkin/llm-bridge-server/internal/config"
	"github.com/kayushkin/llm-bridge-server/internal/harnesscatalog"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
	"github.com/kayushkin/llm-bridge/servicesettings"
)

func testSettings(t *testing.T, environment map[string]string) *servicesettings.Registry {
	t.Helper()
	settings, err := config.NewSettingsRegistry(servicesettings.MapEnvironment(environment))
	if err != nil {
		t.Fatal(err)
	}
	return settings
}

// recordedVersions keeps what the updaters recorded, in memory.
type recordedVersions struct {
	mutex    sync.Mutex
	versions map[string]store.HarnessProgramVersions
	err      error
}

func (records *recordedVersions) RecordHarnessProgramVersions(versions store.HarnessProgramVersions) error {
	records.mutex.Lock()
	defer records.mutex.Unlock()
	if records.versions == nil {
		records.versions = map[string]store.HarnessProgramVersions{}
	}
	records.versions[versions.Harness] = versions
	return nil
}

func (records *recordedVersions) HarnessProgramVersionsByHarness() (map[string]store.HarnessProgramVersions, error) {
	records.mutex.Lock()
	defer records.mutex.Unlock()
	return records.versions, records.err
}

// scriptedShell answers each script from a table and counts what it ran.
type scriptedShell struct {
	mutex   sync.Mutex
	answers map[string][]shellAnswer
	ran     []string
}

type shellAnswer struct {
	output string
	err    error
}

func (shell *scriptedShell) Run(_ context.Context, script string) (string, error) {
	shell.mutex.Lock()
	defer shell.mutex.Unlock()
	shell.ran = append(shell.ran, script)
	answers := shell.answers[script]
	if len(answers) == 0 {
		return "", fmt.Errorf("the test has no answer for %q", script)
	}
	answer := answers[0]
	if len(answers) > 1 {
		shell.answers[script] = answers[1:]
	}
	return answer.output, answer.err
}

func (shell *scriptedShell) count(script string) int {
	shell.mutex.Lock()
	defer shell.mutex.Unlock()
	count := 0
	for _, ran := range shell.ran {
		if ran == script {
			count++
		}
	}
	return count
}

func newHarnesses(t *testing.T, shell Shell, records VersionRecords, now func() time.Time) *Harnesses {
	t.Helper()
	harnesses, err := New(Dependencies{
		Store: records, Settings: testSettings(t, nil), Shell: shell, Now: now,
		WrapperInstalled:   func(h msg.Harness) bool { return h != msg.HarnessDevin },
		ModelLists:         &recordedModelLists{},
		RegisteredModelIDs: func() (map[string]bool, error) { return map[string]bool{"known": true}, nil },
		ReadModelList: func(_ context.Context, h msg.Harness) (msg.HarnessModelList, error) {
			return msg.HarnessModelList{Harness: h, ProgramVersion: "1.0", Models: []msg.HarnessModel{{ID: "known", Name: "Known"}}}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return harnesses
}

// The harnesses that have a session file switch are declared in config, which
// cannot read the harness catalog; they must be the ones whose wrapper
// reports changed sessions, or a harness would be watched with no switch.
func TestTheSessionFileSwitchesAreTheHarnessesThatReportChangedSessions(t *testing.T) {
	want := harnesscatalog.HarnessesWithCapability(harnesscatalog.CapabilityReportChangedSessions)
	if !slices.Equal(config.HarnessesWithSessionFileSwitches, want) {
		t.Errorf("config.HarnessesWithSessionFileSwitches = %v, want the harnesses with %s: %v",
			config.HarnessesWithSessionFileSwitches, harnesscatalog.CapabilityReportChangedSessions, want)
	}
}

func TestEveryHarnessSectionHasAnUpdater(t *testing.T) {
	sections := HarnessesWithSections()
	if len(sections) == 0 {
		t.Fatal("no harness has a section")
	}
	for _, h := range sections {
		if _, found := commandLinePrograms[h]; !found {
			t.Errorf("harness %s has a section but no updater", h)
		}
	}
}

// The tasks pass the registry's own checks and name only declared settings,
// and the updater of Claude Code takes over the job of the task that updated
// Claude Code and Codex together.
func TestTheTasksRegisterWithTheirSwitchesAndFormerKeys(t *testing.T) {
	harnesses := newHarnesses(t, &scriptedShell{}, &recordedVersions{}, time.Now)
	registry, err := backgroundwork.NewRegistry(harnesses.Tasks()...)
	if err != nil {
		t.Fatalf("NewRegistry = %v", err)
	}
	if err := registry.CheckSettings(config.SettingDefinitions()); err != nil {
		t.Fatalf("CheckSettings = %v", err)
	}
	watcher, found := registry.Task(WatcherTaskKey)
	if !found || watcher.Harness != "" || watcher.SwitchedBy != backgroundwork.SwitchedByNothing {
		t.Errorf("watcher = %+v, want a group-wide task that is always on", watcher)
	}
	for _, h := range HarnessesWithSections() {
		updater, found := registry.Task(UpdaterTaskKey(h))
		if !found || updater.Kind != backgroundwork.KindScheduled || updater.Harness != h || updater.Group != backgroundwork.GroupHarnesses {
			t.Errorf("updater of %s = %+v", h, updater)
		}
		if updater.DefaultEnabled != (h != msg.HarnessDevin) {
			t.Errorf("updater of %s starts enabled = %v, want it on only where the wrapper is installed", h, updater.DefaultEnabled)
		}
	}
	for _, h := range config.HarnessesWithSessionFileSwitches {
		sync, found := registry.Task(SessionFileSyncTaskKey(h))
		if !found || sync.SwitchedBy != backgroundwork.SwitchedBySetting || sync.EnabledSettingKey != config.SettingExternalActivityEnabled(h) {
			t.Errorf("session file sync of %s = %+v", h, sync)
		}
	}
	claudeCode, _ := registry.Task(UpdaterTaskKey(msg.HarnessClaudeCode))
	if !slices.Equal(claudeCode.FormerKeys, []string{"harness_cli_update"}) {
		t.Errorf("Claude Code's updater former keys = %v, want harness_cli_update", claudeCode.FormerKeys)
	}
	for _, h := range harnesscatalog.HarnessesWithCapability(harnesscatalog.CapabilityListModels) {
		reader, found := registry.Task(ModelListTaskKey(h))
		if !found || reader.Kind != backgroundwork.KindScheduled || reader.Harness != h || !reader.DefaultEnabled {
			t.Errorf("model list reader of %s = %+v, want a scheduled task that starts on", h, reader)
		}
	}
	schedules := map[string]bool{}
	for _, task := range registry.ScheduledTasks() {
		if schedules[task.DefaultSchedule] {
			t.Errorf("two tasks start at %q", task.DefaultSchedule)
		}
		schedules[task.DefaultSchedule] = true
	}
	devinSync, _ := registry.Task(SessionFileSyncTaskKey(msg.HarnessDevin))
	if problem := devinSync.Problem(); !strings.Contains(problem, "not installed") {
		t.Errorf("Devin's sync with no wrapper says %q, want that it is not installed", problem)
	}
}

func TestTheUpdaterInstallsTheNewestReleaseAndRecordsIt(t *testing.T) {
	shell := &scriptedShell{answers: map[string][]shellAnswer{
		"claude --version": {{output: "2.1.300 (Claude Code)\n"}, {output: "2.1.341 (Claude Code)\n"}},
		"npm view '@anthropic-ai/claude-code' version":                                                              {{output: "2.1.341\n"}},
		"npm install -g '@anthropic-ai/claude-code@2.1.341' && if command -v mise >/dev/null; then mise reshim; fi": {{output: "changed 1 package\n"}},
	}}
	records := &recordedVersions{}
	checkedAt := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	harnesses := newHarnesses(t, shell, records, func() time.Time { return checkedAt })
	output, err := harnesses.update(context.Background(), msg.HarnessClaudeCode, commandLinePrograms[msg.HarnessClaudeCode])
	if err != nil {
		t.Fatalf("update = %v\n%s", err, output)
	}
	for _, want := range []string{"changed 1 package", "claude: 2.1.300 -> 2.1.341 (newest 2.1.341)", "Claude Code 1.0 offers 1 models"} {
		if !strings.Contains(output, want) {
			t.Errorf("output lacks %q:\n%s", want, output)
		}
	}
	recorded := records.versions[string(msg.HarnessClaudeCode)]
	if recorded.InstalledVersion != "2.1.341" || recorded.NewestVersion != "2.1.341" || !recorded.CheckedAt.Equal(checkedAt) {
		t.Errorf("recorded %+v", recorded)
	}
	views, err := harnesses.DescribeHarnesses(context.Background(), []msg.Harness{msg.HarnessClaudeCode})
	if err != nil {
		t.Fatal(err)
	}
	if views[0].InstalledVersion != "2.1.341" || views[0].NewestVersion != "2.1.341" || views[0].Label != "Claude Code" {
		t.Errorf("view after the update = %+v, want the version the update read and no new read", views[0])
	}
	if count := shell.count("claude --version"); count != 2 {
		t.Errorf("claude --version ran %d times, want 2", count)
	}
}

func TestTheUpdaterSkipsTheInstallAtTheNewestRelease(t *testing.T) {
	shell := &scriptedShell{answers: map[string][]shellAnswer{
		"codex --version":                  {{output: "codex-cli 0.177.1\n"}},
		"npm view '@openai/codex' version": {{output: "0.177.1\n"}},
	}}
	harnesses := newHarnesses(t, shell, &recordedVersions{}, time.Now)
	output, err := harnesses.update(context.Background(), msg.HarnessCodex, commandLinePrograms[msg.HarnessCodex])
	if err != nil {
		t.Fatalf("update = %v\n%s", err, output)
	}
	if !strings.Contains(output, "codex 0.177.1 is the newest release") {
		t.Errorf("output = %q", output)
	}
	for _, script := range shell.ran {
		if strings.HasPrefix(script, "npm install") {
			t.Errorf("ran %q at the newest release", script)
		}
	}
}

func TestTheUpdaterFailsUnlessTheProgramIsAtTheNewestReleaseAfterwards(t *testing.T) {
	install := "npm install -g '@openai/codex@0.178.0' && if command -v mise >/dev/null; then mise reshim; fi"
	for _, test := range []struct {
		name    string
		answers map[string][]shellAnswer
		want    string
	}{
		{
			name: "still old",
			answers: map[string][]shellAnswer{
				"codex --version":                  {{output: "codex-cli 0.177.1\n"}},
				"npm view '@openai/codex' version": {{output: "0.178.0\n"}},
				install:                            {{output: "npm error EACCES\n", err: errors.New("exit status 243")}},
			},
			want: "codex is 0.177.1 after the update, not the newest release 0.178.0",
		},
		{
			name: "not installed afterwards",
			answers: map[string][]shellAnswer{
				"codex --version":                  {{output: "bash: codex: command not found\n", err: errors.New("exit status 127")}},
				"npm view '@openai/codex' version": {{output: "0.178.0\n"}},
				install:                            {{output: "added 1 package\n"}},
			},
			want: "command not found",
		},
		{
			name: "npm names no release",
			answers: map[string][]shellAnswer{
				"codex --version":                  {{output: "codex-cli 0.177.1\n"}},
				"npm view '@openai/codex' version": {{output: "0.178.0; touch /tmp/x\n"}},
			},
			want: "not a release number",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			records := &recordedVersions{}
			harnesses := newHarnesses(t, &scriptedShell{answers: test.answers}, records, time.Now)
			output, err := harnesses.update(context.Background(), msg.HarnessCodex, commandLinePrograms[msg.HarnessCodex])
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Errorf("update = %v, want an error naming %q\n%s", err, test.want, output)
			}
		})
	}
}

func TestASelfUpdatingProgramReadsItsNewestReleaseFromItsManifest(t *testing.T) {
	answer := `{"version":"3000.17.16","platforms":{}}`
	status := http.StatusOK
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.WriteHeader(status)
		fmt.Fprint(writer, answer)
	}))
	defer server.Close()
	program := selfUpdatingProgram{commandName: "devin", releaseManifestURL: server.URL, updateArgumentsText: "update --process-model in-process"}
	shell := &scriptedShell{answers: map[string][]shellAnswer{
		"devin --version":                         {{output: "devin 3000.17.10 (abc)\n"}, {output: "devin 3000.17.16 (fd34b432f577)\n"}},
		"devin update --process-model in-process": {{output: "Updated.\n"}},
	}}
	records := &recordedVersions{}
	harnesses := newHarnesses(t, shell, records, time.Now)
	output, err := harnesses.update(context.Background(), msg.HarnessDevin, program)
	if err != nil {
		t.Fatalf("update = %v\n%s", err, output)
	}
	if recorded := records.versions[string(msg.HarnessDevin)]; recorded.NewestVersion != "3000.17.16" || recorded.InstalledVersion != "3000.17.16" {
		t.Errorf("recorded %+v", recorded)
	}

	status, answer = http.StatusBadGateway, "upstream down"
	if _, err := program.newestVersion(context.Background(), harnesses.dependencies); err == nil || !strings.Contains(err.Error(), "502") {
		t.Errorf("newestVersion on a 502 = %v, want an error naming the status", err)
	}
	status, answer = http.StatusOK, `{"version":""}`
	if _, err := program.newestVersion(context.Background(), harnesses.dependencies); err == nil {
		t.Error("newestVersion with no version = nil, want an error")
	}
}

// The page reads each program's version at most once a minute, every
// harness at once.
func TestDescribeHarnessesReadsEachVersionAtMostOnceAMinute(t *testing.T) {
	shell := &scriptedShell{answers: map[string][]shellAnswer{
		"claude --version": {{output: "2.1.341 (Claude Code)\n"}},
		"codex --version":  {{output: "codex-cli 0.177.1\n"}},
		"devin --version":  {{output: "", err: errors.New("exit status 127")}},
	}}
	checkedAt := time.Date(2026, 12, 11, 4, 15, 0, 0, time.UTC)
	records := &recordedVersions{versions: map[string]store.HarnessProgramVersions{
		string(msg.HarnessCodex): {Harness: string(msg.HarnessCodex), InstalledVersion: "0.177.1", NewestVersion: "0.178.0", CheckedAt: checkedAt},
	}}
	now := checkedAt
	harnesses := newHarnesses(t, shell, records, func() time.Time { return now })
	sections := HarnessesWithSections()
	for range 2 {
		views, err := harnesses.DescribeHarnesses(context.Background(), sections)
		if err != nil {
			t.Fatal(err)
		}
		byHarness := map[msg.Harness]backgroundwork.HarnessView{}
		for _, view := range views {
			byHarness[view.Harness] = view
		}
		if view := byHarness[msg.HarnessCodex]; view.InstalledVersion != "0.177.1" || view.NewestVersion != "0.178.0" || view.NewestVersionCheckedAt == nil || view.Program != "codex" {
			t.Errorf("Codex = %+v", view)
		}
		if view := byHarness[msg.HarnessDevin]; view.InstalledVersion != "" || !strings.Contains(view.InstalledVersionError, "exit status 127") || view.NewestVersion != "" {
			t.Errorf("Devin = %+v, want the failed read and no newest release", view)
		}
		now = now.Add(30 * time.Second)
	}
	if count := shell.count("claude --version"); count != 1 {
		t.Errorf("claude --version ran %d times in a minute, want 1", count)
	}
	now = now.Add(time.Minute)
	if _, err := harnesses.DescribeHarnesses(context.Background(), sections); err != nil {
		t.Fatal(err)
	}
	if count := shell.count("claude --version"); count != 2 {
		t.Errorf("claude --version ran %d times after a minute, want 2", count)
	}

	records.err = errors.New("database gone")
	if _, err := harnesses.DescribeHarnesses(context.Background(), sections); err == nil {
		t.Error("DescribeHarnesses with no records = nil, want the error")
	}
}

// The login shell answers only what the script wrote, whatever the profile
// prints first, and a script that fails answers its output with the error.
func TestTheLoginShellAnswersOnlyTheScriptsOutput(t *testing.T) {
	output, err := loginShell{}.Run(context.Background(), "echo one; echo two >&2")
	if err != nil || output != "one\ntwo\n" {
		t.Errorf("Run = %q, %v; want the script's two lines", output, err)
	}
	output, err = loginShell{}.Run(context.Background(), "echo failing; exit 3")
	if err == nil || output != "failing\n" {
		t.Errorf("Run of a failing script = %q, %v; want its output and an error", output, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if _, err := (loginShell{}).Run(ctx, "sleep 30"); err == nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Run past its deadline = %v, want the deadline named", err)
	}
}

func TestInstalledVersionReadsTheReleaseFromEachProgramsAnswer(t *testing.T) {
	for answer, want := range map[string]string{
		"2.1.341 (Claude Code)\n":           "2.1.341",
		"codex-cli 0.177.1\n":               "0.177.1",
		"devin 3000.17.16 (fd34b432f577)\n": "3000.17.16",
		"codex-cli 0.178.0-alpha.2\n":       "0.178.0-alpha.2",
	} {
		shell := &scriptedShell{answers: map[string][]shellAnswer{"x --version": {{output: answer}}}}
		if got, err := installedVersion(context.Background(), shell, "x"); err != nil || got != want {
			t.Errorf("installedVersion of %q = %q, %v; want %q", answer, got, err, want)
		}
	}
	shell := &scriptedShell{answers: map[string][]shellAnswer{"x --version": {{output: "no version here\n"}}}}
	if _, err := installedVersion(context.Background(), shell, "x"); err == nil {
		t.Error("installedVersion of an answer with no release = nil, want an error")
	}
}

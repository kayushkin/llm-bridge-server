package workerprograms

import (
	"bufio"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/access/login"
	"github.com/kayushkin/llm-bridge-server/internal/access/principals"
	"github.com/kayushkin/llm-bridge-server/internal/automation/backgroundwork"
	"github.com/kayushkin/llm-bridge-server/internal/config"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge-server/internal/store/storetest"
	"github.com/kayushkin/llm-bridge-server/postgresstorage/postgrestest"
	"github.com/kayushkin/llm-bridge/servicesettings"
)

const (
	testServerURL                  = "http://127.0.0.1:8160"
	testStartSessionsAsPrincipalID = "principal_000001"
)

// fixture is a bridge core store and a principal-store, each in a Postgres
// database of its own, and a folder of stand-in programs.
type fixture struct {
	store             *store.Store
	principals        *principals.Store
	programsDirectory string
	startSessionsAs   string
	settings          *servicesettings.Registry
	dashToken         string
	now               time.Time
}

// memoryStoredValues keeps a test server's stored settings in a map.
type memoryStoredValues map[string]string

func (values memoryStoredValues) Load() (map[string]string, error) { return values, nil }
func (values memoryStoredValues) Save(key, value string) error {
	values[key] = value
	return nil
}

// newSettings is the server's own settings registry over the environment
// given, with its stored settings in memory.
func newSettings(t *testing.T, environment map[string]string) *servicesettings.Registry {
	t.Helper()
	registry, err := config.NewSettingsRegistry(servicesettings.MapEnvironment(environment))
	if err != nil {
		t.Fatal(err)
	}
	if err := registry.AttachStoredValues(memoryStoredValues{}, nil); err != nil {
		t.Fatal(err)
	}
	return registry
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	principalModule, err := principals.Module()
	if err != nil {
		t.Fatal(err)
	}
	principalDatabase := postgrestest.NewDatabase(t, principalModule)
	return &fixture{
		store:             storetest.NewDatabase(t).OpenStore(),
		principals:        principals.New(principalDatabase.Open(principalModule)),
		programsDirectory: t.TempDir(),
		startSessionsAs:   testStartSessionsAsPrincipalID,
		settings:          newSettings(t, nil),
		dashToken:         "a dash token",
		now:               time.Date(2030, time.March, 15, 12, 0, 0, 0, time.UTC),
	}
}

// principalLookup answers login's lookups from principal-store directly.
type principalLookup struct{ principals *principals.Store }

func (lookup principalLookup) LookUp(ctx context.Context, principalID string) (principals.Principal, error) {
	found, err := lookup.principals.Get(ctx, principalID, false)
	if err != nil {
		return principals.Principal{}, err
	}
	return *found, nil
}

// programsStartedAt builds the tasks as a server process started at the
// given time would, with the shared minting code of the login service.
func (f *fixture) programsStartedAt(t *testing.T, startedAt time.Time) *Programs {
	t.Helper()
	tokenIssuer := &login.Service{Dependencies: login.Dependencies{
		Store:                f.store,
		PrincipalLookupCache: func() login.PrincipalLookupCache { return principalLookup{f.principals} },
	}}
	programs, err := New(Dependencies{
		Store:                      f.store,
		PrincipalStore:             func() PrincipalStore { return f.principals },
		ServicePrincipalTokens:     tokenIssuer,
		ServerURL:                  func() string { return testServerURL },
		ProgramsDirectory:          func() string { return f.programsDirectory },
		StartSessionsAsPrincipalID: func() string { return f.startSessionsAs },
		ProcessStartedAt:           startedAt,
		Settings:                   f.settings,
		DashToken:                  func(context.Context) (string, error) { return f.dashToken, nil },
		HomeDirectory:              "/home/someone",
		Now:                        func() time.Time { return f.now },
	})
	if err != nil {
		t.Fatal(err)
	}
	return programs
}

// installProgram writes a stand-in for a worker program: a shell script
// that runs body.
func (f *fixture) installProgram(t *testing.T, fileName, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(f.programsDirectory, fileName), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

// installEnvironmentRecorder installs a stand-in that writes its whole
// environment beside itself, so a test reads what a run handed it without
// the program printing anything.
func (f *fixture) installEnvironmentRecorder(t *testing.T, fileName string) {
	t.Helper()
	f.installProgram(t, fileName, `env > "$0.environment"; echo ran`)
}

// recordedEnvironment reads what the recorder wrote, every value of every
// name.
func (f *fixture) recordedEnvironment(t *testing.T, fileName string) map[string][]string {
	t.Helper()
	file, err := os.Open(filepath.Join(f.programsDirectory, fileName+".environment"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	environment := map[string][]string{}
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		name, value, found := strings.Cut(scanner.Text(), "=")
		if found {
			environment[name] = append(environment[name], value)
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	return environment
}

func taskOf(t *testing.T, programs *Programs, key string) backgroundwork.Task {
	t.Helper()
	for _, task := range programs.Tasks() {
		if task.Key == key {
			return task
		}
	}
	t.Fatalf("no task %s", key)
	return backgroundwork.Task{}
}

func runTask(t *testing.T, programs *Programs, key string) string {
	t.Helper()
	output, err := taskOf(t, programs, key).Run(context.Background())
	if err != nil {
		t.Fatalf("run %s: %v", key, err)
	}
	return output
}

// The commands older shell jobs ran each program with, with made-up paths;
// programTaskCommands (program_tasks_test.go) adds the program tasks'.
var olderCommandsByTask = map[string][]string{
	"reminder_coordinator": {
		"set -a; . $HOME/.config/workers/reminder-coordinator.env; set +a; exec $HOME/bin/reminder-coordinator",
		"/opt/bridge/bin/reminder-coordinator -dry-run",
	},
	"spend_ceiling_guard": {
		"set -a; . $HOME/.config/workers/spend-ceiling-guard.env; set +a; exec $HOME/bin/spend-ceiling-guard",
	},
	"prediction_resolve_sweep": {
		"set -a; . $HOME/.config/workers/command-line-tools.env; set +a; exec $HOME/bin/prediction-resolve-sweep.sh",
	},
	"model_poll": {
		"set -a; . $HOME/.config/workers/command-line-tools.env; set +a; MS_POSTGRES_URL_FILE=$HOME/.config/landing/postgres-url ASK_ENVIRONMENT_FILE=$HOME/.config/workers/ask.env exec $HOME/bin/model-poll",
		"model-poll",
	},
	"harness_tool_review": {
		`set -a; . $HOME/.config/workers/command-line-tools.env; set +a; PATH="$HOME/.local/share/mise/shims:$PATH" exec $HOME/bin/harness-tool-review.sh`,
	},
}

// Commands no worker program task may take over.
var commandsOfOtherJobs = []string{
	"set -a; . $HOME/.config/workers/command-line-tools.env; set +a; exec $HOME/bin/contact-review-trigger.sh 4 5",
	"$HOME/bin/ask -from someone -title 'model-poll said'",
	"exec $HOME/bin/model-poll-archive",
	"cat $HOME/.config/workers/reminder-coordinator.env",
	"curl -sfS -X POST http://localhost:8099/api/check/disk-root",
}

// Each task takes over the shell job that ran its program, by whatever path,
// and no other task's or job's.
func TestEachTaskRecognizesTheCommandsThatRanItsProgramAndNoOthers(t *testing.T) {
	programs := newFixture(t).programsStartedAt(t, time.Now())
	tasks := programs.Tasks()
	commandsByTask := map[string][]string{}
	for key, commands := range olderCommandsByTask {
		commandsByTask[key] = commands
	}
	for key, commands := range programTaskCommands {
		commandsByTask[key] = commands
	}
	if len(tasks) != len(commandsByTask) {
		t.Fatalf("%d tasks, %d with example commands", len(tasks), len(commandsByTask))
	}
	for _, task := range tasks {
		for commandTask, commands := range commandsByTask {
			for _, command := range commands {
				if got, want := task.RecognizesCommand(command), commandTask == task.Key; got != want {
					t.Errorf("task %s recognizes %q: %v, want %v", task.Key, command, got, want)
				}
			}
		}
		for _, command := range append(append([]string(nil), commandsOfOtherJobs...), commandsNoProgramTaskTakes...) {
			if task.RecognizesCommand(command) {
				t.Errorf("task %s recognizes another job's command %q", task.Key, command)
			}
		}
	}
}

// The tasks make a registry, and every setting a task names is one the
// server declares.
func TestTheTasksMakeARegistryAndNameOnlyDeclaredSettings(t *testing.T) {
	programs := newFixture(t).programsStartedAt(t, time.Now())
	if _, err := backgroundwork.NewRegistry(programs.Tasks()...); err != nil {
		t.Fatal(err)
	}
	declared := map[string]bool{}
	for _, definition := range config.SettingDefinitions() {
		declared[definition.Key] = true
	}
	for _, task := range programs.Tasks() {
		if !task.ActsAsPrincipal {
			t.Errorf("task %s does not say it acts as a principal, so the page offers no principal picker for it", task.Key)
		}
		for _, key := range task.SettingKeys {
			if !declared[key] {
				t.Errorf("task %s names setting %s, which the server does not declare", task.Key, key)
			}
		}
	}
}

// A run hands the program this server's address, a token for the task's own
// principal, the principal its sessions run as and the ask beside it, in
// place of any the server's environment carries, and none of the server's
// secrets.
func TestARunGivesTheProgramTheServerAddressAndItsTokenAndNoServerSecret(t *testing.T) {
	for _, name := range config.SecretEnvironmentVariableNames() {
		t.Setenv(name, "a secret of the server")
	}
	t.Setenv(config.PostgresURLEnvironmentVariable, "postgres://server:password@localhost/bridge")
	t.Setenv(bridgeURLVariable, "http://somewhere-else.example")
	t.Setenv(askProgramVariable, "/elsewhere/ask")
	f := newFixture(t)
	f.installEnvironmentRecorder(t, "reminder-coordinator")
	programs := f.programsStartedAt(t, time.Now())

	if output := runTask(t, programs, "reminder_coordinator"); output != "ran\n" {
		t.Fatalf("output %q", output)
	}
	environment := f.recordedEnvironment(t, "reminder-coordinator")
	for _, name := range config.SecretEnvironmentVariableNames() {
		if _, found := environment[name]; found {
			t.Errorf("the program got the server's %s", name)
		}
	}
	held := programs.heldTokens["reminder_coordinator"]
	recorded, found, err := f.store.BackgroundWorkPrincipalOf("reminder_coordinator")
	if err != nil || !found {
		t.Fatalf("no principal recorded: %v", err)
	}
	want := map[string]string{
		bridgeURLVariable:                   testServerURL,
		bridgeServicePrincipalTokenVariable: held.token,
		startSessionsAsPrincipalIDVariable:  testStartSessionsAsPrincipalID,
		askProgramVariable:                  filepath.Join(f.programsDirectory, "ask"),
	}
	for name, value := range want {
		if got := environment[name]; len(got) != 1 || got[0] != value {
			t.Errorf("%s: the program got %d values, want exactly the one the server set", name, len(got))
		}
	}
	if held.principalID != recorded.PrincipalID || !strings.HasPrefix(held.token, login.ServicePrincipalTokenPrefix+".") {
		t.Fatalf("held token is for %s, the task acts as %s", held.principalID, recorded.PrincipalID)
	}

	// A program that starts no sessions gets no principal to start them as,
	// and no ask.
	f.installEnvironmentRecorder(t, "spend-ceiling-guard")
	runTask(t, programs, "spend_ceiling_guard")
	guardEnvironment := f.recordedEnvironment(t, "spend-ceiling-guard")
	if _, found := guardEnvironment[startSessionsAsPrincipalIDVariable]; found {
		t.Error("spend-ceiling-guard got a principal to start sessions as")
	}
	if got := guardEnvironment[askProgramVariable]; len(got) != 1 || got[0] != "/elsewhere/ask" {
		t.Errorf("spend-ceiling-guard's %s was changed: %v", askProgramVariable, got)
	}
}

// The first run of a task makes its principal: a service holding tokens,
// named after the task, an administrator, recorded as made by the server.
// Every later run in the process carries the same token.
func TestTheFirstRunMakesTheTaskPrincipalAndLaterRunsReuseItsToken(t *testing.T) {
	f := newFixture(t)
	f.installEnvironmentRecorder(t, "model-poll")
	programs := f.programsStartedAt(t, time.Now())

	runTask(t, programs, "model_poll")
	first := programs.heldTokens["model_poll"]
	runTask(t, programs, "model_poll")
	if second := programs.heldTokens["model_poll"]; second != first {
		t.Fatalf("a second run in one process issued another token: %s, then %s", first.recordID, second.recordID)
	}

	recorded, found, err := f.store.BackgroundWorkPrincipalOf("model_poll")
	if err != nil || !found {
		t.Fatalf("no principal recorded: %v", err)
	}
	if recorded.RecordedBy != store.BackgroundWorkTokenIssuer {
		t.Errorf("recorded by %q", recorded.RecordedBy)
	}
	principal, err := f.principals.Get(context.Background(), recorded.PrincipalID, false)
	if err != nil {
		t.Fatal(err)
	}
	if principal.Kind != principals.KindService || !principal.IsAdministrator || !principal.HoldsServicePrincipalTokens || principal.DisplayName != "Background work: New provider models" {
		t.Fatalf("made principal %+v", principal)
	}
	tokens, err := f.store.ListServicePrincipalTokens()
	if err != nil {
		t.Fatal(err)
	}
	if len(tokens) != 1 {
		t.Fatalf("%d tokens issued, want 1", len(tokens))
	}
	if token := tokens[0]; token.ID != first.recordID || token.PrincipalID != recorded.PrincipalID || token.CreatedBy != store.BackgroundWorkTokenIssuer || token.BackgroundWorkTask != "model_poll" {
		t.Fatalf("token record %+v", token)
	}

	// Another task gets a principal of its own.
	f.installEnvironmentRecorder(t, "harness-tool-review.sh")
	runTask(t, programs, "harness_tool_review")
	other, _, err := f.store.BackgroundWorkPrincipalOf("harness_tool_review")
	if err != nil || other.PrincipalID == recorded.PrincipalID {
		t.Fatalf("harness_tool_review acts as %s, model_poll as %s (%v)", other.PrincipalID, recorded.PrincipalID, err)
	}
}

// A token an administrator revoked is replaced at the next run.
func TestARevokedTokenIsReplacedAtTheNextRun(t *testing.T) {
	f := newFixture(t)
	f.installEnvironmentRecorder(t, "prediction-resolve-sweep.sh")
	programs := f.programsStartedAt(t, time.Now())
	runTask(t, programs, "prediction_resolve_sweep")
	first := programs.heldTokens["prediction_resolve_sweep"]
	if _, err := f.store.RevokeServicePrincipalToken(first.recordID, "principal_000001", "a test revokes it"); err != nil {
		t.Fatal(err)
	}

	runTask(t, programs, "prediction_resolve_sweep")
	second := programs.heldTokens["prediction_resolve_sweep"]
	if second.recordID == first.recordID || second.token == first.token || second.principalID != first.principalID {
		t.Fatalf("after a revoke the run carried %s for %s, before %s for %s", second.recordID, second.principalID, first.recordID, first.principalID)
	}
	if got := f.recordedEnvironment(t, "prediction-resolve-sweep.sh")[bridgeServicePrincipalTokenVariable]; len(got) != 1 || got[0] != second.token {
		t.Fatal("the run did not carry the new token")
	}
}

// The next start of the server revokes every token an earlier process issued
// for a task, and no token an administrator issued.
func TestTheNextStartRevokesTheTokensOfEarlierProcesses(t *testing.T) {
	f := newFixture(t)
	f.installEnvironmentRecorder(t, "spend-ceiling-guard")
	earlier := f.programsStartedAt(t, time.Now().Add(-time.Hour))
	runTask(t, earlier, "spend_ceiling_guard")
	earlierToken := earlier.heldTokens["spend_ceiling_guard"]

	administratorsToken := store.ServicePrincipalToken{PrincipalID: earlierToken.principalID, Description: "issued by hand", CreatedBy: "principal_000001"}
	if err := f.store.InsertServicePrincipalToken(&administratorsToken, "a hash of a token an administrator issued"); err != nil {
		t.Fatal(err)
	}

	later := f.programsStartedAt(t, time.Now())
	if err := later.RevokeTokensIssuedBeforeThisStart(); err != nil {
		t.Fatal(err)
	}
	revoked, err := f.store.GetServicePrincipalToken(earlierToken.recordID)
	if err != nil {
		t.Fatal(err)
	}
	if revoked.RevokedAt == nil || revoked.RevokedBy != store.BackgroundWorkTokenIssuer {
		t.Fatalf("the earlier process's token is not revoked by the server: %+v", revoked)
	}
	kept, err := f.store.GetServicePrincipalToken(administratorsToken.ID)
	if err != nil {
		t.Fatal(err)
	}
	if kept.RevokedAt != nil {
		t.Fatal("the start revoked a token an administrator issued")
	}

	// The new process issues its own for the same principal, which a later
	// call at the same start leaves alone.
	runTask(t, later, "spend_ceiling_guard")
	laterToken := later.heldTokens["spend_ceiling_guard"]
	if laterToken.principalID != earlierToken.principalID || laterToken.recordID == earlierToken.recordID {
		t.Fatalf("the later process carries %+v", laterToken.recordID)
	}
	if err := later.RevokeTokensIssuedBeforeThisStart(); err != nil {
		t.Fatal(err)
	}
	if live, err := f.store.GetServicePrincipalToken(laterToken.recordID); err != nil || live.RevokedAt != nil {
		t.Fatalf("the process revoked its own token: %+v %v", live, err)
	}
}

// A program that exits non-zero is an error whose text is its output and why.
func TestAFailingProgramIsAnErrorCarryingItsOutput(t *testing.T) {
	f := newFixture(t)
	f.installProgram(t, "harness-tool-review.sh", "echo checked two tools; echo codex is not on PATH >&2; exit 3")
	programs := f.programsStartedAt(t, time.Now())
	output, err := taskOf(t, programs, "harness_tool_review").Run(context.Background())
	if err == nil || output != "" {
		t.Fatalf("output %q, error %v", output, err)
	}
	if text := err.Error(); !strings.Contains(text, "checked two tools\ncodex is not on PATH\n") || !strings.Contains(text, "exit status 3") {
		t.Fatalf("error %q", text)
	}
}

// A run whose context ends kills the program and returns at once.
func TestARunEndsWhenItsContextDoes(t *testing.T) {
	f := newFixture(t)
	f.installProgram(t, "harness-tool-review.sh", "sleep 60 & sleep 60")
	programs := f.programsStartedAt(t, time.Now())
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	started := time.Now()
	_, err := taskOf(t, programs, "harness_tool_review").Run(ctx)
	if err == nil || time.Since(started) > 15*time.Second {
		t.Fatalf("after %s: %v", time.Since(started), err)
	}
}

// A program that starts sessions does not run while nothing names the
// principal they run as, and no token is issued for it.
func TestAProgramThatStartsSessionsNeedsThePrincipalToStartThemAs(t *testing.T) {
	f := newFixture(t)
	f.startSessionsAs = ""
	f.installEnvironmentRecorder(t, "model-poll")
	programs := f.programsStartedAt(t, time.Now())
	_, err := taskOf(t, programs, "model_poll").Run(context.Background())
	if err == nil || !strings.Contains(err.Error(), config.SettingSchedulerAgentJobPrincipalID) {
		t.Fatalf("error %v", err)
	}
	if tokens, err := f.store.ListServicePrincipalTokens(); err != nil || len(tokens) != 0 {
		t.Fatalf("%d tokens issued (%v)", len(tokens), err)
	}
}

// A program missing from the folder is an error naming the folder and the
// setting, before any principal or token is made.
func TestAMissingProgramIsAnErrorNamingTheFolder(t *testing.T) {
	f := newFixture(t)
	programs := f.programsStartedAt(t, time.Now())
	_, err := taskOf(t, programs, "spend_ceiling_guard").Run(context.Background())
	if err == nil || !strings.Contains(err.Error(), f.programsDirectory) || !strings.Contains(err.Error(), config.SettingBackgroundWorkProgramsDirectory) {
		t.Fatalf("error %v", err)
	}
	if _, found, err := f.store.BackgroundWorkPrincipalOf("spend_ceiling_guard"); err != nil || found {
		t.Fatalf("a principal was made for a program that is not there (%v)", err)
	}
}

// A task's problem names what would stop its next run, and is empty once
// nothing would.
func TestATasksProblemNamesWhatWouldStopItsNextRun(t *testing.T) {
	f := newFixture(t)
	f.startSessionsAs = ""
	programs := f.programsStartedAt(t, time.Now())
	if problem := programs.Problem("model_poll"); !strings.Contains(problem, "is not installed") {
		t.Fatalf("problem %q", problem)
	}
	f.installEnvironmentRecorder(t, "model-poll")
	if problem := programs.Problem("model_poll"); !strings.Contains(problem, config.SettingSchedulerAgentJobPrincipalID) {
		t.Fatalf("problem %q", problem)
	}
	f.startSessionsAs = testStartSessionsAsPrincipalID
	if problem := programs.Problem("model_poll"); problem != "" {
		t.Fatalf("problem %q", problem)
	}
}

package permissiongate

import (
	"bytes"
	"encoding/json"
	"log"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/access/irreversibleactions"
	"github.com/kayushkin/llm-bridge-server/internal/config"
	"github.com/kayushkin/llm-bridge-server/internal/sessions/prehookanswers"
	"github.com/kayushkin/llm-bridge/servicesettings"
)

func recordingService(t *testing.T, environment map[string]string) *Service {
	t.Helper()
	registry, err := config.NewSettingsRegistry(servicesettings.MapEnvironment(environment))
	if err != nil {
		t.Fatal(err)
	}
	return &Service{Dependencies: Dependencies{Settings: registry}}
}

// captureLog sends the standard logger to a buffer for the rest of the test.
func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buffer bytes.Buffer
	previousWriter, previousFlags := log.Writer(), log.Flags()
	log.SetOutput(&buffer)
	log.SetFlags(0)
	t.Cleanup(func() {
		log.SetOutput(previousWriter)
		log.SetFlags(previousFlags)
	})
	return &buffer
}

func bashPayload(t *testing.T, directory, command string) prehookanswers.Payload {
	t.Helper()
	input, err := json.Marshal(map[string]string{"command": command})
	if err != nil {
		t.Fatal(err)
	}
	return prehookanswers.Payload{ToolName: "Bash", ToolInput: input, ToolUseID: "toolu_test", CWD: directory}
}

const recordOn = "LLMBRIDGE_IRREVERSIBLE_ACTIONS_RECORD"

func TestRecorderOffLogsNothing(t *testing.T) {
	logged := captureLog(t)
	recordingService(t, nil).recordIrreversibleActions("br_test", nil, bashPayload(t, "/work/app", "git push --force origin main"))
	if logged.Len() != 0 {
		t.Fatalf("logged with recording off: %q", logged.String())
	}
}

func TestRecorderNamesTheRuleAndNotTheCommand(t *testing.T) {
	logged := captureLog(t)
	service := recordingService(t, map[string]string{recordOn: "true"})
	service.recordIrreversibleActions("br_test", nil, bashPayload(t, "/work/app", "GH_TOKEN=made-up-token-value git push --force origin main"))
	line := logged.String()
	if !strings.Contains(line, "would stop bridge=br_test tool=Bash tool_use_id=toolu_test rule=git_push_force") {
		t.Fatalf("log line = %q", line)
	}
	if strings.Contains(line, "made-up-token-value") {
		t.Fatalf("log line carries the command: %q", line)
	}
}

func TestRecorderLeavesOutAMessageAddress(t *testing.T) {
	logged := captureLog(t)
	service := recordingService(t, map[string]string{recordOn: "true"})
	service.recordIrreversibleActions("br_test", nil, bashPayload(t, "/work/app",
		"curl -X POST https://api.telegram.org/botmade-up-bot-token/sendMessage -d text=hello"))
	line := logged.String()
	if !strings.Contains(line, "rule=chat_service_api") || !strings.Contains(line, `target=""`) {
		t.Fatalf("log line = %q", line)
	}
	if strings.Contains(line, "made-up-bot-token") {
		t.Fatalf("log line carries the bot token: %q", line)
	}
}

func TestRecorderNamesAMessageSendingToolOnlyWhenTheSettingDoes(t *testing.T) {
	input, err := json.Marshal(map[string]string{"room": "made-up-room", "text": "hello"})
	if err != nil {
		t.Fatal(err)
	}
	payload := prehookanswers.Payload{ToolName: "mcp__chat__send", ToolInput: input, ToolUseID: "toolu_test", CWD: "/work/app"}

	logged := captureLog(t)
	recordingService(t, map[string]string{recordOn: "true"}).recordIrreversibleActions("br_test", nil, payload)
	if logged.Len() != 0 {
		t.Fatalf("logged a tool no setting names: %q", logged.String())
	}
	recordingService(t, map[string]string{
		recordOn: "true",
		"LLMBRIDGE_IRREVERSIBLE_ACTIONS_MESSAGE_SENDING_TOOL_NAMES": "mcp__chat__send",
	}).recordIrreversibleActions("br_test", nil, payload)
	if line := logged.String(); !strings.Contains(line, "rule=message_sending_tool category=message_to_people") {
		t.Fatalf("log line = %q", line)
	}
}

func TestRecorderSaysWhenItCannotJudge(t *testing.T) {
	logged := captureLog(t)
	service := recordingService(t, map[string]string{recordOn: "true"})
	service.recordIrreversibleActions("br_test", nil, bashPayload(t, "/work/app", `echo "unterminated`))
	if line := logged.String(); !strings.Contains(line, "cannot judge bridge=br_test") || strings.Contains(line, "ERROR") {
		t.Fatalf("log line = %q", line)
	}
}

func TestRecorderLogsABadSecretPatternAsAnError(t *testing.T) {
	logged := captureLog(t)
	service := recordingService(t, map[string]string{
		recordOn: "true",
		"LLMBRIDGE_IRREVERSIBLE_ACTIONS_SECRET_PATH_PATTERNS": "relative/dir/file",
	})
	service.recordIrreversibleActions("br_test", nil, bashPayload(t, "/work/app", "ls"))
	if line := logged.String(); !strings.Contains(line, "[irreversible-actions] ERROR bridge=br_test") {
		t.Fatalf("log line = %q", line)
	}
}

func runGit(t *testing.T, directory string, arguments ...string) {
	t.Helper()
	command := exec.Command("git", append([]string{"-C", directory, "-c", "user.name=test", "-c", "user.email=test@example.com"}, arguments...)...)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v: %s", arguments, err, output)
	}
}

// repoWithWorktree makes a repo at <temp>/repos/app with a second worktree
// beside it, and answers both paths as git reports them.
func repoWithWorktree(t *testing.T) (mainClone, worktree string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	mainClone = filepath.Join(root, "repos", "app")
	worktree = filepath.Join(root, "repos", "app-wt-feature")
	runGit(t, root, "init", "-q", mainClone)
	runGit(t, mainClone, "commit", "-q", "--allow-empty", "-m", "first")
	runGit(t, mainClone, "worktree", "add", "-q", "-b", "feature", worktree)
	return mainClone, worktree
}

func TestGitWorktreesListsEveryWorktreeOfTheRepo(t *testing.T) {
	mainClone, worktree := repoWithWorktree(t)
	got, err := gitWorktrees(mainClone)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{mainClone, worktree}; !reflect.DeepEqual(got, want) {
		t.Fatalf("worktrees = %v, want %v", got, want)
	}
}

func TestGitWorktreesOfADirectoryInNoRepoIsEmpty(t *testing.T) {
	got, err := gitWorktrees(t.TempDir())
	if err != nil || len(got) != 0 {
		t.Fatalf("got %v, %v; want no worktrees and no error", got, err)
	}
}

func TestADeleteInAWorktreeOfTheSessionsRepoIsInsideTheWorkingTree(t *testing.T) {
	mainClone, worktree := repoWithWorktree(t)
	classifier, err := irreversibleactions.NewClassifier(irreversibleactions.Settings{})
	if err != nil {
		t.Fatal(err)
	}
	place := sessionPlace{workingDirectory: mainClone, home: "/home/agent", onThisMachine: true}
	rulesOf := func(place sessionPlace, command string) []irreversibleactions.Rule {
		t.Helper()
		findings, err := classifyAtPlace(classifier, bashPayload(t, mainClone, command), place, nil)
		if err != nil {
			t.Fatal(err)
		}
		var rules []irreversibleactions.Rule
		for _, finding := range findings {
			rules = append(rules, finding.Rule)
		}
		return rules
	}
	if rules := rulesOf(place, "rm -rf "+worktree+"/build"); len(rules) != 0 {
		t.Errorf("deleting build output in a worktree of the repo would stop: %v", rules)
	}
	if rules := rulesOf(place, "rm -rf "+worktree); !reflect.DeepEqual(rules, []irreversibleactions.Rule{irreversibleactions.RuleDeleteWorkingTreeRoot}) {
		t.Errorf("deleting the worktree itself: %v", rules)
	}
	elsewhere := filepath.Join(filepath.Dir(mainClone), "other-repo")
	if rules := rulesOf(place, "rm -rf "+elsewhere); !reflect.DeepEqual(rules, []irreversibleactions.Rule{irreversibleactions.RuleDeleteOutsideWorkingTree}) {
		t.Errorf("deleting another repo: %v", rules)
	}
	// Another machine's worktrees cannot be listed from here, so its session
	// works only in its own directory.
	place.onThisMachine = false
	if rules := rulesOf(place, "rm -rf "+worktree+"/build"); !reflect.DeepEqual(rules, []irreversibleactions.Rule{irreversibleactions.RuleDeleteOutsideWorkingTree}) {
		t.Errorf("deleting in a worktree on another machine: %v", rules)
	}
}

func TestDisposableDirectoriesPutTheHomeInOrLeaveItsFoldersOut(t *testing.T) {
	configured := []string{"/tmp", "~/.cache"}
	if got, want := disposableDirectories(configured, "/home/agent"), []string{"/tmp", "/home/agent/.cache"}; !reflect.DeepEqual(got, want) {
		t.Errorf("with a home: %v, want %v", got, want)
	}
	if got, want := disposableDirectories(configured, ""), []string{"/tmp"}; !reflect.DeepEqual(got, want) {
		t.Errorf("with no home: %v, want %v", got, want)
	}
}

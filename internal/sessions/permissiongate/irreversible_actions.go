package permissiongate

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"runtime/debug"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/access/irreversibleactions"
	"github.com/kayushkin/llm-bridge-server/internal/access/irreversibleactions/atstake"
	"github.com/kayushkin/llm-bridge-server/internal/childprocessenv"
	"github.com/kayushkin/llm-bridge-server/internal/config"
	"github.com/kayushkin/llm-bridge-server/internal/harness"
	"github.com/kayushkin/llm-bridge-server/internal/sessions/prehookanswers"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

// atStakeTimeLimit bounds what the recorder spends asking git about one tool
// call, which waits meanwhile. The harness waits a day for the gate's answer.
const atStakeTimeLimit = 5 * time.Second

// recordIrreversibleActions writes to the log each action in a tool call that
// the irreversible-action rules would stop, while irreversible_actions.record
// is on, and whether git says a git one would lose anything. It returns
// nothing on purpose, so the gate's answer cannot depend on it: the rules are
// measured on live calls before anyone decides to enforce one. The log line
// names the call by its tool_use_id and never carries the command, which may
// hold a token; the session log has the command.
func (s *Service) recordIrreversibleActions(bridgeID string, sess *store.Session, payload prehookanswers.Payload) {
	if s.Settings == nil || !s.Settings.Boolean(config.SettingIrreversibleActionsRecord) {
		return
	}
	// A panic here would end the request with no answer, and the harness
	// blocks a call whose gate does not answer.
	defer func() {
		if fault := recover(); fault != nil {
			log.Printf("[irreversible-actions] ERROR bridge=%s tool=%s tool_use_id=%s: panic: %v\n%s", bridgeID, payload.ToolName, payload.ToolUseID, fault, debug.Stack())
		}
	}()
	findings, place, err := s.classifyIrreversibleActions(sess, payload)
	switch {
	case errors.Is(err, irreversibleactions.ErrCommandUnparseable):
		// A command the shell parser cannot read is a call the rules could
		// not judge, not a fault in this server. Enforcing would have to ask.
		log.Printf("[irreversible-actions] cannot judge bridge=%s tool=%s tool_use_id=%s: %v", bridgeID, payload.ToolName, payload.ToolUseID, err)
	case err != nil:
		log.Printf("[irreversible-actions] ERROR bridge=%s tool=%s tool_use_id=%s: %v", bridgeID, payload.ToolName, payload.ToolUseID, err)
	default:
		stakes := stakesAtPlace(findings, place)
		for i, finding := range findings {
			log.Printf("[irreversible-actions] would stop bridge=%s tool=%s tool_use_id=%s rule=%s category=%s target=%q at_stake=%s git_said=%q earlier_git_commands=%q",
				bridgeID, payload.ToolName, payload.ToolUseID, finding.Rule, finding.Category, loggableTarget(finding),
				stakes[i].AtStake, stakes[i].GitSaid, earlierGitCommands(finding))
		}
	}
}

// stakesAtPlace asks git what each finding would lose, in the repo as it
// stands now, before the call runs. Another machine's repos cannot be asked
// from here.
func stakesAtPlace(findings []irreversibleactions.Finding, place sessionPlace) []atstake.Stake {
	if place.onThisMachine {
		ctx, cancel := context.WithTimeout(context.Background(), atStakeTimeLimit)
		defer cancel()
		return atstake.Judge(ctx, findings)
	}
	stakes := make([]atstake.Stake, len(findings))
	for i := range findings {
		stakes[i] = atstake.UnknownBecause("the session is not known to run on this server's machine")
	}
	return stakes
}

// earlierGitCommands lists the changes git commands before the finding's make
// in the same call. git was asked before them, so a branch the call merges and
// then deletes reads as unmerged.
func earlierGitCommands(finding irreversibleactions.Finding) string {
	if finding.Git == nil {
		return ""
	}
	return strings.Join(finding.Git.EarlierGitCommands, ", ")
}

// loggableTarget is a finding's target when that is a path. A message
// finding's target is the address it sends to, and a chat service can carry
// its bot token in that address (api.telegram.org/bot<token>/…, a Discord or
// Slack webhook), so it is left out; a git finding has none.
func loggableTarget(finding irreversibleactions.Finding) string {
	switch finding.Category {
	case irreversibleactions.CategorySecretFileRead, irreversibleactions.CategoryDeletionOutsideWorkingTree:
		return finding.Target
	case irreversibleactions.CategoryMessageToPeople,
		irreversibleactions.CategoryRemoteHistoryRewrite,
		irreversibleactions.CategoryRemoteReferenceDeletion,
		irreversibleactions.CategoryUncommittedWorkDiscard,
		irreversibleactions.CategoryUnmergedBranchDeletion:
		return ""
	}
	return ""
}

func (s *Service) classifyIrreversibleActions(sess *store.Session, payload prehookanswers.Payload) ([]irreversibleactions.Finding, sessionPlace, error) {
	classifier, err := irreversibleactions.NewClassifier(irreversibleactions.Settings{
		SecretPathPatterns:      s.Settings.StringList(config.SettingIrreversibleActionsSecretPaths),
		MessageSendingToolNames: s.Settings.StringList(config.SettingIrreversibleActionsMessageTools),
	})
	if err != nil {
		return nil, sessionPlace{}, err
	}
	place, err := s.placeOfSession(sess)
	if err != nil {
		return nil, sessionPlace{}, err
	}
	findings, err := classifyAtPlace(classifier, payload, place, s.Settings.StringList(config.SettingIrreversibleActionsDisposable))
	return findings, place, err
}

// classifyAtPlace judges one tool call as running at place, where the
// configured disposable directories may name folders under the home as ~/.
func classifyAtPlace(classifier *irreversibleactions.Classifier, payload prehookanswers.Payload, place sessionPlace, configuredDisposable []string) ([]irreversibleactions.Finding, error) {
	call := irreversibleactions.Call{
		ToolName:              payload.ToolName,
		ToolInput:             payload.ToolInput,
		CurrentDirectory:      payload.CWD,
		DisposableDirectories: disposableDirectories(configuredDisposable, place.home),
		HomeDirectory:         place.home,
	}
	if place.workingDirectory != "" {
		call.WorkingDirectories = []string{place.workingDirectory}
	}
	findings, err := classifier.Classify(call)
	if err != nil || !place.onThisMachine || place.workingDirectory == "" || !deletesOutsideTheWorkingDirectory(findings) {
		return findings, err
	}
	// A session in a repo's main clone works in that repo's worktrees too.
	// Asking git costs a process, so it is asked only for a delete that
	// would otherwise count as outside.
	worktrees, err := gitWorktrees(place.workingDirectory)
	if err != nil {
		return nil, err
	}
	call.WorkingDirectories = append(call.WorkingDirectories, worktrees...)
	return classifier.Classify(call)
}

// sessionPlace is where a session's tool calls run, as far as this server
// knows: its working directory, and the home directory when the session runs
// on this server's own machine. Another machine's home is not known here.
type sessionPlace struct {
	workingDirectory string
	home             string
	onThisMachine    bool
}

func (s *Service) placeOfSession(sess *store.Session) (sessionPlace, error) {
	if sess == nil {
		return sessionPlace{}, nil
	}
	var instance *msg.Instance
	if sess.InstanceID != "" && s.HarnessStore != nil && s.HarnessStore() != nil {
		// GetInstance leaves Machine empty, and without the machine no
		// session would count as on this machine.
		found, err := s.HarnessStore().GetInstanceWithMachine(sess.InstanceID)
		if err != nil {
			return sessionPlace{}, fmt.Errorf("instance %s: %w", sess.InstanceID, err)
		}
		instance = found
	}
	var place sessionPlace
	place.workingDirectory, _ = harness.WorkingDirForSession(sess, instance)
	if instance != nil && instance.Machine != nil && instance.Machine.Transport == msg.TransportLocal {
		home, err := os.UserHomeDir()
		if err != nil {
			return sessionPlace{}, err
		}
		place.home, place.onThisMachine = home, true
	}
	return place, nil
}

// disposableDirectories puts the home in each ~/ folder, and leaves out the
// ~/ folders when the home is not known.
func disposableDirectories(configured []string, home string) []string {
	directories := make([]string, 0, len(configured))
	for _, directory := range configured {
		if rest, underHome := strings.CutPrefix(directory, "~/"); underHome {
			if home == "" {
				continue
			}
			directory = home + "/" + rest
		}
		directories = append(directories, directory)
	}
	return directories
}

func deletesOutsideTheWorkingDirectory(findings []irreversibleactions.Finding) bool {
	for _, finding := range findings {
		if finding.Rule == irreversibleactions.RuleDeleteOutsideWorkingTree || finding.Rule == irreversibleactions.RuleDeleteWorkingTreeRoot {
			return true
		}
	}
	return false
}

// gitWorktrees lists the worktrees of the repo directory is in, the main one
// included. A directory in no repo has none.
func gitWorktrees(directory string) ([]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var stdout, stderr bytes.Buffer
	command := exec.CommandContext(ctx, "git", "-C", directory, "worktree", "list", "--porcelain")
	command.Env = childprocessenv.EnvironmentWithoutServerSecrets()
	command.Stdout, command.Stderr = &stdout, &stderr
	if err := command.Run(); err != nil {
		if strings.Contains(stderr.String(), "not a git repository") {
			return []string{}, nil
		}
		return nil, fmt.Errorf("git worktree list in %s: %w: %s", directory, err, strings.TrimSpace(stderr.String()))
	}
	var worktrees []string
	for _, line := range strings.Split(stdout.String(), "\n") {
		if path, found := strings.CutPrefix(line, "worktree "); found {
			worktrees = append(worktrees, path)
		}
	}
	return worktrees, nil
}

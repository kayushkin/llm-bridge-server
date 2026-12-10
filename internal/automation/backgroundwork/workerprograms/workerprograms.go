// Package workerprograms is the six background work tasks that run a program
// deploy.sh installs beside the server: the reminder coordinator, the
// spend-ceiling guard, the prediction sweep, model-poll, the harness tool
// review and the harness CLI update. Each run gets the server's own address
// and a token for the task's own service principal from the server, so a
// fresh server runs them with no env file. The contract is "Worker programs"
// in ../README.md.
package workerprograms

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/access/login"
	"github.com/kayushkin/llm-bridge-server/internal/access/principals"
	"github.com/kayushkin/llm-bridge-server/internal/access/requestcaller"
	"github.com/kayushkin/llm-bridge-server/internal/automation/backgroundwork"
	"github.com/kayushkin/llm-bridge-server/internal/config"
	"github.com/kayushkin/llm-bridge-server/internal/store"
)

// Dependencies is what the tasks read from the server that composes them.
type Dependencies struct {
	// Store keeps each task's principal and the tokens issued for it.
	Store *store.Store
	// PrincipalStore makes a task's service principal the first time the
	// task runs with none. It is a function because the server sets its
	// principal store after composing.
	PrincipalStore func() PrincipalStore
	// ServicePrincipalTokens issues the token a run carries, and checks a
	// principal an administrator names for a task.
	ServicePrincipalTokens ServicePrincipalTokenIssuer
	// ServerURL answers this server's own address, httproutes.PublicBaseURL
	// of its listen address: LLM_BRIDGE_URL in every run.
	ServerURL func() string
	// ProgramsDirectory answers background_work.programs_directory, the
	// folder deploy.sh installs the programs into, read at each run.
	ProgramsDirectory func() string
	// StartSessionsAsPrincipalID answers scheduler.agent_job_principal_id,
	// read at each run of a task whose program starts sessions.
	StartSessionsAsPrincipalID func() string
	// ProcessStartedAt is when this server process started. Every token an
	// earlier process issued for a task is revoked against it.
	ProcessStartedAt time.Time
}

// PrincipalStore is what the tasks call on principal-store.
type PrincipalStore interface {
	Create(ctx context.Context, input *principals.Principal) (*principals.Principal, error)
	Patch(ctx context.Context, id string, patch principals.Patch) (*principals.Principal, error)
}

// ServicePrincipalTokenIssuer is the shared minting code of
// POST /service-principal-tokens (*login.Service).
type ServicePrincipalTokenIssuer interface {
	IssueServicePrincipalToken(ctx context.Context, record store.ServicePrincipalToken) (login.IssuedServicePrincipalToken, *requestcaller.CredentialError)
	PrincipalThatHoldsServicePrincipalTokens(ctx context.Context, principalID string) (principals.Principal, *requestcaller.CredentialError)
}

// Programs holds the tasks and the token each holds in this process.
type Programs struct {
	dependencies Dependencies
	// credentialsMutex covers heldTokens and the making and changing of a
	// task's principal, so two runs never make two principals for one task.
	credentialsMutex sync.Mutex
	heldTokens       map[string]heldToken
}

// heldToken is the token a task's runs carry, kept in memory only.
type heldToken struct {
	principalID string
	recordID    string
	token       string
}

// workerProgram is one task and the program it runs.
type workerProgram struct {
	taskKey     string
	title       string
	description string
	group       backgroundwork.Group
	schedule    string
	timeout     time.Duration
	// fileName is the program's name in the programs directory, and what an
	// older shell job's command names it by.
	fileName string
	// startsSessions is set for a program whose sessions (through ask) run
	// as scheduler.agent_job_principal_id.
	startsSessions bool
	// usesAsk is set for a program that runs ask from the programs
	// directory, named to it in ASK_BIN.
	usesAsk bool
}

// workerProgramsInPageOrder is every task this package makes.
var workerProgramsInPageOrder = []workerProgram{
	{
		taskKey: "reminder_coordinator", title: "Reminder coordinator", group: backgroundwork.GroupProjectsAndWork,
		description: "Makes the due occurrences of recurring todos, rolls finished ones forward, rewrites the standing Today note, mirrors opted-in todos to Google Calendar through dash, and nudges about what newly fell due in one session started through ask. Off, recurring todos stop coming round, the Today note goes stale and nobody is nudged.",
		schedule:    "*/15 * * * *", timeout: 5 * time.Minute, fileName: "reminder-coordinator", startsSessions: true, usesAsk: true,
	},
	{
		taskKey: "spend_ceiling_guard", title: "Spend-ceiling guard", group: backgroundwork.GroupProjectsAndWork,
		description: "Holds a todo whose tree of work has spent past the ceiling set on it (auto_hold_at_usd), which stops workers taking up it or anything under it. Off, a tree can keep spending past its ceiling one session at a time.",
		schedule:    "*/5 * * * *", timeout: 5 * time.Minute, fileName: "spend-ceiling-guard",
	},
	{
		taskKey: "prediction_resolve_sweep", title: "Overdue predictions", group: backgroundwork.GroupProjectsAndWork,
		description: "Keeps one todo listing the open predictions past their due date, which the reminder coordinator then nags about by the todo's own schedule. Off, predictions nobody resolved go unlisted and score nothing.",
		schedule:    "0 9 * * *", timeout: 2 * time.Minute, fileName: "prediction-resolve-sweep.sh",
	},
	{
		taskKey: "model_poll", title: "New provider models", group: backgroundwork.GroupModels,
		description: "Syncs model-store with OpenAI's and Anthropic's model lists through model-store's routes, reprices OpenAI models from OpenRouter and ranks new ones, and tells of new Anthropic models in a session started through ask, changing nothing of theirs. Off, new models go unseen and OpenAI prices fall behind.",
		schedule:    "0 6 * * *", timeout: 5 * time.Minute, fileName: "model-poll", startsSessions: true, usesAsk: true,
	},
	{
		taskKey: "harness_tool_review", title: "Harness tool review", group: backgroundwork.GroupModels,
		description: "Keeps one todo listing the harness tools a person should look at: tools a harness reported that nobody registered, which stay off until reviewed, Claude Code tools no session has reported for 14 days, and Codex features that changed since the last run. Off, a new built-in tool stays off with nobody told.",
		schedule:    "30 8 * * *", timeout: 10 * time.Minute, fileName: "harness-tool-review.sh",
	},
	{
		taskKey: "harness_cli_update", title: "Claude Code and Codex update", group: backgroundwork.GroupUpkeep,
		description: "Updates the Claude Code and Codex command-line programs to npm's latest, and fails when either is not at it afterwards. Off, they fall behind, and one that shows its update screen at start stops a session that types into it.",
		schedule:    "15 4 * * *", timeout: 10 * time.Minute, fileName: "update-harness-clis.sh",
	},
}

// New checks the dependencies and answers the tasks' holder. A server a
// test builds by hand may have no store; a run or a call that needs one then
// fails, naming it.
func New(dependencies Dependencies) (*Programs, error) {
	switch {
	case dependencies.PrincipalStore == nil:
		return nil, fmt.Errorf("workerprograms: no principal store")
	case dependencies.ServicePrincipalTokens == nil:
		return nil, fmt.Errorf("workerprograms: nothing issues service principal tokens")
	case dependencies.ServerURL == nil:
		return nil, fmt.Errorf("workerprograms: nothing answers this server's URL")
	case dependencies.ProgramsDirectory == nil:
		return nil, fmt.Errorf("workerprograms: nothing answers %s", config.SettingBackgroundWorkProgramsDirectory)
	case dependencies.StartSessionsAsPrincipalID == nil:
		return nil, fmt.Errorf("workerprograms: nothing answers %s", config.SettingSchedulerAgentJobPrincipalID)
	case dependencies.ProcessStartedAt.IsZero():
		return nil, fmt.Errorf("workerprograms: no process start time")
	}
	return &Programs{dependencies: dependencies, heldTokens: map[string]heldToken{}}, nil
}

// Tasks answers the six tasks, in the order the Background work page shows
// them.
func (programs *Programs) Tasks() []backgroundwork.Task {
	tasks := make([]backgroundwork.Task, 0, len(workerProgramsInPageOrder))
	for _, program := range workerProgramsInPageOrder {
		settingKeys := []string{config.SettingBackgroundWorkProgramsDirectory}
		if program.startsSessions {
			settingKeys = append(settingKeys, config.SettingSchedulerAgentJobPrincipalID)
		}
		tasks = append(tasks, backgroundwork.Task{
			Key:               program.taskKey,
			Title:             program.title,
			Description:       program.description,
			Group:             program.group,
			Kind:              backgroundwork.KindScheduled,
			DefaultSchedule:   program.schedule,
			DefaultEnabled:    true,
			DefaultTimeout:    program.timeout,
			RecognizesCommand: commandRunsProgramNamed(program.fileName),
			Run: func(ctx context.Context) (string, error) {
				return programs.run(ctx, program)
			},
			SettingKeys: settingKeys,
			Problem: func() string {
				return programs.Problem(program.taskKey)
			},
		})
	}
	return tasks
}

// workerProgramOfTask answers the program of a task key.
func workerProgramOfTask(taskKey string) (workerProgram, bool) {
	for _, program := range workerProgramsInPageOrder {
		if program.taskKey == taskKey {
			return program, true
		}
	}
	return workerProgram{}, false
}

// commandRunsProgramNamed answers whether a shell job's command runs the
// program, by any path: some word of the command, or the value a NAME=value
// word assigns, is the program's file name or ends in /<file name>. Quoted
// text is one word, so a title that mentions the program does not count, and
// neither does a file beside it whose name only starts the same, such as an
// env file named after the program.
func commandRunsProgramNamed(fileName string) func(command string) bool {
	return func(command string) bool {
		for _, word := range shellWords(command) {
			if name, value, assigns := strings.Cut(word, "="); assigns && environmentVariableNamePattern.MatchString(name) {
				word = value
			}
			if word == fileName || strings.HasSuffix(word, "/"+fileName) {
				return true
			}
		}
		return false
	}
}

var environmentVariableNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// shellWords splits a command into words as far as recognizing a program
// needs: on blanks and ; & | ( ) outside quotes, with the quote marks
// dropped and the text inside them kept in its word.
func shellWords(command string) []string {
	var words []string
	var word strings.Builder
	var quote rune
	for _, character := range command {
		switch {
		case quote != 0 && character == quote:
			quote = 0
		case quote != 0:
			word.WriteRune(character)
		case character == '\'', character == '"':
			quote = character
		case strings.ContainsRune(" \t\n;&|()", character):
			if word.Len() > 0 {
				words = append(words, word.String())
				word.Reset()
			}
		default:
			word.WriteRune(character)
		}
	}
	if word.Len() > 0 {
		words = append(words, word.String())
	}
	return words
}

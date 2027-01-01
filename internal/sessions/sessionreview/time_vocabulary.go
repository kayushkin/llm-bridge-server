package sessionreview

import (
	"fmt"
	"regexp"
	"slices"
	"time"
)

// The time lens's vocabulary: what a step spent its time on, the rules that
// sort a tool call into one, and the kinds of wasted time a run groups. Every
// list here is served by GET /session-review/vocabulary, so a reader can see
// why a step was sorted as it was.

// StepKind is what one tool call spent its time on.
type StepKind string

const (
	// StepWaiting is sleeping, polling, or waiting on another task to end.
	StepWaiting StepKind = "waiting"
	StepTest    StepKind = "test"
	StepBuild   StepKind = "build"
	StepDeploy  StepKind = "deploy"
	// StepRender is a browser, a screenshot, a film or a generated image.
	StepRender StepKind = "render"
	// StepSubagent is another agent's session doing the work.
	StepSubagent StepKind = "subagent"
	// StepFileTool is reading, writing or searching files with a file tool.
	StepFileTool StepKind = "file_tool"
	// StepOtherTool is any other tool that is not a shell command.
	StepOtherTool StepKind = "other_tool"
	// StepUnsorted is a shell command no rule sorts.
	StepUnsorted StepKind = "unsorted"
)

// StepKindDescription is one step kind as the vocabulary serves it.
type StepKindDescription struct {
	Kind        StepKind `json:"kind"`
	Description string   `json:"description"`
	// Heavy kinds load the machine they run on, so two sessions running
	// them at once compete for it.
	Heavy bool `json:"heavy"`
}

// StepKinds is every step kind, in the order a table shows them.
var StepKinds = []StepKindDescription{
	{StepWaiting, "Sleeping, polling, or waiting on another task or agent to end.", false},
	{StepTest, "Running tests, checks or linters.", true},
	{StepBuild, "Compiling, bundling or installing.", true},
	{StepDeploy, "Deploying or restarting a service.", true},
	{StepRender, "Driving a browser, taking screenshots, filming, or making an image.", true},
	{StepSubagent, "Another agent's session doing the work while this one waits.", false},
	{StepFileTool, "Reading, writing or searching files with a file tool.", false},
	{StepOtherTool, "Any other tool that is not a shell command.", false},
	{StepUnsorted, "A shell command no rule sorts.", false},
}

func stepKindValues() []string {
	values := make([]string, 0, len(StepKinds))
	for _, kind := range StepKinds {
		values = append(values, string(kind.Kind))
	}
	return values
}

func heavyStepKind(kind StepKind) bool {
	for _, description := range StepKinds {
		if description.Kind == kind {
			return description.Heavy
		}
	}
	return false
}

// stepKindRank orders the kinds for the time sweep: when two calls started
// at the same moment, the moments both are in flight go to the kind listed
// first.
func stepKindRank(kind StepKind) int {
	for index, description := range StepKinds {
		if description.Kind == kind {
			return index
		}
	}
	return len(StepKinds)
}

// StepRule sorts a tool call into a step kind. A rule matches a call by its
// tool's name, or, for a tool that runs shell commands, by a pattern its
// command or its description matches. The first rule that matches decides; a
// shell command no rule matches is unsorted, and any other tool no rule names
// is another tool.
type StepRule struct {
	Kind StepKind `json:"kind"`
	// ToolNames match the call's tool name exactly.
	ToolNames []string `json:"tool_names,omitempty"`
	// CommandPattern and DescriptionPattern are Go regular expressions
	// matched against a shell command and its description.
	CommandPattern     string `json:"command_pattern,omitempty"`
	DescriptionPattern string `json:"description_pattern,omitempty"`
	Why                string `json:"why"`
}

// CommandToolNames are the tools whose calls run a shell command, which the
// command rules read.
var CommandToolNames = []string{"Bash", "command_execution"}

// StepRules is every sorting rule, in the order they are tried.
var StepRules = []StepRule{
	{Kind: StepWaiting, ToolNames: []string{"Monitor", "TaskOutput", "BashOutput", "sleep", "wait", "wait_agent"},
		Why: "These tools wait on a background task, another agent or the clock."},
	{Kind: StepSubagent, ToolNames: []string{"Agent", "Task"}, Why: "These tools start a subagent and wait for its answer."},
	{Kind: StepFileTool, ToolNames: []string{"Read", "Edit", "Write", "MultiEdit", "Glob", "Grep", "NotebookEdit", "NotebookRead", "LS", "file_change", "image_view"},
		Why: "These tools read, write or search files."},
	{Kind: StepRender, ToolNames: []string{"image_generation"}, Why: "This tool makes an image."},
	{Kind: StepWaiting, CommandPattern: `(?is)(\bwhile\b.*\b(sleep|tail -f /dev/null)\b|\buntil\b.*\b(sleep|tail -f)\b|\bsleep\s+(\d{3,}|[3-9]\d)\b|\bsleep\s+\d+(\.\d+)?m\b|tail -f /dev/null|\bfor \w+ in \$\(seq [^)]*\d{2,}\).*\b(grep -q|sleep)\b)`,
		Why: "A loop that sleeps, or one sleep of 30 seconds or more, is waiting."},
	{Kind: StepWaiting, DescriptionPattern: `(?i)^(wait|keep waiting|keep following|follow|watch|poll|tell me when|see whether .* (done|finished|ended|live)|check (on|whether) .*(done|finish|ended))`,
		Why: "The agent described the command as waiting or polling."},
	{Kind: StepTest, CommandPattern: `(?i)(cargo (test|nextest|clippy|check)|\bgo (test|vet)\b|\bvitest\b|npm (run )?test|playwright test|\bpytest\b|check\.sh|run-checks|\be2e\b|golangci|lint\.sh)`,
		Why: "The command runs tests, checks or a linter."},
	{Kind: StepBuild, CommandPattern: `(?i)(cargo (build|run)|\bgo build\b|npm run build|vite build|wasm-pack|wasm-bindgen|\btrunk\b|build-ui|\btsc\b|\bmake\b|npm (ci|install)|\bgo install\b|cargo install|generate-ts|\b(build|preview)[\w-]*\.(sh|mjs)\b)`,
		Why: "The command compiles, bundles or installs."},
	{Kind: StepDeploy, CommandPattern: `(?i)(deploy\.sh|deploy-gate|systemctl (--user )?restart)`, Why: "The command deploys or restarts a service."},
	{Kind: StepRender, CommandPattern: `(?i)(\bfilm|screenshot|xvfb|\bchrome\b|google-chrome|puppeteer|render\.mjs|\bffmpeg\b|playwright|bridge-image)`,
		Why: "The command drives a browser, films, renders or makes an image."},
	{Kind: StepSubagent, CommandPattern: `(?i)(bridge-agent|bridge-peer run)`, Why: "The command starts a session of another agent and waits for it."},
	{Kind: StepDeploy, DescriptionPattern: `(?i)\b(deploy|release|publish)`, Why: "The agent described the command as a deploy."},
	{Kind: StepTest, DescriptionPattern: `(?i)\b(tests?|lint|clippy|bench(mark)?s?)\b`, Why: "The agent described the command as a test. A check is not one: agents call any look at something a check."},
	{Kind: StepBuild, DescriptionPattern: `(?i)\b(build|rebuild|compile|pack)`, Why: "The agent described the command as a build."},
	{Kind: StepRender, DescriptionPattern: `(?i)\b(film|shots?|screenshots?|render|photograph|capture|frames?)\b`,
		Why: "The agent described the command as filming, rendering or capturing."},
}

// EditRule says a tool call changes files, so a later run of the same
// command is no rerun without change.
type EditRule struct {
	ToolNames      []string `json:"tool_names,omitempty"`
	CommandPattern string   `json:"command_pattern,omitempty"`
	Why            string   `json:"why"`
}

// EditRules are the calls that count as a change between two runs of a
// command. A shell command can change files in ways no pattern sees, so a
// rerun without change is a rerun with no change seen.
var EditRules = []EditRule{
	{ToolNames: []string{"Edit", "Write", "MultiEdit", "NotebookEdit", "file_change"}, Why: "These tools write files."},
	{CommandPattern: `(?i)(\bsed\s+(-[a-z]*\s+)*-i|\bperl\s+-p?i|\bgit\s+(checkout|switch|reset|pull|merge|rebase|am|apply|cherry-pick|restore|stash|commit)\b|\bapply_patch\b|\bpatch\s|\bcat\s*>|\btee\s|>\s*\S+\.(rs|go|ts|tsx|js|mjs|py|json|toml|ya?ml|md|sh|css|html)\b)`,
		Why: "The command edits files, changes the checked-out tree, or writes a source file."},
}

// TimeLimitRule is a tool's limit on how long one call may run, and where a
// call names its own.
type TimeLimitRule struct {
	ToolName string `json:"tool_name"`
	// DefaultMilliseconds is the limit when the call names none, and
	// MaximumMilliseconds the most a call may name.
	DefaultMilliseconds int64  `json:"default_milliseconds"`
	MaximumMilliseconds int64  `json:"maximum_milliseconds"`
	Why                 string `json:"why"`
}

// TimeLimitRules are the tools whose calls a time limit cuts off. Claude
// Code's Bash stops a foreground command after two minutes unless the call
// sets its timeout.
var TimeLimitRules = []TimeLimitRule{
	{ToolName: "Bash", DefaultMilliseconds: 120_000, MaximumMilliseconds: 600_000,
		Why: "Claude Code's Bash stops a foreground command at its timeout: two minutes unless the call names another, and ten at most."},
}

// cutOffMargin is how close to its limit a call must end to count as cut
// off: up to 2 seconds before (the step's end is when the server saw it) and
// up to 20 after.
const (
	cutOffMarginBefore = 2 * time.Second
	cutOffMarginAfter  = 20 * time.Second
)

// WasteKind is a kind of wasted time a review run groups.
type WasteKind string

const (
	WasteWaitingLoop        WasteKind = "waiting_loop"
	WasteSlowStep           WasteKind = "slow_step"
	WasteRerunWithoutChange WasteKind = "rerun_without_change"
	WasteCutOffAtTimeLimit  WasteKind = "cut_off_at_time_limit"
	WasteMachineContention  WasteKind = "machine_contention"
	WasteSilentTurn         WasteKind = "silent_turn"
)

// WasteKey says what a waste kind's groups are counted by.
type WasteKey string

const (
	// WasteKeyCommand counts each command of a repository on its own.
	WasteKeyCommand    WasteKey = "command"
	WasteKeyRepository WasteKey = "repository"
	WasteKeyMachine    WasteKey = "machine"
	WasteKeyHarness    WasteKey = "harness"
)

// WasteKindDescription is one waste kind as the vocabulary serves it, with
// the bar a group must pass to earn a proposal.
type WasteKindDescription struct {
	Kind        WasteKind `json:"kind"`
	Key         WasteKey  `json:"key"`
	Description string    `json:"description"`
	// Proposable says whether a run drafts a change for a group of this
	// kind. Only a kind counted per command is: a proposal names one app's
	// one command, and a count with no command behind it cannot.
	Proposable bool `json:"proposable"`
	// MinimumHours and MinimumSessions are the bar: a group of a proposable
	// kind, with a repository and a command, earns a proposal when it cost at least MinimumHours in the window, in at
	// least MinimumSessions sessions that each lost SessionMinimumMinutes.
	MinimumHours          float64 `json:"minimum_hours"`
	MinimumSessions       int     `json:"minimum_sessions"`
	SessionMinimumMinutes float64 `json:"session_minimum_minutes"`
}

// WasteKinds is every waste kind, in the order a run lists them.
var WasteKinds = []WasteKindDescription{
	{WasteSlowStep, WasteKeyCommand, "Time spent in one test, build, deploy or render command of one repository.", true, 1, 3, 5},
	{WasteRerunWithoutChange, WasteKeyCommand, "Runs of a test, build, deploy or render that repeat the same command in the same session with no file edit seen since the run before.", true, 1, 3, 5},
	{WasteCutOffAtTimeLimit, WasteKeyCommand, "Foreground commands that ran until their tool's time limit stopped them, so their time bought no answer (inferred from a step that ended at its limit).", true, 1, 3, 5},
	{WasteWaitingLoop, WasteKeyRepository, "Foreground time spent sleeping, polling or waiting, which holds the session and spends a model call each time the agent looks again.", false, 2, 3, 5},
	{WasteMachineContention, WasteKeyMachine, "Time during which heavy steps of two or more sessions ran on one machine at once, each slowing the other.", false, 2, 3, 5},
	{WasteSilentTurn, WasteKeyHarness, "Stretches of 10 minutes or more in which a session was generating and sent no event at all.", false, 2, 3, 5},
}

func describeWasteKind(kind WasteKind) (WasteKindDescription, bool) {
	for _, description := range WasteKinds {
		if description.Kind == kind {
			return description, true
		}
	}
	return WasteKindDescription{}, false
}

// silenceMinimum is the shortest stretch with no event that counts as a
// silent turn.
const silenceMinimum = 10 * time.Minute

// silentStates are the states in which a session is expected to send events
// as it goes.
var silentStates = []string{"model_generating", "compacting"}

// compiledStepRule is a StepRule with its patterns compiled.
type compiledStepRule struct {
	rule        StepRule
	command     *regexp.Regexp
	description *regexp.Regexp
}

type compiledEditRule struct {
	rule    EditRule
	command *regexp.Regexp
}

var (
	compiledStepRules = compileStepRules(StepRules)
	compiledEditRules = compileEditRules(EditRules)
)

func compileStepRules(rules []StepRule) []compiledStepRule {
	compiled := make([]compiledStepRule, 0, len(rules))
	for _, rule := range rules {
		entry := compiledStepRule{rule: rule}
		if rule.CommandPattern != "" {
			entry.command = regexp.MustCompile(rule.CommandPattern)
		}
		if rule.DescriptionPattern != "" {
			entry.description = regexp.MustCompile(rule.DescriptionPattern)
		}
		if !slices.Contains(stepKindValues(), string(rule.Kind)) {
			panic(fmt.Sprintf("step rule %q sorts into unknown kind %q", rule.Why, rule.Kind))
		}
		compiled = append(compiled, entry)
	}
	return compiled
}

func compileEditRules(rules []EditRule) []compiledEditRule {
	compiled := make([]compiledEditRule, 0, len(rules))
	for _, rule := range rules {
		entry := compiledEditRule{rule: rule}
		if rule.CommandPattern != "" {
			entry.command = regexp.MustCompile(rule.CommandPattern)
		}
		compiled = append(compiled, entry)
	}
	return compiled
}

// sortStep is the step kind of a tool call.
func sortStep(toolName, command, description string) StepKind {
	runsCommands := slices.Contains(CommandToolNames, toolName)
	for _, entry := range compiledStepRules {
		if len(entry.rule.ToolNames) > 0 {
			if slices.Contains(entry.rule.ToolNames, toolName) {
				return entry.rule.Kind
			}
			continue
		}
		if !runsCommands {
			continue
		}
		if entry.command != nil && entry.command.MatchString(command) {
			return entry.rule.Kind
		}
		if entry.description != nil && entry.description.MatchString(description) {
			return entry.rule.Kind
		}
	}
	if runsCommands {
		return StepUnsorted
	}
	return StepOtherTool
}

// editsFiles says a tool call changes files, as EditRules see it.
func editsFiles(toolName, command string) bool {
	for _, entry := range compiledEditRules {
		if slices.Contains(entry.rule.ToolNames, toolName) {
			return true
		}
		if entry.command != nil && slices.Contains(CommandToolNames, toolName) && entry.command.MatchString(command) {
			return true
		}
	}
	return false
}

// timeLimitOf is the time limit a call ran under, and false for a tool with
// no limit or a call in the background.
func timeLimitOf(toolName string, timeoutMilliseconds int64, inBackground bool) (time.Duration, bool) {
	if inBackground {
		return 0, false
	}
	for _, rule := range TimeLimitRules {
		if rule.ToolName != toolName {
			continue
		}
		limit := rule.DefaultMilliseconds
		if timeoutMilliseconds > 0 {
			limit = min(timeoutMilliseconds, rule.MaximumMilliseconds)
		}
		return time.Duration(limit) * time.Millisecond, true
	}
	return 0, false
}

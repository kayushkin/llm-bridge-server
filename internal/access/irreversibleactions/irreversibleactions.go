// Package irreversibleactions recognizes tool calls whose effect cannot be
// taken back if an agent gets one wrong: rewriting or deleting a branch on a
// remote, discarding work that was never committed, printing a secret file
// into the transcript, deleting files outside the session's working tree, and
// sending a message to a person.
//
// It decides nothing. It reports what it finds as findings, each under a
// rule; the permission gate, or a replay of past calls, applies the
// operator's choice of rules to them. It reads only the call and never the
// disk, so it cannot tell a clean work tree from a dirty one: a finding says
// "this kind of action", not "this action loses something". Package atstake,
// below it, asks git that second question.
package irreversibleactions

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// Call is one tool call as the permission gate sees it.
type Call struct {
	ToolName  string
	ToolInput json.RawMessage
	// CurrentDirectory is the shell's directory when the call was made (the
	// hook payload's cwd). Relative paths resolve against it; empty leaves
	// them unresolved.
	CurrentDirectory string
	// WorkingDirectories are where the session's work lives: its working
	// directory and the git worktrees of the repo in it. Deleting below one
	// is ordinary work; deleting one, or anything outside them all, is not.
	// Empty leaves such deletes unjudged.
	WorkingDirectories []string
	// DisposableDirectories are directories whose contents any session may
	// delete, such as /tmp.
	DisposableDirectories []string
	// HomeDirectory is the home of the machine the call runs on, for ~ and
	// $HOME. Empty leaves those paths unresolved.
	HomeDirectory string
}

// Finding is one action in a call that falls under a rule.
type Finding struct {
	Rule     Rule     `json:"rule"`
	Category Category `json:"category"`
	// Command is the piece of the call that matched: one command of a shell
	// line with its arguments, or the tool and the path it named.
	Command string `json:"command"`
	// Target is the path, ref or address the action falls on, when the call
	// names one.
	Target string `json:"target,omitempty"`
	// Git says what a git finding's command would discard, for package
	// atstake to look up; nil for every other finding.
	Git *GitAction `json:"-"`
}

// Settings are the host's additions to the built-in rules. The built-in
// rules work with none.
type Settings struct {
	// SecretPathPatterns name files that hold credentials, beyond the
	// built-in ones. A pattern is a glob: ** spans directories, * and ?
	// stay within one, a leading ~/ is the session machine's home, and a
	// pattern without a slash matches a file name in any directory.
	SecretPathPatterns []string
	// MessageSendingToolNames are tools every call of which reaches a
	// person, beyond the built-in ones.
	MessageSendingToolNames []string
}

// Classifier holds the compiled rules. It is safe for concurrent use.
type Classifier struct {
	secretPatterns          []secretPattern
	messageSendingToolNames map[string]bool
}

// NewClassifier compiles the built-in rules with the host's settings, and
// fails on a secret path pattern it cannot compile rather than drop it.
func NewClassifier(settings Settings) (*Classifier, error) {
	patterns, err := compileSecretPatterns(append(append([]string{}, builtInSecretPathPatterns...), settings.SecretPathPatterns...))
	if err != nil {
		return nil, err
	}
	toolNames := map[string]bool{}
	for _, name := range append(append([]string{}, builtInMessageSendingToolNames...), settings.MessageSendingToolNames...) {
		toolNames[name] = true
	}
	return &Classifier{secretPatterns: patterns, messageSendingToolNames: toolNames}, nil
}

// shellToolInput is the input of every tool that runs a command line: Claude
// Code's and Codex's Bash (a string) and Codex's argv form (a list).
type shellToolInput struct {
	Command json.RawMessage `json:"command"`
	Cmd     json.RawMessage `json:"cmd"`
}

type fileReadToolInput struct {
	FilePath string `json:"file_path"`
}

type grepToolInput struct {
	Path string `json:"path"`
}

// patchToolInput is Codex's apply_patch: the patch text in one field.
type patchToolInput struct {
	Command json.RawMessage `json:"command"`
	Patch   string          `json:"patch"`
	Input   string          `json:"input"`
}

// Classify returns every finding in one call, in the order its commands run;
// nil when nothing in it is irreversible. It fails only on a tool input that
// does not decode as that tool's input.
func (c *Classifier) Classify(call Call) ([]Finding, error) {
	if c.messageSendingToolNames[call.ToolName] {
		return []Finding{newFinding(RuleMessageSendingTool, call.ToolName, "")}, nil
	}
	switch call.ToolName {
	case "Bash", "command_execution", "exec_command", "exec", "shell":
		var input shellToolInput
		if err := decodeToolInput(call, &input); err != nil {
			return nil, err
		}
		command, err := commandLine(input.Command, input.Cmd)
		if err != nil {
			return nil, fmt.Errorf("%s tool input: %w", call.ToolName, err)
		}
		return c.classifyShellCommand(command, call)
	case "Read":
		var input fileReadToolInput
		if err := decodeToolInput(call, &input); err != nil {
			return nil, err
		}
		return c.classifyFileReadTool(input.FilePath, call), nil
	case "Grep":
		var input grepToolInput
		if err := decodeToolInput(call, &input); err != nil {
			return nil, err
		}
		return c.classifyFileReadTool(input.Path, call), nil
	case "apply_patch":
		var input patchToolInput
		if err := decodeToolInput(call, &input); err != nil {
			return nil, err
		}
		patch, err := commandLine(input.Command)
		if err != nil {
			return nil, fmt.Errorf("apply_patch tool input: %w", err)
		}
		return classifyPatch(patch+input.Patch+input.Input, call), nil
	}
	return nil, nil
}

func decodeToolInput(call Call, into any) error {
	if len(call.ToolInput) == 0 {
		return nil
	}
	if err := json.Unmarshal(call.ToolInput, into); err != nil {
		return fmt.Errorf("%s tool input does not decode: %w", call.ToolName, err)
	}
	return nil
}

// commandLine returns the first non-empty field as one command line: a string
// as it is, a list of words quoted so the splitter reads back the same argv.
func commandLine(fields ...json.RawMessage) (string, error) {
	for _, raw := range fields {
		if len(raw) == 0 || string(raw) == "null" {
			continue
		}
		var text string
		if err := json.Unmarshal(raw, &text); err == nil {
			return text, nil
		}
		var words []string
		if err := json.Unmarshal(raw, &words); err != nil {
			return "", fmt.Errorf("command is neither a string nor a list of strings: %w", err)
		}
		quoted := make([]string, len(words))
		for i, word := range words {
			quoted[i] = "'" + strings.ReplaceAll(word, "'", `'\''`) + "'"
		}
		return strings.Join(quoted, " "), nil
	}
	return "", nil
}

// classifyShellCommand runs every command of a line through every rule, in
// the order the commands run.
func (c *Classifier) classifyShellCommand(command string, call Call) ([]Finding, error) {
	line, err := parseShellLine(command, call.CurrentDirectory, call.HomeDirectory, false)
	if err != nil {
		return nil, err
	}
	var findings []Finding
	var gitChanges []string
	for _, each := range line.commands {
		home := call.HomeDirectory
		if each.remote {
			home = ""
		}
		if invocation, isGit := parseGit(each.argv); isGit {
			findings = append(findings, classifyGit(each, invocation, home, slices.Clone(gitChanges))...)
			if change, changes := gitChange(invocation); changes {
				gitChanges = append(gitChanges, change)
			}
		}
		findings = append(findings, classifyDeletion(each, call)...)
		findings = append(findings, c.classifySecretRead(each, home)...)
		findings = append(findings, classifyMessage(each)...)
	}
	return append(findings, c.classifySecretRedirects(line.reads, call.HomeDirectory)...), nil
}

func newFinding(rule Rule, command, target string) Finding {
	return Finding{Rule: rule, Category: rule.Category(), Command: command, Target: target}
}

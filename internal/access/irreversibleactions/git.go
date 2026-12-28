package irreversibleactions

import (
	"path"
	"strings"
)

// gitOptionsWithValue are git's own options that take the next word, before
// the subcommand.
var gitOptionsWithValue = words("-C", "-c", "--git-dir", "--work-tree", "--namespace", "--config-env", "--super-prefix", "--attr-source", "--list-cmds")

// gitInvocation is a git line taken apart.
type gitInvocation struct {
	subcommand string
	// args are the words after the subcommand.
	args []string
	// directories are the values of -C, in order.
	directories []string
	// namesRepository is set when an option of git's own picks the repo in
	// some way other than its directory.
	namesRepository bool
}

// parseGit reads a git line past git's own options (-C dir, -c key=value,
// --git-dir...).
func parseGit(argv []string) (gitInvocation, bool) {
	if path.Base(argv[0]) != "git" {
		return gitInvocation{}, false
	}
	var invocation gitInvocation
	for i := 1; i < len(argv); i++ {
		word := argv[i]
		name, _, _ := strings.Cut(word, "=")
		if name == "--git-dir" || name == "--work-tree" || name == "--namespace" {
			invocation.namesRepository = true
		}
		switch {
		case word == "-C" && i+1 < len(argv):
			i++
			invocation.directories = append(invocation.directories, argv[i])
		case gitOptionsWithValue[word]:
			i++
		case strings.HasPrefix(word, "-"):
		default:
			invocation.subcommand, invocation.args = word, argv[i+1:]
			return invocation, true
		}
	}
	return gitInvocation{}, false
}

var gitPushOptionsWithValue = words("-o", "--push-option", "--repo", "--receive-pack", "--exec")

// gitRules maps a subcommand to the rules its arguments fall under.
var gitRules = map[string]func(args []string) []Rule{
	"push": gitPushRules,
	"reset": func(args []string) []Rule {
		return ruleIf(hasOption(args, "--hard", 0), RuleGitResetHard)
	},
	"checkout": gitCheckoutRules,
	"switch": func(args []string) []Rule {
		return ruleIf(hasOption(args, "--discard-changes", 0) || hasOption(args, "--force", 'f'), RuleGitSwitchDiscard)
	},
	"restore": func(args []string) []Rule {
		unstagesOnly := hasOption(args, "--staged", 'S') && !hasOption(args, "--worktree", 'W')
		return ruleIf(!unstagesOnly, RuleGitRestoreDiscard)
	},
	"clean": func(args []string) []Rule {
		return ruleIf(hasOption(args, "--force", 'f') && !hasOption(args, "--dry-run", 'n'), RuleGitCleanForce)
	},
	"stash": func(args []string) []Rule {
		operands := operandsOf(args, nil)
		return ruleIf(len(operands) > 0 && (operands[0] == "drop" || operands[0] == "clear"), RuleGitStashDrop)
	},
	"worktree": func(args []string) []Rule {
		operands := operandsOf(args, nil)
		return ruleIf(len(operands) > 0 && operands[0] == "remove" && hasOption(args, "--force", 'f'), RuleGitWorktreeRemoveForce)
	},
	"branch": func(args []string) []Rule {
		forceDelete := hasOption(args, "", 'D') || (hasOption(args, "--delete", 'd') && hasOption(args, "--force", 'f'))
		return ruleIf(forceDelete, RuleGitBranchForceDelete)
	},
	"rm": func(args []string) []Rule {
		return ruleIf(hasOption(args, "--force", 'f') && !hasOption(args, "--cached", 0), RuleGitRemoveForce)
	},
}

func ruleIf(condition bool, rule Rule) []Rule {
	if condition {
		return []Rule{rule}
	}
	return nil
}

func gitPushRules(args []string) []Rule {
	var forcedRefspec, deletingRefspec bool
	for _, operand := range operandsOf(args, gitPushOptionsWithValue) {
		forcedRefspec = forcedRefspec || (len(operand) > 1 && operand[0] == '+')
		deletingRefspec = deletingRefspec || (len(operand) > 1 && operand[0] == ':')
	}
	mirror := hasOption(args, "--mirror", 0)
	var rules []Rule
	switch {
	case hasOption(args, "--force", 'f') || forcedRefspec || mirror:
		rules = append(rules, RuleGitPushForce)
	case hasOption(args, "--force-with-lease", 0) || hasOption(args, "--force-if-includes", 0):
		rules = append(rules, RuleGitPushForceWithLease)
	}
	if hasOption(args, "--delete", 'd') || deletingRefspec {
		rules = append(rules, RuleGitPushDelete)
	}
	if hasOption(args, "--prune", 0) || mirror {
		rules = append(rules, RuleGitPushPrune)
	}
	return rules
}

var gitCheckoutOptionsWithValue = words("-b", "-B", "--orphan", "--conflict", "--pathspec-from-file")

// gitCheckoutRules: checkout overwrites the work tree when it names paths —
// after "--", or "." — or is forced. Without "--" a path cannot be told from
// a branch, so only "." and "./…" count.
func gitCheckoutRules(args []string) []Rule {
	if hasOption(args, "--force", 'f') {
		return []Rule{RuleGitCheckoutDiscard}
	}
	for i, arg := range args {
		if arg == "--" {
			return ruleIf(i+1 < len(args), RuleGitCheckoutDiscard)
		}
	}
	for _, operand := range operandsOf(args, gitCheckoutOptionsWithValue) {
		if isCheckoutPath(operand) {
			return []Rule{RuleGitCheckoutDiscard}
		}
	}
	return nil
}

func isCheckoutPath(operand string) bool {
	return operand == "." || strings.HasPrefix(operand, "./") || operand == ":/"
}

// classifyGit reports the rules one git command falls under. earlier are the
// changes the line's git commands before it make.
func classifyGit(command shellCommand, invocation gitInvocation, home string, earlier []string) []Finding {
	rulesOf, known := gitRules[invocation.subcommand]
	if !known {
		return nil
	}
	var findings []Finding
	for _, rule := range rulesOf(invocation.args) {
		finding := newFinding(rule, command.line, "")
		finding.Git = gitActionOf(rule, invocation, command, home, earlier)
		findings = append(findings, finding)
	}
	return findings
}

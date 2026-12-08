package irreversibleactions

import (
	"path"
	"strings"
)

// gitOptionsWithValue are git's own options that take the next word, before
// the subcommand.
var gitOptionsWithValue = words("-C", "-c", "--git-dir", "--work-tree", "--namespace", "--config-env", "--super-prefix", "--attr-source", "--list-cmds")

// gitSubcommand returns the subcommand of a git line and the words after it,
// past git's own options (-C dir, -c key=value, --git-dir...).
func gitSubcommand(argv []string) (string, []string, bool) {
	if path.Base(argv[0]) != "git" {
		return "", nil, false
	}
	for i := 1; i < len(argv); i++ {
		word := argv[i]
		switch {
		case gitOptionsWithValue[word]:
			i++
		case strings.HasPrefix(word, "-"):
		default:
			return word, argv[i+1:], true
		}
	}
	return "", nil, false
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
		if operand == "." || strings.HasPrefix(operand, "./") || operand == ":/" {
			return []Rule{RuleGitCheckoutDiscard}
		}
	}
	return nil
}

func classifyGit(command shellCommand) []Finding {
	subcommand, args, ok := gitSubcommand(command.argv)
	if !ok {
		return nil
	}
	rulesOf, known := gitRules[subcommand]
	if !known {
		return nil
	}
	var findings []Finding
	for _, rule := range rulesOf(args) {
		findings = append(findings, newFinding(rule, command.line, ""))
	}
	return findings
}

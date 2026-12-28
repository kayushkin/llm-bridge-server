package irreversibleactions

import (
	"regexp"
	"strings"
)

// GitAction says what a git finding's command would discard, and in which
// repo, as far as the call shows. This package never asks the repo; package
// atstake does.
type GitAction struct {
	// UnknownBecause says why the call does not show enough to ask a repo.
	// The fields below are unset when it is not empty.
	UnknownBecause string
	// Directory is where git runs, its -C options applied.
	Directory string
	Loss      GitLoss
	// EarlierGitCommands are the git commands of the same call that run
	// before this one and change the repo ("merge", "stash push"). The gate
	// asks before the call starts, so git's answer leaves their work out.
	EarlierGitCommands []string
}

// GitLoss is what one git command discards.
//
//sumtype:decl
type GitLoss interface{ gitLoss() }

// WorktreeRemoval deletes a worktree's folder with whatever is in it.
type WorktreeRemoval struct {
	// Worktree is the path as written, or the end of one, which git accepts.
	Worktree string
}

// BranchDeletion deletes local branches, or this clone's copies of remote ones.
type BranchDeletion struct {
	// References are full names: refs/heads/feature.
	References []string
}

// RemoteBranchDeletion deletes branches on a remote.
type RemoteBranchDeletion struct {
	Remote   string
	Branches []string
}

// TrackedFileOverwrite puts files back to what the index or a commit holds,
// or deletes them (git rm).
type TrackedFileOverwrite struct {
	// Source is the commit the files are taken from, as written; empty for
	// the index, and for git rm, which takes them from nowhere.
	Source string
	// Paths are the pathspecs named; none means the whole work tree.
	Paths []string
	// DiscardsStaged says staged changes go too, not only unstaged ones.
	DiscardsStaged bool
}

// UntrackedFileDeletion deletes files git does not track.
type UntrackedFileDeletion struct {
	// Paths are the pathspecs named; none means the current directory.
	Paths []string
	// ExcludePatterns are left alone, beside what the ignore files name.
	ExcludePatterns []string
	// UntrackedDirectories says whole untracked directories go too.
	UntrackedDirectories bool
	// IgnoredToo is -x, IgnoredOnly is -X.
	IgnoredToo, IgnoredOnly bool
}

// StashDrop deletes one stash, or all of them.
type StashDrop struct {
	// Stash is the one named, as written: "stash@{1}" or "1".
	Stash string
	All   bool
}

func (WorktreeRemoval) gitLoss()       {}
func (BranchDeletion) gitLoss()        {}
func (RemoteBranchDeletion) gitLoss()  {}
func (TrackedFileOverwrite) gitLoss()  {}
func (UntrackedFileDeletion) gitLoss() {}
func (StashDrop) gitLoss()             {}

// gitLosses reads, from the words after the subcommand, what a rule's command
// discards, or says why the words do not show it. A push that rewrites
// history has no entry: nothing here says what it would lose.
var gitLosses = map[Rule]func(args []string) (GitLoss, string){
	RuleGitPushDelete:          remoteBranchDeletionOf,
	RuleGitResetHard:           resetLoss,
	RuleGitCheckoutDiscard:     checkoutLoss,
	RuleGitSwitchDiscard:       switchLoss,
	RuleGitRestoreDiscard:      restoreLoss,
	RuleGitCleanForce:          cleanLoss,
	RuleGitStashDrop:           stashLoss,
	RuleGitWorktreeRemoveForce: worktreeLoss,
	RuleGitRemoveForce:         removeLoss,
	RuleGitBranchForceDelete:   branchDeletionOf,
}

// gitActionOf reads what a git finding's command discards. home is empty on
// a machine whose home is not known.
func gitActionOf(rule Rule, invocation gitInvocation, command shellCommand, home string, earlier []string) *GitAction {
	unknown := func(reason string) *GitAction { return &GitAction{UnknownBecause: reason} }
	lossOf, checked := gitLosses[rule]
	switch {
	case !checked:
		return unknown("no check for this rule")
	case command.remote:
		return unknown("it runs on another machine, through ssh")
	case command.argumentsFromInput:
		return unknown("xargs adds words to it that the call does not show")
	case invocation.namesRepository:
		return unknown("it names its repo with --git-dir, --work-tree or --namespace")
	}
	directory := command.directory
	for _, named := range invocation.directories {
		resolved, ok := resolvePath(substituteVariables(named, command.variables), directory, home)
		if !ok {
			return unknown("the call does not show which folder it runs in")
		}
		directory = resolved
	}
	if directory == "" {
		return unknown("the call does not show which folder it runs in")
	}
	args := make([]string, len(invocation.args))
	for i, word := range invocation.args {
		expanded, ok := expandWord(word, command.variables, home)
		if !ok {
			return unknown("it uses a variable, command output or a brace list the call does not spell out")
		}
		args[i] = expanded
	}
	loss, reason := lossOf(args)
	if reason != "" {
		return unknown(reason)
	}
	if drop, isDrop := loss.(StashDrop); isDrop && !drop.All && changesStashList(earlier) {
		return unknown("an earlier command in the call changes the stash list, so the stash it names is not the one there now")
	}
	return &GitAction{Directory: directory, Loss: loss, EarlierGitCommands: earlier}
}

// unshownExpansion matches what the shell replaces with text the call does
// not show: a variable, command or arithmetic output, a process substitution,
// and a brace list, which the splitter leaves as written. stash@{0} is none.
var unshownExpansion = regexp.MustCompile("[$`]|[<>]\\(|\\{[^{}]*(,|\\.\\.)[^{}]*\\}")

// expandWord puts the line's variables and the home into a word, and fails
// when an expansion is left. A glob stays: git reads one in a pathspec.
func expandWord(word string, variables map[string]string, home string) (string, bool) {
	word = substituteVariables(word, variables)
	for _, homeWord := range []string{"~", "$HOME"} {
		rest, underHome := strings.CutPrefix(word, homeWord)
		if underHome && (rest == "" || rest[0] == '/') {
			if home == "" {
				return "", false
			}
			word = home + rest
		}
	}
	return word, !unshownExpansion.MatchString(word)
}

func isGlob(word string) bool { return strings.ContainsAny(word, "*?[") }

const namesNothing = "it names nothing git could look up"

func worktreeLoss(args []string) (GitLoss, string) {
	operands := operandsOf(args, nil)
	if len(operands) != 2 || isGlob(operands[1]) {
		return nil, namesNothing
	}
	return WorktreeRemoval{Worktree: operands[1]}, ""
}

func branchDeletionOf(args []string) (GitLoss, string) {
	prefix := "refs/heads/"
	if hasOption(args, "--remotes", 'r') {
		prefix = "refs/remotes/"
	}
	var deletion BranchDeletion
	for _, name := range operandsOf(args, nil) {
		if isGlob(name) {
			return nil, namesNothing
		}
		deletion.References = append(deletion.References, prefix+name)
	}
	if len(deletion.References) == 0 {
		return nil, namesNothing
	}
	return deletion, ""
}

func remoteBranchDeletionOf(args []string) (GitLoss, string) {
	if hasOption(args, "--repo", 0) {
		return nil, "it names its remote with --repo"
	}
	operands := operandsOf(args, gitPushOptionsWithValue)
	if len(operands) < 2 {
		return nil, namesNothing
	}
	deletion := RemoteBranchDeletion{Remote: operands[0]}
	everyRefspec := hasOption(args, "--delete", 'd')
	for _, refspec := range operands[1:] {
		name, deletes := strings.CutPrefix(refspec, ":")
		if !deletes && !everyRefspec {
			continue
		}
		name = strings.TrimPrefix(name, "refs/heads/")
		if strings.HasPrefix(name, "refs/") || isGlob(name) {
			return nil, "it deletes something other than a branch"
		}
		deletion.Branches = append(deletion.Branches, name)
	}
	return deletion, ""
}

func firstOr(words []string, otherwise string) string {
	if len(words) > 0 {
		return words[0]
	}
	return otherwise
}

func resetLoss(args []string) (GitLoss, string) {
	return TrackedFileOverwrite{Source: firstOr(operandsOf(args, nil), "HEAD"), DiscardsStaged: true}, ""
}

var gitSwitchOptionsWithValue = words("-c", "-C", "--create", "--force-create", "--orphan", "--conflict")

func switchLoss(args []string) (GitLoss, string) {
	return TrackedFileOverwrite{Source: firstOr(operandsOf(args, gitSwitchOptionsWithValue), "HEAD"), DiscardsStaged: true}, ""
}

const pathsInFile = "it reads its paths from a file"

// checkoutLoss reads both forms: of paths, from the index or from a commit
// named before them, and of a whole branch by force.
func checkoutLoss(args []string) (GitLoss, string) {
	if hasOption(args, "--pathspec-from-file", 0) {
		return nil, pathsInFile
	}
	var commits, paths []string
	for i, arg := range args {
		if arg == "--" {
			commits, paths = operandsOf(args[:i], gitCheckoutOptionsWithValue), args[i+1:]
			break
		}
	}
	if len(commits)+len(paths) == 0 {
		operands := operandsOf(args, gitCheckoutOptionsWithValue)
		if len(operands) > 0 && !isCheckoutPath(operands[0]) {
			commits, operands = operands[:1], operands[1:]
		}
		paths = operands
	}
	if len(paths) == 0 {
		return TrackedFileOverwrite{Source: firstOr(commits, "HEAD"), DiscardsStaged: true}, ""
	}
	return TrackedFileOverwrite{Source: firstOr(commits, ""), Paths: paths, DiscardsStaged: len(commits) > 0}, ""
}

var gitRestoreOptionsWithValue = words("-s", "--source", "--conflict", "--pathspec-from-file")

func restoreLoss(args []string) (GitLoss, string) {
	if hasOption(args, "--pathspec-from-file", 0) {
		return nil, pathsInFile
	}
	paths := operandsOf(args, gitRestoreOptionsWithValue)
	if len(paths) == 0 {
		return nil, namesNothing
	}
	overwrite := TrackedFileOverwrite{Paths: paths, DiscardsStaged: hasOption(args, "--staged", 'S')}
	if overwrite.DiscardsStaged {
		overwrite.Source = "HEAD"
	}
	for i, arg := range args {
		if named, found := strings.CutPrefix(arg, "--source="); found {
			overwrite.Source = named
		} else if (arg == "--source" || arg == "-s") && i+1 < len(args) {
			overwrite.Source = args[i+1]
		}
	}
	return overwrite, ""
}

func removeLoss(args []string) (GitLoss, string) {
	if hasOption(args, "--pathspec-from-file", 0) {
		return nil, pathsInFile
	}
	paths := operandsOf(args, nil)
	if len(paths) == 0 {
		return nil, namesNothing
	}
	return TrackedFileOverwrite{Paths: paths, DiscardsStaged: true}, ""
}

func cleanLoss(args []string) (GitLoss, string) {
	optionsWithValue := words("-e", "--exclude")
	deletion := UntrackedFileDeletion{
		Paths:                operandsOf(args, optionsWithValue),
		UntrackedDirectories: hasOption(args, "", 'd'),
		IgnoredToo:           hasOption(args, "", 'x'),
		IgnoredOnly:          hasOption(args, "", 'X'),
	}
	for i, arg := range args {
		if pattern, found := strings.CutPrefix(arg, "--exclude="); found {
			deletion.ExcludePatterns = append(deletion.ExcludePatterns, pattern)
		} else if optionsWithValue[arg] && i+1 < len(args) {
			deletion.ExcludePatterns = append(deletion.ExcludePatterns, args[i+1])
		}
	}
	return deletion, ""
}

func stashLoss(args []string) (GitLoss, string) {
	operands := operandsOf(args, nil)
	if operands[0] == "clear" {
		return StashDrop{All: true}, ""
	}
	return StashDrop{Stash: firstOr(operands[1:], "0")}, ""
}

// gitChange names the change a git command makes to its repo: the subcommand,
// with its own subcommand for stash and worktree. It reports false for a
// command that only reads.
func gitChange(invocation gitInvocation) (string, bool) {
	operands := operandsOf(invocation.args, nil)
	switch invocation.subcommand {
	case "add", "am", "apply", "checkout", "cherry-pick", "clean", "commit", "fetch", "merge", "mv", "pull", "push",
		"rebase", "reset", "restore", "revert", "rm", "switch", "update-ref":
		return invocation.subcommand, true
	case "branch":
		lists := hasOption(invocation.args, "--list", 'l') || hasOption(invocation.args, "--contains", 0) ||
			hasOption(invocation.args, "--merged", 0) || hasOption(invocation.args, "--no-merged", 0)
		return "branch", len(operands) > 0 && !lists
	case "stash":
		operation := firstOr(operands, "push")
		return "stash " + operation, operation != "list" && operation != "show"
	case "worktree":
		operation := firstOr(operands, "list")
		return "worktree " + operation, operation != "list"
	}
	return "", false
}

// changesStashList reports whether a command renumbers the stashes; stash
// apply is the one that leaves the list alone.
func changesStashList(commands []string) bool {
	for _, command := range commands {
		if strings.HasPrefix(command, "stash ") && command != "stash apply" {
			return true
		}
	}
	return false
}

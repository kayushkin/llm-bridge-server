package atstake

import (
	"context"
	"errors"
	"os/exec"
	"slices"
	"strings"

	"github.com/kayushkin/llm-bridge-server/internal/access/irreversibleactions"
	"github.com/kayushkin/llm-bridge-server/internal/repositories/gitactivity"
)

func remoteReference(remote, branch string) string {
	return "refs/remotes/" + remote + "/" + branch
}

// commitOf returns the commit a full reference name points at, and false when
// there is no such reference.
func (repo repository) commitOf(ctx context.Context, reference string) (string, bool, error) {
	output, err := repo.git(ctx, "for-each-ref", "--format=%(refname) %(objectname)", reference)
	if err != nil {
		return "", false, err
	}
	// A pattern also matches every reference below it.
	for _, line := range lines(output) {
		if name, commit, _ := strings.Cut(line, " "); name == reference {
			return commit, true, nil
		}
	}
	return "", false, nil
}

func (repo repository) isAncestor(ctx context.Context, commit, of string) (bool, error) {
	return repo.succeeds(ctx, nil, "merge-base", "--is-ancestor", commit, of)
}

// judgeBranchDeletion says whether deleting a branch leaves commits on no
// other branch or tag.
func judgeBranchDeletion(ctx context.Context, repo repository, reference string, deleted []string) (Stake, error) {
	name := shortName(reference)
	tip, exists, err := repo.commitOf(ctx, reference)
	if err != nil {
		return Stake{}, err
	}
	if !exists {
		return no("there is no branch %s", name), nil
	}
	excluded := append([]string{reference}, deleted...)
	alone, err := repo.commitsNotOnAnotherReference(ctx, tip, excluded)
	if err != nil {
		return Stake{}, err
	}
	defaults, err := repo.defaultBranchReferences(ctx, "origin", excluded)
	if err != nil {
		return Stake{}, err
	}
	if len(alone) == 0 {
		holder, err := repo.referenceHolding(ctx, tip, defaults, excluded)
		return no("%s is contained in %s", name, holder), err
	}
	return repo.judgeCommitsAgainst(ctx, name, tip, alone, defaults)
}

// judgeRemoteBranchDeletion says whether each branch's tip, as this clone last
// saw it, is on the remote's default branch.
func judgeRemoteBranchDeletion(ctx context.Context, repo repository, deletion irreversibleactions.RemoteBranchDeletion, deleted []string) (Stake, error) {
	remotes, err := repo.git(ctx, "remote")
	if err != nil {
		return Stake{}, err
	}
	if !slices.Contains(lines(remotes), deletion.Remote) {
		// Not named: an address can carry a password.
		return UnknownBecause("the remote is not one this clone has by name"), nil
	}
	defaultReference := remoteReference(deletion.Remote, gitactivity.DefaultBranchOf(ctx, repo.directory))
	_, exists, err := repo.commitOf(ctx, defaultReference)
	if err != nil {
		return Stake{}, err
	}
	if !exists {
		return UnknownBecause("this clone has no copy of the default branch of " + deletion.Remote), nil
	}
	return judgeEach(deletion.Branches, func(branch string) (Stake, error) {
		return repo.judgeRemoteBranch(ctx, remoteReference(deletion.Remote, branch), defaultReference, deleted)
	})
}

func (repo repository) judgeRemoteBranch(ctx context.Context, reference, defaultReference string, deleted []string) (Stake, error) {
	name := shortName(reference)
	if reference == defaultReference {
		return yes("%s is the default branch", name), nil
	}
	tip, exists, err := repo.commitOf(ctx, reference)
	if err != nil {
		return Stake{}, err
	}
	if !exists {
		return UnknownBecause("this clone has no copy of " + name), nil
	}
	merged, err := repo.isAncestor(ctx, tip, defaultReference)
	if err != nil {
		return Stake{}, err
	}
	if merged {
		return no("%s is contained in %s", name, shortName(defaultReference)), nil
	}
	missing, err := repo.git(ctx, "rev-list", tip, "--not", defaultReference)
	if err != nil {
		return Stake{}, err
	}
	stake, err := repo.judgeCommitsAgainst(ctx, name, tip, lines(missing), []string{defaultReference})
	if err != nil || stake.AtStake != Yes {
		return stake, err
	}
	holder, err := repo.referenceHolding(ctx, tip, nil, append([]string{reference}, deleted...))
	if holder != "" {
		stake.GitSaid += ", though " + holder + " still holds it"
	}
	return stake, err
}

// judgeCommitsAgainst decides about commits that no reference left standing
// contains: nothing is lost when a default branch has the same changes under
// other commits, after a rebase, a cherry-pick or a squash.
func (repo repository) judgeCommitsAgainst(ctx context.Context, name, tip string, alone, defaults []string) (Stake, error) {
	for _, defaultReference := range defaults {
		copied, how, err := repo.changesAreOn(ctx, tip, alone, defaultReference)
		if err != nil {
			return Stake{}, err
		}
		if copied {
			return no("%s has %d commits whose changes are on %s (%s)", name, len(alone), shortName(defaultReference), how), nil
		}
	}
	compared := "there is no default branch to look for copies on"
	if len(defaults) > 0 {
		compared = "no copy of them all on " + shortName(defaults[0])
	}
	short := make([]string, len(alone))
	for i, commit := range alone {
		short[i] = commit[:min(12, len(commit))]
	}
	return yes("%s has %s; %s", name, counted("commits not merged", short), compared), nil
}

func shortName(reference string) string {
	for _, prefix := range []string{"refs/heads/", "refs/remotes/", "refs/"} {
		if name, found := strings.CutPrefix(reference, prefix); found {
			return name
		}
	}
	return reference
}

// commitsNotOnAnotherReference lists the commits of tip that no branch, copy
// of a remote branch or tag holds, those in excluded aside.
func (repo repository) commitsNotOnAnotherReference(ctx context.Context, tip string, excluded []string) ([]string, error) {
	args := []string{"rev-list", tip, "--not"}
	// --exclude counts for the next --branches or --remotes only, and names
	// a reference without the prefix that option implies.
	for _, kind := range []struct{ prefix, option string }{{"refs/heads/", "--branches"}, {"refs/remotes/", "--remotes"}} {
		for _, reference := range excluded {
			if name, found := strings.CutPrefix(reference, kind.prefix); found {
				args = append(args, "--exclude="+name)
			}
		}
		args = append(args, kind.option)
	}
	output, err := repo.git(ctx, append(args, "--tags")...)
	return lines(output), err
}

// referenceHolding names one branch or tag that contains a commit, one of
// preferred when it does; "" when none outside excluded does.
func (repo repository) referenceHolding(ctx context.Context, commit string, preferred, excluded []string) (string, error) {
	output, err := repo.git(ctx, "for-each-ref", "--contains", commit, "--format=%(refname)", "refs/heads", "refs/remotes", "refs/tags")
	if err != nil {
		return "", err
	}
	holders := without(lines(output), excluded)
	for _, reference := range preferred {
		if slices.Contains(holders, reference) {
			return shortName(reference), nil
		}
	}
	if len(holders) == 0 {
		return "", nil
	}
	return shortName(holders[0]), nil
}

// defaultBranchReferences returns the remote's copy of the default branch and
// the local one, those that exist and are not in excluded. Work can be merged
// into either before the other catches up.
func (repo repository) defaultBranchReferences(ctx context.Context, remote string, excluded []string) ([]string, error) {
	name := gitactivity.DefaultBranchOf(ctx, repo.directory)
	if name == "" {
		return nil, nil
	}
	var references []string
	for _, reference := range without([]string{remoteReference(remote, name), "refs/heads/" + name}, excluded) {
		_, exists, err := repo.commitOf(ctx, reference)
		if err != nil {
			return nil, err
		}
		if exists {
			references = append(references, reference)
		}
	}
	return references, nil
}

// changesAreOn reports whether the changes of the commits, or of the whole
// branch taken as one, are on a branch under other commits, and how git
// showed it.
func (repo repository) changesAreOn(ctx context.Context, tip string, alone []string, branch string) (bool, string, error) {
	cherry, err := repo.git(ctx, "cherry", branch, tip)
	if err != nil {
		return false, "", err
	}
	uncopied := false
	for _, line := range lines(cherry) {
		commit, isMissing := strings.CutPrefix(line, "+ ")
		uncopied = uncopied || (isMissing && slices.Contains(alone, commit))
	}
	if !uncopied {
		return true, "git cherry", nil
	}
	squashed, err := repo.isSquashedOnto(ctx, tip, branch)
	return squashed, "one commit has the whole change", err
}

// isSquashedOnto reports whether one commit on branch since tip forked off
// makes the whole change tip makes, looking only at the files tip changes.
func (repo repository) isSquashedOnto(ctx context.Context, tip, branch string) (bool, error) {
	output, err := repo.git(ctx, "merge-base", branch, tip)
	if exit, exited := errors.AsType[*exec.ExitError](err); exited && exit.ExitCode() == 1 {
		return false, nil // the two share no commit
	}
	if err != nil {
		return false, err
	}
	base := strings.TrimSpace(output)
	names, err := repo.git(ctx, "diff-tree", "-r", "--name-only", "--no-renames", "-z", base, tip)
	if err != nil || names == "" {
		// The branch's commits cancel out: it changes nothing.
		return err == nil, err
	}
	paths := records(names)
	for i, path := range paths {
		paths[i] = ":(top,literal)" + path
	}
	since, err := repo.git(ctx, afterPaths([]string{"rev-list", "--no-merges", branch, "^" + base}, paths)...)
	if err != nil || since == "" {
		return false, err
	}
	whole, err := repo.patchIDs(ctx, "", afterPaths([]string{base, tip}, paths)...)
	if err != nil {
		return false, err
	}
	each, err := repo.patchIDs(ctx, since, afterPaths([]string{"--stdin"}, paths)...)
	if err != nil {
		return false, err
	}
	return len(whole) == 1 && slices.Contains(each, whole[0]), nil
}

// patchIDs returns the patch id of each diff that git diff-tree prints, which
// is the same for the same change at another place in the file.
func (repo repository) patchIDs(ctx context.Context, input string, args ...string) ([]string, error) {
	diff := repo.command(ctx, append([]string{"diff-tree", "-r", "-p", "--no-ext-diff", "--no-textconv", "--no-renames"}, args...))
	identify := repo.command(ctx, []string{"patch-id", "--stable"})
	patches, err := diff.StdoutPipe()
	if err != nil {
		return nil, err
	}
	var diffErrors, identifyErrors, identified strings.Builder
	diff.Stdin, diff.Stderr = strings.NewReader(input), &diffErrors
	identify.Stdin, identify.Stdout, identify.Stderr = patches, &identified, &identifyErrors
	if err := diff.Start(); err != nil {
		return nil, gitError("diff-tree", err, "")
	}
	identifyErr := identify.Run()
	if err := diff.Wait(); err != nil {
		return nil, gitError("diff-tree", err, diffErrors.String())
	}
	if identifyErr != nil {
		return nil, gitError("patch-id", identifyErr, identifyErrors.String())
	}
	var ids []string
	for _, line := range lines(identified.String()) {
		id, _, _ := strings.Cut(line, " ")
		ids = append(ids, id)
	}
	return ids, nil
}

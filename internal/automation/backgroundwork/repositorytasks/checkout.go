package repositorytasks

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/executor"
)

type checkout struct {
	path   string
	remote string
}

func (tree checkout) git(ctx context.Context, args ...string) (string, error) {
	output, err := executor.RunProgramInItsOwnProcessGroup(ctx, "git", append([]string{"-C", tree.path}, args...), []string{"GIT_TERMINAL_PROMPT=0"})
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(output))
	}
	return strings.TrimSuffix(output, "\n"), nil
}

func (tree checkout) checkClone(ctx context.Context) error {
	directory, err := os.Lstat(filepath.Join(tree.path, ".git"))
	if err != nil {
		return err
	}
	if !directory.IsDir() {
		return errors.New("expected the main clone, refusing a linked worktree")
	}
	origin, err := tree.git(ctx, "remote", "get-url", "origin")
	if err != nil {
		return err
	}
	if origin != tree.remote {
		return errors.New("origin differs from the remote registered for this repository")
	}
	return nil
}

// Ask origin each time. A local origin/HEAD can still point at the previous
// default branch after a rename.
func (tree checkout) defaultBranch(ctx context.Context) (string, error) {
	refs, err := tree.git(ctx, "ls-remote", "--symref", "origin", "HEAD")
	if err != nil {
		return "", err
	}
	for line := range strings.SplitSeq(refs, "\n") {
		if ref, ok := strings.CutPrefix(line, "ref: refs/heads/"); ok {
			if branch, ok := strings.CutSuffix(ref, "\tHEAD"); ok && branch != "" {
				return branch, nil
			}
		}
	}
	return "", errors.New("origin did not name its default branch")
}

func (tree checkout) cleanHead(ctx context.Context, branch string) (string, error) {
	current, err := tree.git(ctx, "symbolic-ref", "HEAD")
	if err != nil {
		return "", err
	}
	if current != "refs/heads/"+branch {
		return "", fmt.Errorf("on %s, expected the default branch %s", current, branch)
	}
	changes, err := tree.git(ctx, "status", "--porcelain", "--untracked-files=normal", "--ignore-submodules=none")
	if err != nil {
		return "", err
	}
	if changes != "" {
		return "", errors.New("the checkout has local changes or untracked files")
	}
	return tree.git(ctx, "rev-parse", "--verify", "HEAD")
}

func (tree checkout) fastForward(ctx context.Context) (branch, revision string, err error) {
	if err := tree.checkClone(ctx); err != nil {
		return "", "", err
	}
	branch, err = tree.defaultBranch(ctx)
	if err != nil {
		return "", "", err
	}
	tracking := "refs/remotes/origin/" + branch
	if _, err := tree.git(ctx, "fetch", "--quiet", "--no-tags", "origin", "refs/heads/"+branch+":"+tracking); err != nil {
		return "", "", err
	}
	revision, err = tree.git(ctx, "rev-parse", "--verify", tracking+"^{commit}")
	if err != nil {
		return "", "", err
	}
	entry, err := tree.git(ctx, "ls-tree", revision, "--", "deploy.sh")
	if err != nil {
		return "", "", err
	}
	if !strings.HasPrefix(entry, "100755 blob ") {
		return "", "", errors.New("the fetched commit has no executable deploy.sh")
	}
	head, err := tree.cleanHead(ctx, branch)
	if err != nil {
		return "", "", err
	}
	if head != revision {
		// --ff-only alone succeeds when the local branch is ahead.
		if _, err := tree.git(ctx, "merge-base", "--is-ancestor", head, revision); err != nil {
			return "", "", fmt.Errorf("cannot fast-forward to origin/%s, check for local commits: %w", branch, err)
		}
		if _, err := tree.git(ctx, "merge", "--ff-only", "--no-autostash", "--no-overwrite-ignore", revision); err != nil {
			return "", "", err
		}
	}
	return branch, revision, nil
}

func (tree checkout) checkDeploy(ctx context.Context, branch, revision string) error {
	if err := tree.checkClone(ctx); err != nil {
		return err
	}
	head, err := tree.cleanHead(ctx, branch)
	if err != nil {
		return err
	}
	if head != revision {
		return fmt.Errorf("checkout moved to %s before deployment", head)
	}
	return checkDeployScript(tree.path)
}

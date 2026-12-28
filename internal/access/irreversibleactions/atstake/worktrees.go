package atstake

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/kayushkin/llm-bridge-server/internal/access/irreversibleactions"
)

// worktree is one entry of git worktree list.
type worktree struct {
	path   string
	commit string
	// detached: no branch holds the commits made in it.
	detached bool
	// locked is set by git worktree lock, with the reason given.
	locked     bool
	lockReason string
	// folderGone is what git calls prunable.
	folderGone bool
}

func (repo repository) worktrees(ctx context.Context) ([]worktree, error) {
	output, err := repo.git(ctx, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return nil, err
	}
	var found []worktree
	for _, record := range records(output) {
		name, value, _ := strings.Cut(record, " ")
		if name == "worktree" {
			found = append(found, worktree{path: value})
			continue
		}
		current := &found[len(found)-1]
		switch name {
		case "HEAD":
			current.commit = value
		case "detached":
			current.detached = true
		case "locked":
			current.locked, current.lockReason = true, value
		case "prunable":
			current.folderGone = true
		}
	}
	return found, nil
}

// worktreeNamed finds the worktree a command names as git does: by its path,
// or by the end of its path when only one worktree ends so.
func (repo repository) worktreeNamed(ctx context.Context, name string) (worktree, bool, error) {
	all, err := repo.worktrees(ctx)
	if err != nil {
		return worktree{}, false, err
	}
	path := name
	if !filepath.IsAbs(path) {
		path = filepath.Join(repo.directory, path)
	}
	path = filepath.Clean(path)
	// git lists paths with their symbolic links followed. A path that cannot
	// be followed is not on disk, and is compared as written.
	if followed, err := filepath.EvalSymlinks(path); err == nil {
		path = followed
	}
	var endingSo []worktree
	for _, each := range all {
		if each.path == path {
			return each, true, nil
		}
		if strings.HasSuffix(each.path, "/"+strings.TrimSuffix(name, "/")) {
			endingSo = append(endingSo, each)
		}
	}
	if len(endingSo) == 1 {
		return endingSo[0], true, nil
	}
	return worktree{}, false, nil
}

func judgeWorktreeRemoval(ctx context.Context, repo repository, removal irreversibleactions.WorktreeRemoval, deleted []string) (Stake, error) {
	tree, found, err := repo.worktreeNamed(ctx, removal.Worktree)
	if err != nil {
		return Stake{}, err
	}
	switch {
	case !found:
		return no("the repo has no such worktree"), nil
	case tree.locked:
		// Someone asked git to keep it: Claude Code locks the worktree of a
		// subagent while it works, clean or not. One --force is refused.
		return yes("the worktree is locked (%s)", tree.lockReason), nil
	case tree.folderGone:
		return no("the worktree's folder is already gone"), nil
	}
	files, err := repository{tree.path}.status(ctx, nil)
	if err != nil {
		return Stake{}, err
	}
	if len(files) > 0 {
		paths := make([]string, len(files))
		for i, file := range files {
			paths[i] = file.path
		}
		return yes("%s", counted("changed or untracked files", paths)), nil
	}
	if !tree.detached {
		return no("clean, not locked, and its branch stays"), nil
	}
	// The worktree's own reflog goes with it, so commits on no branch would
	// have nothing left that names them.
	alone, err := repo.commitsNotOnAnotherReference(ctx, tree.commit, deleted)
	if err != nil {
		return Stake{}, err
	}
	if len(alone) == 0 {
		return no("clean, not locked, and its commits are on a branch or tag"), nil
	}
	defaults, err := repo.defaultBranchReferences(ctx, "origin", deleted)
	if err != nil {
		return Stake{}, err
	}
	return repo.judgeCommitsAgainst(ctx, "its detached HEAD", tree.commit, alone, defaults)
}

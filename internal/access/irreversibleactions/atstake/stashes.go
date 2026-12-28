package atstake

import (
	"context"
	"regexp"
	"strconv"
	"strings"

	"github.com/kayushkin/llm-bridge-server/internal/access/irreversibleactions"
)

// stashByNumber matches the two forms git numbers a stash in: 1 and stash@{1}.
var stashByNumber = regexp.MustCompile(`^(?:(?:refs/)?stash@\{)?(\d+)\}?$`)

func judgeStashDrop(ctx context.Context, repo repository, drop irreversibleactions.StashDrop) (Stake, error) {
	output, err := repo.git(ctx, "stash", "list", "--format=%H")
	if err != nil {
		return Stake{}, err
	}
	stashes := lines(output)
	if !drop.All {
		named := stashByNumber.FindStringSubmatch(drop.Stash)
		if named == nil {
			return UnknownBecause("it does not name its stash by number"), nil
		}
		number, err := strconv.Atoi(named[1])
		if err != nil {
			return Stake{}, err
		}
		if number >= len(stashes) {
			return no("there is no such stash"), nil
		}
		stashes = stashes[number : number+1]
	}
	if len(stashes) == 0 {
		return no("there are no stashes"), nil
	}
	root, err := repo.git(ctx, "rev-parse", "--show-toplevel")
	if err != nil {
		return Stake{}, err
	}
	// A patch names its files from the top of the tree.
	top := repository{strings.TrimSuffix(root, "\n")}
	return judgeEach(stashes, func(stash string) (Stake, error) { return top.judgeStash(ctx, stash) })
}

// judgeStash looks for a stash's changes in the working tree and in commits.
func (repo repository) judgeStash(ctx context.Context, stash string) (Stake, error) {
	name := "stash " + stash[:12]
	parents, err := repo.git(ctx, "rev-list", "--parents", "--max-count=1", stash)
	if err != nil {
		return Stake{}, err
	}
	// The stash commit's parents are the commit it was made on, the index,
	// and, with --include-untracked, a root commit of the untracked files.
	commits := strings.Fields(parents)
	base := commits[1]
	changes := [][]string{{base, stash}}
	if len(commits) > 3 {
		changes = append(changes, []string{"--root", commits[3]})
	}
	var files, elsewhere []string
	for _, change := range changes {
		changed, missing, err := repo.filesOfChangeNotKept(ctx, change, base)
		if err != nil {
			return Stake{}, err
		}
		files, elsewhere = append(files, changed...), append(elsewhere, missing...)
	}
	switch {
	case len(files) == 0:
		return no("%s changes no file", name), nil
	case len(elsewhere) > 0:
		return yes("%s: neither the working tree nor a commit has its %s", name, counted("changed files", elsewhere)), nil
	}
	return no("%s: the working tree or a commit has its %s", name, counted("changed files", files)), nil
}

// filesOfChangeNotKept lists the files a change touches, and those of them
// whose change is neither in the working tree nor in a commit made since base.
// change is the arguments that name it to git diff-tree.
func (repo repository) filesOfChangeNotKept(ctx context.Context, change []string, base string) (files, missing []string, err error) {
	names, err := repo.git(ctx, append([]string{"diff-tree", "--no-commit-id", "-r", "--name-only", "--no-renames", "-z"}, change...)...)
	if err != nil {
		return nil, nil, err
	}
	files = records(names)
	if len(files) == 0 {
		return nil, nil, nil
	}
	inTree, err := repo.workingTreeHas(ctx, change, nil)
	if err != nil || inTree {
		return files, nil, err
	}
	for _, file := range files {
		kept, err := repo.workingTreeHas(ctx, change, []string{file})
		if err != nil {
			return nil, nil, err
		}
		if !kept {
			kept, err = repo.commitSinceHas(ctx, base, change[1], file)
			if err != nil {
				return nil, nil, err
			}
		}
		if !kept {
			missing = append(missing, file)
		}
	}
	return files, missing, nil
}

// workingTreeHas asks whether a change could be undone in the working tree,
// which is so only when the tree has it, whatever else changed in the file.
func (repo repository) workingTreeHas(ctx context.Context, change, files []string) (bool, error) {
	show := append([]string{"diff-tree", "--no-commit-id", "-r", "-p", "--binary", "--full-index", "--no-ext-diff", "--no-textconv", "--no-renames"}, change...)
	for i, file := range files {
		files[i] = ":(top,literal)" + file
	}
	patch, err := repo.git(ctx, afterPaths(show, files)...)
	if err != nil {
		return false, err
	}
	return repo.succeeds(ctx, []byte(patch), "apply", "--check", "--reverse", "-")
}

// commitSinceHas asks whether a commit on a branch or tag, made since base,
// holds the file exactly as the stash does.
func (repo repository) commitSinceHas(ctx context.Context, base, stash, file string) (bool, error) {
	entry, err := repo.git(ctx, "ls-tree", "--full-tree", "--format=%(objectname)", stash, "--", ":(top,literal)"+file)
	if err != nil {
		return false, err
	}
	content := strings.TrimSpace(entry)
	if content == "" {
		// The stash deletes the file, and no content is lost with that.
		return true, nil
	}
	found, err := repo.git(ctx, "log", "--branches", "--remotes", "--tags", "--full-history", "--not", base,
		"--find-object="+content, "--no-ext-diff", "--no-textconv", "--max-count=1", "--format=%H", "--", ":(top,literal)"+file)
	return found != "", err
}

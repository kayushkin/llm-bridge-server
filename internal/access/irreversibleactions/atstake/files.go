package atstake

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/kayushkin/llm-bridge-server/internal/access/irreversibleactions"
)

// fileStatus is one line of git status: how the file differs from HEAD in
// the index (staged) and from the index on disk (unstaged), as git's letters.
type fileStatus struct {
	staged, unstaged byte
	path             string
}

func (file fileStatus) untracked() bool { return file.staged == '?' }

// status lists the changed and untracked files, ignored ones left out.
func (repo repository) status(ctx context.Context, paths []string) ([]fileStatus, error) {
	output, err := repo.git(ctx, afterPaths([]string{"status", "--porcelain=v1", "-z", "--untracked-files=normal", "--no-renames"}, paths)...)
	if err != nil {
		return nil, err
	}
	var files []fileStatus
	for _, record := range records(output) {
		files = append(files, fileStatus{staged: record[0], unstaged: record[1], path: record[3:]})
	}
	return files, nil
}

// holdsContent reports whether a status letter means content that exists
// nowhere else. A deleted file has none: putting it back loses nothing.
func holdsContent(letter byte) bool { return letter != ' ' && letter != 'D' }

// judgeTrackedFileOverwrite covers reset --hard, checkout and restore of
// files, switch --discard-changes and rm --force.
func judgeTrackedFileOverwrite(ctx context.Context, repo repository, overwrite irreversibleactions.TrackedFileOverwrite) (Stake, error) {
	files, err := repo.status(ctx, overwrite.Paths)
	if err != nil {
		return Stake{}, err
	}
	var changed, untracked []string
	for _, file := range files {
		switch {
		case file.untracked():
			untracked = append(untracked, file.path)
		case holdsContent(file.unstaged) || (overwrite.DiscardsStaged && holdsContent(file.staged)):
			changed = append(changed, file.path)
		}
	}
	if len(changed) > 0 {
		return yes("%s", counted("changed files", changed)), nil
	}
	if overwrite.Source != "" {
		overwritten, err := repo.untrackedFilesIn(ctx, overwrite.Source, overwrite.Paths)
		if err != nil {
			return Stake{}, err
		}
		if len(overwritten) > 0 {
			return yes("%s", counted("untracked files the commit would overwrite", overwritten)), nil
		}
	}
	if len(untracked) > 0 {
		return no("no changed files; it leaves alone %s", counted("untracked", untracked)), nil
	}
	return no("no changed files"), nil
}

// untrackedFilesIn lists the files on disk that a commit holds and the index
// does not. Taking files from the commit overwrites them without a word.
func (repo repository) untrackedFilesIn(ctx context.Context, commit string, paths []string) ([]string, error) {
	tree, err := repo.git(ctx, "rev-parse", "--verify", "--end-of-options", commit+"^{tree}")
	if err != nil {
		return nil, err
	}
	root, err := repo.git(ctx, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, err
	}
	output, err := repo.git(ctx, afterPaths([]string{"diff-index", "--cached", "--name-only", "--diff-filter=D", "-z", strings.TrimSpace(tree)}, paths)...)
	if err != nil {
		return nil, err
	}
	var present []string
	for _, path := range records(output) {
		_, err := os.Lstat(filepath.Join(strings.TrimSuffix(root, "\n"), path))
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			continue
		}
		if err != nil {
			return nil, err
		}
		present = append(present, path)
	}
	return present, nil
}

// judgeUntrackedFileDeletion covers git clean. It lists the files with
// ls-files, which cannot delete, rather than with a dry run of clean.
func judgeUntrackedFileDeletion(ctx context.Context, repo repository, deletion irreversibleactions.UntrackedFileDeletion) (Stake, error) {
	list := []string{"ls-files", "--others", "--exclude-standard", "--directory", "--no-empty-directory", "-z"}
	for _, pattern := range deletion.ExcludePatterns {
		list = append(list, "--exclude="+pattern)
	}
	// Named paths are cleaned whole; without any, clean goes into untracked
	// directories only with -d.
	wholeDirectories := deletion.UntrackedDirectories || len(deletion.Paths) > 0
	listed := func(options ...string) ([]string, error) {
		output, err := repo.git(ctx, afterPaths(append(append([]string{}, list...), options...), deletion.Paths)...)
		if err != nil {
			return nil, err
		}
		var files []string
		for _, path := range records(output) {
			if wholeDirectories || !strings.HasSuffix(path, "/") {
				files = append(files, path)
			}
		}
		return files, nil
	}
	if !deletion.IgnoredOnly {
		untracked, err := listed()
		if err != nil {
			return Stake{}, err
		}
		if len(untracked) > 0 {
			return yes("%s", counted("untracked", untracked)), nil
		}
	}
	if deletion.IgnoredToo || deletion.IgnoredOnly {
		ignored, err := listed("--ignored")
		if err != nil {
			return Stake{}, err
		}
		if len(ignored) > 0 {
			return no("only ignored files: %s", counted("ignored", ignored)), nil
		}
	}
	return no("no untracked files"), nil
}

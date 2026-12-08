// Package repositorycopies reads every git work tree directly under a
// machine's repositories folder: its origin remote, branch, head commit,
// upstream, commits ahead of and behind the upstream, uncommitted files and
// last commit time. A runner reports what it reads over its connection, and
// llm-bridge-server reads its own machine the same way, so a person can see
// where each machine's copy of a repository has drifted.
//
// It runs only read-only git commands, never fetches, and passes
// --no-optional-locks to git status, so it never takes the index lock an
// agent working in the same copy may need.
package repositorycopies

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/childprocessenv"
	"github.com/kayushkin/llm-bridge/msg"
)

// ReadInterval is how often a machine reads its copies again.
const ReadInterval = 10 * time.Minute

// gitCommandTimeout bounds one git command in one copy.
const gitCommandTimeout = 10 * time.Second

// noSuchRemoteExitStatus is how `git remote get-url` exits for a remote the
// copy does not have.
const noSuchRemoteExitStatus = 2

// Read lists folder and reads every git work tree directly inside it, one
// after another. A missing folder is a report with no copies; a folder that
// cannot be listed is a report with FolderReadError. A copy that cannot be
// read is kept, with its ReadError. When ctx ends partway, the report holds
// the copies read so far, and the caller should drop it.
func Read(ctx context.Context, folder string) msg.RepositoryCopiesReport {
	report := msg.RepositoryCopiesReport{RepositoriesFolder: folder, Copies: []msg.RepositoryCopy{}}
	entries, err := os.ReadDir(folder)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		report.FolderReadError = err.Error()
	}
	for _, entry := range entries {
		if ctx.Err() != nil {
			break
		}
		if !entry.IsDir() {
			continue
		}
		path := filepath.Join(folder, entry.Name())
		isWorkTree, err := isGitWorkTree(path)
		if err != nil {
			report.Copies = append(report.Copies, msg.RepositoryCopy{Path: path, ReadError: err.Error()})
			continue
		}
		if isWorkTree {
			report.Copies = append(report.Copies, readCopy(ctx, path))
		}
	}
	report.ReadAt = time.Now().UTC()
	return report
}

// isGitWorkTree says whether path holds a .git: a folder in a clone, a file
// in a linked worktree.
func isGitWorkTree(path string) (bool, error) {
	info, err := os.Lstat(filepath.Join(path, ".git"))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return info.IsDir() || info.Mode().IsRegular(), nil
}

// readCopy reads one work tree. The origin comes first, so a copy whose
// status fails still shows under its repository.
func readCopy(ctx context.Context, path string) msg.RepositoryCopy {
	repositoryCopy := msg.RepositoryCopy{Path: path}
	if err := readCopyInto(ctx, &repositoryCopy); err != nil {
		repositoryCopy.ReadError = err.Error()
	}
	return repositoryCopy
}

func readCopyInto(ctx context.Context, repositoryCopy *msg.RepositoryCopy) error {
	origin, err := originRemoteURL(ctx, repositoryCopy.Path)
	if err != nil {
		return err
	}
	repositoryCopy.OriginRemoteURL = origin
	status, err := runGit(ctx, repositoryCopy.Path, "--no-optional-locks", "status", "--porcelain=v2", "--branch", "--untracked-files=all")
	if err != nil {
		return err
	}
	if err := readStatus(status, repositoryCopy); err != nil {
		return err
	}
	if repositoryCopy.HeadCommit == "" {
		return nil
	}
	committed, err := runGit(ctx, repositoryCopy.Path, "show", "--no-patch", "--format=%cI", repositoryCopy.HeadCommit)
	if err != nil {
		return err
	}
	lastCommitAt, err := time.Parse(time.RFC3339, strings.TrimSpace(committed))
	if err != nil {
		return fmt.Errorf("read the time of commit %s: %w", repositoryCopy.HeadCommit, err)
	}
	lastCommitAt = lastCommitAt.UTC()
	repositoryCopy.LastCommitAt = &lastCommitAt
	return nil
}

// originRemoteURL is the origin remote's URL, or "" when the copy has none.
func originRemoteURL(ctx context.Context, workTree string) (string, error) {
	output, err := runGit(ctx, workTree, "remote", "get-url", "origin")
	var exitError *exec.ExitError
	if errors.As(err, &exitError) && exitError.ExitCode() == noSuchRemoteExitStatus {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(output), nil
}

// readStatus reads `git status --porcelain=v2 --branch`: the "# branch.*"
// headers name the head commit, branch, upstream and the counts against it,
// and every other line is one changed or untracked file.
func readStatus(status string, repositoryCopy *msg.RepositoryCopy) error {
	for line := range strings.SplitSeq(status, "\n") {
		header, isHeader := strings.CutPrefix(line, "# ")
		if !isHeader {
			if line != "" {
				repositoryCopy.UncommittedFileCount++
			}
			continue
		}
		if err := readStatusHeader(header, repositoryCopy); err != nil {
			return err
		}
	}
	return nil
}

func readStatusHeader(header string, repositoryCopy *msg.RepositoryCopy) error {
	key, value, _ := strings.Cut(header, " ")
	switch key {
	case "branch.oid":
		if value != "(initial)" {
			repositoryCopy.HeadCommit = value
		}
	case "branch.head":
		if value != "(detached)" {
			repositoryCopy.Branch = value
		}
	case "branch.upstream":
		repositoryCopy.UpstreamRef = value
	case "branch.ab":
		var ahead, behind int
		if _, err := fmt.Sscanf(value, "+%d -%d", &ahead, &behind); err != nil {
			return fmt.Errorf("read git status's commits ahead and behind %q: %w", value, err)
		}
		repositoryCopy.CommitsAheadOfUpstream = &ahead
		repositoryCopy.CommitsBehindUpstream = &behind
	}
	return nil
}

// runGit runs one git command in workTree and returns what it printed. A
// failure carries git's exit error and what it said on standard error.
func runGit(ctx context.Context, workTree string, arguments ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, gitCommandTimeout)
	defer cancel()
	command := exec.CommandContext(ctx, "git", append([]string{"-C", workTree}, arguments...)...)
	command.Env = childprocessenv.EnvironmentWithoutServerSecrets()
	var output, errorOutput bytes.Buffer
	command.Stdout = &output
	command.Stderr = &errorOutput
	err := command.Run()
	if err == nil {
		return output.String(), nil
	}
	if ctx.Err() != nil {
		return "", fmt.Errorf("git %s did not finish within %s", strings.Join(arguments, " "), gitCommandTimeout)
	}
	return "", fmt.Errorf("git %s: %w: %s", strings.Join(arguments, " "), err, strings.TrimSpace(errorOutput.String()))
}

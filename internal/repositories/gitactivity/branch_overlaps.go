package gitactivity

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/childprocessenv"
)

// UnmergedBranch is a local branch the default branch does not contain, with
// what merging it would touch.
type UnmergedBranch struct {
	// Ref is the full name ("refs/heads/fix-login").
	Ref         string `json:"ref"`
	Name        string `json:"name"`
	HeadSHA     string `json:"head_sha"`
	CommittedAt int64  `json:"committed_at"`
	// UnrelatedToDefaultBranch says the branch shares no commit with the
	// default branch, so there is no merge base to measure it from. Such a
	// branch has no changed files here and is left out of the overlaps.
	UnrelatedToDefaultBranch bool `json:"unrelated_to_default_branch"`
	// MergeBaseSHA is the commit the branch left the default branch at.
	MergeBaseSHA string `json:"merge_base_sha"`
	// CommitsAheadOfDefaultBranch counts the branch's commits the default
	// branch lacks; CommitsBehindDefaultBranch the reverse.
	CommitsAheadOfDefaultBranch int `json:"commits_ahead_of_default_branch"`
	CommitsBehindDefaultBranch  int `json:"commits_behind_default_branch"`
	// WorktreePath is the worktree that has the branch checked out, or "".
	WorktreePath string          `json:"worktree_path"`
	Sessions     []BranchSession `json:"sessions"`
	// ChangedFiles are the paths that differ between the merge base and the
	// head, a rename counted as both its old and its new path. At most
	// maximum_files_listed are listed; ChangedFileCount counts them all.
	ChangedFiles          []string `json:"changed_files"`
	ChangedFileCount      int      `json:"changed_file_count"`
	ChangedFilesTruncated bool     `json:"changed_files_truncated"`
	// ConflictsWithDefaultBranch says merging the head into the default
	// branch's head as it stands now would stop on conflicts.
	ConflictsWithDefaultBranch        bool     `json:"conflicts_with_default_branch"`
	FilesConflictingWithDefaultBranch []string `json:"files_conflicting_with_default_branch"`
}

// BranchOverlap is two unmerged branches that change at least one file in
// common.
type BranchOverlap struct {
	FirstBranch  string `json:"first_branch"`
	SecondBranch string `json:"second_branch"`
	// SharedFiles are the paths both branches change. At most
	// maximum_files_listed are listed; SharedFileCount counts them all.
	SharedFiles          []string `json:"shared_files"`
	SharedFileCount      int      `json:"shared_file_count"`
	SharedFilesTruncated bool     `json:"shared_files_truncated"`
	// Conflicts says merging the two heads with each other would stop on
	// conflicts, in ConflictingFiles. ConflictingFiles can name a file
	// outside SharedFiles: git merges the heads from their own common
	// ancestor, which is older than the merge base of the branch that left
	// the default branch later, so the default branch's changes in between
	// take part.
	Conflicts        bool     `json:"conflicts"`
	ConflictingFiles []string `json:"conflicting_files"`
}

// BranchOverlapReport is one repo's unmerged local branches and which of them
// will collide.
type BranchOverlapReport struct {
	Repo                 Repo   `json:"repo"`
	DefaultBranch        string `json:"default_branch"`
	DefaultBranchHeadSHA string `json:"default_branch_head_sha"`
	// UnmergedBranchCount counts every unmerged local branch, considered or
	// not.
	UnmergedBranchCount int `json:"unmerged_branch_count"`
	// Branches are the branches considered, the newest head first.
	Branches []UnmergedBranch `json:"branches"`
	// Overlaps are the pairs that change a file in common: pairs that
	// conflict first, then the pairs sharing the most files.
	Overlaps []BranchOverlap `json:"overlaps"`
	// Truncated says a bound cut something: branches left out, or a file
	// list cut short. The fields below say which.
	Truncated bool `json:"truncated"`
	// BranchesNotConsidered names the unmerged branches left out because
	// there were more than MaximumBranches; they are the oldest.
	BranchesNotConsidered []string `json:"branches_not_considered"`
	MaximumBranches       int      `json:"maximum_branches"`
	MaximumFilesListed    int      `json:"maximum_files_listed"`
}

// ErrNoDefaultBranch is returned for a repo with no default branch to measure
// its branches against.
var ErrNoDefaultBranch = errors.New("the repo has no default branch")

// minimumGitMajor and minimumGitMinor are the first git with
// `merge-tree --write-tree`, which merges two commits without a worktree.
const (
	minimumGitMajor = 2
	minimumGitMinor = 38
)

var gitVersionPattern = regexp.MustCompile(`^git version (\d+)\.(\d+)`)

// requireGitThatMergesWithoutAWorktree fails when the installed git is too
// old for `merge-tree --write-tree`. There is no other way to ask whether two
// commits merge cleanly that leaves every worktree alone.
func requireGitThatMergesWithoutAWorktree(ctx context.Context) error {
	command := exec.CommandContext(ctx, "git", "version")
	command.Env = childprocessenv.EnvironmentWithoutServerSecrets()
	output, err := command.Output()
	if err != nil {
		return fmt.Errorf("git version: %w", err)
	}
	return checkGitVersion(strings.TrimSpace(string(output)))
}

func checkGitVersion(versionLine string) error {
	match := gitVersionPattern.FindStringSubmatch(versionLine)
	if match == nil {
		return fmt.Errorf("git version answered %q, which names no version", versionLine)
	}
	major, _ := strconv.Atoi(match[1])
	minor, _ := strconv.Atoi(match[2])
	if major < minimumGitMajor || (major == minimumGitMajor && minor < minimumGitMinor) {
		return fmt.Errorf("the installed git is %d.%d, and branch overlaps need `git merge-tree --write-tree`, which git has from %d.%d", major, minor, minimumGitMajor, minimumGitMinor)
	}
	return nil
}

// gitExit runs git and returns its output and exit code. err is set only when
// git could not be run at all; a caller reads the exit code itself, since git
// uses 1 to mean "no" for some commands and "failed" for others.
func gitExit(ctx context.Context, repositoryPath string, extraEnvironment []string, arguments ...string) (output string, standardError string, exitCode int, err error) {
	command := exec.CommandContext(ctx, "git", append([]string{"-C", repositoryPath}, arguments...)...)
	command.Env = append(childprocessenv.EnvironmentWithoutServerSecrets(), extraEnvironment...)
	var errorOutput strings.Builder
	command.Stderr = &errorOutput
	raw, runError := command.Output()
	if runError != nil {
		var exitError *exec.ExitError
		if errors.As(runError, &exitError) {
			return string(raw), strings.TrimSpace(errorOutput.String()), exitError.ExitCode(), nil
		}
		return "", "", -1, fmt.Errorf("git %s: %w", strings.Join(arguments, " "), runError)
	}
	return string(raw), "", 0, nil
}

func gitFailure(arguments []string, exitCode int, standardError string) error {
	return fmt.Errorf("git %s: exit status %d: %s", strings.Join(arguments, " "), exitCode, standardError)
}

// scratchObjectStore points git's object writes at a directory of its own
// while it still reads the repository's objects. `merge-tree --write-tree`
// writes the merged trees and blobs it works out; with this environment they
// land in the scratch directory, so the repository gains nothing.
type scratchObjectStore struct {
	directory   string
	environment []string
}

func newScratchObjectStore(ctx context.Context, repositoryPath string) (*scratchObjectStore, error) {
	objectDirectory, err := git(ctx, repositoryPath, "rev-parse", "--path-format=absolute", "--git-path", "objects")
	if err != nil {
		return nil, err
	}
	directory, err := os.MkdirTemp("", "git-activity-merge-objects-")
	if err != nil {
		return nil, err
	}
	return &scratchObjectStore{directory: directory, environment: []string{
		"GIT_OBJECT_DIRECTORY=" + directory,
		"GIT_ALTERNATE_OBJECT_DIRECTORIES=" + strings.TrimSpace(objectDirectory),
	}}, nil
}

func (scratch *scratchObjectStore) remove() error { return os.RemoveAll(scratch.directory) }

// mergeConflicts asks whether merging two commits stops on conflicts, and in
// which files. It writes nothing to the repository.
func mergeConflicts(ctx context.Context, repositoryPath string, scratch *scratchObjectStore, first, second string) (bool, []string, error) {
	arguments := []string{"merge-tree", "--write-tree", "--name-only", "--no-messages", "-z", first, second}
	output, standardError, exitCode, err := gitExit(ctx, repositoryPath, scratch.environment, arguments...)
	if err != nil {
		return false, nil, err
	}
	switch exitCode {
	case 0:
		return false, []string{}, nil
	case 1:
		// The merged tree's id, then each conflicted path, each ended by NUL.
		fields := strings.Split(strings.TrimRight(output, "\x00"), "\x00")
		if len(fields) < 2 {
			return false, nil, fmt.Errorf("git %s: reported conflicts and named no file: %q", strings.Join(arguments, " "), output)
		}
		files := uniqueSorted(fields[1:])
		return true, files, nil
	default:
		return false, nil, gitFailure(arguments, exitCode, standardError)
	}
}

func uniqueSorted(values []string) []string {
	seen := map[string]bool{}
	unique := []string{}
	for _, value := range values {
		if value != "" && !seen[value] {
			seen[value] = true
			unique = append(unique, value)
		}
	}
	sort.Strings(unique)
	return unique
}

// changedFilesBetween lists the paths that differ between two commits, with a
// rename shown as its old path and its new one.
func changedFilesBetween(ctx context.Context, repositoryPath, from, to string) ([]string, error) {
	output, err := git(ctx, repositoryPath, "diff", "--name-only", "--no-renames", "-z", from, to)
	if err != nil {
		return nil, err
	}
	return uniqueSorted(strings.Split(output, "\x00")), nil
}

// branchUnderMeasure is a branch with every file it changes, of which the
// wire type lists only some.
type branchUnderMeasure struct {
	branch       UnmergedBranch
	changedFiles []string
}

// BuildBranchOverlaps measures a repo's unmerged local branches against its
// default branch and against each other. It reads the repository and writes
// nothing to it: no ref, no object, no worktree file.
//
// Two branches are compared only when they change a file in common. A pair
// that would collide without one, such as one branch adding a file where the
// other adds a directory of the same name, is not found.
func BuildBranchOverlaps(ctx context.Context, store *Store, repo Repo, maximumBranches, maximumFilesListed int) (BranchOverlapReport, error) {
	report := BranchOverlapReport{Repo: repo, Branches: []UnmergedBranch{}, Overlaps: []BranchOverlap{},
		BranchesNotConsidered: []string{}, MaximumBranches: maximumBranches, MaximumFilesListed: maximumFilesListed}
	if maximumBranches < 1 || maximumFilesListed < 1 {
		return report, fmt.Errorf("the most branches considered (%d) and the most files listed (%d) must each be at least 1", maximumBranches, maximumFilesListed)
	}
	if err := requireGitThatMergesWithoutAWorktree(ctx); err != nil {
		return report, err
	}
	// DefaultBranchOf answers "" for a path git cannot read at all, so ask
	// first whether there is a repository there.
	if _, err := git(ctx, repo.Path, "rev-parse", "--git-dir"); err != nil {
		return report, err
	}
	report.DefaultBranch = DefaultBranchOf(ctx, repo.Path)
	if report.DefaultBranch == "" {
		return report, fmt.Errorf("%w: %s", ErrNoDefaultBranch, repo.Name)
	}
	defaultRef := "refs/heads/" + report.DefaultBranch
	headOutput, err := git(ctx, repo.Path, "rev-parse", "--verify", defaultRef+"^{commit}")
	if err != nil {
		return report, err
	}
	report.DefaultBranchHeadSHA = strings.TrimSpace(headOutput)

	allBranches, err := readBranches(ctx, store, repo, report.DefaultBranch)
	if err != nil {
		return report, err
	}
	unmerged := []Branch{}
	for _, branch := range allBranches {
		if !branch.IsRemote && !branch.MergedIntoDefault && branch.Ref != defaultRef {
			unmerged = append(unmerged, branch)
		}
	}
	sort.Slice(unmerged, func(left, right int) bool {
		if unmerged[left].CommittedAt != unmerged[right].CommittedAt {
			return unmerged[left].CommittedAt > unmerged[right].CommittedAt
		}
		return unmerged[left].Name < unmerged[right].Name
	})
	report.UnmergedBranchCount = len(unmerged)
	if len(unmerged) > maximumBranches {
		for _, branch := range unmerged[maximumBranches:] {
			report.BranchesNotConsidered = append(report.BranchesNotConsidered, branch.Name)
		}
		unmerged = unmerged[:maximumBranches]
		report.Truncated = true
	}
	if len(unmerged) == 0 {
		return report, nil
	}

	scratch, err := newScratchObjectStore(ctx, repo.Path)
	if err != nil {
		return report, err
	}
	defer func() {
		if err := scratch.remove(); err != nil {
			log.Printf("remove the scratch object directory %s: %v", scratch.directory, err)
		}
	}()

	measured := make([]branchUnderMeasure, len(unmerged))
	err = inParallel(len(unmerged), func(index int) error {
		entry, err := measureBranch(ctx, repo.Path, scratch, unmerged[index], report.DefaultBranchHeadSHA)
		measured[index] = entry
		return err
	})
	if err != nil {
		return report, err
	}

	type pair struct{ first, second int }
	var pairs []pair
	var shared [][]string
	for first := 0; first < len(measured); first++ {
		for second := first + 1; second < len(measured); second++ {
			common := intersectSorted(measured[first].changedFiles, measured[second].changedFiles)
			if len(common) > 0 {
				pairs = append(pairs, pair{first, second})
				shared = append(shared, common)
			}
		}
	}
	overlaps := make([]BranchOverlap, len(pairs))
	err = inParallel(len(pairs), func(index int) error {
		first, second := measured[pairs[index].first].branch, measured[pairs[index].second].branch
		if second.Name < first.Name {
			first, second = second, first
		}
		conflicts, files, err := mergeConflicts(ctx, repo.Path, scratch, first.HeadSHA, second.HeadSHA)
		if err != nil {
			return err
		}
		overlap := BranchOverlap{FirstBranch: first.Name, SecondBranch: second.Name, SharedFileCount: len(shared[index]),
			Conflicts: conflicts, ConflictingFiles: files}
		overlap.SharedFiles, overlap.SharedFilesTruncated = firstFiles(shared[index], maximumFilesListed)
		overlaps[index] = overlap
		return nil
	})
	if err != nil {
		return report, err
	}
	sort.SliceStable(overlaps, func(left, right int) bool {
		if overlaps[left].Conflicts != overlaps[right].Conflicts {
			return overlaps[left].Conflicts
		}
		if overlaps[left].SharedFileCount != overlaps[right].SharedFileCount {
			return overlaps[left].SharedFileCount > overlaps[right].SharedFileCount
		}
		if overlaps[left].FirstBranch != overlaps[right].FirstBranch {
			return overlaps[left].FirstBranch < overlaps[right].FirstBranch
		}
		return overlaps[left].SecondBranch < overlaps[right].SecondBranch
	})
	report.Overlaps = overlaps

	for _, entry := range measured {
		branch := entry.branch
		branch.ChangedFileCount = len(entry.changedFiles)
		branch.ChangedFiles, branch.ChangedFilesTruncated = firstFiles(entry.changedFiles, maximumFilesListed)
		if branch.ChangedFilesTruncated {
			report.Truncated = true
		}
		report.Branches = append(report.Branches, branch)
	}
	for _, overlap := range report.Overlaps {
		if overlap.SharedFilesTruncated {
			report.Truncated = true
		}
	}
	return report, nil
}

func measureBranch(ctx context.Context, repositoryPath string, scratch *scratchObjectStore, branch Branch, defaultBranchHeadSHA string) (branchUnderMeasure, error) {
	entry := branchUnderMeasure{changedFiles: []string{}, branch: UnmergedBranch{Ref: branch.Ref, Name: branch.Name, HeadSHA: branch.HeadSHA,
		CommittedAt: branch.CommittedAt, WorktreePath: branch.WorktreePath, Sessions: branch.Sessions,
		ChangedFiles: []string{}, FilesConflictingWithDefaultBranch: []string{}}}

	mergeBaseArguments := []string{"merge-base", defaultBranchHeadSHA, branch.HeadSHA}
	output, standardError, exitCode, err := gitExit(ctx, repositoryPath, nil, mergeBaseArguments...)
	if err != nil {
		return entry, err
	}
	switch exitCode {
	case 0:
		entry.branch.MergeBaseSHA = strings.TrimSpace(output)
	case 1:
		// git's way of saying the two share no commit.
		entry.branch.UnrelatedToDefaultBranch = true
		return entry, nil
	default:
		return entry, gitFailure(mergeBaseArguments, exitCode, standardError)
	}

	counts, err := git(ctx, repositoryPath, "rev-list", "--left-right", "--count", defaultBranchHeadSHA+"..."+branch.HeadSHA)
	if err != nil {
		return entry, err
	}
	fields := strings.Fields(counts)
	if len(fields) != 2 {
		return entry, fmt.Errorf("git rev-list --left-right --count for %s answered %q, not two counts", branch.Name, counts)
	}
	if entry.branch.CommitsBehindDefaultBranch, err = strconv.Atoi(fields[0]); err != nil {
		return entry, fmt.Errorf("git rev-list --left-right --count for %s: %w", branch.Name, err)
	}
	if entry.branch.CommitsAheadOfDefaultBranch, err = strconv.Atoi(fields[1]); err != nil {
		return entry, fmt.Errorf("git rev-list --left-right --count for %s: %w", branch.Name, err)
	}

	if entry.changedFiles, err = changedFilesBetween(ctx, repositoryPath, entry.branch.MergeBaseSHA, branch.HeadSHA); err != nil {
		return entry, err
	}
	// A branch the default branch has not moved past merges by fast-forward.
	if entry.branch.CommitsBehindDefaultBranch > 0 {
		conflicts, files, err := mergeConflicts(ctx, repositoryPath, scratch, defaultBranchHeadSHA, branch.HeadSHA)
		if err != nil {
			return entry, err
		}
		entry.branch.ConflictsWithDefaultBranch = conflicts
		entry.branch.FilesConflictingWithDefaultBranch = files
	}
	return entry, nil
}

// inParallel runs work for every index on a few goroutines and returns the
// first error, having let every started piece finish.
func inParallel(count int, work func(index int) error) error {
	workers := min(runtime.NumCPU(), 8)
	indexes := make(chan int)
	var group sync.WaitGroup
	var firstError error
	var lock sync.Mutex
	for worker := 0; worker < workers; worker++ {
		group.Add(1)
		go func() {
			defer group.Done()
			for index := range indexes {
				if err := work(index); err != nil {
					lock.Lock()
					if firstError == nil {
						firstError = err
					}
					lock.Unlock()
				}
			}
		}()
	}
	for index := 0; index < count; index++ {
		indexes <- index
	}
	close(indexes)
	group.Wait()
	return firstError
}

// intersectSorted returns the values two sorted lists have in common.
func intersectSorted(left, right []string) []string {
	common := []string{}
	for leftIndex, rightIndex := 0, 0; leftIndex < len(left) && rightIndex < len(right); {
		switch {
		case left[leftIndex] == right[rightIndex]:
			common = append(common, left[leftIndex])
			leftIndex++
			rightIndex++
		case left[leftIndex] < right[rightIndex]:
			leftIndex++
		default:
			rightIndex++
		}
	}
	return common
}

func firstFiles(files []string, maximum int) ([]string, bool) {
	if len(files) > maximum {
		return append([]string{}, files[:maximum]...), true
	}
	return append([]string{}, files...), false
}

// filesShownPerLineInText is how many paths one line of the text render
// names before it says how many more there are. The JSON answer lists them
// up to maximum_files_listed.
const filesShownPerLineInText = 12

// BranchOverlapsText renders a report for an agent to read: the branches,
// then the pairs that collide.
func BranchOverlapsText(report BranchOverlapReport, now time.Time) string {
	var text strings.Builder
	conflictingPairs := 0
	for _, overlap := range report.Overlaps {
		if overlap.Conflicts {
			conflictingPairs++
		}
	}
	fmt.Fprintf(&text, "Unmerged branches of %s (repo-store id %d, default branch %q at %s): %d.\n",
		report.Repo.Name, report.Repo.ID, report.DefaultBranch, shortSHA(report.DefaultBranchHeadSHA), report.UnmergedBranchCount)
	if report.UnmergedBranchCount == 0 {
		return text.String()
	}
	fmt.Fprintf(&text, "%s a file in common; %s when its two branches are merged with each other.\n",
		countOf(len(report.Overlaps), "pair changes", "pairs change"), countOf(conflictingPairs, "conflicts", "conflict"))
	if len(report.BranchesNotConsidered) > 0 {
		fmt.Fprintf(&text, "TRUNCATED: only the %d newest branches were measured. Left out: %s.\n", report.MaximumBranches, strings.Join(report.BranchesNotConsidered, ", "))
	}

	text.WriteString("\nBranches, newest first:\n")
	for _, branch := range report.Branches {
		fmt.Fprintf(&text, "  %s  %s  last commit %s", branch.Name, shortSHA(branch.HeadSHA), ageText(now, branch.CommittedAt))
		if branch.UnrelatedToDefaultBranch {
			fmt.Fprintf(&text, "  shares no history with %s, not measured\n", report.DefaultBranch)
		} else {
			fmt.Fprintf(&text, "  %d ahead, %d behind %s", branch.CommitsAheadOfDefaultBranch, branch.CommitsBehindDefaultBranch, report.DefaultBranch)
			if branch.ConflictsWithDefaultBranch {
				fmt.Fprintf(&text, "  CONFLICTS WITH %s in %s", report.DefaultBranch, strings.Join(branch.FilesConflictingWithDefaultBranch, ", "))
			} else {
				fmt.Fprintf(&text, "  merges clean into %s", report.DefaultBranch)
			}
			text.WriteString("\n")
		}
		if branch.WorktreePath != "" {
			fmt.Fprintf(&text, "    worktree %s\n", branch.WorktreePath)
		}
		if len(branch.Sessions) > 0 {
			var sessions []string
			for _, session := range branch.Sessions {
				sessions = append(sessions, session.SessionID)
			}
			fmt.Fprintf(&text, "    sessions: %s\n", strings.Join(sessions, ", "))
		}
		if !branch.UnrelatedToDefaultBranch {
			fmt.Fprintf(&text, "    changes %s: %s\n", countOf(branch.ChangedFileCount, "file", "files"), filesText(branch.ChangedFiles, branch.ChangedFileCount))
		}
	}

	if len(report.Overlaps) == 0 {
		text.WriteString("\nNo two of them change the same file.\n")
		return text.String()
	}
	text.WriteString("\nPairs that change the same files, conflicts first:\n")
	for _, overlap := range report.Overlaps {
		fmt.Fprintf(&text, "  %s + %s: ", overlap.FirstBranch, overlap.SecondBranch)
		if overlap.Conflicts {
			fmt.Fprintf(&text, "CONFLICT in %s; ", strings.Join(overlap.ConflictingFiles, ", "))
		} else {
			text.WriteString("merge clean; ")
		}
		fmt.Fprintf(&text, "%s: %s\n", countOf(overlap.SharedFileCount, "shared file", "shared files"), filesText(overlap.SharedFiles, overlap.SharedFileCount))
	}
	return text.String()
}

// countOf writes a count with the word for it, in the singular for one.
func countOf(count int, one, many string) string {
	if count == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", count, many)
}

// filesText names the first few of the listed files and says how many of the
// whole count it left unnamed.
func filesText(listed []string, count int) string {
	shown := listed
	if len(shown) > filesShownPerLineInText {
		shown = shown[:filesShownPerLineInText]
	}
	line := strings.Join(shown, ", ")
	if count > len(shown) {
		line += fmt.Sprintf(", and %d more", count-len(shown))
	}
	return line
}

func ageText(now time.Time, unixSeconds int64) string {
	age := now.Sub(time.Unix(unixSeconds, 0))
	switch {
	case age < time.Hour:
		return fmt.Sprintf("%dm ago", max(int(age.Minutes()), 0))
	case age < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(age.Hours()))
	default:
		return fmt.Sprintf("%dd ago", int(age.Hours()/24))
	}
}

func (handlers *Handlers) branchOverlaps(writer http.ResponseWriter, request *http.Request) {
	repoStoreID, err := strconv.ParseInt(request.PathValue("repo_store_id"), 10, 64)
	if err != nil || repoStoreID <= 0 {
		writeError(writer, http.StatusBadRequest, errors.New("repo_store_id must be repo-store's numeric id"))
		return
	}
	for name := range request.URL.Query() {
		if name != "format" {
			writeError(writer, http.StatusBadRequest, fmt.Errorf("unknown parameter %q", name))
			return
		}
	}
	format := request.URL.Query().Get("format")
	if format != "" && format != "text" && format != "json" {
		writeError(writer, http.StatusBadRequest, errors.New("format is json (the default) or text"))
		return
	}
	repo, err := handlers.RepoStore.Repo(request.Context(), repoStoreID)
	if err != nil {
		// repo-store runs in this process: a miss is 404, and anything else
		// is its database failing, 500.
		writeError(writer, statusOf(err), err)
		return
	}
	report, err := BuildBranchOverlaps(request.Context(), handlers.Store, repo, handlers.BranchOverlapsMaximumBranches, handlers.BranchOverlapsMaximumFilesListed)
	if errors.Is(err, ErrNoDefaultBranch) {
		writeError(writer, http.StatusConflict, err)
		return
	}
	if err != nil {
		writeError(writer, http.StatusInternalServerError, err)
		return
	}
	if format == "text" {
		writer.Header().Set("Content-Type", "text/plain; charset=utf-8")
		fmt.Fprint(writer, BranchOverlapsText(report, time.Now()))
		return
	}
	writeJSON(writer, http.StatusOK, report)
}

package gitactivity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// scratchRepository is a git repository made for one test, with a clock that
// moves a minute per commit so "newest first" has one answer.
type scratchRepository struct {
	t       *testing.T
	path    string
	home    string
	commits int
}

func newScratchRepository(t *testing.T) *scratchRepository {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	scratch := t.TempDir()
	repository := &scratchRepository{t: t, path: filepath.Join(scratch, "repo"), home: scratch}
	if err := os.MkdirAll(repository.path, 0o755); err != nil {
		t.Fatal(err)
	}
	repository.git("init", "-q", "-b", "main")
	return repository
}

func (repository *scratchRepository) git(arguments ...string) string {
	repository.t.Helper()
	command := exec.Command("git", arguments...)
	command.Dir = repository.path
	when := fmt.Sprintf("%d +0000", 1_700_000_000+60*repository.commits)
	command.Env = append(os.Environ(),
		"HOME="+repository.home, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=agent", "GIT_AUTHOR_EMAIL=agent@example.com",
		"GIT_COMMITTER_NAME=agent", "GIT_COMMITTER_EMAIL=agent@example.com",
		"GIT_AUTHOR_DATE="+when, "GIT_COMMITTER_DATE="+when)
	output, err := command.CombinedOutput()
	if err != nil {
		repository.t.Fatalf("git %s: %v\n%s", strings.Join(arguments, " "), err, output)
	}
	return strings.TrimSpace(string(output))
}

func (repository *scratchRepository) write(name, content string) {
	repository.t.Helper()
	if err := os.WriteFile(filepath.Join(repository.path, name), []byte(content), 0o644); err != nil {
		repository.t.Fatal(err)
	}
}

func (repository *scratchRepository) commit(message string) {
	repository.t.Helper()
	repository.commits++
	repository.git("add", "-A")
	repository.git("commit", "-q", "-m", message)
}

// branchFromMain makes a branch at main's current head with one commit that
// writes the given files, and returns to main.
func (repository *scratchRepository) branchFromMain(name string, files map[string]string) {
	repository.t.Helper()
	repository.git("checkout", "-q", "-b", name, "main")
	for file, content := range files {
		repository.write(file, content)
	}
	repository.commit(name)
	repository.git("checkout", "-q", "main")
}

func (repository *scratchRepository) objectFiles() []string {
	repository.t.Helper()
	var files []string
	err := filepath.WalkDir(filepath.Join(repository.path, ".git", "objects"), func(path string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			files = append(files, path)
		}
		return err
	})
	if err != nil {
		repository.t.Fatal(err)
	}
	slices.Sort(files)
	return files
}

const tenLines = "one\ntwo\nthree\nfour\nfive\nsix\nseven\neight\nnine\nten\n"

// collidingRepository has six unmerged branches from one commit of main and
// one with no shared history, and a main that has since moved:
//
//	first-conflicting, second-conflicting  rewrite the same line of conflict.txt
//	top-editor, bottom-editor              change far ends of shared.txt
//	clean                                  adds a file nobody else touches
//	against-default                        rewrites a line main then rewrote too
//	orphan                                 shares no commit with main
//	already-merged                         is merged into main
func collidingRepository(t *testing.T) *scratchRepository {
	repository := newScratchRepository(t)
	repository.write("conflict.txt", tenLines)
	repository.write("shared.txt", tenLines)
	repository.write("default.txt", tenLines)
	repository.commit("base")

	repository.branchFromMain("first-conflicting", map[string]string{"conflict.txt": strings.Replace(tenLines, "five", "FIRST", 1), "first only.txt": "x\n"})
	repository.branchFromMain("second-conflicting", map[string]string{"conflict.txt": strings.Replace(tenLines, "five", "SECOND", 1)})
	repository.branchFromMain("top-editor", map[string]string{"shared.txt": strings.Replace(tenLines, "one", "TOP", 1)})
	repository.branchFromMain("bottom-editor", map[string]string{"shared.txt": strings.Replace(tenLines, "ten", "BOTTOM", 1)})
	repository.branchFromMain("clean", map[string]string{"only-here.txt": "new\n"})
	repository.branchFromMain("against-default", map[string]string{"default.txt": strings.Replace(tenLines, "five", "BRANCH", 1)})
	repository.branchFromMain("already-merged", map[string]string{"merged.txt": "in\n"})
	repository.commits++
	repository.git("merge", "-q", "--no-ff", "-m", "merge already-merged", "already-merged")

	repository.write("default.txt", strings.Replace(tenLines, "five", "MAIN", 1))
	repository.commit("main rewrites the line against-default rewrote")

	repository.git("checkout", "-q", "--orphan", "orphan")
	repository.git("rm", "-rqf", ".")
	repository.write("elsewhere.txt", "z\n")
	repository.commit("orphan")
	repository.git("checkout", "-q", "main")
	return repository
}

func TestBranchOverlapsFindsThePairsThatCollideAndWritesNothingToTheRepository(t *testing.T) {
	repository := collidingRepository(t)
	worktreePath := filepath.Join(repository.home, "worktree-of-clean")
	repository.git("worktree", "add", "-q", worktreePath, "clean")
	store := newTestStore(t)
	gitDirectory := filepath.Join(repository.path, ".git")
	if err := store.InsertRefUpdates([]SpooledRefUpdate{{RecordedAtUnixNano: 100, SessionID: "br_one", Hook: HookReferenceTransaction, GitSubcommand: "commit",
		GitCommonDirectory: gitDirectory, WorktreePath: repository.path, Ref: "refs/heads/first-conflicting", OldSHA: "a", NewSHA: "b"}},
		map[string]int64{RepositoryPathOf(gitDirectory): 7}); err != nil {
		t.Fatal(err)
	}

	objectsBefore := repository.objectFiles()
	refsBefore := repository.git("for-each-ref")

	report, err := BuildBranchOverlaps(context.Background(), store, Repo{ID: 7, Name: "example", Path: repository.path}, 40, 200)
	if err != nil {
		t.Fatal(err)
	}

	if objectsAfter := repository.objectFiles(); !slices.Equal(objectsBefore, objectsAfter) {
		t.Errorf("the repository's object files changed: %d before, %d after", len(objectsBefore), len(objectsAfter))
	}
	if refsAfter := repository.git("for-each-ref"); refsAfter != refsBefore {
		t.Errorf("the repository's refs changed:\n%s\nbecame\n%s", refsBefore, refsAfter)
	}
	if status := repository.git("status", "--porcelain"); status != "" {
		t.Errorf("the main worktree is no longer clean: %q", status)
	}

	if report.DefaultBranch != "main" || report.DefaultBranchHeadSHA != repository.git("rev-parse", "main") {
		t.Errorf("default branch %q at %q", report.DefaultBranch, report.DefaultBranchHeadSHA)
	}
	if report.UnmergedBranchCount != 7 || report.Truncated || len(report.BranchesNotConsidered) != 0 {
		t.Errorf("unmerged=%d truncated=%v not considered=%v, want 7 with nothing cut", report.UnmergedBranchCount, report.Truncated, report.BranchesNotConsidered)
	}
	var names []string
	byName := map[string]UnmergedBranch{}
	for _, branch := range report.Branches {
		names = append(names, branch.Name)
		byName[branch.Name] = branch
	}
	wantNames := []string{"orphan", "against-default", "clean", "bottom-editor", "top-editor", "second-conflicting", "first-conflicting"}
	if !slices.Equal(names, wantNames) {
		t.Fatalf("branches, newest first = %v, want %v (already-merged and main left out)", names, wantNames)
	}

	first := byName["first-conflicting"]
	if !slices.Equal(first.ChangedFiles, []string{"conflict.txt", "first only.txt"}) || first.ChangedFileCount != 2 || first.ChangedFilesTruncated {
		t.Errorf("first-conflicting changes %v (count %d)", first.ChangedFiles, first.ChangedFileCount)
	}
	if first.CommitsAheadOfDefaultBranch != 1 || first.CommitsBehindDefaultBranch != 3 {
		t.Errorf("first-conflicting is %d ahead and %d behind, want 1 and 3", first.CommitsAheadOfDefaultBranch, first.CommitsBehindDefaultBranch)
	}
	if first.MergeBaseSHA != repository.git("merge-base", "main", "first-conflicting") || first.HeadSHA != repository.git("rev-parse", "first-conflicting") {
		t.Errorf("first-conflicting head %q, merge base %q", first.HeadSHA, first.MergeBaseSHA)
	}
	if len(first.Sessions) != 1 || first.Sessions[0].SessionID != "br_one" {
		t.Errorf("first-conflicting sessions = %+v, want br_one", first.Sessions)
	}
	if first.ConflictsWithDefaultBranch {
		t.Errorf("first-conflicting is said to conflict with main in %v", first.FilesConflictingWithDefaultBranch)
	}
	if byName["clean"].WorktreePath != worktreePath {
		t.Errorf("clean's worktree = %q, want %q", byName["clean"].WorktreePath, worktreePath)
	}
	against := byName["against-default"]
	if !against.ConflictsWithDefaultBranch || !slices.Equal(against.FilesConflictingWithDefaultBranch, []string{"default.txt"}) {
		t.Errorf("against-default: conflicts=%v in %v, want default.txt", against.ConflictsWithDefaultBranch, against.FilesConflictingWithDefaultBranch)
	}
	orphan := byName["orphan"]
	if !orphan.UnrelatedToDefaultBranch || orphan.MergeBaseSHA != "" || len(orphan.ChangedFiles) != 0 {
		t.Errorf("orphan = %+v, want it marked unrelated with no merge base and no files", orphan)
	}

	if len(report.Overlaps) != 2 {
		t.Fatalf("overlaps = %+v, want the conflicting pair and the sharing pair", report.Overlaps)
	}
	conflicting, sharing := report.Overlaps[0], report.Overlaps[1]
	if conflicting.FirstBranch != "first-conflicting" || conflicting.SecondBranch != "second-conflicting" || !conflicting.Conflicts ||
		!slices.Equal(conflicting.ConflictingFiles, []string{"conflict.txt"}) || !slices.Equal(conflicting.SharedFiles, []string{"conflict.txt"}) || conflicting.SharedFileCount != 1 {
		t.Errorf("first overlap = %+v, want the two conflicting branches colliding in conflict.txt", conflicting)
	}
	if sharing.FirstBranch != "bottom-editor" || sharing.SecondBranch != "top-editor" || sharing.Conflicts || len(sharing.ConflictingFiles) != 0 ||
		!slices.Equal(sharing.SharedFiles, []string{"shared.txt"}) {
		t.Errorf("second overlap = %+v, want the two editors of shared.txt merging clean", sharing)
	}

	text := BranchOverlapsText(report, time.Unix(1_700_000_000+3*24*3600, 0))
	for _, want := range []string{
		`Unmerged branches of example (repo-store id 7, default branch "main"`,
		"2 pairs change a file in common; 1 conflicts when its two branches are merged with each other.",
		"first-conflicting + second-conflicting: CONFLICT in conflict.txt; 1 shared file: conflict.txt",
		"bottom-editor + top-editor: merge clean; 1 shared file: shared.txt",
		"CONFLICTS WITH main in default.txt",
		"sessions: br_one",
		"worktree " + worktreePath,
		"shares no history with main, not measured",
		"changes 2 files: conflict.txt, first only.txt",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the text render lacks %q:\n%s", want, text)
		}
	}
}

func TestBranchOverlapsSaysWhatItsBoundsCutOff(t *testing.T) {
	repository := collidingRepository(t)
	store := newTestStore(t)

	report, err := BuildBranchOverlaps(context.Background(), store, Repo{ID: 7, Name: "example", Path: repository.path}, 3, 200)
	if err != nil {
		t.Fatal(err)
	}
	if !report.Truncated || report.UnmergedBranchCount != 7 || len(report.Branches) != 3 || report.MaximumBranches != 3 {
		t.Errorf("truncated=%v unmerged=%d measured=%d, want 3 of 7 and truncated", report.Truncated, report.UnmergedBranchCount, len(report.Branches))
	}
	if want := []string{"bottom-editor", "top-editor", "second-conflicting", "first-conflicting"}; !slices.Equal(report.BranchesNotConsidered, want) {
		t.Errorf("not considered = %v, want the four oldest, %v", report.BranchesNotConsidered, want)
	}
	if text := BranchOverlapsText(report, time.Now()); !strings.Contains(text, "TRUNCATED: only the 3 newest branches were measured. Left out: bottom-editor, top-editor, second-conflicting, first-conflicting.") {
		t.Errorf("the text render does not say what was left out:\n%s", text)
	}

	report, err = BuildBranchOverlaps(context.Background(), store, Repo{ID: 7, Name: "example", Path: repository.path}, 40, 1)
	if err != nil {
		t.Fatal(err)
	}
	if !report.Truncated || len(report.BranchesNotConsidered) != 0 {
		t.Errorf("truncated=%v not considered=%v, want truncated by a file list alone", report.Truncated, report.BranchesNotConsidered)
	}
	for _, branch := range report.Branches {
		if branch.Name != "first-conflicting" {
			if branch.ChangedFilesTruncated {
				t.Errorf("%s's one file is said to be cut short", branch.Name)
			}
			continue
		}
		if !branch.ChangedFilesTruncated || branch.ChangedFileCount != 2 || !slices.Equal(branch.ChangedFiles, []string{"conflict.txt"}) {
			t.Errorf("first-conflicting = %v of %d, truncated=%v; want one of two listed", branch.ChangedFiles, branch.ChangedFileCount, branch.ChangedFilesTruncated)
		}
	}
	// The conflict is still found from every file, listed or not.
	if len(report.Overlaps) != 2 || !report.Overlaps[0].Conflicts {
		t.Errorf("overlaps with one file listed = %+v", report.Overlaps)
	}
}

func TestBranchOverlapsOfARepoWithNothingUnmergedIsEmpty(t *testing.T) {
	repository := newScratchRepository(t)
	repository.write("a.txt", "a\n")
	repository.commit("base")
	report, err := BuildBranchOverlaps(context.Background(), newTestStore(t), Repo{ID: 3, Name: "quiet", Path: repository.path}, 40, 200)
	if err != nil {
		t.Fatal(err)
	}
	if report.UnmergedBranchCount != 0 || len(report.Branches) != 0 || len(report.Overlaps) != 0 || report.Truncated {
		t.Errorf("report = %+v, want nothing unmerged", report)
	}
	encoded, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	for _, list := range []string{`"branches":[]`, `"overlaps":[]`, `"branches_not_considered":[]`} {
		if !strings.Contains(string(encoded), list) {
			t.Errorf("an empty list is not written as %s: %s", list, encoded)
		}
	}
}

func TestBranchOverlapsRouteAnswersEachFailureWithItsOwnStatus(t *testing.T) {
	colliding := collidingRepository(t)
	noDefaultBranch := newScratchRepository(t)
	noDefaultBranch.git("checkout", "-q", "-b", "trunk")
	noDefaultBranch.write("a.txt", "a\n")
	noDefaultBranch.commit("base")
	notARepository := t.TempDir()

	directory := failingRepoDirectory{fakeRepoDirectory: fakeRepoDirectory{repos: []Repo{
		{ID: 7, Name: "example", Path: colliding.path},
		{ID: 8, Name: "trunk-only", Path: noDefaultBranch.path},
		{ID: 9, Name: "not-a-repository", Path: notARepository},
	}}, failingID: 500}
	mux := http.NewServeMux()
	RegisterHandlers(mux, &Handlers{Store: newTestStore(t), RepoStore: directory,
		BranchOverlapsMaximumBranches: 40, BranchOverlapsMaximumFilesListed: 200})
	get := func(path string) *httptest.ResponseRecorder {
		recorder := httptest.NewRecorder()
		mux.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, path, nil))
		return recorder
	}

	answer := get("/repos/7/branch-overlaps")
	var report BranchOverlapReport
	if answer.Code != http.StatusOK || json.Unmarshal(answer.Body.Bytes(), &report) != nil || len(report.Overlaps) != 2 || report.Repo.Name != "example" {
		t.Fatalf("GET /repos/7/branch-overlaps = %d: %s", answer.Code, answer.Body)
	}
	answer = get("/repos/7/branch-overlaps?format=text")
	if answer.Code != http.StatusOK || !strings.HasPrefix(answer.Header().Get("Content-Type"), "text/plain") || !strings.Contains(answer.Body.String(), "CONFLICT in conflict.txt") {
		t.Errorf("?format=text = %d %q: %s", answer.Code, answer.Header().Get("Content-Type"), answer.Body)
	}

	for path, want := range map[string]int{
		"/repos/404/branch-overlaps":          http.StatusNotFound,
		"/repos/500/branch-overlaps":          http.StatusInternalServerError,
		"/repos/8/branch-overlaps":            http.StatusConflict,
		"/repos/9/branch-overlaps":            http.StatusInternalServerError,
		"/repos/zero/branch-overlaps":         http.StatusBadRequest,
		"/repos/7/branch-overlaps?limit=3":    http.StatusBadRequest,
		"/repos/7/branch-overlaps?format=csv": http.StatusBadRequest,
	} {
		if answer := get(path); answer.Code != want {
			t.Errorf("GET %s = %d, want %d: %s", path, answer.Code, want, answer.Body)
		}
	}
	// A git failure names the command that failed.
	if body := get("/repos/9/branch-overlaps").Body.String(); !strings.Contains(body, "git rev-parse") {
		t.Errorf("the answer for a path that is no repository does not name the git command: %s", body)
	}
}

func TestAMergeCheckThatGitCannotRunIsAnErrorNamingTheCommand(t *testing.T) {
	repository := collidingRepository(t)
	scratch, err := newScratchObjectStore(context.Background(), repository.path)
	if err != nil {
		t.Fatal(err)
	}
	defer scratch.remove()
	_, _, err = mergeConflicts(context.Background(), repository.path, scratch, "main", "no-such-branch")
	if err == nil || !strings.Contains(err.Error(), "git merge-tree --write-tree") {
		t.Fatalf("merging with a branch that does not exist = %v, want an error naming git merge-tree", err)
	}
}

func TestAGitTooOldToMergeWithoutAWorktreeIsRefused(t *testing.T) {
	if err := checkGitVersion("git version 2.43.0"); err != nil {
		t.Errorf("git 2.43.0 refused: %v", err)
	}
	if err := checkGitVersion("git version 2.38.0.windows.1"); err != nil {
		t.Errorf("git 2.38.0 refused: %v", err)
	}
	for _, old := range []string{"git version 2.34.1", "git version 1.9.5"} {
		if err := checkGitVersion(old); err == nil || !strings.Contains(err.Error(), "merge-tree --write-tree") {
			t.Errorf("%q = %v, want a refusal naming merge-tree --write-tree", old, err)
		}
	}
	if err := checkGitVersion("something else"); err == nil {
		t.Error("an answer naming no version was accepted")
	}
}

// failingRepoDirectory is repo-store whose database fails for one id, as the
// module in this process does when Postgres does.
type failingRepoDirectory struct {
	fakeRepoDirectory
	failingID int64
}

func (directory failingRepoDirectory) Repo(ctx context.Context, id int64) (Repo, error) {
	if id == directory.failingID {
		return Repo{}, errors.New("repo-store: the database is unreachable")
	}
	return directory.fakeRepoDirectory.Repo(ctx, id)
}

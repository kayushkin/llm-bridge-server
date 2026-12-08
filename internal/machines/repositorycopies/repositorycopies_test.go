package repositorycopies

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kayushkin/llm-bridge/msg"
)

// isolateGit keeps this machine's git configuration, and the hooks it
// names, away from the test's commands and from Read's own.
func isolateGit(t *testing.T) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, name := range []string{"GIT_AUTHOR_NAME", "GIT_COMMITTER_NAME"} {
		t.Setenv(name, "Test Author")
	}
	for _, name := range []string{"GIT_AUTHOR_EMAIL", "GIT_COMMITTER_EMAIL"} {
		t.Setenv(name, "author@example.com")
	}
}

func git(t *testing.T, workTree string, arguments ...string) string {
	t.Helper()
	output, err := exec.Command("git", append([]string{"-C", workTree}, arguments...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v: %s", strings.Join(arguments, " "), err, output)
	}
	return strings.TrimSpace(string(output))
}

func copyAt(t *testing.T, report msg.RepositoryCopiesReport, path string) msg.RepositoryCopy {
	t.Helper()
	for _, repositoryCopy := range report.Copies {
		if repositoryCopy.Path == path {
			return repositoryCopy
		}
	}
	t.Fatalf("no copy at %s in %+v", path, report.Copies)
	return msg.RepositoryCopy{}
}

func TestReadReportsEveryWorkTreeAndKeepsEachFailureInItsOwnCopy(t *testing.T) {
	isolateGit(t)
	folder := t.TempDir()
	remote := filepath.Join(t.TempDir(), "remote.git")
	git(t, folder, "init", "--quiet", "--bare", "--initial-branch=main", remote)

	tracking := filepath.Join(folder, "tracking")
	git(t, folder, "clone", "--quiet", remote, tracking)
	if err := os.WriteFile(filepath.Join(tracking, "tracked.txt"), []byte("one\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(t, tracking, "add", "tracked.txt")
	git(t, tracking, "commit", "--quiet", "-m", "first")
	git(t, tracking, "push", "--quiet", "origin", "main")
	git(t, tracking, "commit", "--quiet", "--allow-empty", "-m", "not pushed")
	if err := os.WriteFile(filepath.Join(tracking, "tracked.txt"), []byte("changed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(tracking, "new-folder"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"new-folder/a.txt", "new-folder/b.txt"} {
		if err := os.WriteFile(filepath.Join(tracking, name), []byte("new\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	worktree := filepath.Join(folder, "tracking-side")
	git(t, tracking, "worktree", "add", "--quiet", "-b", "side", worktree)

	detached := filepath.Join(folder, "detached")
	git(t, folder, "clone", "--quiet", remote, detached)
	git(t, detached, "checkout", "--quiet", "--detach")

	fresh := filepath.Join(folder, "fresh")
	git(t, folder, "init", "--quiet", "--initial-branch=main", fresh)

	broken := filepath.Join(folder, "broken")
	if err := os.MkdirAll(broken, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(broken, ".git"), []byte("gitdir: "+filepath.Join(folder, "nowhere")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.MkdirAll(filepath.Join(folder, "not-a-repository"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "notes.txt"), []byte("a file\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	report := Read(t.Context(), folder)
	if report.RepositoriesFolder != folder || report.FolderReadError != "" || report.ReadAt.IsZero() {
		t.Fatalf("report %+v", report)
	}
	if len(report.Copies) != 5 {
		t.Fatalf("%d copies, want tracking, its worktree, detached, fresh and broken: %+v", len(report.Copies), report.Copies)
	}

	trackingCopy := copyAt(t, report, tracking)
	if trackingCopy.ReadError != "" || trackingCopy.OriginRemoteURL != remote || trackingCopy.Branch != "main" || trackingCopy.UpstreamRef != "origin/main" {
		t.Fatalf("tracking %+v", trackingCopy)
	}
	if trackingCopy.HeadCommit != git(t, tracking, "rev-parse", "HEAD") || trackingCopy.LastCommitAt == nil {
		t.Fatalf("tracking head %+v", trackingCopy)
	}
	if trackingCopy.CommitsAheadOfUpstream == nil || *trackingCopy.CommitsAheadOfUpstream != 1 || trackingCopy.CommitsBehindUpstream == nil || *trackingCopy.CommitsBehindUpstream != 0 {
		t.Fatalf("tracking ahead and behind %+v", trackingCopy)
	}
	// The changed file and both untracked files, counted one by one.
	if trackingCopy.UncommittedFileCount != 3 {
		t.Fatalf("tracking has %d uncommitted files, want 3", trackingCopy.UncommittedFileCount)
	}

	worktreeCopy := copyAt(t, report, worktree)
	if worktreeCopy.ReadError != "" || worktreeCopy.Branch != "side" || worktreeCopy.UpstreamRef != "" || worktreeCopy.CommitsAheadOfUpstream != nil || worktreeCopy.OriginRemoteURL != remote {
		t.Fatalf("worktree %+v", worktreeCopy)
	}

	detachedCopy := copyAt(t, report, detached)
	if detachedCopy.ReadError != "" || detachedCopy.Branch != "" || detachedCopy.HeadCommit == "" || detachedCopy.UncommittedFileCount != 0 {
		t.Fatalf("detached %+v", detachedCopy)
	}

	freshCopy := copyAt(t, report, fresh)
	if freshCopy.ReadError != "" || freshCopy.Branch != "main" || freshCopy.HeadCommit != "" || freshCopy.LastCommitAt != nil || freshCopy.OriginRemoteURL != "" {
		t.Fatalf("fresh %+v", freshCopy)
	}

	if brokenCopy := copyAt(t, report, broken); brokenCopy.ReadError == "" {
		t.Fatalf("broken %+v, want its read error", brokenCopy)
	}
}

func TestAMissingFolderIsAnEmptyReportAndAnUnreadableOneSaysWhy(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "repos")
	report := Read(t.Context(), missing)
	if report.FolderReadError != "" || report.Copies == nil || len(report.Copies) != 0 {
		t.Fatalf("missing folder %+v, want no copies and no error", report)
	}

	notAFolder := filepath.Join(t.TempDir(), "repos")
	if err := os.WriteFile(notAFolder, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if report := Read(t.Context(), notAFolder); report.FolderReadError == "" {
		t.Fatalf("a file where the folder should be %+v, want a folder read error", report)
	}
}

func TestReadStatusKnowsAnUpstreamThatIsGone(t *testing.T) {
	var repositoryCopy msg.RepositoryCopy
	status := "# branch.oid 317ec6a53605216c698d32e07951100497ae60ae\n# branch.head main\n# branch.upstream origin/main\n? x\n"
	if err := readStatus(status, &repositoryCopy); err != nil {
		t.Fatal(err)
	}
	if repositoryCopy.UpstreamRef != "origin/main" || repositoryCopy.CommitsAheadOfUpstream != nil || repositoryCopy.CommitsBehindUpstream != nil || repositoryCopy.UncommittedFileCount != 1 {
		t.Fatalf("%+v, want the upstream named and nothing counted against it", repositoryCopy)
	}
	if err := readStatus("# branch.ab ahead\n", &repositoryCopy); err == nil {
		t.Fatal("counts git did not print as +N -M must fail")
	}
}

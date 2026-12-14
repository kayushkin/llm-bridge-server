package gitactivity

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A mention names a commit by repo-store name or by GitHub owner/name, with a
// full or short sha, and the answer carries the full sha and the repo as
// repo-store has it.
func TestCommitsByMentionFindsTheCommitAndItsRepo(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	scratch := t.TempDir()
	repository := filepath.Join(scratch, "repo")
	if err := os.MkdirAll(repository, 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(arguments ...string) string {
		t.Helper()
		command := exec.Command("git", arguments...)
		command.Dir = repository
		command.Env = append(os.Environ(),
			"HOME="+scratch, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
			"GIT_AUTHOR_NAME=agent", "GIT_AUTHOR_EMAIL=agent@example.com",
			"GIT_COMMITTER_NAME=agent", "GIT_COMMITTER_EMAIL=agent@example.com")
		output, err := command.CombinedOutput()
		if err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(arguments, " "), err, output)
		}
		return strings.TrimSpace(string(output))
	}
	run("init", "-q", "-b", "main")
	run("commit", "-q", "--allow-empty", "-m", "first")
	first := run("rev-parse", "HEAD")
	run("commit", "-q", "--allow-empty", "-m", "second")
	second := run("rev-parse", "HEAD")

	repo := Repo{ID: 7, Name: "dash", Path: repository, GitHubURL: "https://github.com/kayushkin/dash"}
	store := newTestStore(t)
	mux := http.NewServeMux()
	RegisterHandlers(mux, &Handlers{Store: store, RepoStore: fakeRepoDirectory{repos: []Repo{repo, {ID: 8, Name: "other", Path: scratch}}},
		DeployLedger: fakeDeployLedger{}})

	get := func(mention string) (int, CommitAnswer) {
		t.Helper()
		recorder := httptest.NewRecorder()
		mux.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/commits/"+mention, nil))
		var answer CommitAnswer
		if recorder.Code == http.StatusOK {
			if err := json.Unmarshal(recorder.Body.Bytes(), &answer); err != nil {
				t.Fatal(err)
			}
		}
		return recorder.Code, answer
	}

	for _, mention := range []string{"dash@" + second[:7], "dash@" + second, "kayushkin/dash@" + second[:10], "Kayushkin/Dash@" + strings.ToUpper(second[:7])} {
		status, answer := get(mention)
		if status != http.StatusOK {
			t.Errorf("%s: status %d", mention, status)
			continue
		}
		if answer.Commit.SHA != second || answer.Commit.Subject != "second" || strings.Join(answer.Commit.Parents, ",") != first {
			t.Errorf("%s: commit %+v", mention, answer.Commit)
		}
		if answer.Repo.ID != 7 || answer.Repo.GitHubURL != repo.GitHubURL {
			t.Errorf("%s: repo %+v", mention, answer.Repo)
		}
	}

	// origin/main holds the first commit only: the second was never pushed to
	// origin, only to another remote, whose branches do not count.
	run("update-ref", "refs/remotes/origin/main", first)
	run("update-ref", "refs/remotes/upstream/main", second)
	if _, answer := get("dash@" + first[:7]); !answer.Commit.OnOriginBranch {
		t.Errorf("the pushed commit reads as not on an origin branch")
	}
	if _, answer := get("dash@" + second[:7]); answer.Commit.OnOriginBranch {
		t.Errorf("the unpushed commit reads as on an origin branch")
	}
	graph, err := BuildGraph(t.Context(), store, repo, 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, commit := range graph.Commits {
		if commit.OnOriginBranch != (commit.SHA == first) {
			t.Errorf("graph: %q on_origin_branch = %v", commit.Subject, commit.OnOriginBranch)
		}
	}

	for mention, want := range map[string]int{
		"nope@" + second[:7]:         http.StatusNotFound,   // no such repo
		"someone/dash@" + second[:7]: http.StatusNotFound,   // no repo at that GitHub page
		"dash@0000000":               http.StatusNotFound,   // no such commit
		"dash@" + second[:6]:         http.StatusBadRequest, // too short to be a mention
		"dash@--help1":               http.StatusBadRequest, // not hex, so never handed to git
		"dash":                       http.StatusBadRequest,
	} {
		if status, _ := get(mention); status != want {
			t.Errorf("%s: status %d, want %d", mention, status, want)
		}
	}
}

// The answer counts what a commit changed against its first parent (the empty
// tree for a root commit), says whether origin's default branch has it, and
// compares it with the repo's newest deploy by history: a commit committed
// before the deploy on a branch the deploy never saw is still not live.
func TestACommitAnswerCountsTheChangeAndComparesItWithTheNewestDeploy(t *testing.T) {
	repository := newScratchRepository(t)
	repository.write("a.txt", "one\ntwo\n")
	if err := os.MkdirAll(filepath.Join(repository.path, "dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	repository.write("dir/b.txt", "bee\n")
	repository.write("picture.bin", "\x00\x01\x02")
	repository.commit("root")
	root := repository.git("rev-parse", "HEAD")
	repository.write("a.txt", "one\nTWO\n")
	repository.write("dir/c.txt", "sea\n")
	repository.commit("deployed")
	deployed := repository.git("rev-parse", "HEAD")
	repository.git("checkout", "-q", "-b", "side", root)
	repository.write("side.txt", "side\n")
	repository.commit("side")
	side := repository.git("rev-parse", "HEAD")
	repository.git("checkout", "-q", "main")
	repository.write("a.txt", "one\n")
	repository.commit("unpushed")
	unpushed := repository.git("rev-parse", "HEAD")
	repository.git("update-ref", "refs/remotes/origin/main", deployed)
	repository.git("update-ref", "refs/remotes/origin/side", side)

	repo := Repo{ID: 7, Name: "dash", Path: repository.path}
	directory := fakeRepoDirectory{repos: []Repo{repo}}
	store := newTestStore(t)
	ledger := fakeDeployLedger{newest: map[int64]LedgerDeploy{7: {ID: 41, CommitSHA: deployed, CreatedAt: 1_700_000_500}}}
	answerFor := func(ledger DeployLedger, sha string) CommitAnswer {
		t.Helper()
		answer, err := ResolveCommitMention(t.Context(), store, directory, ledger, "dash@"+sha[:7])
		if err != nil {
			t.Fatalf("%s: %v", sha, err)
		}
		return answer
	}
	measured := func(against *CommitAgainstLiveDeploy) string {
		if against == nil {
			return "no deploy"
		}
		if against.ContainsCommit == nil || against.CommitsBehind == nil {
			return "unmeasured: " + against.Error
		}
		return fmt.Sprintf("live=%v behind=%d", *against.ContainsCommit, *against.CommitsBehind)
	}

	rootAnswer := answerFor(ledger, root)
	if got := rootAnswer.Change; got.ComparedWith != "" || got.Insertions != 3 || got.Deletions != 0 || got.BinaryFileCount != 1 ||
		got.ChangedFileCount != 3 || got.ChangedFilesTruncated || strings.Join(got.ChangedFiles, ",") != "a.txt,dir/b.txt,picture.bin" {
		t.Errorf("root change = %+v", got)
	}
	deployedAnswer := answerFor(ledger, deployed)
	if got := deployedAnswer.Change; got.ComparedWith != root || got.Insertions != 2 || got.Deletions != 1 || got.BinaryFileCount != 0 ||
		got.ChangedFileCount != 2 || strings.Join(got.ChangedFiles, ",") != "a.txt,dir/c.txt" {
		t.Errorf("second change = %+v", got)
	}
	if deployedAnswer.LiveDeploy == nil || deployedAnswer.LiveDeploy.DeploymentID != 41 || deployedAnswer.LiveDeploy.CommitSHA != deployed ||
		deployedAnswer.LiveDeploy.DeployedAt != 1_700_000_500 || deployedAnswer.LiveDeploy.Error != "" {
		t.Errorf("deployed commit's live deploy = %+v", deployedAnswer.LiveDeploy)
	}

	for name, want := range map[string]struct {
		sha                   string
		onOriginDefaultBranch bool
		live                  string
	}{
		"root":     {root, true, "live=true behind=0"},
		"deployed": {deployed, true, "live=true behind=0"},
		"side":     {side, false, "live=false behind=1"},
		"unpushed": {unpushed, false, "live=false behind=1"},
	} {
		answer := answerFor(ledger, want.sha)
		if answer.DefaultBranch != "main" || answer.OnOriginDefaultBranch != want.onOriginDefaultBranch {
			t.Errorf("%s: default branch %q, on origin's = %v, want main and %v", name, answer.DefaultBranch, answer.OnOriginDefaultBranch, want.onOriginDefaultBranch)
		}
		if got := measured(answer.LiveDeploy); got != want.live {
			t.Errorf("%s: %s, want %s", name, got, want.live)
		}
	}
	if !answerFor(ledger, side).Commit.OnOriginBranch {
		t.Errorf("the side commit is on origin/side, so it is on an origin branch")
	}

	if got := measured(answerFor(fakeDeployLedger{}, deployed).LiveDeploy); got != "no deploy" {
		t.Errorf("a repo with no deploy: %s", got)
	}
	unknown := fakeDeployLedger{newest: map[int64]LedgerDeploy{7: {ID: 42, CommitSHA: strings.Repeat("ab", 20), CreatedAt: 1}}}
	if got := measured(answerFor(unknown, deployed).LiveDeploy); !strings.HasPrefix(got, "unmeasured: the clone cannot compare this commit with deployed commit "+strings.Repeat("ab", 20)) {
		t.Errorf("a deployed sha the clone lacks: %s", got)
	}

	repository.git("update-ref", "-d", "refs/remotes/origin/main")
	if answerFor(ledger, deployed).OnOriginDefaultBranch {
		t.Errorf("with no origin/main, nothing is on origin's default branch")
	}
}

// A commit that changes more files than one answer lists names the first 200
// and counts them all.
func TestACommitAnswerListsAtMostTwoHundredChangedFiles(t *testing.T) {
	repository := newScratchRepository(t)
	for index := range maximumCommitFilesListed + 1 {
		repository.write(fmt.Sprintf("file-%03d.txt", index), "x\n")
	}
	repository.commit("many")
	sha := repository.git("rev-parse", "HEAD")
	answer, err := ResolveCommitMention(t.Context(), newTestStore(t), fakeRepoDirectory{repos: []Repo{{ID: 3, Name: "wide", Path: repository.path}}},
		fakeDeployLedger{}, "wide@"+sha)
	if err != nil {
		t.Fatal(err)
	}
	change := answer.Change
	if change.ChangedFileCount != maximumCommitFilesListed+1 || len(change.ChangedFiles) != maximumCommitFilesListed || !change.ChangedFilesTruncated ||
		change.Insertions != maximumCommitFilesListed+1 || change.ChangedFiles[0] != "file-000.txt" {
		t.Errorf("change = count %d, listed %d, truncated %v, insertions %d, first %q",
			change.ChangedFileCount, len(change.ChangedFiles), change.ChangedFilesTruncated, change.Insertions, change.ChangedFiles[0])
	}
	if answer.DefaultBranch != "main" || answer.OnOriginDefaultBranch || answer.LiveDeploy != nil {
		t.Errorf("a clone with no origin: default %q, on origin's %v, live %+v", answer.DefaultBranch, answer.OnOriginDefaultBranch, answer.LiveDeploy)
	}
}

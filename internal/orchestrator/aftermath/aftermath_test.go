package aftermath

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
)

// fakeGit answers the git commands aftermath runs from a table keyed by
// "<directory>: <args>". A key missing from the table is a test failure, so
// the test lists every command the code runs.
func fakeGit(t *testing.T, answers map[string]string, notAncestor map[string]bool) func(context.Context, string, ...string) (string, error) {
	return func(_ context.Context, directory string, args ...string) (string, error) {
		key := directory + ": " + strings.Join(args, " ")
		if notAncestor[key] {
			// The real exit status 1 of merge-base --is-ancestor.
			return "", fmt.Errorf("git: %w", exec.Command("false").Run())
		}
		answer, ok := answers[key]
		if !ok {
			if strings.Contains(key, "rev-parse --verify") {
				return "", fmt.Errorf("no such ref: %w", exec.Command("false").Run())
			}
			t.Errorf("unexpected git command %q", key)
			return "", fmt.Errorf("unexpected")
		}
		return answer, nil
	}
}

func TestForSessionSaysWhatTheSessionLeftBehind(t *testing.T) {
	stores := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/ref-updates" && r.URL.Query().Get("session_id") == "br_1":
			fmt.Fprint(w, `{"ref_updates":[
				{"repo_store_id":15,"repository_path":"/r/dash","worktree_path":"/r/dash-wt-x","ref":"refs/heads/feature-x","new_sha":"bbb"},
				{"repo_store_id":15,"repository_path":"/r/dash","worktree_path":"/r/dash","ref":"refs/heads/main","new_sha":"aaa"},
				{"repo_store_id":15,"repository_path":"/r/dash","worktree_path":"/r/dash","ref":"refs/heads/old-fix","new_sha":"ccc"},
				{"repo_store_id":15,"repository_path":"/r/dash","worktree_path":"/r/dash","ref":"refs/remotes/origin/main","new_sha":"aaa"}]}`)
		case r.URL.Path == "/deployments" && r.URL.Query().Get("repo_id") == "15":
			fmt.Fprint(w, `[{"commit_sha":"1111111111111","default_branch":"main","created_at":1792467779}]`)
		default:
			http.Error(w, "unexpected "+r.URL.String(), http.StatusTeapot)
		}
	}))
	defer stores.Close()

	client := New(stores.URL, stores.URL, stores.Client())
	client.Git = fakeGit(t, map[string]string{
		"/r/dash: status --porcelain":                              "",
		"/r/dash: rev-parse --short=9 refs/heads/main":             "aaaaaaaaa",
		"/r/dash: rev-parse --short=9 refs/remotes/origin/main":    "aaaaaaaaa",
		"/r/dash: rev-list --count 1111111111111..refs/heads/main": "2",
		"/r/dash: worktree list --porcelain":                       "worktree /r/dash\nHEAD aaa\nbranch refs/heads/main\n\nworktree /r/dash-wt-x\nHEAD bbb\nbranch refs/heads/feature-x\n",
		"/r/dash: rev-parse --verify --quiet refs/heads/feature-x": "bbb",
		"/r/dash: log -1 --format=%cr refs/heads/feature-x":        "2 hours ago",
		"/r/dash-wt-x: status --porcelain":                         " M a.go\n?? b.go\n",
	}, map[string]bool{
		"/r/dash: merge-base --is-ancestor refs/heads/feature-x refs/heads/main": true,
	})

	session, err := client.ForSession(context.Background(), "br_1")
	if err != nil {
		t.Fatal(err)
	}
	text := session.Text()
	for _, want := range []string{
		"repo:dash (repo-store id 15) /r/dash",
		"main aaaaaaaaa = origin; live 111111111 deployed 10-20 03:42Z, 2 commit(s) on main NOT LIVE",
		"branch feature-x: NOT MERGED, last commit 2 hours ago, worktree /r/dash-wt-x DIRTY (2 path(s))",
		"branch old-fix: gone",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("text lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "branch main") {
		t.Errorf("the default branch is listed as a branch the session moved:\n%s", text)
	}
}

func TestForSessionFailsWhenWorkGraphStoreCannotAnswer(t *testing.T) {
	stores := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "down", http.StatusBadGateway)
	}))
	defer stores.Close()
	if _, err := New(stores.URL, stores.URL, stores.Client()).ForSession(context.Background(), "br_1"); err == nil || !strings.Contains(err.Error(), "502") {
		t.Fatalf("ForSession = %v, want the 502", err)
	}
}

// Findings name each unlanded thing once, keyed by the problem, with text that
// does not change with the clock, and skip repos repo-store does not know.
func TestFindingsListWhatIsUnlandedAndSkipUnregisteredRepos(t *testing.T) {
	session := Session{SessionID: "br_1", Repos: []Repo{
		{RepoStoreID: 15, Path: "/r/dash", DefaultBranch: "main", DefaultSHA: "aaa", OriginSHA: "bbb", MainCloneDirtyFiles: 2,
			LiveSHA: "1111111111111", DefaultCommitsNotLive: 3,
			Branches: []Branch{
				{Name: "feature-x", Exists: true, MergedKnown: true, Merged: false, Worktree: "/r/dash-wt-x", WorktreeDirtyFiles: 4, LastCommitAge: "2 hours ago"},
				{Name: "landed", Exists: true, MergedKnown: true, Merged: true, LastCommitAge: "3 days ago"},
				{Name: "gone"},
			}},
		{RepoStoreID: 0, Path: "/tmp/fixture", MainCloneDirtyFiles: 1, Problems: []string{"no repo-store id"}},
	}}
	findings, skipped := session.Findings()
	if skipped != 1 {
		t.Errorf("skipped %d repos, want the one repo-store does not know", skipped)
	}
	byKey := map[string]Finding{}
	for _, finding := range findings {
		if strings.Contains(finding.Text, "ago") {
			t.Errorf("finding text %q holds a time relative to now", finding.Text)
		}
		byKey[finding.Key] = finding
	}
	for _, key := range []string{
		"main_clone_dirty|/r/dash",
		"default_branch_differs_from_origin|/r/dash|main",
		"default_branch_not_live|/r/dash|main",
		"branch_not_merged|/r/dash|feature-x",
		"worktree_dirty|/r/dash|/r/dash-wt-x",
	} {
		if _, ok := byKey[key]; !ok {
			t.Errorf("no finding %s; have %v", key, byKey)
		}
	}
	if len(findings) != 5 {
		t.Errorf("findings = %d, want 5: a merged branch and a gone one leave nothing", len(findings))
	}
	if got := byKey["branch_not_merged|/r/dash|feature-x"].Text; got != "repo:dash branch feature-x NOT MERGED into main, in worktree /r/dash-wt-x" {
		t.Errorf("text = %q", got)
	}
}

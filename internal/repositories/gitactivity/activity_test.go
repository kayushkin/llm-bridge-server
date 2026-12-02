package gitactivity

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// One repo whose folder is gone, or that repo-store no longer has, must not
// fail the whole answer: its entry says why it could not be read, and the
// other repos are answered as usual.
func TestActivityReportsAMissingRepoFolderInItsOwnEntryAndAnswersTheRest(t *testing.T) {
	present := newScratchRepository(t)
	present.write("a.txt", "a\n")
	present.commit("base")
	present.branchFromMain("feature", map[string]string{"b.txt": "b\n"})
	missingPath := filepath.Join(t.TempDir(), "removed-repo")

	store := newTestStore(t)
	now := time.Now().UnixNano()
	if err := store.InsertRefUpdates([]SpooledRefUpdate{
		{RecordedAtUnixNano: now, SessionID: "br_one", Hook: HookReferenceTransaction, GitSubcommand: "commit",
			GitCommonDirectory: filepath.Join(present.path, ".git"), Ref: "refs/heads/feature", NewSHA: "1"},
		{RecordedAtUnixNano: now, SessionID: "br_two", Hook: HookReferenceTransaction, GitSubcommand: "commit",
			GitCommonDirectory: filepath.Join(missingPath, ".git"), Ref: "refs/heads/main", NewSHA: "2"},
		{RecordedAtUnixNano: now, SessionID: "br_three", Hook: HookReferenceTransaction, GitSubcommand: "commit",
			GitCommonDirectory: "/srv/forgotten/.git", Ref: "refs/heads/main", NewSHA: "3"},
	}, map[string]int64{present.path: 7, missingPath: 8, "/srv/forgotten": 11}); err != nil {
		t.Fatal(err)
	}
	directory := fakeRepoDirectory{repos: []Repo{
		{ID: 7, Name: "present", Path: present.path},
		{ID: 8, Name: "removed", Path: missingPath},
	}}
	mux := http.NewServeMux()
	RegisterHandlers(mux, &Handlers{Store: store, RepoStore: directory,
		BranchOverlapsMaximumBranches: 40, BranchOverlapsMaximumFilesListed: 200})
	get := func(path string) *httptest.ResponseRecorder {
		recorder := httptest.NewRecorder()
		mux.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, path, nil))
		return recorder
	}

	answer := get("/activity")
	if answer.Code != http.StatusOK {
		t.Fatalf("GET /activity with one repo folder missing = %d, want 200: %s", answer.Code, answer.Body)
	}
	var body struct {
		Repos []RepoActivity `json:"repos"`
	}
	if err := json.Unmarshal(answer.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Repos) != 3 {
		t.Fatalf("answer holds %d repos, want 3: %s", len(body.Repos), answer.Body)
	}
	byName := map[string]RepoActivity{}
	for _, repo := range body.Repos {
		byName[repo.Repo.Name] = repo
	}
	removed := byName["removed"]
	if removed.Repo.ID != 8 || !strings.Contains(removed.Error, missingPath+" does not exist") {
		t.Errorf("the missing repo's entry does not name its reason: %+v", removed)
	}
	presentEntry := byName["present"]
	if presentEntry.Error != "" || presentEntry.DefaultBranch != "main" || len(presentEntry.Branches) != 1 || presentEntry.Branches[0].Name != "feature" {
		t.Errorf("the repo whose folder is there was not answered as usual: %+v", presentEntry)
	}
	forgotten := byName[""]
	if forgotten.Repo.ID != 11 || !strings.Contains(forgotten.Error, "no repo 11") {
		t.Errorf("the repo repo-store no longer has does not say so in its own entry: %+v", forgotten)
	}
	if strings.Count(answer.Body.String(), `"error"`) != 2 {
		t.Errorf("only the two broken repos' entries carry an error: %s", answer.Body)
	}

	text := get("/activity?format=text")
	if text.Code != http.StatusOK || !strings.Contains(text.Body.String(), "removed (repo-store id 8)\n  ERROR: the repo folder "+missingPath+" does not exist") ||
		!strings.Contains(text.Body.String(), "feature") {
		t.Errorf("?format=text = %d, does not show the error beside the other repo:\n%s", text.Code, text.Body)
	}
}

// A folder that is there but holds no repository is that repo's own error
// too, naming the git command that failed.
func TestActivityReportsAFolderThatIsNoRepositoryInItsOwnEntry(t *testing.T) {
	notARepository := t.TempDir()
	store := newTestStore(t)
	if err := store.InsertRefUpdates([]SpooledRefUpdate{
		{RecordedAtUnixNano: time.Now().UnixNano(), SessionID: "br_one", Hook: HookReferenceTransaction, GitSubcommand: "commit",
			GitCommonDirectory: filepath.Join(notARepository, ".git"), Ref: "refs/heads/main", NewSHA: "1"},
	}, map[string]int64{notARepository: 9}); err != nil {
		t.Fatal(err)
	}
	activity, err := BuildActivity(t.Context(), store, fakeRepoDirectory{repos: []Repo{{ID: 9, Name: "empty", Path: notARepository}}}, time.Now().Add(-time.Hour))
	if err != nil {
		t.Fatalf("BuildActivity failed as a whole for one repo: %v", err)
	}
	if len(activity) != 1 || !strings.Contains(activity[0].Error, "git for-each-ref") || !strings.Contains(activity[0].Error, notARepository) {
		t.Errorf("the entry does not name the failed git command and folder: %+v", activity)
	}
}

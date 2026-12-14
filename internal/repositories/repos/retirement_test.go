package repos

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func retirementTestServer(t *testing.T) (*httptest.Server, *Store) {
	t.Helper()
	s := openTest(t)
	mux := http.NewServeMux()
	RegisterHandlers(mux, s)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, s
}

func retireURL(srv *httptest.Server, id int64) string {
	return srv.URL + "/repos/" + strconv.FormatInt(id, 10) + "/retire"
}

func TestRetiringARepoKeepsItsIdDeploysAndPullRequests(t *testing.T) {
	srv, s := retirementTestServer(t)
	repo := repoOnGitHub(t, s, "absorbed-store")
	if err := s.RecordDeployment(repo.ID, &Deployment{CommitSHA: "abc1234abc1234abc1234abc1234abc1234abc12", Branch: "main", DefaultBranch: "main", SourcePath: "/repos/absorbed-store", OnDefault: true}); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordPullRequestSync(repo.ID, PullRequestSyncCursor{GitHubURL: "u", StartedAt: 1},
		[]PullRequest{{Number: 7, State: PullRequestStateMerged, UpdatedAt: 100, MergedAt: 90, ClosedAt: 90}}); err != nil {
		t.Fatal(err)
	}

	status, body := do(t, http.MethodPost, retireURL(srv, repo.ID), `{"reason":"absorbed into the server on 2026-12-09"}`)
	if status != http.StatusOK {
		t.Fatalf("retire: %d %s", status, body)
	}
	var answered Repo
	if err := json.Unmarshal(body, &answered); err != nil {
		t.Fatal(err)
	}
	if answered.ID != repo.ID || answered.RetiredAt == nil || answered.RetirementReason != "absorbed into the server on 2026-12-09" {
		t.Fatalf("retire answered %+v, want repo %d retired with its reason", answered, repo.ID)
	}

	deployments, err := s.ListDeployments(repo.ID, 0)
	if err != nil || len(deployments) != 1 || deployments[0].CommitSHA != "abc1234abc1234abc1234abc1234abc1234abc12" {
		t.Fatalf("deploys after retiring = %+v, %v; want the one deploy kept", deployments, err)
	}
	pullRequests, err := s.ListPullRequests(PullRequestListFilter{RepoID: repo.ID, State: PullRequestStateQueryAll, Limit: 10})
	if err != nil || len(pullRequests) != 1 || pullRequests[0].Number != 7 {
		t.Fatalf("pull requests after retiring = %+v, %v; want #7 kept", pullRequests, err)
	}

	// The routine refresh and a rename must not bring a retired repo back.
	refreshed := &Repo{Name: "absorbed-store", GitRemote: repo.GitRemote, Tags: []string{"go"}}
	mustUpsertRepo(t, s, refreshed)
	if refreshed.RetiredAt == nil || *refreshed.RetiredAt != *answered.RetiredAt || refreshed.RetirementReason != answered.RetirementReason {
		t.Fatalf("a tag refresh read back retired_at %v reason %q; the refresh must not touch the retirement", refreshed.RetiredAt, refreshed.RetirementReason)
	}
	renamed, err := s.SetIdentity(repo.ID, RepoIdentity{Name: "absorbed-store-old", Path: "/archive/absorbed-store", GitRemote: repo.GitRemote})
	if err != nil {
		t.Fatal(err)
	}
	if renamed.RetiredAt == nil || renamed.RetirementReason != answered.RetirementReason {
		t.Fatalf("a rename read back retired_at %v reason %q; a rename must not touch the retirement", renamed.RetiredAt, renamed.RetirementReason)
	}
}

func TestALiveRepoAnswersRetiredAtAsNull(t *testing.T) {
	srv, s := retirementTestServer(t)
	repo := &Repo{Name: "live", Path: "/x/live"}
	mustUpsertRepo(t, s, repo)
	status, body := do(t, http.MethodGet, srv.URL+"/repos/"+strconv.FormatInt(repo.ID, 10), "")
	if status != http.StatusOK {
		t.Fatalf("get: %d %s", status, body)
	}
	// The field is always present, so a reader can tell live from unknown.
	if !bytes.Contains(body, []byte(`"retired_at":null`)) || !bytes.Contains(body, []byte(`"retirement_reason":""`)) {
		t.Fatalf("a live repo answered %s; want retired_at null and an empty reason", body)
	}
}

func TestTheRetireRouteRefusesBeforeWriting(t *testing.T) {
	srv, s := retirementTestServer(t)
	repo := &Repo{Name: "game", Path: "/x/game"}
	mustUpsertRepo(t, s, repo)
	url := retireURL(srv, repo.ID)

	for _, refused := range []struct {
		name, url, body string
		want            int
	}{
		{"no reason", url, `{}`, http.StatusBadRequest},
		{"a blank reason", url, `{"reason":"   "}`, http.StatusBadRequest},
		{"an unknown field", url, `{"reason":"gone","retired_at":5}`, http.StatusBadRequest},
		{"not json", url, `gone`, http.StatusBadRequest},
		{"a bad id", srv.URL + "/repos/zero/retire", `{"reason":"gone"}`, http.StatusBadRequest},
		{"an id no repo has", retireURL(srv, repo.ID+1000), `{"reason":"gone"}`, http.StatusNotFound},
	} {
		status, body := do(t, http.MethodPost, refused.url, refused.body)
		if status != refused.want {
			t.Errorf("%s: %d %s, want %d", refused.name, status, body, refused.want)
		}
	}
	stored, err := s.GetRepo(repo.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.RetiredAt != nil || stored.RetirementReason != "" {
		t.Fatalf("a refused request retired the repo: %+v", stored)
	}

	if status, body := do(t, http.MethodPost, url, `{"reason":"first"}`); status != http.StatusOK {
		t.Fatalf("first retirement: %d %s", status, body)
	}
	status, body := do(t, http.MethodPost, url, `{"reason":"second"}`)
	if status != http.StatusConflict || !strings.Contains(string(body), "first") {
		t.Fatalf("second retirement: %d %s, want 409 naming the first reason", status, body)
	}
	stored, err = s.GetRepo(repo.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.RetirementReason != "first" {
		t.Fatalf("reason after a refused second retirement = %q, want the first one kept", stored.RetirementReason)
	}
}

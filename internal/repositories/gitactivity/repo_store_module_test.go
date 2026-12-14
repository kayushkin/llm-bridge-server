package gitactivity

import (
	"context"
	"strings"
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/repositories/repos"
	"github.com/kayushkin/llm-bridge-server/postgresstorage/postgrestest"
)

// A commit made in a repo that was later retired still names that repo, so
// the directory git activity looks repos up in must keep listing it.
func TestTheRepoStoreModuleStillListsARetiredRepo(t *testing.T) {
	module, err := repos.Module()
	if err != nil {
		t.Fatal(err)
	}
	store := repos.New(postgrestest.NewDatabase(t, module).Open(module))
	retired := &repos.Repo{Name: "absorbed-store", Path: "/x/absorbed-store", GitRemote: "git@github.com:example-owner/absorbed-store.git"}
	if _, err := store.UpsertRepo(retired); err != nil {
		t.Fatal(err)
	}
	if _, err := store.RetireRepo(retired.ID, "absorbed into the server"); err != nil {
		t.Fatal(err)
	}
	directory := RepoStoreModule{Store: store}

	ids, err := IDsByPath(context.Background(), directory)
	if err != nil || ids["/x/absorbed-store"] != retired.ID {
		t.Fatalf("IDsByPath = %v, %v; want the retired repo's path mapped to %d", ids, err, retired.ID)
	}
	found, err := RepoByGitHubURL(context.Background(), directory, "https://github.com/example-owner/absorbed-store")
	if err != nil || found.ID != retired.ID {
		t.Fatalf("RepoByGitHubURL = %+v, %v; want the retired repo %d", found, err, retired.ID)
	}
}

// The module's newest deploy is the ledger row with the highest id, and a
// repo with no row has none.
func TestTheRepoStoreModuleReadsARepoNewestDeploy(t *testing.T) {
	module, err := repos.Module()
	if err != nil {
		t.Fatal(err)
	}
	store := repos.New(postgrestest.NewDatabase(t, module).Open(module))
	deployed := &repos.Repo{Name: "deployed", Path: "/x/deployed"}
	never := &repos.Repo{Name: "never-deployed", Path: "/x/never-deployed"}
	for _, repo := range []*repos.Repo{deployed, never} {
		if _, err := store.UpsertRepo(repo); err != nil {
			t.Fatal(err)
		}
	}
	for _, sha := range []string{strings.Repeat("a", 40), strings.Repeat("b", 40)} {
		if err := store.RecordDeployment(deployed.ID, &repos.Deployment{CommitSHA: sha, DefaultBranch: "main", SourcePath: "/x/deployed"}); err != nil {
			t.Fatal(err)
		}
	}
	directory := RepoStoreModule{Store: store}

	newest, found, err := directory.NewestDeployOfRepo(context.Background(), deployed.ID)
	if err != nil || !found || newest.CommitSHA != strings.Repeat("b", 40) || newest.ID == 0 || newest.CreatedAt == 0 {
		t.Fatalf("NewestDeployOfRepo = %+v, %v, %v; want the second deploy", newest, found, err)
	}
	if _, found, err := directory.NewestDeployOfRepo(context.Background(), never.ID); err != nil || found {
		t.Fatalf("a repo with no deploy: found %v, %v", found, err)
	}
}

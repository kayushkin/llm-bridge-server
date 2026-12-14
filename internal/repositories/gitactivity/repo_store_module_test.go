package gitactivity

import (
	"context"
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

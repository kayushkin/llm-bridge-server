package machineroutes

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/harness"
	"github.com/kayushkin/llm-bridge-server/internal/machines"
	"github.com/kayushkin/llm-bridge-server/internal/repositories/repos"
	"github.com/kayushkin/llm-bridge-server/internal/store/storetest"
	"github.com/kayushkin/llm-bridge/msg"
)

func TestCopiesMatchRepoStoreByRemoteAndNeverByFolderName(t *testing.T) {
	repositories := []repos.Repo{
		{ID: 1, Name: "project", GitRemote: "https://github.com/example/project.git"},
		{ID: 2, Name: "tool", GitRemote: "https://git.example.com/team/tool.git"},
		{ID: 3, Name: "shared", GitRemote: "https://git.example.com/team/shared"},
		{ID: 4, Name: "shared-again", GitRemote: "https://git.example.com/team/shared.git"},
		{ID: 5, Name: "no-remote"},
	}
	copies := []msg.RepositoryCopy{
		{Path: "/tmp/repos/project-checkout", OriginRemoteURL: "https://github.com/Example/Project"},
		{Path: "/tmp/repos/tool", OriginRemoteURL: "https://git.example.com/team/tool"},
		{Path: "/tmp/repos/shared", OriginRemoteURL: "https://git.example.com/team/shared.git"},
		{Path: "/tmp/repos/no-remote"},
		// A machine sends 0; whatever else it sends is replaced.
		{Path: "/tmp/repos/elsewhere", OriginRemoteURL: "https://git.example.com/team/elsewhere", RepoID: 99},
	}
	matched := matchRepositoryCopiesToRepoStore(copies, repoIDsByRemote(repositories, nil))
	want := []int64{1, 2, 0, 0, 0}
	for index, repositoryCopy := range matched {
		if repositoryCopy.RepoID != want[index] {
			t.Errorf("%s matched repo %d, want %d", repositoryCopy.Path, repositoryCopy.RepoID, want[index])
		}
	}
	if copies[4].RepoID != 99 {
		t.Fatal("matching changed the stored copies it was given")
	}
}

// A clone that pushes to a private copy of the recorded remote, and every
// worktree and clone of that private copy, is still the repository whose own
// path on this server it is.
func TestCopiesMatchTheOriginOfTheRepositorysOwnClone(t *testing.T) {
	repositories := []repos.Repo{
		{ID: 1, Name: "game", Path: "/tmp/repos/game", GitRemote: "https://github.com/example/game.git"},
		{ID: 2, Name: "site", Path: "/tmp/repos/site"},
	}
	copies := []msg.RepositoryCopy{
		{Path: "/tmp/repos/game", OriginRemoteURL: "/tmp/private/game.git"},
		{Path: "/tmp/repos/game-wt-fix", OriginRemoteURL: "/tmp/private/game.git"},
		{Path: "/tmp/repos/site-wt-fix", OriginRemoteURL: "/tmp/private/site.git"},
		{Path: "/tmp/elsewhere/game", OriginRemoteURL: "git@github.com:example/game.git"},
	}
	// The site's own clone is not among the copies, so nothing says what its
	// private copy is.
	matched := matchRepositoryCopiesToRepoStore(copies, repoIDsByRemote(repositories, copies))
	for index, want := range []int64{1, 1, 0, 1} {
		if matched[index].RepoID != want {
			t.Errorf("%s matched repo %d, want %d", matched[index].Path, matched[index].RepoID, want)
		}
	}
}

// Every machine that reported, by name, with connected true for this
// server's own machine and false for a runner with no connection; a machine
// that never reported is left out.
func TestRepositoryCopiesRouteAnswersEveryMachineThatReported(t *testing.T) {
	harnessStore := storeWithMachines(t)
	bridgeStore := storetest.NewDatabase(t).OpenStore()
	repositories := []repos.Repo{{ID: 7, Name: "project", GitRemote: "https://github.com/example/project.git"}}
	service := &Service{Dependencies: Dependencies{
		Harness:                               harness.NewManager(nil, "", "", 0, nil),
		HarnessStore:                          func() *machines.Store { return harnessStore },
		Store:                                 bridgeStore,
		RepoStoreRepositoriesIncludingRetired: func() ([]repos.Repo, error) { return repositories, nil },
	}}
	mux := http.NewServeMux()
	service.Mount(mux)
	readAt := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	for _, machineID := range []string{"m_server", "m_laptop"} {
		service.recordRepositoryCopies(machineID, msg.RepositoryCopiesReport{RepositoriesFolder: "/tmp/repos", ReadAt: readAt,
			Copies: []msg.RepositoryCopy{{Path: "/tmp/repos/project", OriginRemoteURL: "https://github.com/example/project", Branch: "main"}}})
	}

	response := httptest.NewRecorder()
	mux.ServeHTTP(response, httptest.NewRequest("GET", "/machines/repository-copies", nil))
	var answer []msg.MachineRepositoryCopies
	if err := json.Unmarshal(response.Body.Bytes(), &answer); err != nil || response.Code != http.StatusOK {
		t.Fatalf("GET /machines/repository-copies: %d %s (%v)", response.Code, response.Body, err)
	}
	if len(answer) != 2 || answer[0].MachineName != "laptop" || answer[1].MachineName != "server" {
		t.Fatalf("answer %+v, want laptop and server", answer)
	}
	laptop, server := answer[0], answer[1]
	if laptop.Connected || laptop.Transport != msg.TransportRunner || !server.Connected || server.Transport != msg.TransportLocal {
		t.Fatalf("connected: laptop %v, server %v", laptop.Connected, server.Connected)
	}
	if !server.ReadAt.Equal(readAt) || server.RepositoriesFolder != "/tmp/repos" || len(server.Copies) != 1 || server.Copies[0].RepoID != 7 {
		t.Fatalf("server %+v, want its report with the copy matched to repo 7", server)
	}

	service.recordRepositoryCopies("m_media", msg.RepositoryCopiesReport{RepositoriesFolder: "/tmp/repos", ReadAt: readAt,
		Copies: []msg.RepositoryCopy{{Path: "/tmp/repos/project", OriginRemoteURL: "https://github.com/example/another"}}})
	machinesWithCopy, err := service.MachinesWithCopyOf(7)
	if err != nil {
		t.Fatal(err)
	}
	if len(machinesWithCopy) != 2 || !machinesWithCopy["m_server"] || !machinesWithCopy["m_laptop"] {
		t.Fatalf("machines with a copy of repo 7: %v, want m_server and m_laptop, and not the folder of that name on m_media", machinesWithCopy)
	}

	service.RepoStoreRepositoriesIncludingRetired = func() ([]repos.Repo, error) { return nil, errors.New("repo-store is not open in this server") }
	response = httptest.NewRecorder()
	mux.ServeHTTP(response, httptest.NewRequest("GET", "/machines/repository-copies", nil))
	var refused struct {
		Error struct{ Code string } `json:"error"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &refused); err != nil || response.Code != http.StatusInternalServerError || refused.Error.Code != "repository_copies_unavailable" {
		t.Fatalf("with no repo-store: %d %s (%v), want a JSON error", response.Code, response.Body, err)
	}
}

func TestThisServersFolderIsFiledUnderEveryLocalMachineOnly(t *testing.T) {
	harnessStore := storeWithMachines(t)
	bridgeStore := storetest.NewDatabase(t).OpenStore()
	service := &Service{Dependencies: Dependencies{
		Harness:      harness.NewManager(nil, "", "", 0, nil),
		HarnessStore: func() *machines.Store { return harnessStore },
		Store:        bridgeStore,
	}}
	folder := t.TempDir()

	service.readLocalRepositoryCopies(t.Context(), folder)

	reports, err := bridgeStore.LatestMachineRepositoryCopies()
	if err != nil {
		t.Fatal(err)
	}
	if len(reports) != 1 || reports["m_server"].RepositoriesFolder != folder || reports["m_server"].ReadAt.IsZero() {
		t.Fatalf("reports %+v, want one for m_server, the only local machine", reports)
	}
}

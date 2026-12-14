package gitactivity

import (
	"context"
	"errors"
	"fmt"

	"github.com/kayushkin/llm-bridge-server/internal/repositories/repos"
)

// RepoStoreModule is RepoDirectory and DeployLedger over the repo-store
// module in this process. It answers what repo-store's routes answered over
// HTTP: the same repos, with github_url derived from the remote as repo-store
// derives it, and the same deploys.
type RepoStoreModule struct {
	Store *repos.Store
}

// NewestDeployOfRepo is the deploy GET /deployments/latest names for the
// repo: its ledger row with the highest id.
func (module RepoStoreModule) NewestDeployOfRepo(_ context.Context, repoID int64) (LedgerDeploy, bool, error) {
	deployments, err := module.Store.ListDeployments(repoID, 1)
	if err != nil {
		return LedgerDeploy{}, false, fmt.Errorf("repo-store: reading repo %d's newest deploy: %w", repoID, err)
	}
	if len(deployments) == 0 {
		return LedgerDeploy{}, false, nil
	}
	newest := deployments[0]
	return LedgerDeploy{ID: newest.ID, CommitSHA: newest.CommitSHA, CreatedAt: newest.CreatedAt}, true, nil
}

func repoOf(repo repos.Repo) Repo {
	return Repo{ID: repo.ID, Name: repo.Name, Path: repo.Path, GitHubURL: repo.GitHubURL}
}

// Repos lists retired repos too: a path or GitHub URL a commit names still
// belongs to the repo it was made in after that repo is retired.
func (module RepoStoreModule) Repos(context.Context) ([]Repo, error) {
	repos, err := module.Store.ListRepos(repos.ListFilter{Retirement: repos.LiveAndRetiredRepos})
	if err != nil {
		return nil, fmt.Errorf("repo-store: listing repos: %w", err)
	}
	listed := make([]Repo, 0, len(repos))
	for _, repo := range repos {
		listed = append(listed, repoOf(repo))
	}
	return listed, nil
}

func (module RepoStoreModule) Repo(_ context.Context, id int64) (Repo, error) {
	repo, err := module.Store.GetRepo(id)
	if errors.Is(err, repos.ErrNotFound) {
		return Repo{}, fmt.Errorf("repo-store has no repo %d: %w", id, ErrNotFound)
	}
	if err != nil {
		return Repo{}, fmt.Errorf("repo-store: repo %d: %w", id, err)
	}
	return repoOf(*repo), nil
}

func (module RepoStoreModule) RepoByName(_ context.Context, name string) (Repo, error) {
	repo, err := module.Store.GetRepoByName(name)
	if errors.Is(err, repos.ErrNotFound) {
		return Repo{}, fmt.Errorf("repo-store has no repo named %q: %w", name, ErrNotFound)
	}
	if err != nil {
		return Repo{}, fmt.Errorf("repo-store: repo %q: %w", name, err)
	}
	return repoOf(*repo), nil
}

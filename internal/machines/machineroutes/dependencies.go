package machineroutes

import (
	"sync"

	"github.com/kayushkin/llm-bridge-server/internal/access/grantcheck"
	"github.com/kayushkin/llm-bridge-server/internal/authstoreclient"
	"github.com/kayushkin/llm-bridge-server/internal/harness"
	"github.com/kayushkin/llm-bridge-server/internal/machines"
	"github.com/kayushkin/llm-bridge-server/internal/repositories/repos"
	"github.com/kayushkin/llm-bridge-server/internal/store"
)

// Dependencies is what the machine, instance and runner routes read from the
// server that composes them.
type Dependencies struct {
	GrantChecker *grantcheck.Checker
	// AuthStore is where a credential bound to an instance must exist.
	AuthStore    func() *authstoreclient.Client
	Harness      *harness.Manager
	HarnessStore func() *machines.Store
	Store        *store.Store
	// RepoStoreRepositoriesIncludingRetired lists repo-store's repositories,
	// retired ones too, to match each repository copy to one: a machine may
	// still hold a copy of a retired repository. An error when repo-store is
	// not open.
	RepoStoreRepositoriesIncludingRetired func() ([]repos.Repo, error)
}

// Service answers the machine, instance and runner routes.
type Service struct {
	Dependencies

	// instanceCreation is held while the find-or-create route looks for an
	// instance and makes one, so two calls for one pair make one instance.
	instanceCreation sync.Mutex
}

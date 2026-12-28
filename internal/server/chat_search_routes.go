package server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"slices"
	"strconv"

	"github.com/kayushkin/llm-bridge-server/internal/repositories/repos"
	"github.com/kayushkin/llm-bridge-server/internal/sessions/chatsearch"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/projects"
	"github.com/kayushkin/llm-bridge/msg"
)

// chatSearchPlaces answers what a chat search's project, repository and
// machine filters name, from the modules that hold them.
type chatSearchPlaces struct{ server *Server }

// personMessages is the projects module's record of what people wrote, nil
// until the module is open.
func (s *Server) personMessages() chatsearch.PersonMessages {
	if store := s.projectGoalStore(); store != nil {
		return store
	}
	return nil
}

func (p chatSearchPlaces) SessionsFiledUnder(project string) ([]string, error) {
	store := p.server.projectGoalStore()
	if store == nil {
		return nil, errors.New("the projects module is not open")
	}
	sessionIDs, err := store.SessionsFiledUnder(project)
	if errors.Is(err, projects.ErrNotFound) || errors.Is(err, projects.ErrInvalid) {
		return nil, &chatsearch.UnknownPlaceError{Message: err.Error()}
	}
	return sessionIDs, err
}

func (p chatSearchPlaces) SessionsThatChanged(repository string) ([]string, error) {
	stores := p.server.repositories.Load()
	if stores == nil {
		return nil, errors.New("the repositories module is not open")
	}
	repo, err := repositoryNamed(stores.repos, repository)
	if err != nil {
		return nil, err
	}
	moved, err := stores.workGraph.SessionRepos(0)
	if err != nil {
		return nil, err
	}
	sessionIDs := []string{}
	for _, one := range moved {
		if one.RepoStoreID == repo.ID {
			sessionIDs = append(sessionIDs, one.SessionID)
		}
	}
	return sessionIDs, nil
}

// repositoryNamed is the repository with the id, when the text is a number,
// or the name.
func repositoryNamed(store *repos.Store, idOrName string) (*repos.Repo, error) {
	var repo *repos.Repo
	var err error
	if id, notNumber := strconv.ParseInt(idOrName, 10, 64); notNumber == nil {
		repo, err = store.GetRepo(id)
	} else {
		repo, err = store.GetRepoByName(idOrName)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil, &chatsearch.UnknownPlaceError{Message: fmt.Sprintf("no repository has the id or name %q", idOrName)}
	}
	return repo, err
}

func (p chatSearchPlaces) InstancesOn(machine string) ([]string, error) {
	instances, err := p.server.harnessStore.ListInstances()
	if err != nil {
		return nil, err
	}
	for _, instance := range instances {
		if instance.ID == machine {
			return []string{machine}, nil
		}
	}
	machines, err := p.server.harnessStore.ListMachines()
	if err != nil {
		return nil, err
	}
	at := slices.IndexFunc(machines, func(one msg.Machine) bool { return one.ID == machine || one.Name == machine })
	if at < 0 {
		return nil, &chatsearch.UnknownPlaceError{Message: fmt.Sprintf("no machine or instance has the id or name %q", machine)}
	}
	instanceIDs := []string{}
	for _, instance := range instances {
		if instance.MachineID == machines[at].ID {
			instanceIDs = append(instanceIDs, instance.ID)
		}
	}
	return instanceIDs, nil
}

// recordNamedChats records the earlier chats people named since the last
// pass. It runs after each pass of the person responses recorder, whose
// record it reads.
func (s *Server) recordNamedChats(ctx context.Context, messages *projects.Store) {
	recorded, err := s.continuationService.RecordNamedChats(ctx, messages)
	if err != nil {
		log.Printf("[session continuations] ERROR: the pass failed: %v", err)
	}
	if recorded > 0 {
		log.Printf("[session continuations] recorded %d earlier chats that messages named", recorded)
	}
}

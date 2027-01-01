package machineroutes

import (
	"context"
	"log"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/httpjson"
	"github.com/kayushkin/llm-bridge-server/internal/machines/repositorycopies"
	"github.com/kayushkin/llm-bridge-server/internal/repositories/repos"

	"github.com/kayushkin/llm-bridge/msg"
)

// Repository copies: every runner reports the git work trees under its
// user's ~/repos every 10 minutes (llm-bridge-runner), and this server reads
// its own folder on the same beat. The latest report per machine is kept and
// served by GET /machines/repository-copies, with each copy matched to
// repo-store's repository by its origin remote when it is read.

// StartRepositoryCopiesReader files runners' reports, and reads folder on
// this server's own machine every repositorycopies.ReadInterval.
func (s *Service) StartRepositoryCopiesReader(ctx context.Context, folder string) {
	if s.HarnessStore() == nil {
		log.Printf("[repository-copies] no harness store; repository copies are off")
		return
	}
	s.Harness.Runners().SetRepositoryCopiesReceiver(s.recordRepositoryCopies)
	go func() {
		ticker := time.NewTicker(repositorycopies.ReadInterval)
		defer ticker.Stop()
		for {
			s.readLocalRepositoryCopies(ctx, folder)
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

func (s *Service) recordRepositoryCopies(machineID string, report msg.RepositoryCopiesReport) {
	if err := s.Store.RecordMachineRepositoryCopies(machineID, report); err != nil {
		log.Printf("[repository-copies] record the report of %s: %v", machineID, err)
	}
}

// readLocalRepositoryCopies reads folder and files the report under every
// machine whose transport is local: each of them is this host.
func (s *Service) readLocalRepositoryCopies(ctx context.Context, folder string) {
	localMachineIDs, err := s.localMachineIDs()
	if err != nil {
		log.Printf("[repository-copies] list machines: %v", err)
		return
	}
	if len(localMachineIDs) == 0 {
		return
	}
	report := repositorycopies.Read(ctx, folder)
	if ctx.Err() != nil {
		return
	}
	if report.FolderReadError != "" {
		log.Printf("[repository-copies] read %s: %s", folder, report.FolderReadError)
	}
	for _, machineID := range localMachineIDs {
		s.recordRepositoryCopies(machineID, report)
	}
}

// localMachineIDs are the machines whose transport is local, each of them
// this host.
func (s *Service) localMachineIDs() ([]string, error) {
	machines, err := s.HarnessStore().ListMachines()
	if err != nil {
		return nil, err
	}
	var localMachineIDs []string
	for _, machine := range machines {
		if machine.Transport == msg.TransportLocal {
			localMachineIDs = append(localMachineIDs, machine.ID)
		}
	}
	return localMachineIDs, nil
}

// HandleMachineRepositoryCopies serves GET /machines/repository-copies:
// every machine that has reported, with its latest report, by name.
func (s *Service) HandleMachineRepositoryCopies(w http.ResponseWriter, r *http.Request) {
	machines, err := s.HarnessStore().ListMachines()
	if err != nil {
		httpjson.WriteJSONError(w, http.StatusInternalServerError, "repository_copies_unavailable", err.Error())
		return
	}
	reports, err := s.Store.LatestMachineRepositoryCopies()
	if err != nil {
		httpjson.WriteJSONError(w, http.StatusInternalServerError, "repository_copies_unavailable", err.Error())
		return
	}
	repositories, err := s.RepoStoreRepositoriesIncludingRetired()
	if err != nil {
		httpjson.WriteJSONError(w, http.StatusInternalServerError, "repository_copies_unavailable", err.Error())
		return
	}
	localMachineIDs, err := s.localMachineIDs()
	if err != nil {
		httpjson.WriteJSONError(w, http.StatusInternalServerError, "repository_copies_unavailable", err.Error())
		return
	}
	repoIDsOfRemote := repoIDsByRemote(repositories, copiesOnMachines(reports, localMachineIDs))
	runners := s.Harness.Runners()
	answer := []msg.MachineRepositoryCopies{}
	for _, machine := range machines {
		report, reported := reports[machine.ID]
		if !reported {
			continue
		}
		answer = append(answer, msg.MachineRepositoryCopies{
			MachineID:          machine.ID,
			MachineName:        machine.Name,
			Transport:          machine.Transport,
			Connected:          machine.Transport == msg.TransportLocal || runners.Get(machine.Name) != nil,
			RepositoriesFolder: report.RepositoriesFolder,
			ReadAt:             report.ReadAt,
			Copies:             matchRepositoryCopiesToRepoStore(report.Copies, repoIDsOfRemote),
			FolderReadError:    report.FolderReadError,
		})
	}
	sort.Slice(answer, func(i, j int) bool { return answer[i].MachineName < answer[j].MachineName })
	httpjson.WriteJSON(w, answer)
}

// MatchedRepositoryCopies is every machine's latest report by machine id,
// each copy's RepoID matched to repo-store by its remote as GET
// /machines/repository-copies matches it.
func (s *Service) MatchedRepositoryCopies() (map[string]msg.RepositoryCopiesReport, error) {
	reports, err := s.Store.LatestMachineRepositoryCopies()
	if err != nil {
		return nil, err
	}
	repositories, err := s.RepoStoreRepositoriesIncludingRetired()
	if err != nil {
		return nil, err
	}
	localMachineIDs, err := s.localMachineIDs()
	if err != nil {
		return nil, err
	}
	repoIDsOfRemote := repoIDsByRemote(repositories, copiesOnMachines(reports, localMachineIDs))
	for machineID, report := range reports {
		report.Copies = matchRepositoryCopiesToRepoStore(report.Copies, repoIDsOfRemote)
		reports[machineID] = report
	}
	return reports, nil
}

// MachinesWithCopyOf is the machines whose latest report holds a copy of the
// repository, by machine id. A machine whose folder could not be read when it
// last reported counts as holding none.
func (s *Service) MachinesWithCopyOf(repoID int64) (map[string]bool, error) {
	reports, err := s.MatchedRepositoryCopies()
	if err != nil {
		return nil, err
	}
	machinesWithCopy := map[string]bool{}
	for machineID, report := range reports {
		for _, repositoryCopy := range report.Copies {
			if repositoryCopy.RepoID == repoID {
				machinesWithCopy[machineID] = true
				break
			}
		}
	}
	return machinesWithCopy, nil
}

// copiesOnMachines is every copy the named machines last reported.
func copiesOnMachines(reports map[string]msg.RepositoryCopiesReport, machineIDs []string) []msg.RepositoryCopy {
	copies := []msg.RepositoryCopy{}
	for _, machineID := range machineIDs {
		copies = append(copies, reports[machineID].Copies...)
	}
	return copies
}

// repoIDsByRemote indexes repo-store's repositories by the comparable form
// of their remotes: the one repo-store records, and the origin of the clone
// at the repository's own path on this server, which differs when the clone
// pushes to a private copy of the recorded remote. serverCopies are the
// copies on this server's own machine, where repo-store's paths are. A
// remote two repositories share holds both ids.
func repoIDsByRemote(repositories []repos.Repo, serverCopies []msg.RepositoryCopy) map[string][]int64 {
	originOfPath := map[string]string{}
	for _, repositoryCopy := range serverCopies {
		originOfPath[repositoryCopy.Path] = repositoryCopy.OriginRemoteURL
	}
	index := map[string][]int64{}
	for _, repository := range repositories {
		for _, remote := range []string{comparableRemote(repository.GitRemote), comparableRemote(originOfPath[repository.Path])} {
			if remote != "" && !slices.Contains(index[remote], repository.ID) {
				index[remote] = append(index[remote], repository.ID)
			}
		}
	}
	return index
}

// matchRepositoryCopiesToRepoStore sets each copy's RepoID to the one
// repository whose remotes match its origin, and to 0 when none does or
// when two do, since nothing says which the copy is. Folder names are never
// compared: two machines may name one repository's folder differently.
func matchRepositoryCopiesToRepoStore(copies []msg.RepositoryCopy, repoIDsByRemote map[string][]int64) []msg.RepositoryCopy {
	matched := make([]msg.RepositoryCopy, len(copies))
	for index, repositoryCopy := range copies {
		repositoryCopy.RepoID = 0
		if repoIDs := repoIDsByRemote[comparableRemote(repositoryCopy.OriginRemoteURL)]; len(repoIDs) == 1 {
			repositoryCopy.RepoID = repoIDs[0]
		}
		matched[index] = repositoryCopy
	}
	return matched
}

// comparableRemote is the form two remotes are compared in: a GitHub remote,
// SSH or https, as its page address in lower case, since GitHub's names
// ignore case; any other remote with a trailing .git trimmed. Empty for no
// remote.
func comparableRemote(remote string) string {
	remote = strings.TrimSpace(remote)
	if remote == "" {
		return ""
	}
	if gitHubURL := repos.GitHubURLOfRemote(remote); gitHubURL != "" {
		return strings.ToLower(gitHubURL)
	}
	return strings.TrimSuffix(remote, ".git")
}

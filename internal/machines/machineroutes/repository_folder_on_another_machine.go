package machineroutes

import (
	"path/filepath"
	"strings"

	"github.com/kayushkin/llm-bridge/msg"
)

// MatchingRepositoryFolder is the folder on toMachineID that holds what
// folder holds on fromMachineID, by the two machines' newest reports of their
// repository copies: the same repository's copy, or the same place inside it,
// and the repositories folder itself for the repositories folder. False when
// the reports show none.
//
// A repository is matched by its origin remote and never by its folder's
// name, since two machines may name one differently. The copy there may be
// behind, or on another branch.
func (s *Service) MatchingRepositoryFolder(fromMachineID, folder, toMachineID string) (string, bool, error) {
	reports, err := s.Store.LatestMachineRepositoryCopies()
	if err != nil {
		return "", false, err
	}
	matching, found := matchingRepositoryFolder(reports[fromMachineID], folder, reports[toMachineID])
	return matching, found, nil
}

func matchingRepositoryFolder(here msg.RepositoryCopiesReport, folder string, there msg.RepositoryCopiesReport) (string, bool) {
	folder = filepath.Clean(folder)
	if here.RepositoriesFolder != "" && there.RepositoriesFolder != "" && folder == filepath.Clean(here.RepositoriesFolder) {
		return there.RepositoriesFolder, true
	}
	var copyHere *msg.RepositoryCopy
	for index := range here.Copies {
		copyPath := filepath.Clean(here.Copies[index].Path)
		if folder == copyPath || strings.HasPrefix(folder, copyPath+"/") {
			copyHere = &here.Copies[index]
			break
		}
	}
	if copyHere == nil {
		return "", false
	}
	remote := comparableRemote(copyHere.OriginRemoteURL)
	if remote == "" {
		return "", false
	}
	var copyThere *msg.RepositoryCopy
	for index := range there.Copies {
		candidate := &there.Copies[index]
		if candidate.ReadError == "" && comparableRemote(candidate.OriginRemoteURL) == remote &&
			(copyThere == nil || isCloserCopy(candidate, copyThere, copyHere.Branch)) {
			copyThere = candidate
		}
	}
	if copyThere == nil {
		return "", false
	}
	return filepath.Join(copyThere.Path, strings.TrimPrefix(folder, filepath.Clean(copyHere.Path))), true
}

// isCloserCopy orders a machine's several copies of one repository, each
// linked worktree being a copy of its own: the one on the wanted branch
// first, then the one with the shorter path, since a worktree is commonly
// named after its clone with something added.
func isCloserCopy(candidate, best *msg.RepositoryCopy, wantedBranch string) bool {
	if onBranch := candidate.Branch == wantedBranch; onBranch != (best.Branch == wantedBranch) {
		return onBranch
	}
	return len(candidate.Path) < len(best.Path)
}

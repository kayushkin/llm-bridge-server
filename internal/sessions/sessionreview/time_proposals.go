package sessionreview

import (
	"fmt"
	"time"
)

// Time proposals: a change to one slow command of one repository, for each
// time waste group that passed its kind's bar, checked later against the
// waste it aimed at. A run only opens the proposal. An agent that reads the
// command's scripts and times its parts files the draft (investigation.go),
// since counts and step labels alone say that a command is slow and never
// why. A person decides each one, as for a failure proposal.

const (
	// timeProposalAppliedRest is how long an applied time proposal stands in
	// the way of a new one for its key: until its later check's after window
	// ends.
	timeProposalAppliedRest = LaterCheckWindow + day
	// InvestigationLimit is how long a time proposal waits for an agent to
	// file its draft before it fails, so that a later run may open another.
	InvestigationLimit = 3 * day
)

// openTimeProposals opens a proposal for each time waste group that earns one
// and has no standing proposal for its key, the most seconds first, and
// points every such group at its proposal.
func (s *Service) openTimeProposals(run ReviewRun) error {
	opened := 0
	for _, group := range run.TimeWasteGroups {
		if !group.EarnsProposal {
			continue
		}
		standing, found, err := s.Store.StandingProposalForTimeWaste(group.TimeWasteKey, s.now().Add(-timeProposalAppliedRest), s.now().Add(-DismissalRest))
		if err != nil {
			return err
		}
		if found {
			if err := s.Store.SetTimeWasteGroupProposal(group, standing); err != nil {
				return err
			}
			continue
		}
		if opened == MaximumNewTimeProposalsPerRun {
			continue
		}
		proposal, err := s.Store.CreateDraftingTimeProposal(group)
		if err != nil {
			return err
		}
		if err := s.Store.SetTimeWasteGroupProposal(group, proposal); err != nil {
			return err
		}
		opened++
	}
	return nil
}

// timeLaterCheck measures a key's waste in the windows around appliedAt and
// decides.
func (s *Service) timeLaterCheck(key TimeWasteKey, fixKind FixKind, appliedAt time.Time) (TimeLaterCheck, error) {
	now := s.now()
	beforeStart, beforeEnd, afterStart, afterEnd := timeLaterCheckWindows(appliedAt)
	beforeWindow, err := s.readWasteWindow(beforeStart, beforeEnd)
	if err != nil {
		return TimeLaterCheck{}, err
	}
	afterWindow := wasteWindow{}
	if now.After(afterStart) {
		if afterWindow, err = s.readWasteWindow(afterStart, afterEnd); err != nil {
			return TimeLaterCheck{}, err
		}
	}
	beforeSamples, beforeLost := timeLaterCheckSamples(key, beforeWindow)
	afterSamples, afterLost := timeLaterCheckSamples(key, afterWindow)
	earliest, found, err := s.Store.EarliestProfiledEventAt()
	if err != nil {
		return TimeLaterCheck{}, err
	}
	return decideTimeLaterCheck(timeLaterCheckInputs{key: key, fixKind: fixKind, now: now, earliestCover: earliest, coverFound: found,
		before:        TimeLaterCheckWindow{Start: beforeStart, End: beforeEnd, LostSeconds: beforeLost},
		after:         TimeLaterCheckWindow{Start: afterStart, End: afterEnd, LostSeconds: afterLost},
		beforeSamples: beforeSamples, afterSamples: afterSamples}), nil
}

// displayNames names repositories and machines by id for an answer. Names are
// for a reader only: nothing reads a name back to find a record.
type displayNames struct {
	repositories map[int64]string
	machines     map[string]string
}

func (s *Service) readDisplayNames() (displayNames, error) {
	repositories, err := s.Sources.RepositoryNames()
	if err != nil {
		return displayNames{}, fmt.Errorf("read repo-store's names: %w", err)
	}
	machines, err := s.Sources.MachineNames()
	if err != nil {
		return displayNames{}, fmt.Errorf("read harness-store's machine names: %w", err)
	}
	return displayNames{repositories: repositories, machines: machines}, nil
}

func (names displayNames) nameTimeWasteGroups(groups []TimeWasteGroup) {
	for index := range groups {
		groups[index].RepositoryName = names.repositories[groups[index].RepositoryID]
		groups[index].MachineName = names.machines[groups[index].MachineID]
	}
}

func (names displayNames) nameProposal(proposal *ChangeProposal) {
	if proposal.TimeWaste != nil {
		proposal.TimeWaste.RepositoryName = names.repositories[proposal.TimeWaste.RepositoryID]
		proposal.TimeWaste.MachineName = names.machines[proposal.TimeWaste.MachineID]
	}
}

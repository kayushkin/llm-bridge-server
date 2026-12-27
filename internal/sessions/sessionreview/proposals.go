package sessionreview

import (
	"context"
	"fmt"
	"time"
)

// ReadProposal answers one proposal, its draft settled if its operation has
// ended, and its later check worked out if it was applied.
func (s *Service) ReadProposal(ctx context.Context, id string) (ChangeProposal, error) {
	proposal, err := s.Store.GetProposal(id)
	if err != nil {
		return ChangeProposal{}, err
	}
	names, err := s.readDisplayNames()
	if err != nil {
		return ChangeProposal{}, err
	}
	return s.settleAndCheck(ctx, proposal, names)
}

// ListProposals answers the matching proposals, each read as ReadProposal
// reads one.
func (s *Service) ListProposals(ctx context.Context, filter ProposalFilter) ([]ChangeProposal, error) {
	proposals, err := s.Store.ListProposals(filter)
	if err != nil {
		return nil, err
	}
	names, err := s.readDisplayNames()
	if err != nil {
		return nil, err
	}
	for index, proposal := range proposals {
		if proposals[index], err = s.settleAndCheck(ctx, proposal, names); err != nil {
			return nil, err
		}
	}
	return proposals, nil
}

func (s *Service) settleAndCheck(ctx context.Context, proposal ChangeProposal, names displayNames) (ChangeProposal, error) {
	proposal, err := s.settleDraft(ctx, proposal)
	if err != nil {
		return ChangeProposal{}, fmt.Errorf("settle the draft of %s: %w", proposal.ID, err)
	}
	names.nameProposal(&proposal)
	if proposal.State != ProposalApplied || proposal.Applied == nil || proposal.Draft == nil {
		return proposal, nil
	}
	if proposal.TimeWaste != nil {
		check, err := s.timeLaterCheck(proposal.TimeWaste.TimeWasteKey, proposal.Draft.FixKind, proposal.Applied.At)
		if err != nil {
			return ChangeProposal{}, fmt.Errorf("the later check of %s: %w", proposal.ID, err)
		}
		proposal.TimeLaterCheck = &check
		return proposal, nil
	}
	check, err := s.laterCheck(proposal.FailureKind, proposal.Draft.FixKind, proposal.Applied.At)
	if err != nil {
		return ChangeProposal{}, fmt.Errorf("the later check of %s: %w", proposal.ID, err)
	}
	proposal.LaterCheck = &check
	return proposal, nil
}

// laterCheck counts the two windows around appliedAt and decides.
func (s *Service) laterCheck(kind FailureKind, fixKind FixKind, appliedAt time.Time) (LaterCheck, error) {
	now := s.now()
	before, err := s.countWindow(kind, appliedAt.Add(-LaterCheckWindow), appliedAt, now)
	if err != nil {
		return LaterCheck{}, err
	}
	after, err := s.countWindow(kind, appliedAt, appliedAt.Add(LaterCheckWindow), now)
	if err != nil {
		return LaterCheck{}, err
	}
	earliest, found, err := s.Store.EarliestTurnEndReviewed()
	if err != nil {
		return LaterCheck{}, err
	}
	return decideLaterCheck(laterCheckInputs{fixKind: fixKind, appliedAt: appliedAt, now: now, earliestCover: earliest,
		coverFound: found, before: before, after: after}), nil
}

// countWindow counts one window, up to now when it has not ended.
func (s *Service) countWindow(kind FailureKind, start, end, now time.Time) (LaterCheckWindowCount, error) {
	window := LaterCheckWindowCount{Start: start.UTC(), End: end.UTC()}
	countedTo := end
	if now.Before(end) {
		countedTo = now
	}
	if !countedTo.After(start) {
		return window, nil
	}
	var err error
	if window.ChatsInWindow, err = s.Chats.CountChatsWithBriefRevisionsBetween(start, countedTo); err != nil {
		return LaterCheckWindowCount{}, fmt.Errorf("count the chats: %w", err)
	}
	if window.ChatsWithFailure, err = s.Store.CountChatsWithFailureBetween(kind, start, countedTo); err != nil {
		return LaterCheckWindowCount{}, err
	}
	return window, nil
}

// AcceptProposal records a person's acceptance. The caller has checked that
// decidedBy is a person acting under their own sign-in.
func (s *Service) AcceptProposal(ctx context.Context, id, decidedBy, note string) (ChangeProposal, error) {
	proposal, err := s.ReadProposal(ctx, id)
	if err != nil {
		return ChangeProposal{}, err
	}
	if err := s.Store.AcceptProposal(proposal, decidedBy, note); err != nil {
		return proposal, err
	}
	return s.ReadProposal(ctx, id)
}

// DismissProposal records a person's dismissal, with their reason.
func (s *Service) DismissProposal(ctx context.Context, id, decidedBy, reason string) (ChangeProposal, error) {
	proposal, err := s.ReadProposal(ctx, id)
	if err != nil {
		return ChangeProposal{}, err
	}
	if err := s.Store.DismissProposal(proposal, decidedBy, reason); err != nil {
		return proposal, err
	}
	return s.ReadProposal(ctx, id)
}

// RecordApplied records the change made for an accepted proposal. Its time
// starts the later check's windows.
func (s *Service) RecordApplied(ctx context.Context, id string, applied AppliedChange) (ChangeProposal, error) {
	proposal, err := s.ReadProposal(ctx, id)
	if err != nil {
		return ChangeProposal{}, err
	}
	if err := s.Store.RecordProposalApplied(proposal, applied); err != nil {
		return proposal, err
	}
	return s.ReadProposal(ctx, id)
}

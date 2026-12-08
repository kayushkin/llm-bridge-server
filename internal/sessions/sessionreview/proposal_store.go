package sessionreview

import (
	"database/sql"
	"errors"
	"time"

	"github.com/kayushkin/llm-bridge-server/postgresstorage"
)

// ChangeProposal is a change proposed for one failure kind. Nothing here
// changes a prompt, a skill or code: a person reads it, decides, and records
// the change they made.
type ChangeProposal struct {
	ID             string        `json:"id"`
	FailureKind    FailureKind   `json:"failure_kind"`
	FailureGroupID string        `json:"failure_group_id"`
	State          ProposalState `json:"state"`
	OperationID    string        `json:"operation_id,omitempty"`
	// Draft is the proposed change, present from proposed on.
	Draft *ProposalDraft `json:"draft,omitempty"`
	// Failure is why the draft failed, present on draft_failed.
	Failure *Failure `json:"failure,omitempty"`
	// Decision is the person's acceptance or dismissal.
	Decision *ProposalDecision `json:"decision,omitempty"`
	// Applied is the change made, present on applied.
	Applied *AppliedChange `json:"applied,omitempty"`
	// LaterCheck is whether the failure fell after the change, worked out at
	// each read of an applied proposal.
	LaterCheck *LaterCheck `json:"later_check,omitempty"`
	CreatedAt  time.Time   `json:"created_at"`
	UpdatedAt  time.Time   `json:"updated_at"`

	seq int64
}

// ProposalDraft is the change as the drafting model wrote it.
type ProposalDraft struct {
	FixKind FixKind `json:"fix_kind"`
	Title   string  `json:"title"`
	// Target is where the change goes: a file, a prompt section's title, a
	// skill's name or a service.
	Target string `json:"target"`
	Body   string `json:"body"`
}

// ProposalDecision is a person's acceptance or dismissal of a proposal.
type ProposalDecision struct {
	By   string    `json:"by"`
	At   time.Time `json:"at"`
	Note string    `json:"note,omitempty"`
}

// AppliedChange is the change made for an accepted proposal.
type AppliedChange struct {
	// ChangeRef names the change: a commit as repo@sha, a prompt section's
	// id, a skill's id.
	ChangeRef  string    `json:"change_ref"`
	At         time.Time `json:"at"`
	RecordedBy string    `json:"recorded_by"`
}

const proposalColumns = `seq, failure_kind, failure_group_seq, state, operation_id, fix_kind, title, target, body,
	failure_code, failure_message, decided_by, decided_at, decision_note, applied_change_ref, applied_at, applied_recorded_by,
	created_at, updated_at`

func scanProposal(row rowScanner) (ChangeProposal, error) {
	var proposal ChangeProposal
	var groupSeq int64
	var draft ProposalDraft
	var failureCode, failureMessage string
	var decision ProposalDecision
	var decidedAt sql.NullTime
	var applied AppliedChange
	var appliedAt sql.NullTime
	err := row.Scan(&proposal.seq, &proposal.FailureKind, &groupSeq, &proposal.State, &proposal.OperationID,
		&draft.FixKind, &draft.Title, &draft.Target, &draft.Body, &failureCode, &failureMessage,
		&decision.By, &decidedAt, &decision.Note, &applied.ChangeRef, &appliedAt, &applied.RecordedBy,
		&proposal.CreatedAt, &proposal.UpdatedAt)
	if err != nil {
		return ChangeProposal{}, err
	}
	proposal.ID = postgresstorage.FormatRecordID(ChangeProposalIDPrefix, proposal.seq)
	proposal.FailureGroupID = postgresstorage.FormatRecordID(FailureGroupIDPrefix, groupSeq)
	proposal.Failure = failureOf(failureCode, failureMessage)
	if draft.FixKind != "" {
		proposal.Draft = &draft
	}
	if decidedAt.Valid {
		decision.At = decidedAt.Time
		proposal.Decision = &decision
	}
	if appliedAt.Valid {
		applied.At = appliedAt.Time
		proposal.Applied = &applied
	}
	return proposal, nil
}

// CreateDraftingProposal records a proposal for kind, started by group, whose
// draft is still to be written.
func (s *Store) CreateDraftingProposal(kind FailureKind, group FailureGroup) (ChangeProposal, error) {
	return scanProposal(s.db.QueryRow(`
		INSERT INTO change_proposals (failure_kind, failure_group_seq, state) VALUES ($1, $2, 'drafting')
		RETURNING `+proposalColumns, string(kind), group.seq))
}

// SetProposalOperation records the operation that drafts a proposal.
func (s *Store) SetProposalOperation(proposal ChangeProposal, operationID string) error {
	return expectOneRow(s.db.Exec(`
		UPDATE change_proposals SET operation_id = $2, updated_at = now() WHERE seq = $1 AND state = 'drafting'`, proposal.seq, operationID))
}

// FailProposalDraft settles a proposal still drafting as draft_failed.
func (s *Store) FailProposalDraft(proposal ChangeProposal, failure Failure) error {
	return expectOneRow(s.db.Exec(`
		UPDATE change_proposals SET state = 'draft_failed', failure_code = $2, failure_message = $3, updated_at = now()
		WHERE seq = $1 AND state = 'drafting'`, proposal.seq, failure.Code, failure.Message))
}

// CompleteProposalDraft writes the draft of a proposal still drafting and
// makes it proposed.
func (s *Store) CompleteProposalDraft(proposal ChangeProposal, draft ProposalDraft) error {
	return expectOneRow(s.db.Exec(`
		UPDATE change_proposals SET state = 'proposed', fix_kind = $2, title = $3, target = $4, body = $5, updated_at = now()
		WHERE seq = $1 AND state = 'drafting'`, proposal.seq, string(draft.FixKind), draft.Title, draft.Target, draft.Body))
}

// AcceptProposal records a person's acceptance of a proposed change.
func (s *Store) AcceptProposal(proposal ChangeProposal, decidedBy, note string) error {
	return expectOneRow(s.db.Exec(`
		UPDATE change_proposals SET state = 'accepted', decided_by = $2, decided_at = now(), decision_note = $3, updated_at = now()
		WHERE seq = $1 AND state = 'proposed'`, proposal.seq, decidedBy, note))
}

// DismissProposal records a person's dismissal of a proposal that is proposed
// or accepted and not yet applied, or whose draft failed.
func (s *Store) DismissProposal(proposal ChangeProposal, decidedBy, reason string) error {
	return expectOneRow(s.db.Exec(`
		UPDATE change_proposals SET state = 'dismissed', decided_by = $2, decided_at = now(), decision_note = $3, updated_at = now()
		WHERE seq = $1 AND state IN ('proposed', 'accepted', 'draft_failed')`, proposal.seq, decidedBy, reason))
}

// RecordProposalApplied records the change made for an accepted proposal.
func (s *Store) RecordProposalApplied(proposal ChangeProposal, applied AppliedChange) error {
	return expectOneRow(s.db.Exec(`
		UPDATE change_proposals SET state = 'applied', applied_change_ref = $2, applied_at = $3, applied_recorded_by = $4, updated_at = now()
		WHERE seq = $1 AND state = 'accepted'`, proposal.seq, applied.ChangeRef, applied.At.UTC(), applied.RecordedBy))
}

// GetProposal answers one proposal.
func (s *Store) GetProposal(id string) (ChangeProposal, error) {
	seq, err := postgresstorage.ParseRecordID(ChangeProposalIDPrefix, id)
	if err != nil {
		return ChangeProposal{}, ErrNotFound
	}
	proposal, err := scanProposal(s.db.QueryRow(`SELECT `+proposalColumns+` FROM change_proposals WHERE seq = $1`, seq))
	if errors.Is(err, sql.ErrNoRows) {
		return ChangeProposal{}, ErrNotFound
	}
	return proposal, err
}

// ProposalFilter selects proposals. The zero value selects every one.
type ProposalFilter struct {
	State       ProposalState
	FailureKind FailureKind
	// Limit caps the proposals, newest first.
	Limit int
}

// ListProposals answers the matching proposals, newest first.
func (s *Store) ListProposals(filter ProposalFilter) ([]ChangeProposal, error) {
	rows, err := s.db.Query(`
		SELECT `+proposalColumns+` FROM change_proposals
		WHERE ($1 = '' OR state = $1) AND ($2 = '' OR failure_kind = $2) ORDER BY seq DESC LIMIT $3`,
		string(filter.State), string(filter.FailureKind), filter.Limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	proposals := []ChangeProposal{}
	for rows.Next() {
		proposal, err := scanProposal(rows)
		if err != nil {
			return nil, err
		}
		proposals = append(proposals, proposal)
	}
	return proposals, rows.Err()
}

// StandingProposalForKind finds the newest proposal for kind that stands in
// the way of a new one: being drafted, waiting on a person, accepted and not
// yet applied, applied after appliedAfter (its later check has not had its
// whole window), or dismissed after dismissedAfter (a person said no, and the
// kind rests). found is false when there is none.
func (s *Store) StandingProposalForKind(kind FailureKind, appliedAfter, dismissedAfter time.Time) (ChangeProposal, bool, error) {
	proposal, err := scanProposal(s.db.QueryRow(`
		SELECT `+proposalColumns+` FROM change_proposals
		WHERE failure_kind = $1 AND (state IN ('drafting', 'proposed', 'accepted')
		   OR (state = 'applied' AND applied_at > $2) OR (state = 'dismissed' AND decided_at > $3))
		ORDER BY seq DESC LIMIT 1`, string(kind), appliedAfter.UTC(), dismissedAfter.UTC()))
	if errors.Is(err, sql.ErrNoRows) {
		return ChangeProposal{}, false, nil
	}
	if err != nil {
		return ChangeProposal{}, false, err
	}
	return proposal, true, nil
}

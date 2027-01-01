package sessionreview

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/kayushkin/llm-bridge-server/postgresstorage"
)

// ChangeProposal is a change proposed for one failure kind, or for one kind
// of wasted time in one repository, machine or harness. Nothing here changes
// a prompt, a skill or code: a person reads it, decides, and records the
// change they made.
type ChangeProposal struct {
	ID string `json:"id"`
	// FailureKind and FailureGroupID are a failure proposal's aim, absent on
	// a time proposal.
	FailureKind    FailureKind `json:"failure_kind,omitempty"`
	FailureGroupID string      `json:"failure_group_id,omitempty"`
	// TimeWaste is a time proposal's aim, absent on a failure proposal.
	TimeWaste   *ProposalTimeWaste `json:"time_waste,omitempty"`
	State       ProposalState      `json:"state"`
	OperationID string             `json:"operation_id,omitempty"`
	// Draft is the proposed change, present from proposed on.
	Draft *ProposalDraft `json:"draft,omitempty"`
	// Measurement is what the agent that drafted a time proposal measured,
	// and DraftedBy the principal it acted as; absent on a draft a model
	// wrote.
	Measurement *Measurement `json:"measurement,omitempty"`
	DraftedBy   string       `json:"drafted_by,omitempty"`
	// Failure is why the draft failed, present on draft_failed.
	Failure *Failure `json:"failure,omitempty"`
	// Acceptance is the person's acceptance, present from accepted on and
	// kept when an accepted proposal is dismissed.
	Acceptance *ProposalDecision `json:"acceptance,omitempty"`
	// Dismissal is the person's dismissal and its reason, present on
	// dismissed.
	Dismissal *ProposalDecision `json:"dismissal,omitempty"`
	// AllowedDecisions is what a person may decide on the proposal in its
	// state now, by ProposalDecisionRules.
	AllowedDecisions []ProposalDecisionKind `json:"allowed_decisions"`
	// Applied is the change made, present on applied.
	Applied *AppliedChange `json:"applied,omitempty"`
	// LaterCheck is whether the failure fell after the change, worked out at
	// each read of an applied failure proposal.
	LaterCheck *LaterCheck `json:"later_check,omitempty"`
	// TimeLaterCheck is whether the wasted time fell after the change,
	// worked out at each read of an applied time proposal.
	TimeLaterCheck *TimeLaterCheck `json:"time_later_check,omitempty"`
	CreatedAt      time.Time       `json:"created_at"`
	UpdatedAt      time.Time       `json:"updated_at"`

	seq int64
}

// ProposalTimeWaste is the time waste group a time proposal aims at, and the
// key it stands for.
type ProposalTimeWaste struct {
	GroupID      string `json:"group_id"`
	TimeWasteKey `tstype:",extends"`
	// RepositoryName and MachineName name the key for display, read when the
	// proposal is answered.
	RepositoryName string `json:"repository_name,omitempty"`
	MachineName    string `json:"machine_name,omitempty"`
}

// ProposalDraft is the change as the drafting model or the investigating
// agent wrote it.
type ProposalDraft struct {
	FixKind FixKind `json:"fix_kind"`
	Title   string  `json:"title"`
	// Target is where the change goes: a file, a prompt section's title, a
	// skill's name or a service.
	Target string `json:"target"`
	Body   string `json:"body"`
}

// ProposalDecision is one decision a person made on a proposal: who, when,
// and their note or reason.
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

// proposalSelect reads proposals with the key of the time waste group each
// time proposal aims at.
const proposalSelect = `SELECT proposal.seq, proposal.failure_kind, proposal.failure_group_seq, proposal.time_waste_group_seq, proposal.state,
	proposal.operation_id, proposal.fix_kind, proposal.title, proposal.target, proposal.body, proposal.failure_code, proposal.failure_message,
	proposal.accepted_by, proposal.accepted_at, proposal.acceptance_note, proposal.dismissed_by, proposal.dismissed_at, proposal.dismissal_reason,
	proposal.applied_change_ref, proposal.applied_at, proposal.applied_recorded_by,
	proposal.measurement, proposal.drafted_by, proposal.created_at, proposal.updated_at,
	waste.waste_kind, waste.repository_id, waste.step_kind, waste.command_name, waste.machine_id, waste.harness
	FROM change_proposals proposal LEFT JOIN time_waste_groups waste ON waste.seq = proposal.time_waste_group_seq`

func scanProposal(row rowScanner) (ChangeProposal, error) {
	var proposal ChangeProposal
	var failureGroupSeq, timeWasteGroupSeq sql.NullInt64
	var wasteKind, stepKind, commandName, machineID, harness sql.NullString
	var measurement []byte
	var repositoryID sql.NullInt64
	var draft ProposalDraft
	var failureCode, failureMessage string
	var acceptance, dismissal ProposalDecision
	var acceptedAt, dismissedAt sql.NullTime
	var applied AppliedChange
	var appliedAt sql.NullTime
	err := row.Scan(&proposal.seq, &proposal.FailureKind, &failureGroupSeq, &timeWasteGroupSeq, &proposal.State, &proposal.OperationID,
		&draft.FixKind, &draft.Title, &draft.Target, &draft.Body, &failureCode, &failureMessage,
		&acceptance.By, &acceptedAt, &acceptance.Note, &dismissal.By, &dismissedAt, &dismissal.Note, &applied.ChangeRef, &appliedAt, &applied.RecordedBy,
		&measurement, &proposal.DraftedBy, &proposal.CreatedAt, &proposal.UpdatedAt, &wasteKind, &repositoryID, &stepKind, &commandName, &machineID, &harness)
	if err != nil {
		return ChangeProposal{}, err
	}
	if measurement != nil {
		proposal.Measurement = &Measurement{}
		if err := json.Unmarshal(measurement, proposal.Measurement); err != nil {
			return ChangeProposal{}, fmt.Errorf("change proposal %d: measurement: %w", proposal.seq, err)
		}
	}
	proposal.ID = postgresstorage.FormatRecordID(ChangeProposalIDPrefix, proposal.seq)
	if failureGroupSeq.Valid {
		proposal.FailureGroupID = postgresstorage.FormatRecordID(FailureGroupIDPrefix, failureGroupSeq.Int64)
	}
	if timeWasteGroupSeq.Valid {
		proposal.TimeWaste = &ProposalTimeWaste{GroupID: postgresstorage.FormatRecordID(TimeWasteGroupIDPrefix, timeWasteGroupSeq.Int64),
			TimeWasteKey: TimeWasteKey{WasteKind: WasteKind(wasteKind.String), RepositoryID: repositoryID.Int64, StepKind: StepKind(stepKind.String),
				CommandName: commandName.String, MachineID: machineID.String, Harness: harness.String}}
	}
	proposal.Failure = failureOf(failureCode, failureMessage)
	if draft.FixKind != "" {
		proposal.Draft = &draft
	}
	if acceptedAt.Valid {
		acceptance.At = acceptedAt.Time
		proposal.Acceptance = &acceptance
	}
	if dismissedAt.Valid {
		dismissal.At = dismissedAt.Time
		proposal.Dismissal = &dismissal
	}
	proposal.AllowedDecisions = allowedDecisions(proposal.State)
	if appliedAt.Valid {
		applied.At = appliedAt.Time
		proposal.Applied = &applied
	}
	return proposal, nil
}

// CreateDraftingProposal records a proposal for kind, started by group, whose
// draft is still to be written.
func (s *Store) CreateDraftingProposal(kind FailureKind, group FailureGroup) (ChangeProposal, error) {
	var seq int64
	if err := s.db.QueryRow(`INSERT INTO change_proposals (failure_kind, failure_group_seq, state) VALUES ($1, $2, 'drafting') RETURNING seq`,
		string(kind), group.seq).Scan(&seq); err != nil {
		return ChangeProposal{}, err
	}
	return s.getProposalBySeq(seq)
}

// CreateDraftingTimeProposal records a proposal for a time waste group's key,
// started by that group, whose draft is still to be written.
func (s *Store) CreateDraftingTimeProposal(group TimeWasteGroup) (ChangeProposal, error) {
	var seq int64
	if err := s.db.QueryRow(`INSERT INTO change_proposals (failure_kind, time_waste_group_seq, state) VALUES ('', $1, 'drafting') RETURNING seq`,
		group.seq).Scan(&seq); err != nil {
		return ChangeProposal{}, err
	}
	return s.getProposalBySeq(seq)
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

// CompleteInvestigatedDraft writes the draft an agent filed for a proposal
// still drafting, with what it measured, and makes it proposed.
func (s *Store) CompleteInvestigatedDraft(proposal ChangeProposal, draft ProposalDraft, measurement Measurement, draftedBy string) error {
	encoded, err := json.Marshal(measurement)
	if err != nil {
		return err
	}
	return expectOneRow(s.db.Exec(`
		UPDATE change_proposals SET state = 'proposed', fix_kind = $2, title = $3, target = $4, body = $5, measurement = $6, drafted_by = $7,
			updated_at = now()
		WHERE seq = $1 AND state = 'drafting'`, proposal.seq, string(draft.FixKind), draft.Title, draft.Target, draft.Body, encoded, draftedBy))
}

// AcceptProposal records a person's acceptance of a proposed change.
func (s *Store) AcceptProposal(proposal ChangeProposal, decidedBy, note string) error {
	return expectOneRow(s.db.Exec(`
		UPDATE change_proposals SET state = 'accepted', accepted_by = $2, accepted_at = now(), acceptance_note = $3, updated_at = now()
		WHERE seq = $1 AND state = ANY($4::text[])`, proposal.seq, decidedBy, note, statesAllowing(DecisionAccept)))
}

// DismissProposal records a person's dismissal of a proposal in a state
// ProposalDecisionRules allows it from, keeping any acceptance before it.
func (s *Store) DismissProposal(proposal ChangeProposal, decidedBy, reason string) error {
	return expectOneRow(s.db.Exec(`
		UPDATE change_proposals SET state = 'dismissed', dismissed_by = $2, dismissed_at = now(), dismissal_reason = $3, updated_at = now()
		WHERE seq = $1 AND state = ANY($4::text[])`, proposal.seq, decidedBy, reason, statesAllowing(DecisionDismiss)))
}

// RecordProposalApplied records the change made for an accepted proposal.
func (s *Store) RecordProposalApplied(proposal ChangeProposal, applied AppliedChange) error {
	return expectOneRow(s.db.Exec(`
		UPDATE change_proposals SET state = 'applied', applied_change_ref = $2, applied_at = $3, applied_recorded_by = $4, updated_at = now()
		WHERE seq = $1 AND state = ANY($5::text[])`, proposal.seq, applied.ChangeRef, applied.At.UTC(), applied.RecordedBy,
		statesAllowing(DecisionRecordApplied)))
}

// GetProposal answers one proposal.
func (s *Store) GetProposal(id string) (ChangeProposal, error) {
	seq, err := postgresstorage.ParseRecordID(ChangeProposalIDPrefix, id)
	if err != nil {
		return ChangeProposal{}, ErrNotFound
	}
	return s.getProposalBySeq(seq)
}

func (s *Store) getProposalBySeq(seq int64) (ChangeProposal, error) {
	proposal, err := scanProposal(s.db.QueryRow(proposalSelect+` WHERE proposal.seq = $1`, seq))
	if errors.Is(err, sql.ErrNoRows) {
		return ChangeProposal{}, ErrNotFound
	}
	return proposal, err
}

// ProposalFilter selects proposals. The zero value selects every one.
type ProposalFilter struct {
	State       ProposalState
	FailureKind FailureKind
	WasteKind   WasteKind
	// Limit caps the proposals, newest first.
	Limit int
}

// ListProposals answers the matching proposals, newest first.
func (s *Store) ListProposals(filter ProposalFilter) ([]ChangeProposal, error) {
	rows, err := s.db.Query(proposalSelect+`
		WHERE ($1 = '' OR proposal.state = $1) AND ($2 = '' OR proposal.failure_kind = $2) AND ($3 = '' OR waste.waste_kind = $3)
		ORDER BY proposal.seq DESC LIMIT $4`,
		string(filter.State), string(filter.FailureKind), string(filter.WasteKind), filter.Limit)
	if err != nil {
		return nil, err
	}
	return collectProposals(rows)
}

func collectProposals(rows *sql.Rows) ([]ChangeProposal, error) {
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
	return s.standingProposal(s.db.QueryRow(proposalSelect+`
		WHERE proposal.failure_kind = $1 AND `+proposalStands("$2", "$3")+`
		ORDER BY proposal.seq DESC LIMIT 1`, string(kind), appliedAfter.UTC(), dismissedAfter.UTC()))
}

// StandingProposalForTimeWaste finds the newest time proposal for key that
// stands in the way of a new one, by the same rules as
// StandingProposalForKind.
func (s *Store) StandingProposalForTimeWaste(key TimeWasteKey, appliedAfter, dismissedAfter time.Time) (ChangeProposal, bool, error) {
	return s.standingProposal(s.db.QueryRow(proposalSelect+`
		WHERE waste.waste_kind = $1 AND waste.repository_id = $2 AND waste.step_kind = $3 AND waste.command_name = $4 AND waste.machine_id = $5
		  AND waste.harness = $6 AND `+proposalStands("$7", "$8")+`
		ORDER BY proposal.seq DESC LIMIT 1`, string(key.WasteKind), key.RepositoryID, string(key.StepKind), key.CommandName, key.MachineID, key.Harness,
		appliedAfter.UTC(), dismissedAfter.UTC()))
}

// proposalStands is the condition on a proposal that stands: being drafted,
// waiting on a person, accepted and not applied, applied after the time in
// parameter appliedAfter, or dismissed after the one in dismissedAfter.
func proposalStands(appliedAfter, dismissedAfter string) string {
	return `(proposal.state IN ('drafting', 'proposed', 'accepted')
	OR (proposal.state = 'applied' AND proposal.applied_at > ` + appliedAfter + `) OR (proposal.state = 'dismissed' AND proposal.dismissed_at > ` + dismissedAfter + `))`
}

func (s *Store) standingProposal(row *sql.Row) (ChangeProposal, bool, error) {
	proposal, err := scanProposal(row)
	if errors.Is(err, sql.ErrNoRows) {
		return ChangeProposal{}, false, nil
	}
	if err != nil {
		return ChangeProposal{}, false, err
	}
	return proposal, true, nil
}

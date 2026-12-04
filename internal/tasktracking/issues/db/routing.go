package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/model"
	"github.com/kayushkin/llm-bridge-server/postgresstorage"
)

// Support duty, staged routing and routing holds: the rows and the writes
// that must be atomic. Who is eligible, and who is chosen, is decided by the
// API, which asks principal-store and grant-store; the store checks only what
// it owns: the settings revision, the activation sequence, the card's
// assignments and the open hold.

// The id prefixes of the five kinds of record.
const (
	DutyClaimIDPrefix             = "duty_claim"
	RoutingPolicyIDPrefix         = "routing_policy"
	RoutingPolicyRevisionIDPrefix = "routing_policy_revision"
	RoutingDecisionIDPrefix       = "routing_decision"
	RoutingHoldIDPrefix           = "routing_hold"
)

var (
	// ErrDutySettingsChanged refuses a settings write made on an old revision.
	ErrDutySettingsChanged = errors.New("the board's duty settings changed; reload before setting them")
	// ErrDutyNotEnabled refuses a claim on a board whose duty is off.
	ErrDutyNotEnabled = errors.New("duty is not enabled on this board")
	// ErrRoutingActivationChanged refuses a switch made on an old activation.
	ErrRoutingActivationChanged = errors.New("the board's routing policy was switched since it was read; reload before switching it")
	// ErrRoutingPolicyNotActive refuses switching off a policy that is off.
	ErrRoutingPolicyNotActive = errors.New("the board's routing policy is not active")
)

// ============================ Duty settings ============================

func dutySettingsIn(run executor, boardID string) (*model.DutySettings, error) {
	settings := &model.DutySettings{}
	err := run.QueryRow(
		`SELECT board_id, revision, enabled, heartbeat_ttl_seconds, set_by, created_at
		 FROM duty_settings_revisions WHERE board_id = ? ORDER BY revision DESC LIMIT 1`, boardID,
	).Scan(&settings.BoardID, &settings.Revision, &settings.Enabled, &settings.HeartbeatTTLSeconds, &settings.SetBy, &settings.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return settings, nil
}

// DutySettingsOfBoard is the board's duty settings in force, or nil when it
// never had any.
func (s *Store) DutySettingsOfBoard(boardID string) (*model.DutySettings, error) {
	return dutySettingsIn(s.db, boardID)
}

// SetDutySettings writes the board's next settings revision, when the
// revision in force is still expectedRevision (0 for a board with none).
func (s *Store) SetDutySettings(boardID string, expectedRevision int64, enabled bool, heartbeatTTLSeconds int64, setBy string, at time.Time) (*model.DutySettings, error) {
	var written *model.DutySettings
	err := s.db.writeImmediately(func(run executor) error {
		current, err := dutySettingsIn(run, boardID)
		if err != nil {
			return err
		}
		var currentRevision int64
		if current != nil {
			currentRevision = current.Revision
		}
		if currentRevision != expectedRevision {
			return ErrDutySettingsChanged
		}
		written = &model.DutySettings{
			BoardID: boardID, Revision: currentRevision + 1, Enabled: enabled,
			HeartbeatTTLSeconds: heartbeatTTLSeconds, SetBy: setBy, CreatedAt: storedTime(at),
		}
		_, err = run.Exec(
			`INSERT INTO duty_settings_revisions (board_id, revision, enabled, heartbeat_ttl_seconds, set_by, created_at)
			 VALUES (?, ?, ?, ?, ?, ?)`,
			written.BoardID, written.Revision, written.Enabled, written.HeartbeatTTLSeconds, written.SetBy, written.CreatedAt,
		)
		return err
	})
	if err != nil {
		return nil, err
	}
	return written, nil
}

// ============================ Duty claims ============================

const dutyClaimColumns = `seq, board_id, principal_id, claimed_at, last_heartbeat_at, ended_at, end_reason, ended_by`

func scanDutyClaim(r scanner) (model.DutyClaim, error) {
	var claim model.DutyClaim
	var sequence int64
	var endedAt sql.NullTime
	var endReason string
	if err := r.Scan(&sequence, &claim.BoardID, &claim.PrincipalID, &claim.ClaimedAt, &claim.LastHeartbeatAt, &endedAt, &endReason, &claim.EndedBy); err != nil {
		return claim, err
	}
	claim.ID = postgresstorage.FormatRecordID(DutyClaimIDPrefix, sequence)
	if endedAt.Valid {
		ended := endedAt.Time
		claim.EndedAt = &ended
	}
	claim.EndReason = model.DutyClaimEndReason(endReason)
	return claim, nil
}

func queryDutyClaims(run executor, query string, arguments ...any) ([]model.DutyClaim, error) {
	rows, err := run.Query(query, arguments...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	claims := []model.DutyClaim{}
	for rows.Next() {
		claim, err := scanDutyClaim(rows)
		if err != nil {
			return nil, err
		}
		claims = append(claims, claim)
	}
	return claims, rows.Err()
}

func dutyClaimIn(run executor, claimID string) (*model.DutyClaim, int64, error) {
	sequence, err := postgresstorage.ParseRecordID(DutyClaimIDPrefix, claimID)
	if err != nil {
		return nil, 0, ErrNotFound
	}
	claim, err := scanDutyClaim(run.QueryRow(`SELECT `+dutyClaimColumns+` FROM duty_claims WHERE seq = ?`, sequence))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, 0, ErrNotFound
	}
	if err != nil {
		return nil, 0, err
	}
	return &claim, sequence, nil
}

// GetDutyClaim reads one claim by id.
func (s *Store) GetDutyClaim(claimID string) (*model.DutyClaim, error) {
	claim, _, err := dutyClaimIn(s.db, claimID)
	return claim, err
}

// OpenDutyClaimsOfBoard is every claim on the board that has not ended,
// oldest first. Whether each still counts is for the reader to derive.
func (s *Store) OpenDutyClaimsOfBoard(boardID string) ([]model.DutyClaim, error) {
	return queryDutyClaims(s.db, `SELECT `+dutyClaimColumns+` FROM duty_claims WHERE board_id = ? AND ended_at IS NULL ORDER BY seq ASC`, boardID)
}

// EndedDutyClaimsOfBoard is the board's ended claims, newest first, at most
// limit of them.
func (s *Store) EndedDutyClaimsOfBoard(boardID string, limit int) ([]model.DutyClaim, error) {
	return queryDutyClaims(s.db, `SELECT `+dutyClaimColumns+` FROM duty_claims WHERE board_id = ? AND ended_at IS NOT NULL ORDER BY seq DESC LIMIT ?`, boardID, limit)
}

func endDutyClaimIn(run executor, sequence int64, reason model.DutyClaimEndReason, endedBy string, at time.Time) error {
	_, err := run.Exec(`UPDATE duty_claims SET ended_at = ?, end_reason = ?, ended_by = ? WHERE seq = ? AND ended_at IS NULL`,
		storedTime(at), string(reason), endedBy, sequence)
	return err
}

// DutyClaimed is what ClaimDuty did.
type DutyClaimed struct {
	Claim model.DutyClaim
	// Created is false when the principal already held a claim that still
	// counted: that claim's heartbeat was refreshed and it is the answer.
	Created bool
	// Expired is the principal's earlier claim this call found past the
	// heartbeat time and ended, when there was one.
	Expired *model.DutyClaim
}

// ClaimDuty puts principalID on duty on the board at the moment at. The
// board's duty must be on. A claim of theirs that still counts is refreshed
// and answered; one past the heartbeat time is ended as expired and a new one
// made, so a claim's claimed_at is always the start of one unbroken stretch.
func (s *Store) ClaimDuty(boardID, principalID string, at time.Time) (*DutyClaimed, error) {
	at = storedTime(at)
	var claimed *DutyClaimed
	err := s.db.writeImmediately(func(run executor) error {
		settings, err := dutySettingsIn(run, boardID)
		if err != nil {
			return err
		}
		if settings == nil || !settings.Enabled {
			return ErrDutyNotEnabled
		}
		claimed = &DutyClaimed{}
		var sequence int64
		open, err := scanDutyClaim(run.QueryRow(`SELECT `+dutyClaimColumns+` FROM duty_claims WHERE board_id = ? AND principal_id = ? AND ended_at IS NULL`, boardID, principalID))
		switch {
		case errors.Is(err, sql.ErrNoRows):
		case err != nil:
			return err
		default:
			sequence, err = postgresstorage.ParseRecordID(DutyClaimIDPrefix, open.ID)
			if err != nil {
				return err
			}
			if !open.ExpiredAt(at, settings.HeartbeatTTLSeconds) {
				if _, err := run.Exec(`UPDATE duty_claims SET last_heartbeat_at = ? WHERE seq = ?`, at, sequence); err != nil {
					return err
				}
				open.LastHeartbeatAt = at
				claimed.Claim = open
				return nil
			}
			if err := endDutyClaimIn(run, sequence, model.DutyClaimEndExpired, "", at); err != nil {
				return err
			}
			open.EndedAt, open.EndReason = &at, model.DutyClaimEndExpired
			claimed.Expired = &open
		}
		if err := run.QueryRow(
			`INSERT INTO duty_claims (board_id, principal_id, claimed_at, last_heartbeat_at) VALUES (?, ?, ?, ?) RETURNING seq`,
			boardID, principalID, at, at,
		).Scan(&sequence); err != nil {
			return err
		}
		claimed.Claim = model.DutyClaim{
			ID: postgresstorage.FormatRecordID(DutyClaimIDPrefix, sequence), BoardID: boardID, PrincipalID: principalID,
			ClaimedAt: at, LastHeartbeatAt: at,
		}
		claimed.Created = true
		return nil
	})
	if err != nil {
		return nil, err
	}
	return claimed, nil
}

// HeartbeatDutyClaim refreshes a claim at the moment at and answers it as it
// stands afterwards. A claim that had ended is answered unchanged. A claim
// the heartbeat finds over is ended by it and answered ended: past the
// heartbeat time in force now (expired), or on a board whose duty is off
// (duty_switched_off). The caller reads EndedAt to tell which happened.
func (s *Store) HeartbeatDutyClaim(claimID string, at time.Time) (*model.DutyClaim, error) {
	at = storedTime(at)
	var answer *model.DutyClaim
	err := s.db.writeImmediately(func(run executor) error {
		claim, sequence, err := dutyClaimIn(run, claimID)
		if err != nil {
			return err
		}
		answer = claim
		if claim.EndedAt != nil {
			return nil
		}
		settings, err := dutySettingsIn(run, claim.BoardID)
		if err != nil {
			return err
		}
		end := model.DutyClaimEndReason("")
		switch {
		case settings == nil || !settings.Enabled:
			end = model.DutyClaimEndDutySwitchedOff
		case claim.ExpiredAt(at, settings.HeartbeatTTLSeconds):
			end = model.DutyClaimEndExpired
		}
		if end != "" {
			if err := endDutyClaimIn(run, sequence, end, "", at); err != nil {
				return err
			}
			claim.EndedAt, claim.EndReason = &at, end
			return nil
		}
		if _, err := run.Exec(`UPDATE duty_claims SET last_heartbeat_at = ? WHERE seq = ?`, at, sequence); err != nil {
			return err
		}
		claim.LastHeartbeatAt = at
		return nil
	})
	if err != nil {
		return nil, err
	}
	return answer, nil
}

// EndDutyClaim ends a claim for reason. ended reports whether this call ended
// it: a claim already ended is answered as it was, with its first reason.
func (s *Store) EndDutyClaim(claimID string, reason model.DutyClaimEndReason, endedBy string, at time.Time) (claim *model.DutyClaim, ended bool, err error) {
	at = storedTime(at)
	err = s.db.writeImmediately(func(run executor) error {
		var sequence int64
		claim, sequence, err = dutyClaimIn(run, claimID)
		if err != nil {
			return err
		}
		if claim.EndedAt != nil {
			return nil
		}
		if err := endDutyClaimIn(run, sequence, reason, endedBy, at); err != nil {
			return err
		}
		claim.EndedAt, claim.EndReason, claim.EndedBy = &at, reason, endedBy
		ended = true
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	return claim, ended, nil
}

// ============================ Routing policy ============================

type routingPolicyRevisionRow struct {
	sequence       int64
	policySequence int64
	model.RoutingPolicyRevision
}

const routingPolicyRevisionColumns = `r.seq, r.policy_seq, p.board_id, r.revision, r.definition, r.created_by, r.created_at`
const routingPolicyRevisionTables = `routing_policy_revisions r JOIN routing_policies p ON p.seq = r.policy_seq`

func scanRoutingPolicyRevision(r scanner) (*routingPolicyRevisionRow, error) {
	row := &routingPolicyRevisionRow{}
	var definition string
	if err := r.Scan(&row.sequence, &row.policySequence, &row.BoardID, &row.Revision, &definition, &row.CreatedBy, &row.CreatedAt); err != nil {
		return nil, err
	}
	row.ID = postgresstorage.FormatRecordID(RoutingPolicyRevisionIDPrefix, row.sequence)
	row.PolicyID = postgresstorage.FormatRecordID(RoutingPolicyIDPrefix, row.policySequence)
	if err := json.Unmarshal([]byte(definition), &row.Definition); err != nil {
		return nil, fmt.Errorf("reading the stored definition of %s: %w", row.ID, err)
	}
	return row, nil
}

func routingPolicyRevisionBySequenceIn(run executor, sequence int64) (*routingPolicyRevisionRow, error) {
	row, err := scanRoutingPolicyRevision(run.QueryRow(`SELECT `+routingPolicyRevisionColumns+` FROM `+routingPolicyRevisionTables+` WHERE r.seq = ?`, sequence))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return row, err
}

func routingPolicyRevisionByIDIn(run executor, revisionID string) (*routingPolicyRevisionRow, error) {
	sequence, err := postgresstorage.ParseRecordID(RoutingPolicyRevisionIDPrefix, revisionID)
	if err != nil {
		return nil, ErrNotFound
	}
	return routingPolicyRevisionBySequenceIn(run, sequence)
}

// GetRoutingPolicyRevisionByID reads one revision by its id.
func (s *Store) GetRoutingPolicyRevisionByID(revisionID string) (*model.RoutingPolicyRevision, error) {
	row, err := routingPolicyRevisionByIDIn(s.db, revisionID)
	if err != nil {
		return nil, err
	}
	return &row.RoutingPolicyRevision, nil
}

// GetRoutingPolicyRevision reads one revision of a board's policy by number.
func (s *Store) GetRoutingPolicyRevision(boardID string, revision int64) (*model.RoutingPolicyRevision, error) {
	row, err := scanRoutingPolicyRevision(s.db.QueryRow(
		`SELECT `+routingPolicyRevisionColumns+` FROM `+routingPolicyRevisionTables+` WHERE p.board_id = ? AND r.revision = ?`, boardID, revision))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &row.RoutingPolicyRevision, nil
}

// ListRoutingPolicyRevisions is every revision of a board's policy, newest
// first.
func (s *Store) ListRoutingPolicyRevisions(boardID string) ([]model.RoutingPolicyRevision, error) {
	rows, err := s.db.Query(`SELECT `+routingPolicyRevisionColumns+` FROM `+routingPolicyRevisionTables+` WHERE p.board_id = ? ORDER BY r.revision DESC`, boardID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	revisions := []model.RoutingPolicyRevision{}
	for rows.Next() {
		row, err := scanRoutingPolicyRevision(rows)
		if err != nil {
			return nil, err
		}
		revisions = append(revisions, row.RoutingPolicyRevision)
	}
	return revisions, rows.Err()
}

// routingPolicyIn assembles a board's policy with what it does now. It
// answers nil for a board with none.
func routingPolicyIn(run executor, boardID string) (*model.RoutingPolicy, int64, error) {
	policy := &model.RoutingPolicy{BoardID: boardID}
	var sequence int64
	err := run.QueryRow(`SELECT seq, created_by, created_at FROM routing_policies WHERE board_id = ?`, boardID).Scan(&sequence, &policy.CreatedBy, &policy.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, 0, nil
	}
	if err != nil {
		return nil, 0, err
	}
	policy.ID = postgresstorage.FormatRecordID(RoutingPolicyIDPrefix, sequence)
	if err := run.QueryRow(`SELECT COALESCE(MAX(revision), 0) FROM routing_policy_revisions WHERE policy_seq = ?`, sequence).Scan(&policy.LatestRevision); err != nil {
		return nil, 0, err
	}
	activation := &model.RoutingPolicyActivation{}
	var revisionSequence sql.NullInt64
	err = run.QueryRow(
		`SELECT seq, revision_seq, activated_by, note, created_at FROM routing_policy_activations WHERE policy_seq = ? ORDER BY seq DESC LIMIT 1`, sequence,
	).Scan(&activation.Sequence, &revisionSequence, &activation.ActivatedBy, &activation.Note, &activation.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return policy, sequence, nil
	}
	if err != nil {
		return nil, 0, err
	}
	policy.LastActivation, policy.ActivationSequence = activation, activation.Sequence
	if revisionSequence.Valid {
		revision, err := routingPolicyRevisionBySequenceIn(run, revisionSequence.Int64)
		if err != nil {
			return nil, 0, err
		}
		activation.RevisionID, activation.Revision = revision.ID, revision.Revision
		policy.ActiveRevision = &revision.RoutingPolicyRevision
	}
	return policy, sequence, nil
}

// RoutingPolicyOfBoard is the board's policy and what it does now, or nil for
// a board with none.
func (s *Store) RoutingPolicyOfBoard(boardID string) (*model.RoutingPolicy, error) {
	policy, _, err := routingPolicyIn(s.db, boardID)
	return policy, err
}

// CreateRoutingPolicyRevision writes the next revision of the board's policy,
// making the policy on its first. It activates nothing.
func (s *Store) CreateRoutingPolicyRevision(boardID string, definition model.RoutingPolicyDefinition, createdBy string, at time.Time) (*model.RoutingPolicyRevision, error) {
	at = storedTime(at)
	encoded, err := json.Marshal(definition)
	if err != nil {
		return nil, err
	}
	var written *model.RoutingPolicyRevision
	err = s.db.writeImmediately(func(run executor) error {
		policy, policySequence, err := routingPolicyIn(run, boardID)
		if err != nil {
			return err
		}
		var latest int64
		if policy == nil {
			if err := run.QueryRow(`INSERT INTO routing_policies (board_id, created_by, created_at) VALUES (?, ?, ?) RETURNING seq`, boardID, createdBy, at).Scan(&policySequence); err != nil {
				return err
			}
		} else {
			latest = policy.LatestRevision
		}
		var sequence int64
		if err := run.QueryRow(
			`INSERT INTO routing_policy_revisions (policy_seq, revision, definition, created_by, created_at) VALUES (?, ?, ?, ?, ?) RETURNING seq`,
			policySequence, latest+1, string(encoded), createdBy, at,
		).Scan(&sequence); err != nil {
			return err
		}
		written = &model.RoutingPolicyRevision{
			ID:       postgresstorage.FormatRecordID(RoutingPolicyRevisionIDPrefix, sequence),
			PolicyID: postgresstorage.FormatRecordID(RoutingPolicyIDPrefix, policySequence),
			BoardID:  boardID, Revision: latest + 1, Definition: definition, CreatedBy: createdBy, CreatedAt: at,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return written, nil
}

// SwitchRoutingPolicy turns one revision of the board's policy on (revision
// above 0) or the policy off (revision 0), when the newest activation is
// still expectedActivationSequence (0 for a policy never switched). A missing
// policy or revision is ErrNotFound; switching off a policy that is off is
// ErrRoutingPolicyNotActive.
func (s *Store) SwitchRoutingPolicy(boardID string, revision, expectedActivationSequence int64, activatedBy, note string, at time.Time) (*model.RoutingPolicy, error) {
	at = storedTime(at)
	var switched *model.RoutingPolicy
	err := s.db.writeImmediately(func(run executor) error {
		policy, policySequence, err := routingPolicyIn(run, boardID)
		if err != nil {
			return err
		}
		if policy == nil {
			return ErrNotFound
		}
		if policy.ActivationSequence != expectedActivationSequence {
			return ErrRoutingActivationChanged
		}
		var revisionSequence any
		if revision > 0 {
			var sequence int64
			err := run.QueryRow(`SELECT seq FROM routing_policy_revisions WHERE policy_seq = ? AND revision = ?`, policySequence, revision).Scan(&sequence)
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			if err != nil {
				return err
			}
			revisionSequence = sequence
		} else if policy.ActiveRevision == nil {
			return ErrRoutingPolicyNotActive
		}
		if _, err := run.Exec(
			`INSERT INTO routing_policy_activations (policy_seq, revision_seq, activated_by, note, created_at) VALUES (?, ?, ?, ?, ?)`,
			policySequence, revisionSequence, activatedBy, note, at,
		); err != nil {
			return err
		}
		switched, _, err = routingPolicyIn(run, boardID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return switched, nil
}

// RoutedCountsOfRevision is how many cards each principal was assigned by the
// decisions of one policy revision: what strategy weighted divides by weight.
func (s *Store) RoutedCountsOfRevision(revisionID string) (map[string]int64, error) {
	sequence, err := postgresstorage.ParseRecordID(RoutingPolicyRevisionIDPrefix, revisionID)
	if err != nil {
		return nil, ErrNotFound
	}
	rows, err := s.db.Query(
		`SELECT chosen_principal_id, COUNT(*) FROM routing_decisions WHERE policy_revision_seq = ? AND outcome = ? GROUP BY chosen_principal_id`,
		sequence, string(model.RoutingOutcomeAssigned))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts := map[string]int64{}
	for rows.Next() {
		var principalID string
		var count int64
		if err := rows.Scan(&principalID, &count); err != nil {
			return nil, err
		}
		counts[principalID] = count
	}
	return counts, rows.Err()
}

// ============================ Routing holds ============================

type routingHoldRow struct {
	sequence                 int64
	openedByDecisionSequence int64
	model.RoutingHold
}

const routingHoldColumns = `seq, card_id, board_id, opened_by_decision_seq, opened_at, closed_at, close_reason, closed_by_decision_seq, closed_by`

func scanRoutingHold(r scanner) (*routingHoldRow, error) {
	row := &routingHoldRow{}
	var closedAt sql.NullTime
	var closeReason string
	var closedByDecisionSequence sql.NullInt64
	if err := r.Scan(&row.sequence, &row.CardID, &row.BoardID, &row.openedByDecisionSequence, &row.OpenedAt, &closedAt, &closeReason, &closedByDecisionSequence, &row.ClosedBy); err != nil {
		return nil, err
	}
	row.ID = postgresstorage.FormatRecordID(RoutingHoldIDPrefix, row.sequence)
	row.OpenedByDecisionID = postgresstorage.FormatRecordID(RoutingDecisionIDPrefix, row.openedByDecisionSequence)
	if closedAt.Valid {
		closed := closedAt.Time
		row.ClosedAt = &closed
	}
	row.CloseReason = model.RoutingHoldCloseReason(closeReason)
	if closedByDecisionSequence.Valid {
		row.ClosedByDecisionID = postgresstorage.FormatRecordID(RoutingDecisionIDPrefix, closedByDecisionSequence.Int64)
	}
	return row, nil
}

func openRoutingHoldIn(run executor, cardID, boardID string) (*routingHoldRow, error) {
	row, err := scanRoutingHold(run.QueryRow(`SELECT `+routingHoldColumns+` FROM routing_holds WHERE card_id = ? AND board_id = ? AND closed_at IS NULL`, cardID, boardID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return row, err
}

func routingHoldByIDIn(run executor, holdID string) (*routingHoldRow, error) {
	sequence, err := postgresstorage.ParseRecordID(RoutingHoldIDPrefix, holdID)
	if err != nil {
		return nil, ErrNotFound
	}
	row, err := scanRoutingHold(run.QueryRow(`SELECT `+routingHoldColumns+` FROM routing_holds WHERE seq = ?`, sequence))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return row, err
}

// GetRoutingHold reads one hold by id.
func (s *Store) GetRoutingHold(holdID string) (*model.RoutingHold, error) {
	row, err := routingHoldByIDIn(s.db, holdID)
	if err != nil {
		return nil, err
	}
	return &row.RoutingHold, nil
}

// OpenRoutingHoldOfCard is the card's open hold on the board, or nil.
func (s *Store) OpenRoutingHoldOfCard(cardID, boardID string) (*model.RoutingHold, error) {
	row, err := openRoutingHoldIn(s.db, cardID, boardID)
	if err != nil || row == nil {
		return nil, err
	}
	return &row.RoutingHold, nil
}

// ListRoutingHoldsOfBoard is the board's holds: the open ones oldest first,
// so the card that has waited longest is looked at first, or with openOnly
// false every hold, newest first. At most limit of them.
func (s *Store) ListRoutingHoldsOfBoard(boardID string, openOnly bool, limit int) ([]model.RoutingHold, error) {
	query := `SELECT ` + routingHoldColumns + ` FROM routing_holds WHERE board_id = ?`
	if openOnly {
		query += ` AND closed_at IS NULL ORDER BY seq ASC`
	} else {
		query += ` ORDER BY seq DESC`
	}
	rows, err := s.db.Query(query+` LIMIT ?`, boardID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	holds := []model.RoutingHold{}
	for rows.Next() {
		row, err := scanRoutingHold(rows)
		if err != nil {
			return nil, err
		}
		holds = append(holds, row.RoutingHold)
	}
	return holds, rows.Err()
}

// CountOpenRoutingHoldsOfBoard is how many cards wait on the board.
func (s *Store) CountOpenRoutingHoldsOfBoard(boardID string) (int, error) {
	var count int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM routing_holds WHERE board_id = ? AND closed_at IS NULL`, boardID).Scan(&count)
	return count, err
}

func closeRoutingHoldIn(run executor, hold *routingHoldRow, reason model.RoutingHoldCloseReason, closedByDecisionSequence int64, closedBy string, at time.Time) error {
	var decision any
	if closedByDecisionSequence > 0 {
		decision = closedByDecisionSequence
	}
	if _, err := run.Exec(`UPDATE routing_holds SET closed_at = ?, close_reason = ?, closed_by_decision_seq = ?, closed_by = ? WHERE seq = ? AND closed_at IS NULL`,
		at, string(reason), decision, closedBy, hold.sequence); err != nil {
		return err
	}
	hold.ClosedAt, hold.CloseReason, hold.ClosedBy = &at, reason, closedBy
	if closedByDecisionSequence > 0 {
		hold.ClosedByDecisionID = postgresstorage.FormatRecordID(RoutingDecisionIDPrefix, closedByDecisionSequence)
	}
	return nil
}

// closeRoutingHoldsOfCardAssignedOutsideRoutingIn closes every open hold of
// a card, on any board, because someone was just put on it by something
// other than a routing decision. It runs in the transaction that wrote the
// assignment, so no hold is ever open on a card a person assigned: a hold
// waking later finds itself closed and does nothing.
func closeRoutingHoldsOfCardAssignedOutsideRoutingIn(run executor, cardID, assignedBy string, at time.Time) error {
	_, err := run.Exec(`UPDATE routing_holds SET closed_at = ?, close_reason = ?, closed_by = ? WHERE card_id = ? AND closed_at IS NULL`,
		at, string(model.RoutingHoldClosedAssignedOutsideRouting), assignedBy, cardID)
	return err
}

// CancelRoutingHold closes a hold by an administrator's hand and writes the
// card event for it in the same transaction. closed reports whether this call
// closed it; a hold already closed is answered as it was.
func (s *Store) CancelRoutingHold(holdID, closedBy, note string, clockState model.ClockState, at time.Time) (hold *model.RoutingHold, event *model.CardEvent, err error) {
	at = storedTime(at)
	err = s.db.writeImmediately(func(run executor) error {
		row, err := routingHoldByIDIn(run, holdID)
		if err != nil {
			return err
		}
		hold = &row.RoutingHold
		if row.ClosedAt != nil {
			return nil
		}
		if err := closeRoutingHoldIn(run, row, model.RoutingHoldClosedCancelled, 0, closedBy, at); err != nil {
			return err
		}
		detail, err := json.Marshal(model.RoutingEventDetail{
			Source: model.RoutingEventSource, RoutingDecisionID: row.OpenedByDecisionID, RoutingHoldID: row.ID,
			Reason: string(model.RoutingHoldClosedCancelled),
		})
		if err != nil {
			return err
		}
		event, err = recordCardEventIn(run, &model.CardEvent{
			CardID: row.CardID, BoardID: row.BoardID, Kind: model.EventRoutingHoldClosed, ClockState: clockState,
			Actor: closedBy, Summary: note, Detail: detail, OccurredAt: at,
		})
		return err
	})
	if err != nil {
		return nil, nil, err
	}
	return hold, event, nil
}

// ============================ Routing decisions ============================

const routingDecisionColumns = `d.seq, d.card_id, d.board_id, d.policy_seq, d.policy_revision_seq, r.revision,
	d.trigger_kind, d.trigger_ref, d.card_event_id, d.requested_by, d.outcome, d.not_routable_reason,
	d.chosen_principal_id, d.hold_seq, d.reevaluates_decision_seq, d.evaluation, d.assignments_version, d.effect, d.created_at`
const routingDecisionTables = `routing_decisions d JOIN routing_policy_revisions r ON r.seq = d.policy_revision_seq`

func scanRoutingDecision(r scanner) (*model.RoutingDecision, error) {
	decision := &model.RoutingDecision{}
	var sequence, policySequence, revisionSequence int64
	var triggerKind, outcome, notRoutableReason, evaluation, effect string
	var holdSequence, reevaluatesSequence sql.NullInt64
	if err := r.Scan(&sequence, &decision.CardID, &decision.BoardID, &policySequence, &revisionSequence, &decision.PolicyRevision,
		&triggerKind, &decision.TriggerRef, &decision.CardEventID, &decision.RequestedBy, &outcome, &notRoutableReason,
		&decision.ChosenPrincipalID, &holdSequence, &reevaluatesSequence, &evaluation, &decision.AssignmentsVersion, &effect, &decision.CreatedAt); err != nil {
		return nil, err
	}
	decision.ID = postgresstorage.FormatRecordID(RoutingDecisionIDPrefix, sequence)
	decision.PolicyID = postgresstorage.FormatRecordID(RoutingPolicyIDPrefix, policySequence)
	decision.PolicyRevisionID = postgresstorage.FormatRecordID(RoutingPolicyRevisionIDPrefix, revisionSequence)
	decision.TriggerKind = model.RoutingTriggerKind(triggerKind)
	decision.Outcome = model.RoutingOutcome(outcome)
	decision.NotRoutableReason = model.RoutingNotRoutableReason(notRoutableReason)
	if holdSequence.Valid {
		decision.HoldID = postgresstorage.FormatRecordID(RoutingHoldIDPrefix, holdSequence.Int64)
	}
	if reevaluatesSequence.Valid {
		decision.ReevaluatesDecisionID = postgresstorage.FormatRecordID(RoutingDecisionIDPrefix, reevaluatesSequence.Int64)
	}
	if err := json.Unmarshal([]byte(evaluation), &decision.Evaluation); err != nil {
		return nil, fmt.Errorf("reading the stored evaluation of %s: %w", decision.ID, err)
	}
	if effect != "" {
		decision.Effect = json.RawMessage(effect)
	}
	return decision, nil
}

// GetRoutingDecision reads one decision by id.
func (s *Store) GetRoutingDecision(decisionID string) (*model.RoutingDecision, error) {
	sequence, err := postgresstorage.ParseRecordID(RoutingDecisionIDPrefix, decisionID)
	if err != nil {
		return nil, ErrNotFound
	}
	return routingDecisionBySequenceIn(s.db, sequence)
}

func routingDecisionBySequenceIn(run executor, sequence int64) (*model.RoutingDecision, error) {
	decision, err := scanRoutingDecision(run.QueryRow(`SELECT `+routingDecisionColumns+` FROM `+routingDecisionTables+` WHERE d.seq = ?`, sequence))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return decision, err
}

// ListRoutingDecisions is the board's decisions newest first, narrowed to one
// card when cardID is set and to those before beforeDecisionID when that is
// set. At most limit of them.
func (s *Store) ListRoutingDecisions(boardID, cardID, beforeDecisionID string, limit int) ([]model.RoutingDecision, error) {
	query := `SELECT ` + routingDecisionColumns + ` FROM ` + routingDecisionTables + ` WHERE d.board_id = ?`
	arguments := []any{boardID}
	if cardID != "" {
		query += ` AND d.card_id = ?`
		arguments = append(arguments, cardID)
	}
	if beforeDecisionID != "" {
		before, err := postgresstorage.ParseRecordID(RoutingDecisionIDPrefix, beforeDecisionID)
		if err != nil {
			return nil, fmt.Errorf("before %q is not a routing decision id", beforeDecisionID)
		}
		query += ` AND d.seq < ?`
		arguments = append(arguments, before)
	}
	rows, err := s.db.Query(query+` ORDER BY d.seq DESC LIMIT ?`, append(arguments, limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	decisions := []model.RoutingDecision{}
	for rows.Next() {
		decision, err := scanRoutingDecision(rows)
		if err != nil {
			return nil, err
		}
		decisions = append(decisions, *decision)
	}
	return decisions, rows.Err()
}

// RoutingDecisionIntent is what an evaluation proposes. ApplyRoutingDecision
// checks it against the card as it stands at the write and records what was
// actually done, which may differ from Outcome.
type RoutingDecisionIntent struct {
	CardID, BoardID  string
	PolicyRevisionID string
	TriggerKind      model.RoutingTriggerKind
	TriggerRef       string
	CardEventID      string
	RequestedBy      string
	// Outcome is the evaluation's proposal: assigned (with
	// ChosenPrincipalID), held, left_unassigned, already_assigned,
	// source_unavailable, refused_authority or card_not_routable (with
	// NotRoutableReason).
	Outcome           model.RoutingOutcome
	NotRoutableReason model.RoutingNotRoutableReason
	ChosenPrincipalID string
	// HoldID is the hold a hold_reevaluation was started for.
	HoldID     string
	Evaluation model.RoutingEvaluation
	// AssignmentsVersion is AssignmentVersion of the card's assignments as
	// the evaluation read them.
	AssignmentsVersion string
	// ClockState is what the card events of this decision record: an
	// assignment or a hold says nothing about the budget clock, so the
	// caller passes the state the card was already in.
	ClockState model.ClockState
	At         time.Time
}

// AppliedRoutingDecision is what ApplyRoutingDecision did.
type AppliedRoutingDecision struct {
	Decision model.RoutingDecision
	// Replayed is true when the same cause under the same revision had been
	// decided before: Decision is that first one and nothing was written.
	Replayed bool
	// Events are the card events written with the decision, for the caller
	// to hand to the board's message triggers once the write has committed.
	Events []*model.CardEvent
}

func assignmentsOfCardIn(run executor, cardID string) ([]model.CardAssignment, error) {
	rows, err := run.Query(`SELECT `+cardAssignmentColumns+` FROM card_assignments WHERE card_id=? ORDER BY created_at ASC, principal_id ASC`, cardID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	snapshot := []model.CardAssignment{}
	for rows.Next() {
		item, err := scanCardAssignment(rows)
		if err != nil {
			return nil, err
		}
		snapshot = append(snapshot, item)
	}
	return snapshot, rows.Err()
}

// ApplyRoutingDecision records one routing decision and does what it decided,
// in one transaction under the store's write lock, which every assignment
// write also takes. So between the checks below and the writes nothing else
// assigns the card, and two routers deciding at once write one after the
// other, the second seeing what the first did.
//
// In order:
//
//  1. The same cause under the same revision (card, board, trigger kind and
//     reference, policy revision) answers the first decision and writes
//     nothing. That is the deduplication, and it is why a retried request or
//     a second look woken by the same claim cannot assign twice.
//  2. A reevaluation whose hold has been closed records hold_already_closed
//     and does nothing: an old hold never acts on a card someone has since
//     dealt with.
//  3. For a proposal that depends on who is on the card, the assignments are
//     read again. If they are not the ones the evaluation read, the outcome
//     is assignment_changed; if they are and someone is on the card, it is
//     already_assigned. Either way nothing is assigned.
//  4. Otherwise the proposal is carried out: the assignment row and its
//     assigned event, or a hold opened, kept or closed.
//
// Every decision is a new row. A hold is opened by one decision and closed by
// another; neither earlier row is rewritten.
func (s *Store) ApplyRoutingDecision(intent RoutingDecisionIntent) (*AppliedRoutingDecision, error) {
	at := storedTime(intent.At)
	evaluation, err := json.Marshal(intent.Evaluation)
	if err != nil {
		return nil, err
	}
	if !model.ValidClockState(intent.ClockState) {
		return nil, fmt.Errorf("invalid clock_state %q", intent.ClockState)
	}
	if intent.TriggerRef == "" {
		return nil, errors.New("a routing decision needs a trigger reference: it is what a repeat is recognized by")
	}
	applied := &AppliedRoutingDecision{}
	err = s.db.writeImmediately(func(run executor) error {
		revision, err := routingPolicyRevisionByIDIn(run, intent.PolicyRevisionID)
		if err != nil {
			return fmt.Errorf("policy revision %s: %w", intent.PolicyRevisionID, err)
		}
		if revision.BoardID != intent.BoardID {
			return fmt.Errorf("policy revision %s belongs to board %s, not %s", revision.ID, revision.BoardID, intent.BoardID)
		}

		// 1. The same cause under the same revision.
		var existing int64
		err = run.QueryRow(
			`SELECT seq FROM routing_decisions WHERE card_id = ? AND board_id = ? AND trigger_kind = ? AND trigger_ref = ? AND policy_revision_seq = ?`,
			intent.CardID, intent.BoardID, string(intent.TriggerKind), intent.TriggerRef, revision.sequence,
		).Scan(&existing)
		if err == nil {
			first, err := routingDecisionBySequenceIn(run, existing)
			if err != nil {
				return err
			}
			applied.Decision, applied.Replayed = *first, true
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}

		openHold, err := openRoutingHoldIn(run, intent.CardID, intent.BoardID)
		if err != nil {
			return err
		}
		outcome, notRoutableReason, chosenPrincipalID := intent.Outcome, intent.NotRoutableReason, intent.ChosenPrincipalID
		var holdSequence, reevaluatesSequence int64

		// 2. A reevaluation is for one hold, which must still be the open one.
		if intent.TriggerKind == model.RoutingTriggerHoldReevaluation {
			reevaluated, err := routingHoldByIDIn(run, intent.HoldID)
			if err != nil {
				return fmt.Errorf("hold %s: %w", intent.HoldID, err)
			}
			if reevaluated.CardID != intent.CardID || reevaluated.BoardID != intent.BoardID {
				return fmt.Errorf("hold %s is not card %s on board %s", reevaluated.ID, intent.CardID, intent.BoardID)
			}
			holdSequence, reevaluatesSequence = reevaluated.sequence, reevaluated.openedByDecisionSequence
			if openHold == nil || openHold.sequence != reevaluated.sequence {
				outcome, notRoutableReason, chosenPrincipalID = model.RoutingOutcomeHoldAlreadyClosed, "", ""
			}
		} else if openHold != nil {
			holdSequence = openHold.sequence
		}

		// 3. Who is on the card now, against who the evaluation saw.
		snapshot, err := assignmentsOfCardIn(run, intent.CardID)
		if err != nil {
			return err
		}
		switch outcome {
		case model.RoutingOutcomeAssigned, model.RoutingOutcomeHeld, model.RoutingOutcomeLeftUnassigned, model.RoutingOutcomeAlreadyAssigned:
			switch {
			case AssignmentVersion(snapshot) != intent.AssignmentsVersion:
				outcome, chosenPrincipalID = model.RoutingOutcomeAssignmentChanged, ""
			case len(snapshot) > 0:
				outcome, chosenPrincipalID = model.RoutingOutcomeAlreadyAssigned, ""
			}
		}
		if outcome == model.RoutingOutcomeAssigned && chosenPrincipalID == "" {
			return errors.New("a routing decision that assigns must name who")
		}

		var decisionSequence int64
		if err := run.QueryRow(
			`INSERT INTO routing_decisions
			   (card_id, board_id, policy_seq, policy_revision_seq, trigger_kind, trigger_ref, card_event_id, requested_by,
			    outcome, not_routable_reason, chosen_principal_id, hold_seq, reevaluates_decision_seq, evaluation, assignments_version, created_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING seq`,
			intent.CardID, intent.BoardID, revision.policySequence, revision.sequence, string(intent.TriggerKind), intent.TriggerRef,
			intent.CardEventID, intent.RequestedBy, string(outcome), string(notRoutableReason), chosenPrincipalID,
			nullableSequence(holdSequence), nullableSequence(reevaluatesSequence), string(evaluation), intent.AssignmentsVersion, at,
		).Scan(&decisionSequence); err != nil {
			return err
		}
		decisionID := postgresstorage.FormatRecordID(RoutingDecisionIDPrefix, decisionSequence)

		recordEvent := func(kind model.EventKind, boardID, summary string, detail model.RoutingEventDetail) error {
			detail.Source, detail.RoutingDecisionID, detail.PolicyRevisionID = model.RoutingEventSource, decisionID, revision.ID
			encoded, err := json.Marshal(detail)
			if err != nil {
				return err
			}
			event, err := recordCardEventIn(run, &model.CardEvent{
				CardID: intent.CardID, BoardID: boardID, Kind: kind, ClockState: intent.ClockState,
				Actor: model.RoutingEventSource, Summary: summary, Detail: encoded, OccurredAt: at,
			})
			if err != nil {
				return err
			}
			applied.Events = append(applied.Events, event)
			return nil
		}
		closeOpenHold := func(reason model.RoutingHoldCloseReason, writeEvent bool) error {
			if openHold == nil {
				return nil
			}
			if err := closeRoutingHoldIn(run, openHold, reason, decisionSequence, "", at); err != nil {
				return err
			}
			holdSequence = openHold.sequence
			if !writeEvent {
				return nil
			}
			return recordEvent(model.EventRoutingHoldClosed, intent.BoardID, string(reason), model.RoutingEventDetail{RoutingHoldID: openHold.ID, Reason: string(reason)})
		}

		// 4. What the decision does.
		var effect string
		switch outcome {
		case model.RoutingOutcomeAssigned:
			assignment := model.CardAssignment{CardID: intent.CardID, PrincipalID: chosenPrincipalID, AssignedBy: decisionID, CreatedAt: at}
			if _, err := run.Exec(`INSERT INTO card_assignments (`+cardAssignmentColumns+`) VALUES (?, ?, ?, ?)`,
				assignment.CardID, assignment.PrincipalID, assignment.AssignedBy, assignment.CreatedAt); err != nil {
				return err
			}
			encoded, err := json.Marshal(assignment)
			if err != nil {
				return err
			}
			effect = string(encoded)
			if err := closeOpenHold(model.RoutingHoldClosedAssigned, false); err != nil {
				return err
			}
			detail := model.RoutingEventDetail{PrincipalID: chosenPrincipalID}
			if openHold != nil {
				detail.RoutingHoldID = openHold.ID
			}
			// Card-wide, like every assigned event: who is on a card is one
			// fact about it wherever it sits.
			if err := recordEvent(model.EventAssigned, "", chosenPrincipalID, detail); err != nil {
				return err
			}
		case model.RoutingOutcomeHeld:
			if openHold == nil {
				if err := run.QueryRow(
					`INSERT INTO routing_holds (card_id, board_id, opened_by_decision_seq, opened_at) VALUES (?, ?, ?, ?) RETURNING seq`,
					intent.CardID, intent.BoardID, decisionSequence, at,
				).Scan(&holdSequence); err != nil {
					return err
				}
				holdID := postgresstorage.FormatRecordID(RoutingHoldIDPrefix, holdSequence)
				if err := recordEvent(model.EventRoutingHeld, intent.BoardID, "no candidate", model.RoutingEventDetail{RoutingHoldID: holdID}); err != nil {
					return err
				}
			}
		case model.RoutingOutcomeLeftUnassigned:
			if err := closeOpenHold(model.RoutingHoldClosedPolicyLeavesUnassigned, true); err != nil {
				return err
			}
		case model.RoutingOutcomeAlreadyAssigned, model.RoutingOutcomeAssignmentChanged:
			// Every assignment write closes the card's holds itself. This
			// covers a card someone was on before its hold was opened.
			if len(snapshot) > 0 {
				if err := closeOpenHold(model.RoutingHoldClosedAssignedOutsideRouting, true); err != nil {
					return err
				}
			}
		case model.RoutingOutcomeCardNotRoutable:
			switch notRoutableReason {
			case model.RoutingCardLeftBoard:
				if err := closeOpenHold(model.RoutingHoldClosedCardLeftBoard, true); err != nil {
					return err
				}
			case model.RoutingCardFinished:
				if err := closeOpenHold(model.RoutingHoldClosedCardFinished, true); err != nil {
					return err
				}
			}
		}

		// The hold a decision opened and the assignment it wrote are known
		// only after its row has a number, so they are filled in here, in
		// the transaction that wrote the row. Once that commits the row is
		// never written again.
		if _, err := run.Exec(`UPDATE routing_decisions SET hold_seq = ?, effect = ? WHERE seq = ?`, nullableSequence(holdSequence), effect, decisionSequence); err != nil {
			return err
		}
		decision, err := routingDecisionBySequenceIn(run, decisionSequence)
		if err != nil {
			return err
		}
		applied.Decision = *decision
		return nil
	})
	if err != nil {
		return nil, err
	}
	return applied, nil
}

func nullableSequence(sequence int64) any {
	if sequence == 0 {
		return nil
	}
	return sequence
}

// RoutingDecisionForTrigger is the decision already recorded for one cause
// under one policy revision, or nil when there is none. A caller asks before
// it evaluates, so a repeat is answered from the record even when an owner
// the evaluation would ask cannot answer now.
func (s *Store) RoutingDecisionForTrigger(cardID, boardID string, triggerKind model.RoutingTriggerKind, triggerRef, policyRevisionID string) (*model.RoutingDecision, error) {
	revisionSequence, err := postgresstorage.ParseRecordID(RoutingPolicyRevisionIDPrefix, policyRevisionID)
	if err != nil {
		return nil, ErrNotFound
	}
	decision, err := scanRoutingDecision(s.db.QueryRow(
		`SELECT `+routingDecisionColumns+` FROM `+routingDecisionTables+`
		 WHERE d.card_id = ? AND d.board_id = ? AND d.trigger_kind = ? AND d.trigger_ref = ? AND d.policy_revision_seq = ?`,
		cardID, boardID, string(triggerKind), triggerRef, revisionSequence))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return decision, err
}

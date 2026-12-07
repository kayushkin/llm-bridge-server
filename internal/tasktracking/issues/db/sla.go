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

// Contractual SLA: a board's policy, its revisions and publications, the
// tickets a window of opening times holds, and export jobs.
//
// Nothing here works out a deadline. How a ticket stands is computed by
// package slatiming from what this file reads; the store keeps only what was
// decided (a revision, a publication) and what was asked for (an export).
//
// Every time written here is the store's own clock, as a ticket's and a
// placement's are. Which revision governs a ticket is read by comparing a
// publication's time with the ticket's and the placement's, and two clocks
// could put a publication on the wrong side of a ticket opened beside it.

// The id prefixes of the four kinds of record.
const (
	SLAPolicyIDPrefix         = "sla_policy"
	SLAPolicyRevisionIDPrefix = "sla_policy_revision"
	SLAPublicationIDPrefix    = "sla_publication"
	SLAExportIDPrefix         = "sla_export"
)

var (
	// ErrSLAPublicationChanged refuses a publication or withdrawal made on
	// an old reading of the policy.
	ErrSLAPublicationChanged = errors.New("the board's SLA policy was published or withdrawn since it was read; reload before changing it")
	// ErrSLAPolicyNotPublished refuses withdrawing a policy nothing of which
	// is in force.
	ErrSLAPolicyNotPublished = errors.New("the board's SLA policy has no revision in force")
	// ErrSLARevisionAlreadyInForce refuses publishing the revision that is
	// in force already: the publication would say nothing.
	ErrSLARevisionAlreadyInForce = errors.New("that revision is the one in force")
)

// ============================ Revisions ============================

const slaPolicyRevisionSelect = `SELECT r.seq, r.policy_seq, p.board_id, r.revision, r.definition, r.note, r.created_by, r.created_at
	FROM sla_policy_revisions r JOIN sla_policies p ON p.seq = r.policy_seq`

func scanSLAPolicyRevision(r scanner) (model.SLAPolicyRevision, error) {
	var revision model.SLAPolicyRevision
	var sequence, policySequence int64
	var definition string
	if err := r.Scan(&sequence, &policySequence, &revision.BoardID, &revision.Revision, &definition, &revision.Note, &revision.CreatedBy, &revision.CreatedAt); err != nil {
		return revision, err
	}
	revision.ID = postgresstorage.FormatRecordID(SLAPolicyRevisionIDPrefix, sequence)
	revision.PolicyID = postgresstorage.FormatRecordID(SLAPolicyIDPrefix, policySequence)
	if err := json.Unmarshal([]byte(definition), &revision.Definition); err != nil {
		return revision, fmt.Errorf("reading the stored definition of %s: %w", revision.ID, err)
	}
	return revision, nil
}

// oneSLAPolicyRevision is the revision the condition names, or ErrNotFound.
func oneSLAPolicyRevision(run executor, condition string, arguments ...any) (*model.SLAPolicyRevision, error) {
	revision, err := scanSLAPolicyRevision(run.QueryRow(slaPolicyRevisionSelect+` WHERE `+condition, arguments...))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &revision, nil
}

func slaPolicyRevisionByID(run executor, revisionID string) (*model.SLAPolicyRevision, error) {
	sequence, err := postgresstorage.ParseRecordID(SLAPolicyRevisionIDPrefix, revisionID)
	if err != nil {
		return nil, ErrNotFound
	}
	return oneSLAPolicyRevision(run, `r.seq = ?`, sequence)
}

// GetSLAPolicyRevisionByID reads one revision by its id.
func (s *Store) GetSLAPolicyRevisionByID(revisionID string) (*model.SLAPolicyRevision, error) {
	return slaPolicyRevisionByID(s.db, revisionID)
}

// GetSLAPolicyRevision reads one revision of a board's policy by number.
func (s *Store) GetSLAPolicyRevision(boardID string, revision int64) (*model.SLAPolicyRevision, error) {
	return oneSLAPolicyRevision(s.db, `p.board_id = ? AND r.revision = ?`, boardID, revision)
}

// ListSLAPolicyRevisions is every revision of a board's policy, newest
// first.
func (s *Store) ListSLAPolicyRevisions(boardID string) ([]model.SLAPolicyRevision, error) {
	return queryAll(s.db, scanSLAPolicyRevision, slaPolicyRevisionSelect+` WHERE p.board_id = ? ORDER BY r.revision DESC`, boardID)
}

// ============================ Policy and publications ============================

const slaPublicationSelect = `SELECT b.seq, b.revision_seq, COALESCE(r.revision, 0), b.published_by, b.note, b.created_at
	FROM sla_policy_publications b LEFT JOIN sla_policy_revisions r ON r.seq = b.revision_seq`

func scanSLAPublication(r scanner) (model.SLAPolicyPublication, error) {
	publication := model.SLAPolicyPublication{}
	var revisionSequence sql.NullInt64
	if err := r.Scan(&publication.Sequence, &revisionSequence, &publication.Revision, &publication.PublishedBy, &publication.Note, &publication.CreatedAt); err != nil {
		return publication, err
	}
	publication.ID = postgresstorage.FormatRecordID(SLAPublicationIDPrefix, publication.Sequence)
	if revisionSequence.Valid {
		publication.RevisionID = postgresstorage.FormatRecordID(SLAPolicyRevisionIDPrefix, revisionSequence.Int64)
	}
	return publication, nil
}

// slaPolicyIn assembles a board's policy with what it promises now, and its
// sequence. The policy is nil for a board with none.
func slaPolicyIn(run executor, boardID string) (*model.SLAPolicy, int64, error) {
	policy := &model.SLAPolicy{BoardID: boardID}
	var sequence int64
	err := run.QueryRow(`SELECT p.seq, p.created_by, p.created_at, (SELECT COALESCE(MAX(r.revision), 0) FROM sla_policy_revisions r WHERE r.policy_seq = p.seq)
		FROM sla_policies p WHERE p.board_id = ?`, boardID).Scan(&sequence, &policy.CreatedBy, &policy.CreatedAt, &policy.LatestRevision)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, 0, nil
	}
	if err != nil {
		return nil, 0, err
	}
	policy.ID = postgresstorage.FormatRecordID(SLAPolicyIDPrefix, sequence)
	publication, err := scanSLAPublication(run.QueryRow(slaPublicationSelect+` WHERE b.policy_seq = ? ORDER BY b.seq DESC LIMIT 1`, sequence))
	if errors.Is(err, sql.ErrNoRows) {
		return policy, sequence, nil
	}
	if err != nil {
		return nil, 0, err
	}
	policy.LastPublication, policy.PublicationSequence = &publication, publication.Sequence
	if !publication.Withdrawn() {
		if policy.PublishedRevision, err = slaPolicyRevisionByID(run, publication.RevisionID); err != nil {
			return nil, 0, err
		}
	}
	return policy, sequence, nil
}

// SLAPolicyOfBoard is the board's policy and what it promises tickets opened
// now, or nil for a board with none.
func (s *Store) SLAPolicyOfBoard(boardID string) (*model.SLAPolicy, error) {
	policy, _, err := slaPolicyIn(s.db, boardID)
	return policy, err
}

// CreateSLAPolicyRevision writes the next revision of the board's policy,
// making the policy on its first. It publishes nothing.
func (s *Store) CreateSLAPolicyRevision(boardID string, definition model.SLAPolicyDefinition, note, createdBy string) (*model.SLAPolicyRevision, error) {
	encoded, err := json.Marshal(definition)
	if err != nil {
		return nil, err
	}
	written := &model.SLAPolicyRevision{BoardID: boardID, Definition: definition, Note: note, CreatedBy: createdBy, CreatedAt: now()}
	err = s.db.writeImmediately(func(run executor) error {
		policy, policySequence, err := slaPolicyIn(run, boardID)
		if err != nil {
			return err
		}
		if policy == nil {
			err = run.QueryRow(`INSERT INTO sla_policies (board_id, created_by, created_at) VALUES (?, ?, ?) RETURNING seq`, boardID, createdBy, written.CreatedAt).Scan(&policySequence)
		} else {
			written.Revision = policy.LatestRevision
		}
		if err != nil {
			return err
		}
		written.Revision++
		var sequence int64
		if err := run.QueryRow(
			`INSERT INTO sla_policy_revisions (policy_seq, revision, definition, note, created_by, created_at) VALUES (?, ?, ?, ?, ?, ?) RETURNING seq`,
			policySequence, written.Revision, string(encoded), note, createdBy, written.CreatedAt,
		).Scan(&sequence); err != nil {
			return err
		}
		written.ID = postgresstorage.FormatRecordID(SLAPolicyRevisionIDPrefix, sequence)
		written.PolicyID = postgresstorage.FormatRecordID(SLAPolicyIDPrefix, policySequence)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return written, nil
}

// ChangeSLAPublication publishes a revision of the board's policy or
// withdraws the policy, when the newest publication is still
// expectedPublicationSequence (0 for a policy never published). A missing
// policy or revision is ErrNotFound; withdrawing a policy with nothing in
// force is ErrSLAPolicyNotPublished, and publishing the revision in force is
// ErrSLARevisionAlreadyInForce.
//
// The publication's time is taken inside the transaction that holds the
// store's write lock, so publications are in time order as well as in
// sequence order, and "the newest publication at or before a ticket's
// opening" has one answer.
func (s *Store) ChangeSLAPublication(boardID string, change model.SLAPublicationChange, expectedPublicationSequence int64, publishedBy string) error {
	return s.db.writeImmediately(func(run executor) error {
		policy, policySequence, err := slaPolicyIn(run, boardID)
		switch {
		case err != nil:
			return err
		case policy == nil:
			return ErrNotFound
		case policy.PublicationSequence != expectedPublicationSequence:
			return ErrSLAPublicationChanged
		}
		var revisionSequence sql.NullInt64
		var note string
		switch change := change.(type) {
		case *model.PublishSLAPolicyRequest:
			note = change.Note
			err := run.QueryRow(`SELECT seq FROM sla_policy_revisions WHERE policy_seq = ? AND revision = ?`, policySequence, change.Revision).Scan(&revisionSequence)
			switch {
			case errors.Is(err, sql.ErrNoRows):
				return ErrNotFound
			case err != nil:
				return err
			case policy.PublishedRevision != nil && policy.PublishedRevision.Revision == change.Revision:
				return ErrSLARevisionAlreadyInForce
			}
		case *model.WithdrawSLAPolicyRequest:
			note = change.Note
			if policy.PublishedRevision == nil {
				return ErrSLAPolicyNotPublished
			}
		}
		at := now()
		if policy.LastPublication != nil && !at.After(policy.LastPublication.CreatedAt) {
			// Two publications in the same microsecond, or a clock that
			// stepped back: keep them in order.
			at = policy.LastPublication.CreatedAt.Add(time.Microsecond)
		}
		_, err = run.Exec(`INSERT INTO sla_policy_publications (policy_seq, revision_seq, published_by, note, created_at) VALUES (?, ?, ?, ?, ?)`,
			policySequence, revisionSequence, publishedBy, note, at)
		return err
	})
}

// SLAPublicationsOfBoard is every publication and withdrawal of the board's
// policy, oldest first: the history a ticket's governing revision is read
// from. It is empty for a board with no policy.
func (s *Store) SLAPublicationsOfBoard(boardID string) ([]model.SLAPolicyPublication, error) {
	return queryAll(s.db, scanSLAPublication,
		slaPublicationSelect+` WHERE b.policy_seq = (SELECT seq FROM sla_policies WHERE board_id = ?) ORDER BY b.seq ASC`, boardID)
}

// ============================ Tickets on a board ============================

// SLATicketOnBoard is a ticket as one board holds it.
type SLATicketOnBoard struct {
	Ticket  model.Ticket
	BoardID string
	// OpenedAt is the later of the ticket being written and the card being
	// placed on the board: the first moment the card was a ticket there.
	OpenedAt time.Time
}

const slaTicketOnBoardSelect = `SELECT t.card_id, t.requester_principal_id, t.channel, t.source_entity_type, t.source_entity_ref, t.created_at, t.updated_at,
	p.board_id, GREATEST(t.created_at, p.created_at) FROM tickets t JOIN placements p ON p.card_id = t.card_id`

func scanSLATicketOnBoard(r scanner) (SLATicketOnBoard, error) {
	var row SLATicketOnBoard
	var channel string
	if err := r.Scan(&row.Ticket.CardID, &row.Ticket.RequesterPrincipalID, &channel, &row.Ticket.SourceEntityType, &row.Ticket.SourceEntityRef,
		&row.Ticket.CreatedAt, &row.Ticket.UpdatedAt, &row.BoardID, &row.OpenedAt); err != nil {
		return row, err
	}
	row.Ticket.Channel = model.TicketChannel(channel)
	return row, nil
}

// SLATicketPlacementsOfCard is the card's ticket on every board the card
// sits on, in board order. It is empty when the card is not a ticket or is
// on no board.
func (s *Store) SLATicketPlacementsOfCard(cardID string) ([]SLATicketOnBoard, error) {
	return queryAll(s.db, scanSLATicketOnBoard, slaTicketOnBoardSelect+` WHERE t.card_id = ? ORDER BY p.board_id`, cardID)
}

// CountSLATicketsOfBoard is how many tickets on the board were opened there
// at or after from and before to.
func (s *Store) CountSLATicketsOfBoard(boardID string, from, to time.Time) (int, error) {
	var count int
	err := s.db.QueryRow(
		`SELECT COUNT(*) FROM tickets t JOIN placements p ON p.card_id = t.card_id
		 WHERE p.board_id = ? AND GREATEST(t.created_at, p.created_at) >= ? AND GREATEST(t.created_at, p.created_at) < ?`,
		boardID, storedTime(from), storedTime(to)).Scan(&count)
	return count, err
}

// ListSLATicketsOfBoard is the board's tickets opened there at or after from
// and before to, newest opened first, at most limit of them.
func (s *Store) ListSLATicketsOfBoard(boardID string, from, to time.Time, limit int) ([]SLATicketOnBoard, error) {
	return queryAll(s.db, scanSLATicketOnBoard, slaTicketOnBoardSelect+`
		 WHERE p.board_id = ? AND GREATEST(t.created_at, p.created_at) >= ? AND GREATEST(t.created_at, p.created_at) < ?
		 ORDER BY GREATEST(t.created_at, p.created_at) DESC, t.card_id ASC LIMIT ?`,
		boardID, storedTime(from), storedTime(to), limit)
}

// ============================ Exports ============================

const slaExportColumns = `seq, board_id, requested_by, opened_from, opened_to, format, state, error_code, error_detail,
	created_at, started_at, finished_at, provenance, ticket_count, content_bytes, content_sha256`

func scanSLAExport(r scanner) (model.SLAExport, error) {
	var export model.SLAExport
	var sequence int64
	var startedAt, finishedAt sql.NullTime
	var provenance string
	if err := r.Scan(&sequence, &export.BoardID, &export.RequestedBy, &export.Window.From, &export.Window.To, &export.Format, &export.State, &export.ErrorCode, &export.ErrorDetail,
		&export.CreatedAt, &startedAt, &finishedAt, &provenance, &export.TicketCount, &export.ContentBytes, &export.ContentSHA256); err != nil {
		return export, err
	}
	export.ID = postgresstorage.FormatRecordID(SLAExportIDPrefix, sequence)
	if startedAt.Valid {
		export.StartedAt = &startedAt.Time
	}
	if finishedAt.Valid {
		export.FinishedAt = &finishedAt.Time
	}
	if provenance != "" {
		export.Provenance = &model.SLAReportProvenance{}
		if err := json.Unmarshal([]byte(provenance), export.Provenance); err != nil {
			return export, fmt.Errorf("reading the stored provenance of %s: %w", export.ID, err)
		}
	}
	return export, nil
}

// oneSLAExport is the export job the statement answers, or ErrNotFound.
func oneSLAExport(run executor, statement string, arguments ...any) (*model.SLAExport, error) {
	export, err := scanSLAExport(run.QueryRow(statement, arguments...))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &export, nil
}

// CreateSLAExport records an export job as queued.
func (s *Store) CreateSLAExport(boardID, requestedBy string, window model.SLAWindow, format model.SLAExportFormat) (*model.SLAExport, error) {
	return oneSLAExport(s.db,
		`INSERT INTO sla_exports (board_id, requested_by, opened_from, opened_to, format, state, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)
		 RETURNING `+slaExportColumns,
		boardID, requestedBy, storedTime(window.From), storedTime(window.To), format, model.SLAExportQueued, now())
}

func slaExportSequence(exportID string) (int64, error) {
	sequence, err := postgresstorage.ParseRecordID(SLAExportIDPrefix, exportID)
	if err != nil {
		return 0, ErrNotFound
	}
	return sequence, nil
}

// GetSLAExport reads one export job, without its content.
func (s *Store) GetSLAExport(exportID string) (*model.SLAExport, error) {
	sequence, err := slaExportSequence(exportID)
	if err != nil {
		return nil, err
	}
	return oneSLAExport(s.db, `SELECT `+slaExportColumns+` FROM sla_exports WHERE seq = ?`, sequence)
}

// ListSLAExportsOfBoard is the board's export jobs, newest first, at most
// limit of them. A requestedBy narrows them to one person's.
func (s *Store) ListSLAExportsOfBoard(boardID, requestedBy string, limit int) ([]model.SLAExport, error) {
	return queryAll(s.db, scanSLAExport,
		`SELECT `+slaExportColumns+` FROM sla_exports WHERE board_id = ? AND (? = '' OR requested_by = ?) ORDER BY seq DESC LIMIT ?`,
		boardID, requestedBy, requestedBy, limit)
}

// moveSLAExport makes one change of state on a job that is still in one of
// the states it may be changed from, and answers the job as it then is.
// moved is false when the job had left those states already: a job is
// finished once, by whoever gets there first.
func (s *Store) moveSLAExport(exportID string, from []model.SLAExportState, assignments string, arguments ...any) (export *model.SLAExport, moved bool, err error) {
	sequence, err := slaExportSequence(exportID)
	if err != nil {
		return nil, false, err
	}
	arguments = append(arguments, sequence)
	for _, state := range from {
		arguments = append(arguments, state)
	}
	export, err = oneSLAExport(s.db,
		`UPDATE sla_exports SET `+assignments+` WHERE seq = ? AND state IN (`+placeholders(len(from))+`) RETURNING `+slaExportColumns, arguments...)
	if errors.Is(err, ErrNotFound) {
		export, err = s.GetSLAExport(exportID)
		return export, false, err
	}
	return export, err == nil, err
}

// StartSLAExport marks a queued job running.
func (s *Store) StartSLAExport(exportID string) (*model.SLAExport, bool, error) {
	return s.moveSLAExport(exportID, []model.SLAExportState{model.SLAExportQueued}, `state = ?, started_at = ?`, model.SLAExportRunning, now())
}

// CompleteSLAExport stores a running job's content and what it was computed
// from. A job that is no longer running (it was failed as interrupted while
// its rows were collected) keeps the state it has, and the content is not
// stored.
func (s *Store) CompleteSLAExport(exportID string, provenance model.SLAReportProvenance, ticketCount int, content []byte, contentSHA256 string) (*model.SLAExport, bool, error) {
	encoded, err := json.Marshal(provenance)
	if err != nil {
		return nil, false, err
	}
	return s.moveSLAExport(exportID, []model.SLAExportState{model.SLAExportRunning},
		`state = ?, finished_at = ?, provenance = ?, ticket_count = ?, content = ?, content_bytes = ?, content_sha256 = ?`,
		model.SLAExportCompleted, now(), string(encoded), ticketCount, content, int64(len(content)), contentSHA256)
}

// FailSLAExport ends a queued or running job with the reason.
func (s *Store) FailSLAExport(exportID string, code model.SLAExportErrorCode, detail string) (*model.SLAExport, bool, error) {
	return s.moveSLAExport(exportID, []model.SLAExportState{model.SLAExportQueued, model.SLAExportRunning},
		`state = ?, finished_at = ?, error_code = ?, error_detail = ?`, model.SLAExportFailed, now(), code, detail)
}

// SLAExportContent is a completed job's content. A job that is missing, or
// has none, is ErrNotFound.
func (s *Store) SLAExportContent(exportID string) ([]byte, error) {
	sequence, err := slaExportSequence(exportID)
	if err != nil {
		return nil, err
	}
	var content []byte
	err = s.db.QueryRow(`SELECT content FROM sla_exports WHERE seq = ? AND state = ?`, sequence, model.SLAExportCompleted).Scan(&content)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && content == nil) {
		return nil, ErrNotFound
	}
	return content, err
}

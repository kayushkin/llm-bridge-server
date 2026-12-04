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

type slaPolicyRevisionRow struct {
	sequence       int64
	policySequence int64
	model.SLAPolicyRevision
}

const slaPolicyRevisionColumns = `r.seq, r.policy_seq, p.board_id, r.revision, r.definition, r.note, r.created_by, r.created_at`
const slaPolicyRevisionTables = `sla_policy_revisions r JOIN sla_policies p ON p.seq = r.policy_seq`

func scanSLAPolicyRevision(r scanner) (*slaPolicyRevisionRow, error) {
	row := &slaPolicyRevisionRow{}
	var definition string
	if err := r.Scan(&row.sequence, &row.policySequence, &row.BoardID, &row.Revision, &definition, &row.Note, &row.CreatedBy, &row.CreatedAt); err != nil {
		return nil, err
	}
	row.ID = postgresstorage.FormatRecordID(SLAPolicyRevisionIDPrefix, row.sequence)
	row.PolicyID = postgresstorage.FormatRecordID(SLAPolicyIDPrefix, row.policySequence)
	if err := json.Unmarshal([]byte(definition), &row.Definition); err != nil {
		return nil, fmt.Errorf("reading the stored definition of %s: %w", row.ID, err)
	}
	return row, nil
}

func slaPolicyRevisionBySequenceIn(run executor, sequence int64) (*slaPolicyRevisionRow, error) {
	row, err := scanSLAPolicyRevision(run.QueryRow(`SELECT `+slaPolicyRevisionColumns+` FROM `+slaPolicyRevisionTables+` WHERE r.seq = ?`, sequence))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return row, err
}

// GetSLAPolicyRevisionByID reads one revision by its id.
func (s *Store) GetSLAPolicyRevisionByID(revisionID string) (*model.SLAPolicyRevision, error) {
	sequence, err := postgresstorage.ParseRecordID(SLAPolicyRevisionIDPrefix, revisionID)
	if err != nil {
		return nil, ErrNotFound
	}
	row, err := slaPolicyRevisionBySequenceIn(s.db, sequence)
	if err != nil {
		return nil, err
	}
	return &row.SLAPolicyRevision, nil
}

// GetSLAPolicyRevision reads one revision of a board's policy by number.
func (s *Store) GetSLAPolicyRevision(boardID string, revision int64) (*model.SLAPolicyRevision, error) {
	row, err := scanSLAPolicyRevision(s.db.QueryRow(
		`SELECT `+slaPolicyRevisionColumns+` FROM `+slaPolicyRevisionTables+` WHERE p.board_id = ? AND r.revision = ?`, boardID, revision))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &row.SLAPolicyRevision, nil
}

// ListSLAPolicyRevisions is every revision of a board's policy, newest
// first.
func (s *Store) ListSLAPolicyRevisions(boardID string) ([]model.SLAPolicyRevision, error) {
	rows, err := s.db.Query(`SELECT `+slaPolicyRevisionColumns+` FROM `+slaPolicyRevisionTables+` WHERE p.board_id = ? ORDER BY r.revision DESC`, boardID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	revisions := []model.SLAPolicyRevision{}
	for rows.Next() {
		row, err := scanSLAPolicyRevision(rows)
		if err != nil {
			return nil, err
		}
		revisions = append(revisions, row.SLAPolicyRevision)
	}
	return revisions, rows.Err()
}

// ============================ Policy and publications ============================

const slaPublicationColumns = `b.seq, b.revision_seq, COALESCE(r.revision, 0), b.published_by, b.note, b.created_at`
const slaPublicationTables = `sla_policy_publications b LEFT JOIN sla_policy_revisions r ON r.seq = b.revision_seq`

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

// slaPolicyIn assembles a board's policy with what it promises now. It
// answers nil for a board with none.
func slaPolicyIn(run executor, boardID string) (*model.SLAPolicy, int64, error) {
	policy := &model.SLAPolicy{BoardID: boardID}
	var sequence int64
	err := run.QueryRow(`SELECT seq, created_by, created_at FROM sla_policies WHERE board_id = ?`, boardID).Scan(&sequence, &policy.CreatedBy, &policy.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, 0, nil
	}
	if err != nil {
		return nil, 0, err
	}
	policy.ID = postgresstorage.FormatRecordID(SLAPolicyIDPrefix, sequence)
	if err := run.QueryRow(`SELECT COALESCE(MAX(revision), 0) FROM sla_policy_revisions WHERE policy_seq = ?`, sequence).Scan(&policy.LatestRevision); err != nil {
		return nil, 0, err
	}
	publication, err := scanSLAPublication(run.QueryRow(
		`SELECT `+slaPublicationColumns+` FROM `+slaPublicationTables+` WHERE b.policy_seq = ? ORDER BY b.seq DESC LIMIT 1`, sequence))
	if errors.Is(err, sql.ErrNoRows) {
		return policy, sequence, nil
	}
	if err != nil {
		return nil, 0, err
	}
	policy.LastPublication, policy.PublicationSequence = &publication, publication.Sequence
	if !publication.Withdrawn() {
		revisionSequence, err := postgresstorage.ParseRecordID(SLAPolicyRevisionIDPrefix, publication.RevisionID)
		if err != nil {
			return nil, 0, err
		}
		revision, err := slaPolicyRevisionBySequenceIn(run, revisionSequence)
		if err != nil {
			return nil, 0, err
		}
		policy.PublishedRevision = &revision.SLAPolicyRevision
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
	var written *model.SLAPolicyRevision
	err = s.db.writeImmediately(func(run executor) error {
		at := now()
		policy, policySequence, err := slaPolicyIn(run, boardID)
		if err != nil {
			return err
		}
		var latest int64
		if policy == nil {
			if err := run.QueryRow(`INSERT INTO sla_policies (board_id, created_by, created_at) VALUES (?, ?, ?) RETURNING seq`, boardID, createdBy, at).Scan(&policySequence); err != nil {
				return err
			}
		} else {
			latest = policy.LatestRevision
		}
		var sequence int64
		if err := run.QueryRow(
			`INSERT INTO sla_policy_revisions (policy_seq, revision, definition, note, created_by, created_at) VALUES (?, ?, ?, ?, ?, ?) RETURNING seq`,
			policySequence, latest+1, string(encoded), note, createdBy, at,
		).Scan(&sequence); err != nil {
			return err
		}
		written = &model.SLAPolicyRevision{
			ID:       postgresstorage.FormatRecordID(SLAPolicyRevisionIDPrefix, sequence),
			PolicyID: postgresstorage.FormatRecordID(SLAPolicyIDPrefix, policySequence),
			BoardID:  boardID, Revision: latest + 1, Definition: definition, Note: note, CreatedBy: createdBy, CreatedAt: at,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return written, nil
}

// PublishSLAPolicy puts one revision of the board's policy in force (revision
// above 0) or withdraws the policy (revision 0), when the newest publication
// is still expectedPublicationSequence (0 for a policy never published). A
// missing policy or revision is ErrNotFound; withdrawing a policy with
// nothing in force is ErrSLAPolicyNotPublished, and publishing the revision
// in force is ErrSLARevisionAlreadyInForce.
//
// The publication's time is taken inside the transaction that holds the
// store's write lock, so publications are in time order as well as in
// sequence order, and "the newest publication at or before a ticket's
// opening" has one answer.
func (s *Store) PublishSLAPolicy(boardID string, revision, expectedPublicationSequence int64, publishedBy, note string) (*model.SLAPolicy, error) {
	var published *model.SLAPolicy
	err := s.db.writeImmediately(func(run executor) error {
		policy, policySequence, err := slaPolicyIn(run, boardID)
		if err != nil {
			return err
		}
		if policy == nil {
			return ErrNotFound
		}
		if policy.PublicationSequence != expectedPublicationSequence {
			return ErrSLAPublicationChanged
		}
		var revisionSequence any
		if revision > 0 {
			var sequence int64
			err := run.QueryRow(`SELECT seq FROM sla_policy_revisions WHERE policy_seq = ? AND revision = ?`, policySequence, revision).Scan(&sequence)
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			if err != nil {
				return err
			}
			if policy.PublishedRevision != nil && policy.PublishedRevision.Revision == revision {
				return ErrSLARevisionAlreadyInForce
			}
			revisionSequence = sequence
		} else if policy.PublishedRevision == nil {
			return ErrSLAPolicyNotPublished
		}
		at := now()
		if policy.LastPublication != nil && !at.After(policy.LastPublication.CreatedAt) {
			// Two publications in the same microsecond, or a clock that
			// stepped back: keep them in order.
			at = policy.LastPublication.CreatedAt.Add(time.Microsecond)
		}
		if _, err := run.Exec(
			`INSERT INTO sla_policy_publications (policy_seq, revision_seq, published_by, note, created_at) VALUES (?, ?, ?, ?, ?)`,
			policySequence, revisionSequence, publishedBy, note, at,
		); err != nil {
			return err
		}
		published, _, err = slaPolicyIn(run, boardID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return published, nil
}

// SLAPublicationsOfBoard is every publication and withdrawal of the board's
// policy, oldest first: the history a ticket's governing revision is read
// from. It is empty for a board with no policy.
func (s *Store) SLAPublicationsOfBoard(boardID string) ([]model.SLAPolicyPublication, error) {
	rows, err := s.db.Query(
		`SELECT `+slaPublicationColumns+` FROM `+slaPublicationTables+`
		 WHERE b.policy_seq = (SELECT seq FROM sla_policies WHERE board_id = ?) ORDER BY b.seq ASC`, boardID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	publications := []model.SLAPolicyPublication{}
	for rows.Next() {
		publication, err := scanSLAPublication(rows)
		if err != nil {
			return nil, err
		}
		publications = append(publications, publication)
	}
	return publications, rows.Err()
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

const slaTicketOnBoardColumns = `t.card_id, t.requester_principal_id, t.channel, t.source_entity_type, t.source_entity_ref, t.created_at, t.updated_at,
	p.board_id, GREATEST(t.created_at, p.created_at)`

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

func (s *Store) slaTicketsOnBoards(query string, arguments ...any) ([]SLATicketOnBoard, error) {
	rows, err := s.db.Query(query, arguments...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	tickets := []SLATicketOnBoard{}
	for rows.Next() {
		ticket, err := scanSLATicketOnBoard(rows)
		if err != nil {
			return nil, err
		}
		tickets = append(tickets, ticket)
	}
	return tickets, rows.Err()
}

// SLATicketPlacementsOfCard is the card's ticket on every board the card
// sits on, in board order. It is empty when the card is not a ticket or is
// on no board.
func (s *Store) SLATicketPlacementsOfCard(cardID string) ([]SLATicketOnBoard, error) {
	return s.slaTicketsOnBoards(
		`SELECT `+slaTicketOnBoardColumns+` FROM tickets t JOIN placements p ON p.card_id = t.card_id
		 WHERE t.card_id = ? ORDER BY p.board_id`, cardID)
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
	return s.slaTicketsOnBoards(
		`SELECT `+slaTicketOnBoardColumns+` FROM tickets t JOIN placements p ON p.card_id = t.card_id
		 WHERE p.board_id = ? AND GREATEST(t.created_at, p.created_at) >= ? AND GREATEST(t.created_at, p.created_at) < ?
		 ORDER BY GREATEST(t.created_at, p.created_at) DESC, t.card_id ASC LIMIT ?`,
		boardID, storedTime(from), storedTime(to), limit)
}

// ============================ Exports ============================

const slaExportColumns = `seq, board_id, requested_by, opened_from, opened_to, format, state, error_code, error_detail,
	created_at, started_at, finished_at, provenance, ticket_count, content_bytes, content_sha256`

func scanSLAExport(r scanner) (*model.SLAExport, error) {
	export := &model.SLAExport{}
	var sequence int64
	var format, state, errorCode, provenance string
	var startedAt, finishedAt sql.NullTime
	if err := r.Scan(&sequence, &export.BoardID, &export.RequestedBy, &export.Window.From, &export.Window.To, &format, &state, &errorCode, &export.ErrorDetail,
		&export.CreatedAt, &startedAt, &finishedAt, &provenance, &export.TicketCount, &export.ContentBytes, &export.ContentSHA256); err != nil {
		return nil, err
	}
	export.ID = postgresstorage.FormatRecordID(SLAExportIDPrefix, sequence)
	export.Format, export.State, export.ErrorCode = model.SLAExportFormat(format), model.SLAExportState(state), model.SLAExportErrorCode(errorCode)
	if startedAt.Valid {
		at := startedAt.Time.UTC()
		export.StartedAt = &at
	}
	if finishedAt.Valid {
		at := finishedAt.Time.UTC()
		export.FinishedAt = &at
	}
	if provenance != "" {
		export.Provenance = &model.SLAReportProvenance{}
		if err := json.Unmarshal([]byte(provenance), export.Provenance); err != nil {
			return nil, fmt.Errorf("reading the stored provenance of %s: %w", export.ID, err)
		}
	}
	return export, nil
}

// CreateSLAExport records an export job as queued.
func (s *Store) CreateSLAExport(boardID, requestedBy string, window model.SLAWindow, format model.SLAExportFormat) (*model.SLAExport, error) {
	return scanSLAExport(s.db.QueryRow(
		`INSERT INTO sla_exports (board_id, requested_by, opened_from, opened_to, format, state, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)
		 RETURNING `+slaExportColumns,
		boardID, requestedBy, storedTime(window.From), storedTime(window.To), string(format), string(model.SLAExportQueued), now()))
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
	export, err := scanSLAExport(s.db.QueryRow(`SELECT `+slaExportColumns+` FROM sla_exports WHERE seq = ?`, sequence))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return export, err
}

// ListSLAExportsOfBoard is the board's export jobs, newest first, at most
// limit of them. A requestedBy narrows them to one person's.
func (s *Store) ListSLAExportsOfBoard(boardID, requestedBy string, limit int) ([]model.SLAExport, error) {
	query, arguments := `SELECT `+slaExportColumns+` FROM sla_exports WHERE board_id = ?`, []any{boardID}
	if requestedBy != "" {
		query += ` AND requested_by = ?`
		arguments = append(arguments, requestedBy)
	}
	rows, err := s.db.Query(query+` ORDER BY seq DESC LIMIT ?`, append(arguments, limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	exports := []model.SLAExport{}
	for rows.Next() {
		export, err := scanSLAExport(rows)
		if err != nil {
			return nil, err
		}
		exports = append(exports, *export)
	}
	return exports, rows.Err()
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
	states := make([]string, len(from))
	for index, state := range from {
		states[index] = string(state)
	}
	arguments = append(arguments, sequence)
	arguments = append(arguments, anySlice(states)...)
	export, err = scanSLAExport(s.db.QueryRow(
		`UPDATE sla_exports SET `+assignments+` WHERE seq = ? AND state IN (`+placeholders(len(states))+`) RETURNING `+slaExportColumns, arguments...))
	if errors.Is(err, sql.ErrNoRows) {
		export, err = s.GetSLAExport(exportID)
		return export, false, err
	}
	return export, err == nil, err
}

// StartSLAExport marks a queued job running.
func (s *Store) StartSLAExport(exportID string) (*model.SLAExport, bool, error) {
	return s.moveSLAExport(exportID, []model.SLAExportState{model.SLAExportQueued},
		`state = ?, started_at = ?`, string(model.SLAExportRunning), now())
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
		string(model.SLAExportCompleted), now(), string(encoded), ticketCount, content, int64(len(content)), contentSHA256)
}

// FailSLAExport ends a queued or running job with the reason.
func (s *Store) FailSLAExport(exportID string, code model.SLAExportErrorCode, detail string) (*model.SLAExport, bool, error) {
	return s.moveSLAExport(exportID, []model.SLAExportState{model.SLAExportQueued, model.SLAExportRunning},
		`state = ?, finished_at = ?, error_code = ?, error_detail = ?`,
		string(model.SLAExportFailed), now(), string(code), detail)
}

// SLAExportContent is a completed job's content. A job that is missing, or
// has none, is ErrNotFound.
func (s *Store) SLAExportContent(exportID string) ([]byte, error) {
	sequence, err := slaExportSequence(exportID)
	if err != nil {
		return nil, err
	}
	var content []byte
	err = s.db.QueryRow(`SELECT content FROM sla_exports WHERE seq = ? AND state = ?`, sequence, string(model.SLAExportCompleted)).Scan(&content)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && content == nil) {
		return nil, ErrNotFound
	}
	return content, err
}

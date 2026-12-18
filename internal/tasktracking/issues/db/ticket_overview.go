package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/model"
)

var ErrTicketWindow = errors.New("window must be week_open, open, resolved or all")

// TicketOverview includes all recent tickets plus up to 200 older open
// candidates in week_open. Each other window holds up to 750 tickets.
func (s *Store) TicketOverview(boardID, window string, asOf time.Time) (*model.TicketOverview, error) {
	const ordered = ` ORDER BY updated_at DESC, card_id`
	const open = `COALESCE(lifecycle_state, '') NOT IN ('resolved', 'closed')`
	selection := `SELECT * FROM candidates`
	switch window {
	case "week_open":
		selection = `SELECT * FROM candidates WHERE created_at >= cutoff
			UNION ALL
			SELECT * FROM (SELECT * FROM candidates WHERE created_at < cutoff AND ` + open + ordered + ` LIMIT 200) older
			WHERE updated_at >= cutoff OR EXISTS (SELECT 1 FROM card_links WHERE card_id = older.card_id AND entity_type = 'email')`
	case "open":
		selection += ` WHERE ` + open + ordered + ` LIMIT 750`
	case "resolved":
		selection += ` WHERE lifecycle_state = 'resolved'` + ordered + ` LIMIT 750`
	case "all":
		selection += ordered + ` LIMIT 750`
	default:
		return nil, ErrTicketWindow
	}
	board, err := s.GetBoard(boardID)
	if err != nil {
		return nil, err
	}
	columns, err := s.ListColumns(boardID)
	if err != nil {
		return nil, err
	}
	if columns == nil {
		columns = []*model.Column{}
	}
	ladder, err := s.GetPriorityLadder(boardID)
	if err != nil {
		return nil, err
	}
	// Only current links and active events on this board or the whole card
	// count towards the latest mail time.
	rows, err := queryAll(s.db, scanTicketOverviewRow, `
		WITH candidates AS (
			SELECT p.card_id, p.column_id, i.title, i.priority, i.tags, i.created_at, i.updated_at,
			       c.lifecycle_state, ?::timestamptz AS cutoff
			FROM placements p JOIN tickets USING (card_id)
			JOIN items i ON i.id = p.card_id
			JOIN columns c ON c.id = p.column_id AND c.board_id = p.board_id
			WHERE p.board_id = ? AND i.deleted_at IS NULL
		), selected AS (`+selection+`), email_links AS (
			SELECT l.card_id, l.entity_ref, count(*) OVER (PARTITION BY l.entity_ref) AS uses
			FROM card_links l JOIN selected USING (card_id) WHERE l.entity_type = 'email'
		), active_events AS MATERIALIZED (
			SELECT e.card_id, NULLIF(e.detail, '')::json->>'entity_ref' AS entity_ref, e.occurred_at
			FROM card_events e JOIN selected USING (card_id)
			WHERE e.kind IN ('email_received','email_sent') AND e.board_id IN ('', ?)
				AND NOT EXISTS (SELECT 1 FROM card_events r
					WHERE r.supersedes_event_id <> '' AND r.supersedes_event_id = e.id)
		), email AS MATERIALIZED (
			SELECT l.card_id, max(e.occurred_at) AS last_email_at,
			       json_agg(DISTINCT l.entity_ref ORDER BY l.entity_ref) FILTER (WHERE l.uses > 1) AS shared
			FROM email_links l LEFT JOIN active_events e USING (card_id, entity_ref)
			GROUP BY l.card_id
		)
		SELECT s.card_id, s.column_id, s.title, s.priority, s.tags, s.created_at, s.updated_at, email.last_email_at,
		       COALESCE(email.shared, '[]'),
		       array_to_json(ARRAY(SELECT principal_id FROM card_assignments WHERE card_id = s.card_id ORDER BY created_at, principal_id)),
		       array_to_json(ARRAY(SELECT entity_ref FROM card_links WHERE card_id = s.card_id AND entity_type = 'project' ORDER BY created_at, id))
		FROM selected s LEFT JOIN email USING (card_id) ORDER BY s.updated_at DESC, s.card_id`,
		asOf.Add(-7*24*time.Hour), boardID, boardID)
	if err != nil {
		return nil, err
	}
	ids := make([]string, len(rows))
	for i := range rows {
		ids[i] = rows[i].CardID
	}
	labels, err := s.ClassificationLabelsForCards(boardID, ids)
	if err != nil {
		return nil, err
	}
	for i := range rows {
		rows[i].Labels = labels[rows[i].CardID].Labels
	}
	return &model.TicketOverview{BoardID: boardID, Taxonomy: board.Taxonomy, Columns: columns,
		PriorityLadder: ladder, Tickets: rows}, nil
}

func scanTicketOverviewRow(row scanner) (model.TicketOverviewRow, error) {
	var ticket model.TicketOverviewRow
	var tags, shared, owners, projects []byte
	var last sql.NullTime
	if err := row.Scan(&ticket.CardID, &ticket.ColumnID, &ticket.Title, &ticket.Priority, &tags,
		&ticket.CreatedAt, &ticket.UpdatedAt, &last, &shared, &owners, &projects); err != nil {
		return ticket, err
	}
	if last.Valid {
		ticket.LastEmailAt = &last.Time
	}
	for _, field := range []struct {
		raw []byte
		out *[]string
	}{{tags, &ticket.Tags}, {shared, &ticket.SharedEmailRefs}, {owners, &ticket.AssigneeIDs}, {projects, &ticket.ProjectIDs}} {
		if err := json.Unmarshal(field.raw, field.out); err != nil {
			return ticket, err
		}
	}
	return ticket, nil
}

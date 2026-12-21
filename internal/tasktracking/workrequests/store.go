package workrequests

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"

	"github.com/kayushkin/llm-bridge-server/internal/access/requestcaller"
)

func (s *Service) appendRevision(ctx context.Context, next Revision) (Revision, error) {
	err := s.DB.QueryRowContext(ctx, `
		INSERT INTO revisions (id, revision, requester_id, assignee_id, title, instructions,
			request_type, issue_id, project_id, parent_request_id, session_ids, status,
			response, action, actor_id, note, proposed_by)
		VALUES (COALESCE(NULLIF($1, ''), 'work_request_' || gen_random_uuid()::text),
			$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17)
		ON CONFLICT DO NOTHING RETURNING id, recorded_at`,
		next.ID, next.Revision, next.RequesterID, next.AssigneeID, next.Title, next.Instructions,
		next.RequestType, next.IssueID, next.ProjectID, next.ParentRequestID, next.SessionIDs,
		next.Status, next.Response, next.Action, next.ActorID, next.Note, next.ProposedBy).Scan(&next.ID, &next.RecordedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Revision{}, errConflict
	}
	if err != nil {
		return Revision{}, fmt.Errorf("record work request revision: %w", err)
	}
	return next, nil
}

func readRevision(row interface{ Scan(...any) error }) (Revision, error) {
	var data []byte
	if err := row.Scan(&data); err != nil {
		return Revision{}, err
	}
	var revision Revision
	if err := json.Unmarshal(data, &revision); err != nil {
		return Revision{}, fmt.Errorf("decode work request: %w", err)
	}
	return revision, nil
}

func (s *Service) current(ctx context.Context, caller requestcaller.Caller, id string) (Revision, error) {
	current, err := readRevision(s.DB.QueryRowContext(ctx,
		`SELECT to_jsonb(r) FROM revisions r WHERE id=$1 ORDER BY revision DESC LIMIT 1`, id))
	if err != nil {
		return Revision{}, err
	}
	if !caller.IsAdministrator && caller.PrincipalID != current.AssigneeID && caller.PrincipalID != current.RequesterID {
		return Revision{}, sql.ErrNoRows
	}
	if err := s.checkIssue(caller, current.IssueID, false); err != nil {
		return Revision{}, err
	}
	return current, nil
}

func (s *Service) list(ctx context.Context, caller requestcaller.Caller, filter url.Values) ([]Revision, error) {
	// Check for a newer revision regardless of its assignee. An old assignee
	// must not see a stale request once it changes hands.
	rows, err := s.DB.QueryContext(ctx, `
		SELECT to_jsonb(r) FROM revisions r
		WHERE ($1 OR requester_id=$2 OR assignee_id=$2)
			AND ($3='' OR assignee_id=$3) AND ($4='' OR status=$4)
			AND ($5='' OR issue_id=$5) AND ($6='' OR project_id=$6)
			AND ($7='' OR parent_request_id=$7) AND ($8='' OR $8=ANY(session_ids))
			AND NOT EXISTS (SELECT 1 FROM revisions newer WHERE newer.id=r.id AND newer.revision>r.revision)
		ORDER BY recorded_at DESC, id`, caller.IsAdministrator, caller.PrincipalID,
		filter.Get("assignee_id"), filter.Get("status"), filter.Get("issue_id"), filter.Get("project_id"),
		filter.Get("parent_request_id"), filter.Get("session_id"))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []Revision{}
	for rows.Next() {
		current, err := readRevision(rows)
		if err != nil {
			return nil, err
		}
		err = s.checkIssue(caller, current.IssueID, false)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		result = append(result, current)
	}
	return result, rows.Err()
}

func (s *Service) history(ctx context.Context, current Revision) ([]Revision, error) {
	// Never include changes after the revision we checked for access.
	rows, err := s.DB.QueryContext(ctx, `SELECT to_jsonb(r) FROM revisions r
		WHERE id=$1 AND revision <= $2 ORDER BY revision`, current.ID, current.Revision)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var history []Revision
	for rows.Next() {
		revision, err := readRevision(rows)
		if err != nil {
			return nil, err
		}
		history = append(history, revision)
	}
	return history, rows.Err()
}

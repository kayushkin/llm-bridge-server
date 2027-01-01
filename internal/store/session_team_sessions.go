package store

import (
	"context"
	"fmt"
	"time"
)

// TeamSession is a session with the records that say who it works for.
type TeamSession struct {
	SessionID           string
	DisplayName         string
	Type                string
	Purpose             string
	Origin              string
	ControlledBy        string
	PrincipalID         string
	InstanceID          string
	State               string
	FolderName          string
	ManagerSessionID    string
	ForkedFromSessionID string
	// StartedByButtonInSessionID is the session whose agent offered the
	// button that started it, "" when none did.
	StartedByButtonInSessionID string
	HasOpenQuestion            bool
	SpendUSD                   float64
	CreatedAt                  time.Time
	UpdatedAt                  time.Time
}

// TeamSessions is every chat, and every session another one manages, that is
// out of the Archive folder or changed since then. It leaves out an account
// chat and the sessions that write its replies: together they are one person's
// chat with the bot, answered in a new session each time, and no work of
// anybody's team.
func (s *Store) TeamSessions(ctx context.Context, changedSince time.Time) ([]TeamSession, error) {
	rows, err := s.dbRO.QueryContext(ctx, `
		SELECT COALESCE(NULLIF(sessions.session_id, ''), bridge_id), display_name, sessions.type, purpose, origin, controlled_by, principal_id, instance_id, state, folder_name,
			manager_session_id, forked_from_session_id, COALESCE(button.session_id, ''),
			EXISTS (SELECT 1 FROM signals WHERE signals.session_id = sessions.bridge_id AND signals.kind = 'question' AND signals.state = 'open'),
			spend_usd, created_at, updated_at
		FROM sessions LEFT JOIN (
			SELECT DISTINCT ON (result_session_id) result_session_id, session_id FROM session_actions
			WHERE type = '`+newSessionActionStoreType+`' AND result_session_id <> '' ORDER BY result_session_id, offered_at
		) button ON button.result_session_id = sessions.bridge_id
		WHERE (sessions.type = 'interactive' OR manager_session_id <> '') AND (folder_name <> '`+ArchiveFolder+`' OR updated_at >= $1)
			AND purpose NOT IN ('`+AccountChatPurpose+`', '`+AccountAgentPurpose+`')`, changedSince)
	if err != nil {
		return nil, fmt.Errorf("reading the sessions of teams: %w", err)
	}
	defer rows.Close()
	var sessions []TeamSession
	for rows.Next() {
		var session TeamSession
		if err := rows.Scan(&session.SessionID, &session.DisplayName, &session.Type, &session.Purpose, &session.Origin, &session.ControlledBy, &session.PrincipalID,
			&session.InstanceID, &session.State, &session.FolderName, &session.ManagerSessionID, &session.ForkedFromSessionID, &session.StartedByButtonInSessionID,
			&session.HasOpenQuestion, &session.SpendUSD, &session.CreatedAt, &session.UpdatedAt); err != nil {
			return nil, err
		}
		sessions = append(sessions, session)
	}
	return sessions, rows.Err()
}

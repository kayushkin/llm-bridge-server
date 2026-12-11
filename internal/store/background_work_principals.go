package store

// background_work_principals says which service principal each background
// work task that runs an installed program acts as
// (internal/automation/backgroundwork/workerprograms). The migration says
// what a row holds.

import (
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// BackgroundWorkPrincipal is one row of background_work_principals.
type BackgroundWorkPrincipal struct {
	TaskKey     string `json:"task_key"`
	PrincipalID string `json:"principal_id"`
	// RecordedBy is the administrator who pointed the task at the principal,
	// or BackgroundWorkTokenIssuer when the server made the principal itself.
	RecordedBy string    `json:"recorded_by"`
	RecordedAt time.Time `json:"recorded_at"`
}

// BackgroundWorkPrincipalOf answers the principal a task acts as, and false
// when no row names one yet.
func (s *Store) BackgroundWorkPrincipalOf(taskKey string) (BackgroundWorkPrincipal, bool, error) {
	recorded := BackgroundWorkPrincipal{TaskKey: taskKey}
	err := s.db.QueryRow(`SELECT principal_id, recorded_by, recorded_at FROM background_work_principals WHERE task_key = $1`, taskKey).
		Scan(&recorded.PrincipalID, &recorded.RecordedBy, &recorded.RecordedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return BackgroundWorkPrincipal{}, false, nil
	}
	if err != nil {
		return BackgroundWorkPrincipal{}, false, fmt.Errorf("read the principal background work task %s acts as: %w", taskKey, err)
	}
	return recorded, true, nil
}

// RecordBackgroundWorkPrincipal says which principal a task acts as from now
// on, replacing any principal recorded before, and answers the row written.
func (s *Store) RecordBackgroundWorkPrincipal(taskKey, principalID, recordedBy string) (BackgroundWorkPrincipal, error) {
	if taskKey == "" || principalID == "" || recordedBy == "" {
		return BackgroundWorkPrincipal{}, fmt.Errorf("record background work principal: task, principal and recorder are all required")
	}
	recorded := BackgroundWorkPrincipal{TaskKey: taskKey, PrincipalID: principalID, RecordedBy: recordedBy, RecordedAt: time.Now().UTC()}
	if _, err := s.db.Exec(`INSERT INTO background_work_principals (task_key, principal_id, recorded_by, recorded_at) VALUES ($1, $2, $3, $4)
		ON CONFLICT (task_key) DO UPDATE SET principal_id = excluded.principal_id, recorded_by = excluded.recorded_by, recorded_at = excluded.recorded_at`,
		recorded.TaskKey, recorded.PrincipalID, recorded.RecordedBy, recorded.RecordedAt); err != nil {
		return BackgroundWorkPrincipal{}, fmt.Errorf("record the principal background work task %s acts as: %w", taskKey, err)
	}
	return recorded, nil
}

// RecordBackgroundWorkPrincipalIfNone records the principal a task acts as
// only when no row names one yet, and answers the row that stands: the one
// written, or the one another caller wrote first.
func (s *Store) RecordBackgroundWorkPrincipalIfNone(taskKey, principalID, recordedBy string) (BackgroundWorkPrincipal, error) {
	if taskKey == "" || principalID == "" || recordedBy == "" {
		return BackgroundWorkPrincipal{}, fmt.Errorf("record background work principal: task, principal and recorder are all required")
	}
	if _, err := s.db.Exec(`INSERT INTO background_work_principals (task_key, principal_id, recorded_by, recorded_at) VALUES ($1, $2, $3, $4)
		ON CONFLICT (task_key) DO NOTHING`, taskKey, principalID, recordedBy, time.Now().UTC()); err != nil {
		return BackgroundWorkPrincipal{}, fmt.Errorf("record the principal background work task %s acts as: %w", taskKey, err)
	}
	standing, found, err := s.BackgroundWorkPrincipalOf(taskKey)
	if err != nil {
		return BackgroundWorkPrincipal{}, err
	}
	if !found {
		return BackgroundWorkPrincipal{}, fmt.Errorf("background work task %s has no principal right after one was recorded", taskKey)
	}
	return standing, nil
}

// BackgroundWorkPrincipals answers every task's recorded principal, by task
// key.
func (s *Store) BackgroundWorkPrincipals() (map[string]BackgroundWorkPrincipal, error) {
	rows, err := s.db.Query(`SELECT task_key, principal_id, recorded_by, recorded_at FROM background_work_principals`)
	if err != nil {
		return nil, fmt.Errorf("read the principals background work tasks act as: %w", err)
	}
	defer rows.Close()
	byTask := map[string]BackgroundWorkPrincipal{}
	for rows.Next() {
		var recorded BackgroundWorkPrincipal
		if err := rows.Scan(&recorded.TaskKey, &recorded.PrincipalID, &recorded.RecordedBy, &recorded.RecordedAt); err != nil {
			return nil, fmt.Errorf("read the principals background work tasks act as: %w", err)
		}
		byTask[recorded.TaskKey] = recorded
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read the principals background work tasks act as: %w", err)
	}
	return byTask, nil
}

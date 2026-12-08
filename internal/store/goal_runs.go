package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge/msg"
)

// goal_runs and goal_run_checks keep the goal runs of internal/sessions/goalruns;
// the migration says what a row holds. Rows are never deleted.

// GoalRunIDPrefix starts every goal run id: goal_run_000001.
const GoalRunIDPrefix = "goal_run_"

// GoalRunCheckIDPrefix starts every check id: goal_run_check_000001.
const GoalRunCheckIDPrefix = "goal_run_check_"

// ErrGoalRunNotFound is returned for a goal run id no row has.
var ErrGoalRunNotFound = errors.New("goal run not found")

// ErrGoalRunAlreadyOpen is returned when a session that already holds a run
// that has not ended is given another.
var ErrGoalRunAlreadyOpen = errors.New("the session already has a goal run that has not ended")

func goalRunID(number int64) string { return fmt.Sprintf("%s%06d", GoalRunIDPrefix, number) }

func goalRunCheckID(number int64) string {
	return fmt.Sprintf("%s%06d", GoalRunCheckIDPrefix, number)
}

func goalRunNumber(id string) (int64, error) {
	number, err := strconv.ParseInt(strings.TrimPrefix(id, GoalRunIDPrefix), 10, 64)
	if err != nil || !strings.HasPrefix(id, GoalRunIDPrefix) {
		return 0, fmt.Errorf("%q is not a goal run id: %w", id, ErrGoalRunNotFound)
	}
	return number, nil
}

const goalRunColumns = `number, session_id, project_goal_id, objective, persistence, maximum_cost_usd, maximum_continuations,
	maximum_duration_minutes, state, state_reason, spend_at_start_usd, spent_usd, continuations_sent, needs_person_streak,
	went_beyond, spend_warning_sent, last_report, started_by, created_at, updated_at, finished_at`

func scanGoalRun(row interface{ Scan(...any) error }) (msg.GoalRun, error) {
	var (
		run         msg.GoalRun
		number      int64
		persistence string
		state       string
		finishedAt  sql.NullTime
	)
	err := row.Scan(&number, &run.SessionID, &run.ProjectGoalID, &run.Objective, &persistence, &run.MaximumCostUSD, &run.MaximumContinuations,
		&run.MaximumDurationMinutes, &state, &run.StateReason, &run.SpendAtStartUSD, &run.SpentUSD, &run.ContinuationsSent, &run.NeedsPersonStreak,
		&run.WentBeyond, &run.SpendWarningSent, &run.LastReport, &run.StartedBy, &run.CreatedAt, &run.UpdatedAt, &finishedAt)
	if err != nil {
		return msg.GoalRun{}, err
	}
	run.ID = goalRunID(number)
	run.Persistence = msg.GoalRunPersistence(persistence)
	run.State = msg.GoalRunState(state)
	run.CreatedAt = run.CreatedAt.UTC()
	run.UpdatedAt = run.UpdatedAt.UTC()
	if finishedAt.Valid {
		at := finishedAt.Time.UTC()
		run.FinishedAt = &at
	}
	return run, nil
}

// CreateGoalRun writes a new run and returns it with its id and times.
func (s *Store) CreateGoalRun(run msg.GoalRun) (msg.GoalRun, error) {
	now := time.Now().UTC()
	row := s.db.QueryRow(`INSERT INTO goal_runs (session_id, project_goal_id, objective, persistence, maximum_cost_usd, maximum_continuations,
		maximum_duration_minutes, state, state_reason, spend_at_start_usd, started_by, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $12) RETURNING `+goalRunColumns,
		run.SessionID, run.ProjectGoalID, run.Objective, string(run.Persistence), run.MaximumCostUSD, run.MaximumContinuations,
		run.MaximumDurationMinutes, string(run.State), run.StateReason, run.SpendAtStartUSD, run.StartedBy, now)
	created, err := scanGoalRun(row)
	if isUniqueViolation(err) {
		return msg.GoalRun{}, ErrGoalRunAlreadyOpen
	}
	if err != nil {
		return msg.GoalRun{}, fmt.Errorf("create a goal run for %s: %w", run.SessionID, err)
	}
	return created, nil
}

// GoalRun reads one run.
func (s *Store) GoalRun(id string) (msg.GoalRun, error) {
	number, err := goalRunNumber(id)
	if err != nil {
		return msg.GoalRun{}, err
	}
	run, err := scanGoalRun(s.db.QueryRow(`SELECT `+goalRunColumns+` FROM goal_runs WHERE number = $1`, number))
	if errors.Is(err, sql.ErrNoRows) {
		return msg.GoalRun{}, fmt.Errorf("%s: %w", id, ErrGoalRunNotFound)
	}
	return run, err
}

// OpenGoalRunOfSession reads the session's run that has not ended, and false
// when it has none. It reads the writer's pool, since a turn end decides on
// it right after a write.
func (s *Store) OpenGoalRunOfSession(sessionID string) (msg.GoalRun, bool, error) {
	run, err := scanGoalRun(s.db.QueryRow(`SELECT `+goalRunColumns+` FROM goal_runs
		WHERE session_id = $1 AND state NOT IN ('complete', 'stopped')`, sessionID))
	if errors.Is(err, sql.ErrNoRows) {
		return msg.GoalRun{}, false, nil
	}
	if err != nil {
		return msg.GoalRun{}, false, err
	}
	return run, true, nil
}

// GoalRunFilter narrows ListGoalRuns. Zero fields do not filter.
type GoalRunFilter struct {
	ID        string
	SessionID string
	State     msg.GoalRunState
	// ProjectGoalIDs narrows to the runs that serve any of these project
	// goals; empty does not narrow.
	ProjectGoalIDs []string
	// OwnedByPrincipalID and OwnedThroughPeerPrincipalID narrow to the runs
	// of sessions a restricted caller may see, as on SessionBriefFilter.
	OwnedByPrincipalID          string
	OwnedThroughPeerPrincipalID string
	Limit                       int
}

// ListGoalRuns lists runs, newest first.
func (s *Store) ListGoalRuns(filter GoalRunFilter) ([]msg.GoalRun, error) {
	query := `SELECT ` + goalRunColumns + ` FROM goal_runs WHERE true`
	var args queryArguments
	if filter.ID != "" {
		number, err := goalRunNumber(filter.ID)
		if err != nil {
			return nil, err
		}
		query += ` AND number = ` + args.add(number)
	}
	if filter.SessionID != "" {
		query += ` AND session_id = ` + args.add(filter.SessionID)
	}
	if len(filter.ProjectGoalIDs) > 0 {
		query += ` AND project_goal_id = ANY(` + args.add(filter.ProjectGoalIDs) + `)`
	}
	if filter.State != "" {
		query += ` AND state = ` + args.add(string(filter.State))
	}
	if filter.OwnedByPrincipalID != "" {
		query += ` AND session_id IN (SELECT bridge_id FROM sessions WHERE principal_id = ` + args.add(filter.OwnedByPrincipalID) + `)`
	}
	if filter.OwnedThroughPeerPrincipalID != "" {
		query += ` AND session_id IN (SELECT session_id FROM session_peer_origins WHERE peer_principal_id = ` + args.add(filter.OwnedThroughPeerPrincipalID) + `)`
	}
	query += ` ORDER BY number DESC`
	if filter.Limit > 0 {
		query += ` LIMIT ` + args.add(filter.Limit)
	}
	rows, err := s.dbRO.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	runs := []msg.GoalRun{}
	for rows.Next() {
		run, err := scanGoalRun(rows)
		if err != nil {
			return nil, err
		}
		runs = append(runs, run)
	}
	return runs, rows.Err()
}

// SaveGoalRun writes every field of a run that can change. With check set, it
// records the check in the same transaction and returns it with its id.
func (s *Store) SaveGoalRun(run msg.GoalRun, check *msg.GoalRunCheck) (msg.GoalRun, error) {
	number, err := goalRunNumber(run.ID)
	if err != nil {
		return msg.GoalRun{}, err
	}
	transaction, err := s.db.Begin()
	if err != nil {
		return msg.GoalRun{}, err
	}
	defer transaction.Rollback()
	now := time.Now().UTC()
	var finishedAt any
	if run.FinishedAt != nil {
		finishedAt = run.FinishedAt.UTC()
	}
	saved, err := scanGoalRun(transaction.QueryRow(`UPDATE goal_runs SET objective = $1, persistence = $2, maximum_cost_usd = $3,
		maximum_continuations = $4, maximum_duration_minutes = $5, state = $6, state_reason = $7, spent_usd = $8, continuations_sent = $9,
		needs_person_streak = $10, went_beyond = $11, spend_warning_sent = $12, last_report = $13, updated_at = $14, finished_at = $15
		WHERE number = $16 RETURNING `+goalRunColumns,
		run.Objective, string(run.Persistence), run.MaximumCostUSD, run.MaximumContinuations, run.MaximumDurationMinutes,
		string(run.State), run.StateReason, run.SpentUSD, run.ContinuationsSent, run.NeedsPersonStreak, run.WentBeyond,
		run.SpendWarningSent, run.LastReport, now, finishedAt, number))
	if errors.Is(err, sql.ErrNoRows) {
		return msg.GoalRun{}, fmt.Errorf("%s: %w", run.ID, ErrGoalRunNotFound)
	}
	if isUniqueViolation(err) {
		return msg.GoalRun{}, ErrGoalRunAlreadyOpen
	}
	if err != nil {
		return msg.GoalRun{}, fmt.Errorf("save %s: %w", run.ID, err)
	}
	if check != nil {
		var checkNumber int64
		if err := transaction.QueryRow(`INSERT INTO goal_run_checks (goal_run_number, all_done, work_remaining, needs_person, asks_person,
			summary, decision, spent_usd, model, created_at) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10) RETURNING number`,
			number, check.AllDone, check.WorkRemaining, check.NeedsPerson, check.AsksPerson, check.Summary, string(check.Decision), check.SpentUSD,
			check.Model, now).Scan(&checkNumber); err != nil {
			return msg.GoalRun{}, fmt.Errorf("record a check of %s: %w", run.ID, err)
		}
		check.ID, check.GoalRunID, check.CreatedAt = goalRunCheckID(checkNumber), run.ID, now
	}
	if err := transaction.Commit(); err != nil {
		return msg.GoalRun{}, err
	}
	return saved, nil
}

// GoalRunChecks lists a run's checks, newest first.
func (s *Store) GoalRunChecks(goalRunID string) ([]msg.GoalRunCheck, error) {
	number, err := goalRunNumber(goalRunID)
	if err != nil {
		return nil, err
	}
	rows, err := s.dbRO.Query(`SELECT number, all_done, work_remaining, needs_person, asks_person, summary, decision, spent_usd, model, created_at
		FROM goal_run_checks WHERE goal_run_number = $1 ORDER BY number DESC`, number)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	checks := []msg.GoalRunCheck{}
	for rows.Next() {
		var (
			check       msg.GoalRunCheck
			checkNumber int64
			decision    string
		)
		if err := rows.Scan(&checkNumber, &check.AllDone, &check.WorkRemaining, &check.NeedsPerson, &check.AsksPerson, &check.Summary, &decision,
			&check.SpentUSD, &check.Model, &check.CreatedAt); err != nil {
			return nil, err
		}
		check.ID, check.GoalRunID, check.Decision, check.CreatedAt = goalRunCheckID(checkNumber), goalRunID, msg.GoalRunDecision(decision), check.CreatedAt.UTC()
		checks = append(checks, check)
	}
	return checks, rows.Err()
}

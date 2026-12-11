package orchestratorstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Settings are what a person edits through PUT /orchestrator/config.
type Settings struct {
	// Enabled is autonomous mode: when false, a message to the home session
	// is refused for every trigger but "user", so the sweep stops raising
	// leftovers and chatting still works.
	Enabled bool `json:"enabled"`
	// WeekLimitUSD is the ceiling on the orchestrator's spend in the current
	// week; zero means none. The week's spend resets at the weekly anchor;
	// the limit does not.
	WeekLimitUSD float64 `json:"week_limit_usd"`
}

// InitialWeekLimitUSD is the weekly limit a module with no state starts with,
// the limit the standalone orchestratord gave a new state file.
const InitialWeekLimitUSD = 25

// HomeSession is the one session the orchestrator lives in. Its spend is the
// session's spend_usd, a running total over the session's whole life, so the
// week's share of it is that total less what it stood at when the week began.
type HomeSession struct {
	SessionID string    `json:"session_id"`
	CreatedAt time.Time `json:"created_at"`
	// ReplacedSessionID is the home session this one replaced; empty for the
	// first.
	ReplacedSessionID string `json:"replaced_session_id,omitempty"`
	// SpendAtWeekStartUSD is the last reading taken before the current week
	// began, or zero for a session created this week. The reading is taken at
	// the start of every turn, so a turn that runs across the week boundary
	// is counted in the new week.
	SpendAtWeekStartUSD float64   `json:"spend_at_week_start_usd"`
	LastSpendUSD        float64   `json:"last_spend_usd"`
	LastSpendReadAt     time.Time `json:"last_spend_read_at"`
}

// SweepSessionBeforeCode is one sweep that ran in a session of its own under
// the home session, until the sweep moved into code on 2026-12-07. They are
// history: their spend counts in the week they ran, and the agents part
// leaves them out as the orchestrator's own sessions.
type SweepSessionBeforeCode struct {
	SessionID       string    `json:"session_id"`
	CreatedAt       time.Time `json:"created_at"`
	LastSpendUSD    float64   `json:"last_spend_usd"`
	LastSpendReadAt time.Time `json:"last_spend_read_at"`
	Report          string    `json:"report,omitempty"`
	ReportedAt      time.Time `json:"reported_at,omitzero"`
}

// WeekSpend is the week as the limit gate reads it.
type WeekSpend struct {
	Start    time.Time
	SpentUSD float64
	// ReadAt is when the home session's spend was last read; zero with no
	// home session.
	ReadAt time.Time
}

// SmallestCeilingUSD is the ceiling of a home session that has spent nothing
// in a week that has no money left. Zero would mean no ceiling at all.
const SmallestCeilingUSD = 0.000001

// ErrNoHomeSession is a question about the home session when none is on
// record.
var ErrNoHomeSession = errors.New("no home session on record")

// ErrNegativeWeekLimit is a weekly limit below zero.
var ErrNegativeWeekLimit = errors.New("the weekly limit is below zero")

// state is the module's one row of state, with the home session when there is
// one, read inside a locked transaction.
type state struct {
	settings                   Settings
	weekStart                  time.Time
	spentOutsideHomeSessionUSD float64
	sweptAt                    time.Time
	home                       *HomeSession
}

// WeekStartOf is the week t falls in: the Monday at 00:00 UTC on or before t.
// The week is counted in UTC whatever zone the server runs in, as the
// standalone orchestratord, which ran in UTC, counted it.
func WeekStartOf(t time.Time) time.Time {
	t = t.UTC()
	daysSinceMonday := (int(t.Weekday()) + 6) % 7
	year, month, day := t.Date()
	return time.Date(year, month, day, 0, 0, 0, 0, time.UTC).AddDate(0, 0, -daysSinceMonday)
}

// readState reads the state row and the home session, making the state row
// on first use: autonomous mode off, InitialWeekLimitUSD, this week, and the
// sweep clock started now, so sessions created from here on count as new
// rather than every session ever created. It then rolls the week over if now
// is in a later week. The caller holds the write lock.
func readState(ctx context.Context, tx *sql.Tx, now time.Time) (state, error) {
	var current state
	err := tx.QueryRowContext(ctx, `SELECT autonomous_mode_enabled, week_limit_usd, week_start, spent_outside_home_session_usd, swept_at FROM state`).
		Scan(&current.settings.Enabled, &current.settings.WeekLimitUSD, &current.weekStart, &current.spentOutsideHomeSessionUSD, &current.sweptAt)
	if isNoRows(err) {
		current = state{settings: Settings{WeekLimitUSD: InitialWeekLimitUSD}, weekStart: WeekStartOf(now), sweptAt: now}
		if _, err := tx.ExecContext(ctx, `INSERT INTO state (autonomous_mode_enabled, week_limit_usd, week_start, spent_outside_home_session_usd, swept_at) VALUES ($1, $2, $3, $4, $5)`,
			current.settings.Enabled, current.settings.WeekLimitUSD, current.weekStart, current.spentOutsideHomeSessionUSD, current.sweptAt); err != nil {
			return state{}, fmt.Errorf("orchestrator: starting the state: %w", err)
		}
	} else if err != nil {
		return state{}, fmt.Errorf("orchestrator: reading the state: %w", err)
	}
	var home HomeSession
	var lastSpendReadAt sql.NullTime
	err = tx.QueryRowContext(ctx, `SELECT session_id, created_at, replaced_session_id, spend_at_week_start_usd, last_spend_usd, last_spend_read_at FROM home_session`).
		Scan(&home.SessionID, &home.CreatedAt, &home.ReplacedSessionID, &home.SpendAtWeekStartUSD, &home.LastSpendUSD, &lastSpendReadAt)
	switch {
	case isNoRows(err):
	case err != nil:
		return state{}, fmt.Errorf("orchestrator: reading the home session: %w", err)
	default:
		home.LastSpendReadAt = timeOf(lastSpendReadAt)
		current.home = &home
	}
	if this := WeekStartOf(now); this.After(current.weekStart) {
		current.weekStart = this
		current.spentOutsideHomeSessionUSD = 0
		if _, err := tx.ExecContext(ctx, `UPDATE state SET week_start = $1, spent_outside_home_session_usd = 0`, this); err != nil {
			return state{}, fmt.Errorf("orchestrator: rolling the week over: %w", err)
		}
		if current.home != nil {
			current.home.SpendAtWeekStartUSD = current.home.LastSpendUSD
			if _, err := tx.ExecContext(ctx, `UPDATE home_session SET spend_at_week_start_usd = last_spend_usd`); err != nil {
				return state{}, fmt.Errorf("orchestrator: rolling the week over: %w", err)
			}
		}
	}
	return current, nil
}

// withState runs work on the state as of now, under the write lock.
func (s *Store) withState(ctx context.Context, now time.Time, work func(tx *sql.Tx, current *state) error) error {
	return s.inLockedTransaction(ctx, func(tx *sql.Tx) error {
		current, err := readState(ctx, tx, now)
		if err != nil {
			return err
		}
		return work(tx, &current)
	})
}

// Settings reads autonomous mode and the weekly limit.
func (s *Store) Settings(ctx context.Context) (Settings, error) {
	var settings Settings
	err := s.withState(ctx, time.Now(), func(_ *sql.Tx, current *state) error {
		settings = current.settings
		return nil
	})
	return settings, err
}

// UpdateSettings applies the fields that are not nil and answers the result.
// A limit below zero is refused.
func (s *Store) UpdateSettings(ctx context.Context, enabled *bool, weekLimitUSD *float64) (Settings, error) {
	if weekLimitUSD != nil && *weekLimitUSD < 0 {
		return Settings{}, fmt.Errorf("week_limit_usd %v: %w", *weekLimitUSD, ErrNegativeWeekLimit)
	}
	var settings Settings
	err := s.withState(ctx, time.Now(), func(tx *sql.Tx, current *state) error {
		if enabled != nil {
			current.settings.Enabled = *enabled
		}
		if weekLimitUSD != nil {
			current.settings.WeekLimitUSD = *weekLimitUSD
		}
		if _, err := tx.ExecContext(ctx, `UPDATE state SET autonomous_mode_enabled = $1, week_limit_usd = $2`, current.settings.Enabled, current.settings.WeekLimitUSD); err != nil {
			return fmt.Errorf("orchestrator: saving the settings: %w", err)
		}
		settings = current.settings
		return nil
	})
	return settings, err
}

// --- the sweep cursor ---

// SweptAt is when the last committed sweep began.
func (s *Store) SweptAt(ctx context.Context) (time.Time, error) {
	var sweptAt time.Time
	err := s.withState(ctx, time.Now(), func(_ *sql.Tx, current *state) error {
		sweptAt = current.sweptAt
		return nil
	})
	return sweptAt, err
}

// SessionStates is every session's state as the last committed sweep read it.
func (s *Store) SessionStates(ctx context.Context) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT session_id, state FROM session_states`)
	if err != nil {
		return nil, fmt.Errorf("orchestrator: reading the session states: %w", err)
	}
	defer rows.Close()
	states := map[string]string{}
	for rows.Next() {
		var sessionID, sessionState string
		if err := rows.Scan(&sessionID, &sessionState); err != nil {
			return nil, fmt.Errorf("orchestrator: reading the session states: %w", err)
		}
		states[sessionID] = sessionState
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("orchestrator: reading the session states: %w", err)
	}
	return states, nil
}

// RecordSweep saves every session's state as of a sweep that began at
// sweptAt, replacing the last sweep's.
func (s *Store) RecordSweep(ctx context.Context, snapshot map[string]string, sweptAt time.Time) error {
	return s.withState(ctx, time.Now(), func(tx *sql.Tx, _ *state) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM session_states`); err != nil {
			return fmt.Errorf("orchestrator: replacing the session states: %w", err)
		}
		if err := insertSessionStates(ctx, tx, snapshot); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE state SET swept_at = $1`, sweptAt); err != nil {
			return fmt.Errorf("orchestrator: saving when the sweep began: %w", err)
		}
		return nil
	})
}

func insertSessionStates(ctx context.Context, tx *sql.Tx, snapshot map[string]string) error {
	for sessionID, sessionState := range snapshot {
		if _, err := tx.ExecContext(ctx, `INSERT INTO session_states (session_id, state) VALUES ($1, $2)`, sessionID, sessionState); err != nil {
			return fmt.Errorf("orchestrator: saving the state of %s: %w", sessionID, err)
		}
	}
	return nil
}

// --- the home session ---

// HomeSession answers the home session on record, or false when there is
// none.
func (s *Store) HomeSession(ctx context.Context) (HomeSession, bool, error) {
	var home *HomeSession
	err := s.withState(ctx, time.Now(), func(_ *sql.Tx, current *state) error {
		home = current.home
		return nil
	})
	if err != nil || home == nil {
		return HomeSession{}, false, err
	}
	return *home, true, nil
}

// ReplaceHomeSession records sessionID as the home session. What the session
// it replaces had spent this week, as last read, moves to the week's spend
// outside the home session, so a replacement does not reset the week.
func (s *Store) ReplaceHomeSession(ctx context.Context, sessionID string, createdAt time.Time) (HomeSession, error) {
	next := HomeSession{SessionID: sessionID, CreatedAt: createdAt}
	err := s.withState(ctx, time.Now(), func(tx *sql.Tx, current *state) error {
		if previous := current.home; previous != nil {
			next.ReplacedSessionID = previous.SessionID
			if _, err := tx.ExecContext(ctx, `UPDATE state SET spent_outside_home_session_usd = spent_outside_home_session_usd + $1`,
				previous.LastSpendUSD-previous.SpendAtWeekStartUSD); err != nil {
				return fmt.Errorf("orchestrator: keeping the replaced home session's spend: %w", err)
			}
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM home_session`); err != nil {
			return fmt.Errorf("orchestrator: replacing the home session: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO home_session (session_id, created_at, replaced_session_id, spend_at_week_start_usd, last_spend_usd, last_spend_read_at) VALUES ($1, $2, $3, 0, 0, NULL)`,
			next.SessionID, next.CreatedAt, next.ReplacedSessionID); err != nil {
			return fmt.Errorf("orchestrator: recording the home session: %w", err)
		}
		return nil
	})
	if err != nil {
		return HomeSession{}, err
	}
	return next, nil
}

// RecordHomeSessionSpend keeps a reading of the home session's spend_usd.
// A reading for a session that is not the home session on record is refused:
// it would be added to the wrong counter.
func (s *Store) RecordHomeSessionSpend(ctx context.Context, sessionID string, spendUSD float64, readAt time.Time) error {
	return s.withState(ctx, readAt, func(tx *sql.Tx, current *state) error {
		if current.home == nil || current.home.SessionID != sessionID {
			return fmt.Errorf("spend reading for %s, which is not the home session on record", sessionID)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE home_session SET last_spend_usd = $1, last_spend_read_at = $2`, spendUSD, readAt); err != nil {
			return fmt.Errorf("orchestrator: keeping the home session's spend: %w", err)
		}
		return nil
	})
}

// --- the sweep sessions from before the sweep moved into code ---

// SweepSessionsBeforeCode lists the sweep sessions on record, oldest first.
func (s *Store) SweepSessionsBeforeCode(ctx context.Context) ([]SweepSessionBeforeCode, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT session_id, created_at, last_spend_usd, last_spend_read_at, report, reported_at FROM sweep_sessions_before_code ORDER BY created_at, session_id`)
	if err != nil {
		return nil, fmt.Errorf("orchestrator: reading the sweep sessions: %w", err)
	}
	defer rows.Close()
	sweeps := []SweepSessionBeforeCode{}
	for rows.Next() {
		var sweep SweepSessionBeforeCode
		var lastSpendReadAt, reportedAt sql.NullTime
		if err := rows.Scan(&sweep.SessionID, &sweep.CreatedAt, &sweep.LastSpendUSD, &lastSpendReadAt, &sweep.Report, &reportedAt); err != nil {
			return nil, fmt.Errorf("orchestrator: reading the sweep sessions: %w", err)
		}
		sweep.LastSpendReadAt, sweep.ReportedAt = timeOf(lastSpendReadAt), timeOf(reportedAt)
		sweeps = append(sweeps, sweep)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("orchestrator: reading the sweep sessions: %w", err)
	}
	return sweeps, nil
}

// sweepSpendSince is the spend of the sweep sessions created at or after
// weekStart, as last read.
func sweepSpendSince(ctx context.Context, tx *sql.Tx, weekStart time.Time) (float64, error) {
	var total float64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(sum(last_spend_usd), 0) FROM sweep_sessions_before_code WHERE created_at >= $1`, weekStart).Scan(&total); err != nil {
		return 0, fmt.Errorf("orchestrator: adding up the sweep sessions' spend: %w", err)
	}
	return total, nil
}

// --- the week's spend ---

// Week answers the current week and its spend as of the last reading,
// rolling over first if a new week has started. A rollover zeroes the spend
// outside the home session and counts the home session's share from its last
// reading; it leaves the limit as it was.
func (s *Store) Week(ctx context.Context) (WeekSpend, error) {
	var spend WeekSpend
	err := s.withState(ctx, time.Now(), func(tx *sql.Tx, current *state) error {
		var err error
		spend, err = weekSpend(ctx, tx, current)
		return err
	})
	return spend, err
}

// weekSpend adds the home session's share and this week's sweep sessions to
// the spend outside the home session.
func weekSpend(ctx context.Context, tx *sql.Tx, current *state) (WeekSpend, error) {
	sweeps, err := sweepSpendSince(ctx, tx, current.weekStart)
	if err != nil {
		return WeekSpend{}, err
	}
	spend := WeekSpend{Start: current.weekStart, SpentUSD: current.spentOutsideHomeSessionUSD + sweeps}
	if home := current.home; home != nil {
		spend.SpentUSD += home.LastSpendUSD - home.SpendAtWeekStartUSD
		spend.ReadAt = home.LastSpendReadAt
	}
	return spend, nil
}

// HomeSessionCeilingUSD is the max_budget the home session must carry so that
// the server stops it where the week's limit is reached: its spend at the
// week's start plus what the limit leaves after the spend outside it. Zero
// means no ceiling, the server's own convention, and is what a zero limit
// gives. A week already spent gives the session's last reading, which the
// server reads as reached; a session that has spent nothing yet cannot be
// given a ceiling it has reached, so it gets SmallestCeilingUSD and stops
// after its first turn costs anything.
func (s *Store) HomeSessionCeilingUSD(ctx context.Context) (float64, error) {
	var ceiling float64
	err := s.withState(ctx, time.Now(), func(tx *sql.Tx, current *state) error {
		if current.home == nil {
			return ErrNoHomeSession
		}
		limit := current.settings.WeekLimitUSD
		if limit <= 0 {
			ceiling = 0
			return nil
		}
		sweeps, err := sweepSpendSince(ctx, tx, current.weekStart)
		if err != nil {
			return err
		}
		home := current.home
		ceiling = home.SpendAtWeekStartUSD + limit - current.spentOutsideHomeSessionUSD - sweeps
		if ceiling <= home.LastSpendUSD {
			ceiling = home.LastSpendUSD
		}
		if ceiling <= 0 {
			ceiling = SmallestCeilingUSD
		}
		return nil
	})
	return ceiling, err
}

// ResetWeek forces the current week's spend back to zero: nothing outside the
// home session, and the home session's share counted from its last reading.
// Sweep sessions created this week are counted as before; none has run since
// 2026-12-07.
func (s *Store) ResetWeek(ctx context.Context) (WeekSpend, error) {
	now := time.Now()
	var spend WeekSpend
	err := s.withState(ctx, now, func(tx *sql.Tx, current *state) error {
		current.weekStart = WeekStartOf(now)
		current.spentOutsideHomeSessionUSD = 0
		if _, err := tx.ExecContext(ctx, `UPDATE state SET week_start = $1, spent_outside_home_session_usd = 0`, current.weekStart); err != nil {
			return fmt.Errorf("orchestrator: resetting the week: %w", err)
		}
		if current.home != nil {
			current.home.SpendAtWeekStartUSD = current.home.LastSpendUSD
			if _, err := tx.ExecContext(ctx, `UPDATE home_session SET spend_at_week_start_usd = last_spend_usd`); err != nil {
				return fmt.Errorf("orchestrator: resetting the week: %w", err)
			}
		}
		var err error
		spend, err = weekSpend(ctx, tx, current)
		return err
	})
	return spend, err
}

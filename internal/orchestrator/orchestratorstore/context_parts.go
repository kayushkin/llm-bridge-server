package orchestratorstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// ContextPartVersion is one recorded state of one context part (agents,
// tasks, leftovers), so the chat can show each part's content, its size, and
// how it changed over time.
type ContextPartVersion struct {
	ID        string    `json:"id"`
	Part      string    `json:"part"`
	Title     string    `json:"title"`
	Timestamp time.Time `json:"timestamp"`
	Content   string    `json:"content"`
	Tokens    int       `json:"tokens"`
	// RanOrchestrator says whether the version was read for an orchestrator
	// turn: a home session turn, or before 2026-10-15 a one-shot run.
	RanOrchestrator bool `json:"ran_orchestrator"`
	// Note says what caused the update.
	Note string `json:"note"`
}

// ContextPartState is a part's newest version and how many it has.
type ContextPartState struct {
	Part         string             `json:"part"`
	Title        string             `json:"title"`
	Latest       ContextPartVersion `json:"latest"`
	VersionCount int                `json:"version_count"`
}

// ErrUnknownContextPartVersion is a version id the part does not have.
var ErrUnknownContextPartVersion = errors.New("no such version")

const contextPartVersionColumns = `version_id, part, title, recorded_at, content, tokens, ran_orchestrator, note`

func scanContextPartVersion(row interface{ Scan(...any) error }) (ContextPartVersion, error) {
	var version ContextPartVersion
	err := row.Scan(&version.ID, &version.Part, &version.Title, &version.Timestamp, &version.Content, &version.Tokens, &version.RanOrchestrator, &version.Note)
	return version, err
}

// RecordContextPart appends a version of a part when its content differs from
// the part's newest version, and answers the newest version and whether it
// appended one. ranOrchestrator says the version was read for a home session
// turn. A new version's id is its time in nanoseconds and its number, the
// form the standalone orchestratord gave them.
func (s *Store) RecordContextPart(ctx context.Context, part, title, content string, tokens int, ranOrchestrator bool, note string, now time.Time) (ContextPartVersion, bool, error) {
	var recorded ContextPartVersion
	appended := false
	err := s.inLockedTransaction(ctx, func(tx *sql.Tx) error {
		latest, err := scanContextPartVersion(tx.QueryRowContext(ctx, `SELECT `+contextPartVersionColumns+` FROM context_part_versions WHERE part = $1 ORDER BY seq DESC LIMIT 1`, part))
		switch {
		case err == nil && latest.Content == content:
			recorded = latest
			return nil
		case err != nil && !isNoRows(err):
			return fmt.Errorf("orchestrator: reading the newest %s: %w", part, err)
		}
		var sequence int64
		if err := tx.QueryRowContext(ctx, `SELECT nextval(pg_get_serial_sequence('context_part_versions', 'seq'))`).Scan(&sequence); err != nil {
			return fmt.Errorf("orchestrator: numbering a version of %s: %w", part, err)
		}
		recorded = ContextPartVersion{ID: fmt.Sprintf("%d-%d", now.UnixNano(), sequence), Part: part, Title: title, Timestamp: now, Content: content, Tokens: tokens, RanOrchestrator: ranOrchestrator, Note: note}
		if _, err := tx.ExecContext(ctx, `INSERT INTO context_part_versions (seq, `+contextPartVersionColumns+`) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
			sequence, recorded.ID, recorded.Part, recorded.Title, recorded.Timestamp, recorded.Content, recorded.Tokens, recorded.RanOrchestrator, recorded.Note); err != nil {
			return fmt.Errorf("orchestrator: recording a version of %s: %w", part, err)
		}
		appended = true
		return nil
	})
	if err != nil {
		return ContextPartVersion{}, false, err
	}
	return recorded, appended, nil
}

// CurrentContextParts answers each part's newest version and how many it has,
// by part name.
func (s *Store) CurrentContextParts(ctx context.Context) ([]ContextPartState, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT newest.version_id, newest.part, newest.title, newest.recorded_at, newest.content, newest.tokens, newest.ran_orchestrator, newest.note, counts.version_count
		FROM (SELECT DISTINCT ON (part) `+contextPartVersionColumns+` FROM context_part_versions ORDER BY part, seq DESC) newest
		JOIN (SELECT part, count(*) AS version_count FROM context_part_versions GROUP BY part) counts ON counts.part = newest.part
		ORDER BY newest.part`)
	if err != nil {
		return nil, fmt.Errorf("orchestrator: reading the context parts: %w", err)
	}
	defer rows.Close()
	parts := []ContextPartState{}
	for rows.Next() {
		var state ContextPartState
		version := &state.Latest
		if err := rows.Scan(&version.ID, &version.Part, &version.Title, &version.Timestamp, &version.Content, &version.Tokens, &version.RanOrchestrator, &version.Note, &state.VersionCount); err != nil {
			return nil, fmt.Errorf("orchestrator: reading the context parts: %w", err)
		}
		state.Part, state.Title = version.Part, version.Title
		parts = append(parts, state)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("orchestrator: reading the context parts: %w", err)
	}
	return parts, nil
}

// ContextPartHistory answers up to limit of a part's newest versions, newest
// first; every version when limit is not above zero.
func (s *Store) ContextPartHistory(ctx context.Context, part string, limit int) ([]ContextPartVersion, error) {
	query := `SELECT ` + contextPartVersionColumns + ` FROM context_part_versions WHERE part = $1 ORDER BY seq DESC`
	arguments := []any{part}
	if limit > 0 {
		query += ` LIMIT $2`
		arguments = append(arguments, limit)
	}
	rows, err := s.db.QueryContext(ctx, query, arguments...)
	if err != nil {
		return nil, fmt.Errorf("orchestrator: reading the history of %s: %w", part, err)
	}
	defer rows.Close()
	versions := []ContextPartVersion{}
	for rows.Next() {
		version, err := scanContextPartVersion(rows)
		if err != nil {
			return nil, fmt.Errorf("orchestrator: reading the history of %s: %w", part, err)
		}
		versions = append(versions, version)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("orchestrator: reading the history of %s: %w", part, err)
	}
	return versions, nil
}

// ContextPartVersionByID answers one version of a part.
func (s *Store) ContextPartVersionByID(ctx context.Context, part, id string) (ContextPartVersion, error) {
	version, err := scanContextPartVersion(s.db.QueryRowContext(ctx, `SELECT `+contextPartVersionColumns+` FROM context_part_versions WHERE part = $1 AND version_id = $2`, part, id))
	if isNoRows(err) {
		return ContextPartVersion{}, fmt.Errorf("version %s of %s: %w", id, part, ErrUnknownContextPartVersion)
	}
	if err != nil {
		return ContextPartVersion{}, fmt.Errorf("orchestrator: reading version %s of %s: %w", id, part, err)
	}
	return version, nil
}

// OneShotRun is one `claude -p` orchestrator run from before the home
// session, kept as history.
type OneShotRun struct {
	ID      string    `json:"id"`
	At      time.Time `json:"at"`
	Trigger string    `json:"trigger"`
	Model   string    `json:"model"`
	// ModelRole is the model-store role Model was resolved from; empty when
	// the model was pinned.
	ModelRole         string  `json:"model_role,omitempty"`
	Message           string  `json:"message"`
	Reply             string  `json:"reply"`
	InjectedTokens    int     `json:"injected_tokens"`
	InputTokens       int     `json:"input_tokens"`
	OutputTokens      int     `json:"output_tokens"`
	CacheReadTokens   int     `json:"cache_read_tokens"`
	CacheCreateTokens int     `json:"cache_create_tokens"`
	CostUSD           float64 `json:"cost_usd"`
	DurationMS        int     `json:"duration_ms"`
	Pinged            bool    `json:"pinged"`
	Error             string  `json:"error,omitempty"`
}

const oneShotRunColumns = `run_id, at, trigger, model, model_role, message, reply, injected_tokens, input_tokens, output_tokens, cache_read_tokens, cache_create_tokens, cost_usd, duration_ms, pinged, error`

// RecentOneShotRuns answers up to limit of the newest one-shot runs, newest
// first; every run when limit is not above zero.
func (s *Store) RecentOneShotRuns(ctx context.Context, limit int) ([]OneShotRun, error) {
	query := `SELECT ` + oneShotRunColumns + ` FROM one_shot_runs ORDER BY seq DESC`
	var arguments []any
	if limit > 0 {
		query += ` LIMIT $1`
		arguments = append(arguments, limit)
	}
	rows, err := s.db.QueryContext(ctx, query, arguments...)
	if err != nil {
		return nil, fmt.Errorf("orchestrator: reading the one-shot runs: %w", err)
	}
	defer rows.Close()
	runs := []OneShotRun{}
	for rows.Next() {
		var run OneShotRun
		if err := rows.Scan(&run.ID, &run.At, &run.Trigger, &run.Model, &run.ModelRole, &run.Message, &run.Reply, &run.InjectedTokens, &run.InputTokens, &run.OutputTokens,
			&run.CacheReadTokens, &run.CacheCreateTokens, &run.CostUSD, &run.DurationMS, &run.Pinged, &run.Error); err != nil {
			return nil, fmt.Errorf("orchestrator: reading the one-shot runs: %w", err)
		}
		runs = append(runs, run)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("orchestrator: reading the one-shot runs: %w", err)
	}
	return runs, nil
}

// CostWindow is the cost and number of runs in one window of time.
type CostWindow struct {
	CostUSD float64 `json:"cost_usd"`
	Runs    int     `json:"runs"`
}

// OneShotCostWindows adds up the one-shot runs over the last 24 hours, the
// last 7 days, the week that began at weekStart, and their whole life.
func (s *Store) OneShotCostWindows(ctx context.Context, now, weekStart time.Time) (map[string]CostWindow, error) {
	var last24Hours, last7Days, week, lifetime CostWindow
	if err := s.db.QueryRowContext(ctx, `SELECT
			COALESCE(sum(cost_usd) FILTER (WHERE at > $1), 0), count(*) FILTER (WHERE at > $1),
			COALESCE(sum(cost_usd) FILTER (WHERE at > $2), 0), count(*) FILTER (WHERE at > $2),
			COALESCE(sum(cost_usd) FILTER (WHERE at >= $3), 0), count(*) FILTER (WHERE at >= $3),
			COALESCE(sum(cost_usd), 0), count(*)
		FROM one_shot_runs`, now.Add(-24*time.Hour), now.Add(-7*24*time.Hour), weekStart).Scan(
		&last24Hours.CostUSD, &last24Hours.Runs, &last7Days.CostUSD, &last7Days.Runs, &week.CostUSD, &week.Runs, &lifetime.CostUSD, &lifetime.Runs); err != nil {
		return nil, fmt.Errorf("orchestrator: adding up the one-shot runs: %w", err)
	}
	return map[string]CostWindow{"last_24h": last24Hours, "last_7d": last7Days, "week": week, "lifetime": lifetime}, nil
}

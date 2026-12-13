package usage

import (
	"database/sql"
	"fmt"
	"time"
)

// LimitWindow represents a single rate-limit window for a provider.
//
// Field semantics intentionally match the union of:
//   - Anthropic /api/oauth/usage (utilization 0-100, resets_at ISO string)
//   - Codex app-server rate limits (usedPercent 0-100, windowDurationMins, resetsAt unix sec)
//
// Both shapes are normalized here. ResetsAt is always unix seconds.
//
// Used, Limit and Unit are set for a window the provider counts in units
// (Devin: ACUs used of the billing cycle's limit); UsedPercent is then
// Used / Limit. A window reported as a percent alone leaves them unset.
//
// Scope is set for a window that limits only part of the subscription
// (Anthropic's weekly limit on one model). Such a window full does not mean the
// subscription is used up, so nothing that decides whether to use a
// subscription may read it as if it did.
type LimitWindow struct {
	UsedPercent   float64     `json:"used_percent"`
	WindowMinutes *int64      `json:"window_minutes,omitempty"`
	ResetsAt      *int64      `json:"resets_at,omitempty"` // unix seconds
	Used          *float64    `json:"used,omitempty"`
	Limit         *float64    `json:"limit,omitempty"`
	Unit          string      `json:"unit,omitempty"`
	Scope         *LimitScope `json:"scope,omitempty"`
}

// LimitScope is the part of a subscription one window limits, as the provider
// names it. Kind is the provider's name for the kind of limit
// ("weekly_scoped"). ModelID is the provider's id for the model it covers,
// empty when the provider sends none (Anthropic sends none today). ModelLabel
// is the model's name as the provider shows it ("Fable"), for display only:
// never match a model on it.
type LimitScope struct {
	Kind       string `json:"kind"`
	ModelID    string `json:"model_id,omitempty"`
	ModelLabel string `json:"model_label,omitempty"`
}

// ProviderLimits is the latest snapshot for one provider.
type ProviderLimits struct {
	Provider   string                  `json:"provider"`              // "anthropic", "codex", "devin"
	PlanType   string                  `json:"plan_type,omitempty"`   // "max", "plus", etc.
	Tier       string                  `json:"tier,omitempty"`        // anthropic rate_limit_tier
	Windows    map[string]*LimitWindow `json:"windows"`               // keyed by window name
	SnapshotAt int64                   `json:"snapshot_at"`           // unix seconds
	Source     string                  `json:"source"`                // "api", "app-server"
	StaleAfter *int64                  `json:"stale_after,omitempty"` // unix seconds when the snapshot becomes stale; set by the server, not stored
}

// IsStale returns true if StaleAfter is set and in the past.
func (p *ProviderLimits) IsStale() bool {
	if p == nil || p.StaleAfter == nil {
		return false
	}
	return time.Now().Unix() > *p.StaleAfter
}

// SaveLimits persists a full provider snapshot. One row per window.
// snapshot_at must be set on the input; if zero, time.Now() is used.
func (s *Store) SaveLimits(p ProviderLimits, rawJSON []byte) error {
	if p.Provider == "" {
		return fmt.Errorf("provider is required")
	}
	if p.SnapshotAt == 0 {
		p.SnapshotAt = time.Now().Unix()
	}

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	stmt, err := tx.Prepare(`
		INSERT INTO limit_snapshots
			(snapshot_at, provider, window_key, used_percent, window_minutes, resets_at, plan_type, tier, source, raw_json,
			 used_amount, limit_amount, unit, scope_kind, scope_model_id, scope_model_label)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, NULLIF($13, ''), $14, $15, $16)
	`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	rawStr := string(rawJSON)
	for key, win := range p.Windows {
		if win == nil {
			continue
		}
		var scopeKind, scopeModelID, scopeModelLabel sql.NullString
		if win.Scope != nil {
			if win.Scope.Kind == "" {
				return fmt.Errorf("window %s of %s has a scope with no kind", key, p.Provider)
			}
			scopeKind = sql.NullString{String: win.Scope.Kind, Valid: true}
			scopeModelID = sql.NullString{String: win.Scope.ModelID, Valid: true}
			scopeModelLabel = sql.NullString{String: win.Scope.ModelLabel, Valid: true}
		}
		if _, err := stmt.Exec(
			p.SnapshotAt, p.Provider, key, win.UsedPercent,
			win.WindowMinutes, win.ResetsAt, p.PlanType, p.Tier, p.Source, rawStr,
			win.Used, win.Limit, win.Unit, scopeKind, scopeModelID, scopeModelLabel,
		); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// LatestLimits returns the most recent snapshot for a provider, reconstructed across all windows.
// Returns nil (no error) if no snapshot exists.
func (s *Store) LatestLimits(provider string) (*ProviderLimits, error) {
	// Find the snapshot_at of the most recent set of rows for this provider.
	// MAX over no rows is NULL: a provider never read has no snapshot.
	var newest sql.NullInt64
	if err := s.db.QueryRow(
		`SELECT MAX(snapshot_at) FROM limit_snapshots WHERE provider = $1`, provider,
	).Scan(&newest); err != nil {
		return nil, err
	}
	if !newest.Valid || newest.Int64 == 0 {
		return nil, nil
	}
	snapAt := newest.Int64

	rows, err := s.db.Query(`
		SELECT window_key, used_percent, window_minutes, resets_at, plan_type, tier, source,
		       used_amount, limit_amount, COALESCE(unit, ''), scope_kind, scope_model_id, scope_model_label
		FROM limit_snapshots WHERE provider = $1 AND snapshot_at = $2
		ORDER BY window_key
	`, provider, snapAt)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := &ProviderLimits{Provider: provider, Windows: map[string]*LimitWindow{}, SnapshotAt: snapAt}
	for rows.Next() {
		var (
			key        string
			usedPct    float64
			winMin     sql.NullInt64
			resets     sql.NullInt64
			plan, tier sql.NullString
			source     string
			used, lim  sql.NullFloat64
			unit       string
			scope      scopeColumns
		)
		if err := rows.Scan(&key, &usedPct, &winMin, &resets, &plan, &tier, &source, &used, &lim, &unit,
			&scope.kind, &scope.modelID, &scope.modelLabel); err != nil {
			return nil, err
		}
		w := &LimitWindow{UsedPercent: usedPct, Unit: unit, Scope: scope.limitScope()}
		if used.Valid {
			w.Used = &used.Float64
		}
		if lim.Valid {
			w.Limit = &lim.Float64
		}
		if winMin.Valid {
			v := winMin.Int64
			w.WindowMinutes = &v
		}
		if resets.Valid {
			v := resets.Int64
			w.ResetsAt = &v
		}
		out.Windows[key] = w
		if plan.Valid {
			out.PlanType = plan.String
		}
		if tier.Valid {
			out.Tier = tier.String
		}
		out.Source = source
	}
	return out, rows.Err()
}

// LimitHistoryFilter scopes a history query.
type LimitHistoryFilter struct {
	Provider string // required
	Window   string // optional
	Since    int64  // unix seconds; 0 = no lower bound
	Until    int64  // unix seconds; 0 = no upper bound
	Limit    int    // 0 = no limit
}

// LimitHistoryRow is one snapshot row returned by HistoryLimits. Used, Limit,
// Unit and Scope are the window's, as LimitWindow carries them.
type LimitHistoryRow struct {
	SnapshotAt    int64       `json:"snapshot_at"`
	WindowKey     string      `json:"window_key"`
	UsedPercent   float64     `json:"used_percent"`
	WindowMinutes *int64      `json:"window_minutes,omitempty"`
	ResetsAt      *int64      `json:"resets_at,omitempty"`
	Used          *float64    `json:"used,omitempty"`
	Limit         *float64    `json:"limit,omitempty"`
	Unit          string      `json:"unit,omitempty"`
	Scope         *LimitScope `json:"scope,omitempty"`
	PlanType      string      `json:"plan_type,omitempty"`
	Source        string      `json:"source"`
}

// HistoryLimits returns snapshot rows ordered by snapshot_at ascending.
func (s *Store) HistoryLimits(f LimitHistoryFilter) ([]LimitHistoryRow, error) {
	if f.Provider == "" {
		return nil, fmt.Errorf("provider is required")
	}
	if f.Since < 0 || f.Until < 0 || f.Limit < 0 {
		return nil, fmt.Errorf("since, until and limit may not be negative (since %d, until %d, limit %d)", f.Since, f.Until, f.Limit)
	}
	q := `SELECT snapshot_at, window_key, used_percent, window_minutes, resets_at, plan_type, source,
	             used_amount, limit_amount, COALESCE(unit, ''), scope_kind, scope_model_id, scope_model_label
	      FROM limit_snapshots WHERE provider = $1`
	args := []interface{}{f.Provider}
	if f.Window != "" {
		args = append(args, f.Window)
		q += fmt.Sprintf(" AND window_key = $%d", len(args))
	}
	if f.Since > 0 {
		args = append(args, f.Since)
		q += fmt.Sprintf(" AND snapshot_at >= $%d", len(args))
	}
	if f.Until > 0 {
		args = append(args, f.Until)
		q += fmt.Sprintf(" AND snapshot_at <= $%d", len(args))
	}
	// Ties within one reading come out by window name, as the standalone
	// store's index gave them.
	q += ` ORDER BY snapshot_at ASC, window_key COLLATE "C" ASC, id ASC`
	if f.Limit > 0 {
		q += fmt.Sprintf(" LIMIT %d", f.Limit)
	}

	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []LimitHistoryRow
	for rows.Next() {
		var r LimitHistoryRow
		var winMin, resets sql.NullInt64
		var plan sql.NullString
		var used, lim sql.NullFloat64
		var scope scopeColumns
		if err := rows.Scan(&r.SnapshotAt, &r.WindowKey, &r.UsedPercent, &winMin, &resets, &plan, &r.Source,
			&used, &lim, &r.Unit, &scope.kind, &scope.modelID, &scope.modelLabel); err != nil {
			return nil, err
		}
		if used.Valid {
			r.Used = &used.Float64
		}
		if lim.Valid {
			r.Limit = &lim.Float64
		}
		r.Scope = scope.limitScope()
		if winMin.Valid {
			v := winMin.Int64
			r.WindowMinutes = &v
		}
		if resets.Valid {
			v := resets.Int64
			r.ResetsAt = &v
		}
		if plan.Valid {
			r.PlanType = plan.String
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// scopeColumns are a row's three scope columns, all NULL for a window that
// covers the whole subscription.
type scopeColumns struct {
	kind, modelID, modelLabel sql.NullString
}

func (c scopeColumns) limitScope() *LimitScope {
	if !c.kind.Valid {
		return nil
	}
	return &LimitScope{Kind: c.kind.String, ModelID: c.modelID.String, ModelLabel: c.modelLabel.String}
}

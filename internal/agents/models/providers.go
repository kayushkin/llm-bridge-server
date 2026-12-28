package models

import (
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// AddProvider registers a provider, or renames one already registered.
func (s *Store) AddProvider(p Provider) error {
	_, err := s.db.Exec(
		`INSERT INTO providers (id, name) VALUES ($1, $2)
		 ON CONFLICT (id) DO UPDATE SET name = excluded.name`,
		p.ID, p.Name,
	)
	return err
}

// Providers lists all registered providers.
func (s *Store) Providers() ([]Provider, error) {
	rows, err := s.db.Query(`SELECT id, name FROM providers ORDER BY listed_order`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var providers []Provider
	for rows.Next() {
		var p Provider
		if err := rows.Scan(&p.ID, &p.Name); err != nil {
			continue
		}
		providers = append(providers, p)
	}
	return providers, nil
}

// AddModel registers a model. It overwrites every column of an existing row
// with m's, as the standalone store's INSERT OR REPLACE did, so a field the
// caller leaves at its zero value is written as zero. That is why sync copies
// the user-set fields off the existing row before calling here.
func (s *Store) AddModel(m Model) error {
	_, err := s.db.Exec(
		`INSERT INTO models (id, provider, name, short_name, max_tokens, input_cost, output_cost, enabled, priority)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		 ON CONFLICT (id) DO UPDATE SET provider = excluded.provider, name = excluded.name,
		   short_name = excluded.short_name, max_tokens = excluded.max_tokens, input_cost = excluded.input_cost,
		   output_cost = excluded.output_cost, enabled = excluded.enabled, priority = excluded.priority`,
		m.ID, m.Provider, m.Name, m.ShortName, m.MaxTokens, m.InputCost, m.OutputCost, m.Enabled, m.Priority,
	)
	if err != nil {
		return err
	}
	for _, alias := range m.Aliases {
		if _, err := s.db.Exec(
			`INSERT INTO model_aliases (alias, model_id) VALUES ($1, $2)
			 ON CONFLICT (alias) DO UPDATE SET model_id = excluded.model_id`, alias, m.ID); err != nil {
			return fmt.Errorf("alias %q of %s: %w", alias, m.ID, err)
		}
	}
	return nil
}

// Models lists models for a provider.
func (s *Store) Models(provider string) ([]Model, error) {
	rows, err := s.db.Query(
		`SELECT id, provider, name, short_name, max_tokens, input_cost, output_cost, enabled, priority FROM models WHERE provider = $1 ORDER BY priority, id`,
		provider,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var models []Model
	for rows.Next() {
		var m Model
		var enabled bool
		if err := rows.Scan(&m.ID, &m.Provider, &m.Name, &m.ShortName, &m.MaxTokens, &m.InputCost, &m.OutputCost, &enabled, &m.Priority); err != nil {
			continue
		}
		m.Enabled = enabled
		// Load aliases
		aliasRows, _ := s.db.Query(`SELECT alias FROM model_aliases WHERE model_id = $1 ORDER BY listed_order`, m.ID)
		if aliasRows != nil {
			for aliasRows.Next() {
				var a string
				aliasRows.Scan(&a)
				m.Aliases = append(m.Aliases, a)
			}
			aliasRows.Close()
		}
		models = append(models, m)
	}
	return models, nil
}

// ModelIDs answers the id of every model in the registry, enabled or not.
func (s *Store) ModelIDs() (map[string]bool, error) {
	rows, err := s.db.Query(`SELECT id FROM models`)
	if err != nil {
		return nil, fmt.Errorf("read the registry's model ids: %w", err)
	}
	defer rows.Close()
	ids := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("read the registry's model ids: %w", err)
		}
		ids[id] = true
	}
	return ids, rows.Err()
}

// ResolveModel resolves a model ID, alias, or canonical role to a full Model.
//
// Lookup order is id, then alias, then role. Roles are checked LAST on purpose:
// the role set is fixed (CanonicalRoles), so a collision with a
// real id or alias is unlikely, but if one ever exists the concrete id/alias
// wins and the role is never consulted — a caller that names a real row gets
// that row, not a pointer to something else.
func (s *Store) ResolveModel(idOrAliasOrRole string) (*Model, error) {
	// 1. Direct ID.
	if m, err := s.modelByID(idOrAliasOrRole); err == nil {
		return m, nil
	}

	// 2. Alias.
	var modelID string
	err := s.db.QueryRow(`SELECT model_id FROM model_aliases WHERE alias = $1`, idOrAliasOrRole).Scan(&modelID)
	if err == nil {
		m, err := s.modelByID(modelID)
		if err != nil {
			return nil, fmt.Errorf("alias %q points at unknown model %q", idOrAliasOrRole, modelID)
		}
		return m, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}

	// 3. Canonical role (see the doc comment for why this comes after id and alias).
	if IsCanonicalRole(idOrAliasOrRole) {
		// Read model_roles directly rather than via ResolveRole: ResolveRole calls
		// back into ResolveModel with the assigned id, so going through it here
		// would be a needless round trip on the happy path.
		err := s.db.QueryRow(`SELECT model_id FROM model_roles WHERE role = $1`, idOrAliasOrRole).Scan(&modelID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("role %q is not assigned", idOrAliasOrRole)
		}
		if err != nil {
			return nil, err
		}
		m, err := s.modelByID(modelID)
		if err != nil {
			return nil, fmt.Errorf("role %q points at unknown model %q", idOrAliasOrRole, modelID)
		}
		return m, nil
	}

	return nil, fmt.Errorf("model not found: %s", idOrAliasOrRole)
}

// modelByID loads one model row by its exact id. sql.ErrNoRows is returned
// unwrapped so callers can distinguish "absent" from a real database error.
func (s *Store) modelByID(id string) (*Model, error) {
	var m Model
	var enabled bool
	err := s.db.QueryRow(
		`SELECT id, provider, name, short_name, max_tokens, input_cost, output_cost, enabled, priority FROM models WHERE id = $1`,
		id,
	).Scan(&m.ID, &m.Provider, &m.Name, &m.ShortName, &m.MaxTokens, &m.InputCost, &m.OutputCost, &enabled, &m.Priority)
	if err != nil {
		return nil, err
	}
	m.Enabled = enabled
	return &m, nil
}

// AllModelsWithStatus returns all models joined with their health data.
func (s *Store) AllModelsWithStatus() ([]ModelStatus, error) {
	rows, err := s.db.Query(`
		SELECT m.id, m.provider, m.name, m.short_name, m.max_tokens, m.input_cost, m.output_cost, m.enabled, m.priority,
		       COALESCE(h.last_success_at, 0), COALESCE(h.last_success_ms, 0), COALESCE(h.avg_response_ms, 0),
		       COALESCE(h.last_error_at, 0), COALESCE(h.last_error, ''), COALESCE(h.consecutive_errors, 0)
		FROM models m
		LEFT JOIN model_health h ON m.id = h.model
		ORDER BY m.priority, m.id
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var result []ModelStatus
	for rows.Next() {
		var ms ModelStatus
		var enabled bool
		var successAt, errorAt int64
		var health ModelHealth

		if err := rows.Scan(
			&ms.ID, &ms.Provider, &ms.Name, &ms.ShortName, &ms.MaxTokens, &ms.InputCost, &ms.OutputCost, &enabled, &ms.Priority,
			&successAt, &health.LastSuccessMs, &health.AvgResponseMs,
			&errorAt, &health.LastError, &health.ConsecutiveErr,
		); err != nil {
			continue
		}

		ms.Enabled = enabled
		health.Model = ms.ID
		if successAt > 0 {
			health.LastSuccessAt = time.Unix(successAt, 0)
		}
		if errorAt > 0 {
			health.LastErrorAt = time.Unix(errorAt, 0)
		}
		ms.Health = &health
		result = append(result, ms)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Load aliases per model. Without this the HTTP surface reported
	// aliases:null for every row — the `best` pointer and every nickname were
	// invisible to any consumer reading /api/models, which is the entire reason
	// callers reinvented their own default resolution. Done after the rows loop,
	// so the outer query's connection is back in the pool first.
	for i := range result {
		aliasRows, err := s.db.Query(`SELECT alias FROM model_aliases WHERE model_id = $1 ORDER BY listed_order`, result[i].ID)
		if err != nil {
			return nil, err
		}
		for aliasRows.Next() {
			var a string
			if err := aliasRows.Scan(&a); err != nil {
				aliasRows.Close()
				return nil, err
			}
			result[i].Aliases = append(result[i].Aliases, a)
		}
		aliasRows.Close()
	}
	return result, nil
}

// FailoverChain returns enabled models ordered by priority (for failover).
func (s *Store) FailoverChain() ([]Model, error) {
	rows, err := s.db.Query(`
		SELECT id, provider, name, short_name, max_tokens, input_cost, output_cost, enabled, priority
		FROM models WHERE enabled ORDER BY priority, id
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var models []Model
	for rows.Next() {
		var m Model
		var enabled bool
		if err := rows.Scan(&m.ID, &m.Provider, &m.Name, &m.ShortName, &m.MaxTokens, &m.InputCost, &m.OutputCost, &enabled, &m.Priority); err != nil {
			continue
		}
		m.Enabled = true
		models = append(models, m)
	}
	return models, nil
}

// SetEnabled enables or disables a model.
func (s *Store) SetEnabled(modelID string, enabled bool) error {
	res, err := s.db.Exec("UPDATE models SET enabled = $1 WHERE id = $2", enabled, modelID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("model %q not found", modelID)
	}
	return nil
}

// SetCost updates a model's per-million-token input and output cost.
// Like SetEnabled, it keys on the exact model ID, not an alias.
func (s *Store) SetCost(modelID string, inputCost, outputCost float64) error {
	res, err := s.db.Exec(
		"UPDATE models SET input_cost = $1, output_cost = $2 WHERE id = $3",
		inputCost, outputCost, modelID,
	)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("model %q not found", modelID)
	}
	return nil
}

// SetContextWindow updates how many tokens a model can read at once. A sync
// sets it for Anthropic and Google; OpenAI's model list does not say, so a row
// there keeps the guess it was added with until someone sets it.
// Like SetEnabled, it keys on the exact model ID, not an alias.
func (s *Store) SetContextWindow(modelID string, tokens int) error {
	if tokens <= 0 {
		return fmt.Errorf("a context window is a positive number of tokens, not %d", tokens)
	}
	res, err := s.db.Exec("UPDATE models SET max_tokens = $1 WHERE id = $2", tokens, modelID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("model %q not found", modelID)
	}
	return nil
}

// SetPriority updates a model's failover priority (lower = preferred).
// Like SetEnabled, it keys on the exact model ID, not an alias.
func (s *Store) SetPriority(modelID string, priority int) error {
	res, err := s.db.Exec("UPDATE models SET priority = $1 WHERE id = $2", priority, modelID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("model %q not found", modelID)
	}
	return nil
}

// SetShortName updates a model's short display nickname, the terse label a UI
// falls back to when the full name will not fit. It does not create an alias:
// nothing resolves a model by its short name, so two models sharing one is a
// cosmetic annoyance rather than an ambiguous lookup.
// Like SetEnabled, it keys on the exact model ID, not an alias.
func (s *Store) SetShortName(modelID, short string) error {
	res, err := s.db.Exec("UPDATE models SET short_name = $1 WHERE id = $2", short, modelID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("model %q not found", modelID)
	}
	return nil
}

// AddAlias points an alias at a model. The model must already exist, and the
// alias must not collide with an existing model ID (ResolveModel tries IDs
// first, so such an alias would be permanently unreachable) or an alias that
// already points elsewhere. Remove the old alias first to repoint it.
func (s *Store) AddAlias(modelID, alias string) error {
	var exists string
	if err := s.db.QueryRow("SELECT id FROM models WHERE id = $1", modelID).Scan(&exists); err != nil {
		return fmt.Errorf("model %q not found", modelID)
	}
	if err := s.db.QueryRow("SELECT id FROM models WHERE id = $1", alias).Scan(&exists); err == nil {
		return fmt.Errorf("alias %q collides with an existing model ID and would be unreachable", alias)
	}
	var current string
	if err := s.db.QueryRow("SELECT model_id FROM model_aliases WHERE alias = $1", alias).Scan(&current); err == nil {
		if current == modelID {
			return nil // already points where asked; nothing to do
		}
		return fmt.Errorf("alias %q already points to %q; remove it first to repoint", alias, current)
	}
	_, err := s.db.Exec("INSERT INTO model_aliases (alias, model_id) VALUES ($1, $2)", alias, modelID)
	return err
}

// RemoveAlias deletes an alias. It is an error, not a silent no-op, to remove
// one that does not exist.
func (s *Store) RemoveAlias(alias string) error {
	res, err := s.db.Exec("DELETE FROM model_aliases WHERE alias = $1", alias)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("alias %q not found", alias)
	}
	return nil
}

// DeleteModel removes a model and every alias that pointed at it. It keys on the
// exact model ID and is an error if no such model exists.
func (s *Store) DeleteModel(modelID string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.Exec("DELETE FROM model_aliases WHERE model_id = $1", modelID); err != nil {
		return err
	}
	res, err := tx.Exec("DELETE FROM models WHERE id = $1", modelID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("model %q not found", modelID)
	}
	return tx.Commit()
}

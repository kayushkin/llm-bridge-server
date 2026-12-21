package store

import (
	"context"
	"time"
)

// HourlySessionCost is the increase in the running session estimate in one
// clock hour. A resumed session carries its earlier cost into the first hour.
type HourlySessionCost struct {
	SessionID string
	HourStart int64
	USD       float64
}

func (s *Store) HourlySessionCosts(ctx context.Context, since time.Time) ([]HourlySessionCost, error) {
	rows, err := s.reader.QueryContext(ctx, `
		WITH costs AS (
			SELECT session_id, hour_start_unix, session_cost_total_usd -
				COALESCE(MAX(session_cost_total_usd) OVER (
					PARTITION BY session_id ORDER BY hour_start_unix
					ROWS BETWEEN UNBOUNDED PRECEDING AND 1 PRECEDING), 0) AS increase
			FROM session_usage_by_hour WHERE session_cost_total_usd IS NOT NULL
		)
		SELECT session_id, hour_start_unix, increase FROM costs
		WHERE hour_start_unix >= $1 AND increase > 0`, hourStartUnixOf(since))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var costs []HourlySessionCost
	for rows.Next() {
		var cost HourlySessionCost
		if err := rows.Scan(&cost.SessionID, &cost.HourStart, &cost.USD); err != nil {
			return nil, err
		}
		costs = append(costs, cost)
	}
	return costs, rows.Err()
}

// SessionCostsBefore looks up one session's cumulative cost just before
// each reset. A reset credit can take effect in the middle of an hour.
func (s *Store) SessionCostsBefore(ctx context.Context, sessionID string, boundaries []int64) ([]float64, error) {
	rows, err := s.reader.QueryContext(ctx, `
		SELECT COALESCE((
			SELECT (data->'session_cost'->>'total_usd')::double precision
			FROM events WHERE session_id = $1 AND type = 'session_cost'
				AND created_at < to_timestamp(boundary)
			ORDER BY id DESC LIMIT 1
		), 0)
		FROM unnest($2::bigint[]) AS boundary ORDER BY boundary`, sessionID, boundaries)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var totals []float64
	for rows.Next() {
		var total float64
		if err := rows.Scan(&total); err != nil {
			return nil, err
		}
		totals = append(totals, total)
	}
	return totals, rows.Err()
}

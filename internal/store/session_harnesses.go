package store

import (
	"context"

	"github.com/kayushkin/llm-bridge/msg"
)

// SessionHarnesses returns the harnesses of sessions with recorded costs.
func (s *Store) SessionHarnesses(ctx context.Context, sessionIDs []string) (map[string]msg.Harness, error) {
	rows, err := s.dbRO.QueryContext(ctx, `SELECT bridge_id, harness FROM sessions WHERE bridge_id = ANY($1)`, sessionIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	harnesses := make(map[string]msg.Harness, len(sessionIDs))
	for rows.Next() {
		var id string
		var harness msg.Harness
		if err := rows.Scan(&id, &harness); err != nil {
			return nil, err
		}
		harnesses[id] = harness
	}
	return harnesses, rows.Err()
}

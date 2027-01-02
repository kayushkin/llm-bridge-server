package store

import (
	"encoding/json"
	"fmt"
)

// SubagentSessionsByCall is the session of each subagent a session started,
// by the id of every call it was announced under on the session's stream.
//
// The pattern only leaves out the rows that cannot be announcements; each
// body is decoded here, not by Postgres, whose JSON operators refuse a body
// holding \u0000.
func (s *Store) SubagentSessionsByCall(sessionID string) (map[string]string, error) {
	rows, err := s.reader.Query(`SELECT id, data::text FROM events
		WHERE session_id = $1 AND type = 'system' AND data::text LIKE '%subagent_session_id%' ORDER BY id`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	sessions := map[string]string{}
	for rows.Next() {
		var id int64
		var body string
		if err := rows.Scan(&id, &body); err != nil {
			return nil, err
		}
		var event struct {
			System struct {
				Subtype           string `json:"subtype"`
				ToolUseID         string `json:"tool_use_id"`
				SubagentSessionID string `json:"subagent_session_id"`
			} `json:"system"`
		}
		if err := json.Unmarshal([]byte(body), &event); err != nil {
			return nil, fmt.Errorf("system event %d of session %s: %w", id, sessionID, err)
		}
		if event.System.Subtype == "task_started" && event.System.ToolUseID != "" && event.System.SubagentSessionID != "" {
			sessions[event.System.ToolUseID] = event.System.SubagentSessionID
		}
	}
	return sessions, rows.Err()
}

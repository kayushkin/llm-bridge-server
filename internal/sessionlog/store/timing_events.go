package store

import (
	"strconv"
	"strings"
	"time"
)

// The session review's time profiler reads every event of a session, but of
// each only when it was stored and, for a status, a tool call and a task's
// notification, the few fields that time a step. It never reads a tool's
// output: outputs hold whole files and images, and the events answer of the
// session log routes, which puts every image back, once took this host's
// memory with one session's reading.

// Lengths the timing read cuts each text to.
const (
	timingCommandCharacters      = 1000
	timingDescriptionCharacters  = 300
	timingNotificationCharacters = 4000
)

// TimingEvent is one session event as the time profiler reads it.
type TimingEvent struct {
	ID        int64
	Type      string
	CreatedAt time.Time

	// A session_status event: its state and reason, and the ids of the tool
	// calls and harness tasks in flight as of it.
	State           string
	Reason          string
	ToolIDsInFlight []string
	TaskIDsInFlight []string

	// A tool_call event: the call's id and name, and the input fields that
	// say what it ran: its command and description cut short, whether it ran
	// in the background, and the time limit it was given in milliseconds, 0
	// when it named none.
	ToolID              string
	ToolName            string
	Command             string
	Description         string
	RunInBackground     bool
	TimeoutMilliseconds int64

	// A user_message event that tells of harness tasks ending: the
	// <task-notification> blocks of its text without their summaries, empty
	// for every other user message.
	TaskNotifications string
}

// ActiveSession is a session and when its newest event was stored.
type ActiveSession struct {
	SessionID  string
	LastActive time.Time
}

// SessionsActiveSince answers the sessions with an event stored at or after
// since, newest first.
func (s *Store) SessionsActiveSince(since time.Time) ([]ActiveSession, error) {
	rows, err := s.reader.Query(`SELECT session_id, last_active FROM sessions WHERE last_active >= $1 ORDER BY last_active DESC, session_id`, since.UTC())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	sessions := []ActiveSession{}
	for rows.Next() {
		var session ActiveSession
		if err := rows.Scan(&session.SessionID, &session.LastActive); err != nil {
			return nil, err
		}
		sessions = append(sessions, session)
	}
	return sessions, rows.Err()
}

// TimingEvents answers every event of the session, oldest first, as
// TimingEvent. A body is read only for the three types it takes fields from,
// and as json rather than jsonb, so a body holding a \u0000 elsewhere, which
// jsonb refuses, still reads; every other row gives its id, type and time
// from its own columns.
func (s *Store) TimingEvents(sessionID string) ([]TimingEvent, error) {
	rows, err := s.reader.Query(`
		SELECT id, type, created_at,
		       CASE WHEN type = 'session_status' THEN COALESCE(data->'status'->>'state', '') ELSE '' END,
		       CASE WHEN type = 'session_status' THEN COALESCE(data->'status'->>'reason', '') ELSE '' END,
		       CASE WHEN type = 'session_status' AND json_typeof(data->'status'->'tools') = 'array'
		            THEN COALESCE((SELECT string_agg(tool->>'tool_id', ' ') FROM json_array_elements(data->'status'->'tools') AS tool), '') ELSE '' END,
		       CASE WHEN type = 'session_status' AND json_typeof(data->'status'->'subagents') = 'array'
		            THEN COALESCE((SELECT string_agg(task->>'task_id', ' ') FROM json_array_elements(data->'status'->'subagents') AS task), '') ELSE '' END,
		       CASE WHEN type = 'tool_call' THEN COALESCE(data->'tool_call'->>'tool_id', '') ELSE '' END,
		       CASE WHEN type = 'tool_call' THEN COALESCE(data->'tool_call'->>'name', '') ELSE '' END,
		       CASE WHEN type = 'tool_call' AND json_typeof(data->'tool_call'->'input') = 'object'
		            THEN COALESCE(left(data->'tool_call'->'input'->>'command', $2), '') ELSE '' END,
		       CASE WHEN type = 'tool_call' AND json_typeof(data->'tool_call'->'input') = 'object'
		            THEN COALESCE(left(data->'tool_call'->'input'->>'description', $3), '') ELSE '' END,
		       CASE WHEN type = 'tool_call' AND json_typeof(data->'tool_call'->'input') = 'object'
		            THEN COALESCE(data->'tool_call'->'input'->>'run_in_background', '') ELSE '' END,
		       CASE WHEN type = 'tool_call' AND json_typeof(data->'tool_call'->'input') = 'object'
		            THEN COALESCE(data->'tool_call'->'input'->>'timeout', '') ELSE '' END,
		       CASE WHEN type = 'user_message' AND strpos(data->'result'->>'text', '<task-notification>') > 0
		            THEN left(regexp_replace(data->'result'->>'text', '<summary>.*?</summary>', '', 'g'), $4) ELSE '' END
		FROM events
		WHERE session_id = $1
		ORDER BY id`, sessionID, timingCommandCharacters, timingDescriptionCharacters, timingNotificationCharacters)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	events := []TimingEvent{}
	for rows.Next() {
		var event TimingEvent
		var toolIDs, taskIDs, runInBackground, timeout string
		if err := rows.Scan(&event.ID, &event.Type, &event.CreatedAt, &event.State, &event.Reason, &toolIDs, &taskIDs,
			&event.ToolID, &event.ToolName, &event.Command, &event.Description, &runInBackground, &timeout, &event.TaskNotifications); err != nil {
			return nil, err
		}
		event.ToolIDsInFlight = strings.Fields(toolIDs)
		event.TaskIDsInFlight = strings.Fields(taskIDs)
		event.RunInBackground = runInBackground == "true"
		event.TimeoutMilliseconds = wholeMilliseconds(timeout)
		events = append(events, event)
	}
	return events, rows.Err()
}

// wholeMilliseconds reads a time limit an agent wrote as a number; anything
// that is not a positive number is no limit.
func wholeMilliseconds(text string) int64 {
	value, err := strconv.ParseFloat(strings.TrimSpace(text), 64)
	if err != nil || value <= 0 {
		return 0
	}
	return int64(value)
}

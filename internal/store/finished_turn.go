package store

import "time"

// FinishedTurn is a session's newest finished turn as the session review reads
// it: the result event that ended it and, when the session's own principal
// began it by answering the turn before, that answer and the reply it answered.
type FinishedTurn struct {
	ResultEventID int64
	TurnID        string
	EndedAt       time.Time
	// FollowUp is nil when the turn began with anything but the principal's
	// answer to an earlier reply.
	FollowUp *FollowUp
}

// FollowUp is a person's message that started a turn and the final reply of
// the turn before it.
type FollowUp struct {
	UserMessageEventID int64
	Text               string
	PreviousReply      string
}

// CountChatsWithBriefRevisionsBetween counts the sessions with at least one
// brief revision written in [from, to): the chats that had a settled turn the
// brief pass read.
func (s *Store) CountChatsWithBriefRevisionsBetween(from, to time.Time) (int, error) {
	var count int
	err := s.dbRO.QueryRow(
		`SELECT COUNT(DISTINCT session_id) FROM session_brief_revisions WHERE created_at >= $1 AND created_at < $2`,
		from.UTC(), to.UTC(),
	).Scan(&count)
	return count, err
}

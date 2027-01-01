package projects

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// What chat search (internal/sessions/chatsearch) reads of the messages
// people wrote. Migration 0006 says how Postgres keeps their words.

// PersonMessageWordMatch is one word of a search found in one chat's messages.
type PersonMessageWordMatch struct {
	// Word is the word's place in the list searched for.
	Word      int
	SessionID string
	// Messages is how many of the chat's messages hold it.
	Messages int
}

// PersonMessageWordMatches is every chat with a message that holds one of the
// words. Each word is a tsquery of one word, as chatsearch writes them.
func (store *Store) PersonMessageWordMatches(ctx context.Context, wordQueries []string) ([]PersonMessageWordMatch, error) {
	rows, err := store.database.QueryContext(ctx, `
		SELECT searched.position - 1, response.session_id, count(*)
		FROM unnest($1::text[]) WITH ORDINALITY AS searched (word, position)
		JOIN person_responses response ON response.text_words @@ searched.word::tsquery AND `+writtenByThePerson+`
		GROUP BY 1, 2`, wordQueries)
	if err != nil {
		return nil, fmt.Errorf("searching people's messages: %w", err)
	}
	defer rows.Close()
	var matches []PersonMessageWordMatch
	for rows.Next() {
		var match PersonMessageWordMatch
		if err := rows.Scan(&match.Word, &match.SessionID, &match.Messages); err != nil {
			return nil, err
		}
		matches = append(matches, match)
	}
	return matches, rows.Err()
}

// PersonMessageCounts is how many messages people wrote in each chat inside
// [since, until); a zero time leaves that side open. A chat with none is
// absent.
func (store *Store) PersonMessageCounts(ctx context.Context, since, until time.Time) (map[string]int64, error) {
	query, arguments := `SELECT session_id, count(*) FROM person_responses WHERE `+writtenByThePerson, []any{}
	if !since.IsZero() {
		arguments = append(arguments, since.Unix())
		query += fmt.Sprintf(" AND sent_at >= $%d", len(arguments))
	}
	if !until.IsZero() {
		arguments = append(arguments, until.Unix())
		query += fmt.Sprintf(" AND sent_at < $%d", len(arguments))
	}
	rows, err := store.database.QueryContext(ctx, query+` GROUP BY session_id`, arguments...)
	if err != nil {
		return nil, fmt.Errorf("counting people's messages: %w", err)
	}
	defer rows.Close()
	counts := map[string]int64{}
	for rows.Next() {
		var sessionID string
		var count int64
		if err := rows.Scan(&sessionID, &count); err != nil {
			return nil, err
		}
		counts[sessionID] = count
	}
	return counts, rows.Err()
}

// PersonMessageExcerpt is the part of a chat's best matching message around
// the words searched for.
type PersonMessageExcerpt struct {
	EventID int64
	SentAt  time.Time
	Text    string
}

// PersonMessageExcerpts is, for each of the chats that has one, the message
// that best matches the words, cut to the part around them. anyWordQuery is a
// tsquery of the words joined by |.
func (store *Store) PersonMessageExcerpts(ctx context.Context, sessionIDs []string, anyWordQuery string) (map[string]PersonMessageExcerpt, error) {
	rows, err := store.database.QueryContext(ctx, `
		SELECT best.session_id, best.event_id, best.sent_at,
			ts_headline('english', left(best.text, 20000), $2::tsquery, 'StartSel="", StopSel="", MaxWords=28, MinWords=14')
		FROM (
			SELECT DISTINCT ON (session_id) session_id, event_id, sent_at, text
			FROM person_responses
			WHERE session_id = ANY($1) AND text_words @@ $2::tsquery AND `+writtenByThePerson+`
			ORDER BY session_id, ts_rank(text_words, $2::tsquery) DESC, event_id DESC
		) best`, sessionIDs, anyWordQuery)
	if err != nil {
		return nil, fmt.Errorf("reading the messages a search matched: %w", err)
	}
	defer rows.Close()
	excerpts := map[string]PersonMessageExcerpt{}
	for rows.Next() {
		var sessionID string
		var excerpt PersonMessageExcerpt
		var sentAt int64
		if err := rows.Scan(&sessionID, &excerpt.EventID, &sentAt, &excerpt.Text); err != nil {
			return nil, err
		}
		excerpt.SentAt = time.Unix(sentAt, 0)
		excerpts[sessionID] = excerpt
	}
	return excerpts, rows.Err()
}

// PersonResponsesRecordedAfter is the next limit messages recorded after the
// response with an id, in the order they were recorded; "" starts at the
// first.
func (store *Store) PersonResponsesRecordedAfter(ctx context.Context, responseID string, limit int) ([]PersonResponse, error) {
	number, isID := recordNumberOf(PersonResponseIDPrefix, responseID)
	if !isID && responseID != "" {
		return nil, fmt.Errorf("%w: %q is not a person's response id", ErrInvalid, responseID)
	}
	rows, err := store.database.QueryContext(ctx, `SELECT `+personResponseColumns+` FROM person_responses WHERE number > $1 AND `+writtenByThePerson+` ORDER BY number LIMIT $2`, number, limit)
	if err != nil {
		return nil, err
	}
	return scanPersonResponses(rows)
}

// SessionsFiledUnder is every session filed under a project or under any
// project below it. The project is named by its id, or by its name, which
// exactly one live project must carry; none is ErrNotFound and several are
// ErrInvalid.
func (store *Store) SessionsFiledUnder(project string) ([]string, error) {
	number, isID := recordNumberOf(ProjectIDPrefix, project)
	if !isID {
		live, err := store.Projects(ProjectFilter{})
		if err != nil {
			return nil, err
		}
		var named []Project
		for _, candidate := range live {
			if strings.EqualFold(candidate.Name, project) {
				named = append(named, candidate)
			}
		}
		switch len(named) {
		case 0:
			return nil, fmt.Errorf("project %q: %w", project, ErrNotFound)
		case 1:
			number, _ = recordNumberOf(ProjectIDPrefix, named[0].ID)
		default:
			return nil, fmt.Errorf("%w: %d live projects are named %q; give one's id", ErrInvalid, len(named), project)
		}
	} else if _, err := store.Project(project); err != nil {
		return nil, err
	}
	rows, err := store.database.Query(`
		WITH RECURSIVE below (number) AS (
			SELECT $1::bigint
			UNION
			SELECT child.number FROM projects child JOIN below ON child.parent_number = below.number
		)
		SELECT DISTINCT entity_ref FROM project_links WHERE entity_type = $2 AND project_number IN (SELECT number FROM below)`, number, EntitySession)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	sessionIDs := []string{}
	for rows.Next() {
		var sessionID string
		if err := rows.Scan(&sessionID); err != nil {
			return nil, err
		}
		sessionIDs = append(sessionIDs, sessionID)
	}
	return sessionIDs, rows.Err()
}

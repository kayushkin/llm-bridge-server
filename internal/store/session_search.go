package store

import (
	"context"
	"fmt"
)

// What chat search (internal/sessions/chatsearch) reads here: the words of a
// query, and the sessions whose title or goal holds them. Migration 0018 says
// how Postgres keeps those words.

// Where a session holds a word it was searched for.
const (
	SessionWordInTitle = "title"
	SessionWordInGoal  = "goal"
)

// SessionWordMatch is one word of a search found in one session.
type SessionWordMatch struct {
	// Word is the word's place in the list searched for.
	Word      int
	Where     string
	SessionID string
}

// SearchWords is the distinct words of a text as search compares them:
// lowercase, stemmed, without the common ones, in alphabetical order.
func (s *Store) SearchWords(ctx context.Context, text string) ([]string, error) {
	rows, err := s.dbRO.QueryContext(ctx, `SELECT unnest(tsvector_to_array(search_words($1)))`, text)
	if err != nil {
		return nil, fmt.Errorf("splitting a search into words: %w", err)
	}
	defer rows.Close()
	var words []string
	for rows.Next() {
		var word string
		if err := rows.Scan(&word); err != nil {
			return nil, err
		}
		words = append(words, word)
	}
	return words, rows.Err()
}

// TitleAndGoalWordMatches is every session whose title, or a goal of its
// brief, holds one of the words. Each word is a tsquery of one word, as
// chatsearch writes them.
func (s *Store) TitleAndGoalWordMatches(ctx context.Context, wordQueries []string) ([]SessionWordMatch, error) {
	rows, err := s.dbRO.QueryContext(ctx, `
		SELECT searched.position - 1, 'title', title.session_id
		FROM unnest($1::text[]) WITH ORDINALITY AS searched (word, position)
		JOIN session_title_words title ON title.words @@ searched.word::tsquery
		UNION ALL
		SELECT DISTINCT searched.position - 1, 'goal', revision.session_id
		FROM unnest($1::text[]) WITH ORDINALITY AS searched (word, position)
		JOIN session_brief_revisions revision ON revision.overall_goal_words @@ searched.word::tsquery`, wordQueries)
	if err != nil {
		return nil, fmt.Errorf("searching titles and goals: %w", err)
	}
	defer rows.Close()
	var matches []SessionWordMatch
	for rows.Next() {
		var match SessionWordMatch
		if err := rows.Scan(&match.Word, &match.Where, &match.SessionID); err != nil {
			return nil, err
		}
		matches = append(matches, match)
	}
	return matches, rows.Err()
}

// SessionsWithTitleContaining is every session whose title holds the text as
// typed, whatever its case.
func (s *Store) SessionsWithTitleContaining(ctx context.Context, text string) ([]string, error) {
	rows, err := s.dbRO.QueryContext(ctx, `SELECT session_id FROM session_title_words WHERE position(lower($1) IN lowercase_title) > 0`, text)
	if err != nil {
		return nil, fmt.Errorf("searching titles: %w", err)
	}
	defer rows.Close()
	var sessionIDs []string
	for rows.Next() {
		var sessionID string
		if err := rows.Scan(&sessionID); err != nil {
			return nil, err
		}
		sessionIDs = append(sessionIDs, sessionID)
	}
	return sessionIDs, rows.Err()
}

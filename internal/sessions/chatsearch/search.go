// Package chatsearch finds chats by what they are called, what they are for
// and what the person wrote in them, from word indexes Postgres keeps
// (migration 0018 of the bridge core and 0006 of the projects module). It
// never reads the session log; that is the deep search
// (internal/sessionlog/store), which a caller asks for by name.
package chatsearch

import (
	"context"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/projects"
	"github.com/kayushkin/llm-bridge/msg"
)

// PersonMessages is the recorded messages of people, which the projects
// module holds.
type PersonMessages interface {
	PersonMessageWordMatches(ctx context.Context, wordQueries []string) ([]projects.PersonMessageWordMatch, error)
	PersonMessageCounts(ctx context.Context, since, until time.Time) (map[string]int64, error)
	PersonMessageExcerpts(ctx context.Context, sessionIDs []string, anyWordQuery string) (map[string]projects.PersonMessageExcerpt, error)
}

// Places turns a project, repository or machine a search names, by its id or
// by its name, into the sessions or instances there. An unknown one is an
// *UnknownPlaceError.
type Places interface {
	// SessionsFiledUnder is the sessions filed under the project or any
	// project below it.
	SessionsFiledUnder(project string) ([]string, error)
	// SessionsThatChanged is the sessions that moved a ref of the repository.
	SessionsThatChanged(repository string) ([]string, error)
	InstancesOn(machine string) ([]string, error)
}

// UnknownPlaceError is a filter that names nothing the server holds.
type UnknownPlaceError struct{ Message string }

func (e *UnknownPlaceError) Error() string { return e.Message }

// Request is one search. Every filter that is set must hold; a filter of
// several values holds for any of them.
type Request struct {
	// Text is what to look for. Empty lists what the filters leave, newest
	// first.
	Text string
	// Since and Until narrow to the chats a person wrote in, or started,
	// inside [Since, Until); a zero time leaves that side open. A session no
	// person wrote in counts by its whole life.
	Since, Until time.Time
	Projects     []string
	Repositories []string
	Machines     []string
	Harnesses    []string
	// EverySession searches the sessions no person talks in too: delegates,
	// scheduled jobs, workers. One-shot model calls are never searched.
	EverySession bool
	Limit        int
	// OwnedByPrincipalID and OwnedThroughPeerPrincipalID are the caller's
	// scope (requestcaller.SessionScopeFilterOfRequest), never its choice.
	OwnedByPrincipalID          string
	OwnedThroughPeerPrincipalID string
}

func (request Request) narrows() bool {
	return !request.Since.IsZero() || !request.Until.IsZero() ||
		len(request.Projects)+len(request.Repositories)+len(request.Machines)+len(request.Harnesses) > 0
}

// Hit is one chat a search found, best first.
type Hit struct {
	SessionID   string    `json:"session_id"`
	DisplayName string    `json:"display_name"`
	Harness     string    `json:"harness"`
	WorkingDir  string    `json:"working_dir"`
	State       string    `json:"state"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
	// MatchCount is how many places hold a word of the search: the title, the
	// goal, and each message of the person's.
	MatchCount int `json:"match_count"`
	// TitleMatched is set when the title holds every word, or the text as
	// typed; those chats come first.
	TitleMatched bool `json:"title_matched"`
	// Excerpt is the best matching message of the person's, absent when only
	// the title or the goal matched and beyond the first excerptedHits.
	Excerpt *Excerpt `json:"excerpt,omitempty"`
}

// Excerpt is the part of a message around the words searched for.
type Excerpt struct {
	EventID int64     `json:"event_id"`
	SentAt  time.Time `json:"sent_at"`
	Text    string    `json:"text"`
}

const (
	defaultLimit = 50
	maximumLimit = 500
	// excerptedHits is how many hits carry an excerpt: cutting one out reads
	// the whole message.
	excerptedHits = 50
	// maximumWords is how many words of a long text are looked up.
	maximumWords = 40
	// sessionsRead is the most sessions one search ranks, newest first.
	sessionsRead = 5000
)

// Service answers searches.
type Service struct {
	Store *store.Store
	// Messages is nil until the projects module is open.
	Messages func() PersonMessages
	Places   Places
}

// Search answers a request, best first.
func (s *Service) Search(ctx context.Context, request Request) ([]Hit, error) {
	request.Text = strings.TrimSpace(request.Text)
	if request.Limit <= 0 {
		request.Limit = defaultLimit
	}
	request.Limit = min(request.Limit, maximumLimit)
	if request.Text == "" && !request.narrows() {
		return []Hit{}, nil
	}
	filter, reachable, err := s.sessionFilter(request)
	if err != nil || !reachable {
		return []Hit{}, err
	}
	messages := s.Messages()
	if messages == nil {
		return nil, errMessagesOff
	}
	written, err := messages.PersonMessageCounts(ctx, time.Time{}, time.Time{})
	if err != nil {
		return nil, err
	}
	var found matches
	if request.Text != "" {
		found, err = s.match(ctx, messages, request.Text)
		if err != nil {
			return nil, err
		}
		filter.SessionIDs = intersection(filter.SessionIDs, found.sessionIDs())
		if len(filter.SessionIDs) == 0 {
			return []Hit{}, nil
		}
	}
	if !request.Since.IsZero() || !request.Until.IsZero() {
		writtenInWindow, err := messages.PersonMessageCounts(ctx, request.Since, request.Until)
		if err != nil {
			return nil, err
		}
		filter.ActiveIn = &store.SessionActivityWindow{Since: request.Since, Until: request.Until,
			Written: slices.Sorted(maps.Keys(written)), WrittenInWindow: slices.Sorted(maps.Keys(writtenInWindow))}
	}
	rows, err := s.Store.ListSessionSummaries(sessionsRead, "", filter)
	if err != nil {
		return nil, err
	}
	hits := found.rank(rows, written)
	hits = hits[:min(len(hits), request.Limit)]
	return hits, addExcerpts(ctx, messages, hits, found.words)
}

// sessionFilter is the request's filters as the session list takes them, and
// false when a filter leaves no session at all.
func (s *Service) sessionFilter(request Request) (store.SessionSummaryFilter, bool, error) {
	filter := store.SessionSummaryFilter{
		Harnesses: request.Harnesses, WithoutOneShots: true,
		OwnedByPrincipalID: request.OwnedByPrincipalID, OwnedThroughPeerPrincipalID: request.OwnedThroughPeerPrincipalID,
	}
	if !request.EverySession {
		filter.Types = []string{string(msg.SessionTypeInteractive)}
	}
	instanceIDs, err := union(request.Machines, s.Places.InstancesOn)
	if err != nil {
		return filter, false, err
	}
	filter.InstanceIDs = instanceIDs
	filed, err := union(request.Projects, s.Places.SessionsFiledUnder)
	if err != nil {
		return filter, false, err
	}
	changed, err := union(request.Repositories, s.Places.SessionsThatChanged)
	if err != nil {
		return filter, false, err
	}
	filter.SessionIDs = intersection(filed, changed)
	nothingLeft := (instanceIDs != nil && len(instanceIDs) == 0) || (filter.SessionIDs != nil && len(filter.SessionIDs) == 0)
	return filter, !nothingLeft, nil
}

// match looks the text up everywhere it can be found.
func (s *Service) match(ctx context.Context, messages PersonMessages, text string) (matches, error) {
	words, err := s.Store.SearchWords(ctx, text)
	if err != nil {
		return matches{}, err
	}
	found := matches{text: text, words: wordsThatTellChatsApart(words), places: map[string]map[int]wordPlaces{}, literalTitles: map[string]bool{}}
	literal, err := s.Store.SessionsWithTitleContaining(ctx, text)
	if err != nil {
		return matches{}, err
	}
	for _, sessionID := range literal {
		found.literalTitles[sessionID] = true
	}
	if len(found.words) == 0 {
		return found, nil
	}
	queries := make([]string, len(found.words))
	for i, word := range found.words {
		queries[i] = wordQuery(word)
	}
	titlesAndGoals, err := s.Store.TitleAndGoalWordMatches(ctx, queries)
	if err != nil {
		return matches{}, err
	}
	for _, match := range titlesAndGoals {
		found.at(match.SessionID, match.Word, func(places *wordPlaces) {
			if match.Where == store.SessionWordInTitle {
				places.title = true
			} else {
				places.goal = true
			}
		})
	}
	inMessages, err := messages.PersonMessageWordMatches(ctx, queries)
	if err != nil {
		return matches{}, err
	}
	for _, match := range inMessages {
		found.at(match.SessionID, match.Word, func(places *wordPlaces) { places.messages = match.Messages })
	}
	return found, nil
}

func addExcerpts(ctx context.Context, messages PersonMessages, hits []Hit, words []string) error {
	if len(words) == 0 || len(hits) == 0 {
		return nil
	}
	excerpted := hits[:min(len(hits), excerptedHits)]
	sessionIDs := make([]string, len(excerpted))
	for i, hit := range excerpted {
		sessionIDs[i] = hit.SessionID
	}
	queries := make([]string, len(words))
	for i, word := range words {
		queries[i] = wordQuery(word)
	}
	excerpts, err := messages.PersonMessageExcerpts(ctx, sessionIDs, strings.Join(queries, " | "))
	if err != nil {
		return err
	}
	for i := range excerpted {
		if excerpt, found := excerpts[excerpted[i].SessionID]; found {
			excerpted[i].Excerpt = &Excerpt{EventID: excerpt.EventID, SentAt: excerpt.SentAt, Text: strings.Join(strings.Fields(excerpt.Text), " ")}
		}
	}
	return nil
}

// union is everything read answers for any of the names: nil for no names,
// which narrows nothing, and empty for names that hold nothing.
func union(names []string, read func(string) ([]string, error)) ([]string, error) {
	if len(names) == 0 {
		return nil, nil
	}
	all := []string{}
	for _, name := range names {
		some, err := read(name)
		if err != nil {
			return nil, err
		}
		all = append(all, some...)
	}
	slices.Sort(all)
	return slices.Compact(all), nil
}

// intersection is the ids in both lists. A nil list narrows nothing; an empty
// one that is not nil leaves nothing.
func intersection(a, b []string) []string {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	inB := make(map[string]bool, len(b))
	for _, id := range b {
		inB[id] = true
	}
	both := []string{}
	for _, id := range a {
		if inB[id] {
			both = append(both, id)
		}
	}
	return both
}

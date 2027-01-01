// Package continuations says which earlier chats a chat continues: the one it
// was forked from, the one whose button started it, and the ones the person
// named in it.
package continuations

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/projects"
)

// PersonMessages is the recorded messages of people, which the projects
// module holds.
type PersonMessages interface {
	PersonResponsesRecordedAfter(ctx context.Context, responseID string, limit int) ([]projects.PersonResponse, error)
	// PersonResponses is the messages of one chat still taken for a person's.
	PersonResponses(filter projects.PersonResponseFilter) ([]projects.PersonResponse, error)
	// EventIDsOfSessionWrittenResponses is the messages that turned out to be
	// another session's.
	EventIDsOfSessionWrittenResponses(ctx context.Context) ([]int64, error)
}

// Service records the chats people name and answers what a chat continues.
type Service struct {
	Store *store.Store
}

const messagesReadAtOnce = 500

// RecordNamedChats reads the messages people wrote since the last pass and
// records each earlier chat one names, by its id or by its title in quotation
// marks. It answers how many it found. A title without quotation marks is not
// taken as a name: of 270 such matches in the messages up to December 2026,
// nearly all were the same everyday words, "What's the weather" and the like.
func (s *Service) RecordNamedChats(ctx context.Context, messages PersonMessages) (int, error) {
	if err := s.takeBackLinksSessionsNamed(ctx, messages); err != nil {
		return 0, err
	}
	readThrough, err := s.Store.SessionContinuationReaderPosition(ctx)
	if err != nil {
		return 0, err
	}
	recorded := 0
	for {
		batch, err := messages.PersonResponsesRecordedAfter(ctx, readThrough, messagesReadAtOnce)
		if err != nil || len(batch) == 0 {
			return recorded, err
		}
		named, err := s.chatsNamedIn(ctx, batch)
		if err != nil {
			return recorded, err
		}
		readThrough = batch[len(batch)-1].ID
		if err := s.Store.RecordSessionContinuations(ctx, named, readThrough); err != nil {
			return recorded, err
		}
		recorded += len(named)
	}
}

// takeBackLinksSessionsNamed removes the links whose message turned out to be
// another session's, and keeps those a message of the person's in the same
// chat names as well.
func (s *Service) takeBackLinksSessionsNamed(ctx context.Context, messages PersonMessages) error {
	eventIDs, err := messages.EventIDsOfSessionWrittenResponses(ctx)
	if err != nil || len(eventIDs) == 0 {
		return err
	}
	linked, err := s.Store.SessionsLinkedByMessages(ctx, eventIDs)
	if err != nil {
		return err
	}
	for _, sessionID := range linked {
		theirs, err := messages.PersonResponses(projects.PersonResponseFilter{SessionID: sessionID})
		if err != nil {
			return err
		}
		named, err := s.chatsNamedIn(ctx, theirs)
		if err != nil {
			return err
		}
		if err := s.Store.ReplaceSessionContinuationsOfMessages(ctx, sessionID, eventIDs, named); err != nil {
			return err
		}
	}
	return nil
}

// chatsNamedIn is the earlier chats the messages name.
func (s *Service) chatsNamedIn(ctx context.Context, messages []projects.PersonResponse) ([]store.SessionContinuation, error) {
	var sessionIDs, titles []string
	for _, message := range messages {
		sessionIDs = append(append(sessionIDs, message.SessionID), sessionIDsIn(message.Text)...)
		titles = append(titles, quotedTitlesIn(message.Text)...)
	}
	sessions, err := s.Store.SessionsNamed(ctx, sessionIDs, titles)
	if err != nil {
		return nil, err
	}
	byID, byTitle := map[string]store.NamedSession{}, map[string][]store.NamedSession{}
	for _, session := range sessions {
		byID[session.SessionID] = session
		byTitle[session.LowercaseTitle] = append(byTitle[session.LowercaseTitle], session)
	}
	var named []store.SessionContinuation
	for _, message := range messages {
		chat, known := byID[message.SessionID]
		if !known {
			continue
		}
		startedBefore := func(session store.NamedSession) bool { return session.CreatedAt.Before(chat.CreatedAt) }
		add := func(earlier store.NamedSession, basis string) {
			named = append(named, store.SessionContinuation{SessionID: chat.SessionID, EarlierSessionID: earlier.SessionID, Basis: basis, EventID: message.EventID})
		}
		for _, sessionID := range sessionIDsIn(message.Text) {
			if session, found := byID[sessionID]; found && startedBefore(session) {
				add(session, store.ContinuesAsNamedByID)
			}
		}
		for _, title := range quotedTitlesIn(message.Text) {
			// Two earlier chats of one title: the words do not say which.
			if earlier := slices.DeleteFunc(slices.Clone(byTitle[title]), func(session store.NamedSession) bool { return !startedBefore(session) }); len(earlier) == 1 {
				add(earlier[0], store.ContinuesAsNamedByTitle)
			}
		}
	}
	return named, nil
}

// maximumNamed is how many chats one message may name. A message with more is
// a listing or a pasted log, not a pointer to what it continues.
const maximumNamed = 5

var sessionIDPattern = regexp.MustCompile(`\bbr_[0-9]{16,20}\b`)

// sessionIDsIn is the session ids a message holds, nil when it holds more
// than a person names.
func sessionIDsIn(text string) []string {
	sessionIDs := sessionIDPattern.FindAllString(text, -1)
	slices.Sort(sessionIDs)
	sessionIDs = slices.Compact(sessionIDs)
	if len(sessionIDs) > maximumNamed {
		return nil
	}
	return sessionIDs
}

// quotationMarks pairs each opening mark with its closing one.
var quotationMarks = map[rune]rune{'\'': '\'', '"': '"', '`': '`', '‘': '’', '“': '”'}

// The characters a quoted title may have. A shorter one is a word quoted for
// another reason, and the title index keeps the first 200.
const (
	shortestTitle = 8
	longestTitle  = 200
)

// quotedTitlesIn is every quoted text in a message that could be a title,
// lowercase. A title may hold the closing mark itself, as an apostrophe, so
// each place the quotation may end is tried.
func quotedTitlesIn(text string) []string {
	var titles []string
	before := ' '
	for at, opening := range text {
		closing, opens := quotationMarks[opening]
		if opens && !unicode.IsLetter(before) && !unicode.IsDigit(before) {
			titles = append(titles, quotationsFrom(text[at+utf8.RuneLen(opening):], closing)...)
		}
		before = opening
	}
	slices.Sort(titles)
	return slices.Compact(titles)
}

// quotationsFrom is every text from the start of rest to a closing mark that
// may end the quotation: one no letter or digit follows, on the same line.
func quotationsFrom(rest string, closing rune) []string {
	var quotations []string
	characters := 0
	for at, character := range rest {
		if character == '\n' || characters > longestTitle {
			break
		}
		if character == closing && characters >= shortestTitle {
			after, _ := utf8.DecodeRuneInString(rest[at+utf8.RuneLen(closing):])
			if !unicode.IsLetter(after) && !unicode.IsDigit(after) {
				quotations = append(quotations, strings.ToLower(strings.TrimSpace(rest[:at])))
			}
		}
		characters++
	}
	return quotations
}

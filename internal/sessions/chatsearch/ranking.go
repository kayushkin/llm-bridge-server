package chatsearch

import (
	"math"
	"slices"
	"strings"

	"github.com/kayushkin/llm-bridge-server/internal/store"
)

// How a hit is scored. Each word of the search scores a chat by BM25: a rare
// word counts more than a common one, a word in the title or the goal more
// than one in a message, and a word in ten messages more than in one but not
// ten times more. Tried on the real "which chat was it?" requests of
// 2026-12-28.
const (
	titleWeight = 4
	goalWeight  = 2
	// saturation and lengthShare are BM25's k1 and b.
	saturation  = 1.2
	lengthShare = 0.5
	// leastWeightMatched is the share of the search's words, rare ones
	// counting more, a chat must hold to be a hit at all.
	leastWeightMatched = 1.0 / 3
)

// wordsForChats are what a person calls the thing searched for, as search
// words. They say nothing about which one.
var wordsForChats = []string{"chat", "convers", "convo", "session"}

// wordsThatTellChatsApart leaves out the words for a chat itself, unless the
// search has no others, and cuts a long text to its first maximumWords.
func wordsThatTellChatsApart(words []string) []string {
	telling := slices.DeleteFunc(slices.Clone(words), func(word string) bool { return slices.Contains(wordsForChats, word) })
	if len(telling) == 0 {
		telling = words
	}
	return telling[:min(len(telling), maximumWords)]
}

// wordQuery is one word as a tsquery that finds it.
func wordQuery(word string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, "'", "''").Replace(word) + "'"
}

// wordPlaces is where one chat holds one word.
type wordPlaces struct {
	title, goal bool
	messages    int
}

func (places wordPlaces) count() int {
	count := places.messages
	if places.title {
		count++
	}
	if places.goal {
		count++
	}
	return count
}

func (places wordPlaces) weight() float64 {
	weight := float64(places.messages)
	if places.title {
		weight += titleWeight
	}
	if places.goal {
		weight += goalWeight
	}
	return weight
}

// matches is everywhere a search's text was found.
type matches struct {
	text  string
	words []string
	// places is where each chat holds each word, by the word's place in words.
	places map[string]map[int]wordPlaces
	// literalTitles are the chats whose title holds the text as typed.
	literalTitles map[string]bool
}

func (m matches) at(sessionID string, word int, change func(*wordPlaces)) {
	if m.places[sessionID] == nil {
		m.places[sessionID] = map[int]wordPlaces{}
	}
	places := m.places[sessionID][word]
	change(&places)
	m.places[sessionID][word] = places
}

// sessionIDs is every chat the text may name: one that holds a word, one
// whose title holds the text, and the text itself, which may be an id.
func (m matches) sessionIDs() []string {
	sessionIDs := []string{m.text}
	for sessionID := range m.places {
		sessionIDs = append(sessionIDs, sessionID)
	}
	for sessionID := range m.literalTitles {
		sessionIDs = append(sessionIDs, sessionID)
	}
	slices.Sort(sessionIDs)
	return slices.Compact(sessionIDs)
}

// rank turns the rows into hits, best first: the chat whose id was given,
// then the chats whose title matches, then the rest by score, newest first
// among equals. With no text searched for it keeps the rows' order. messages
// is how many messages each chat holds.
func (m matches) rank(rows []store.SessionSummaryRow, messages map[string]int64) []Hit {
	type scoredHit struct {
		Hit
		score float64
	}
	weights, averageLength := m.wordWeights(rows, messages)
	scored := make([]scoredHit, 0, len(rows))
	for _, row := range rows {
		hit := scoredHit{Hit: hitOfRow(row)}
		inTitle, weightMatched, weightSearched := 0, 0.0, 0.0
		lengthRatio := float64(messages[row.SessionID]) / averageLength
		for word := range m.words {
			weightSearched += weights[word]
			places, found := m.places[row.SessionID][word]
			if !found {
				continue
			}
			if places.title {
				inTitle++
			}
			hit.MatchCount += places.count()
			weightMatched += weights[word]
			frequency := places.weight()
			hit.score += weights[word] * frequency * (saturation + 1) / (frequency + saturation*(1-lengthShare+lengthShare*lengthRatio))
		}
		hit.TitleMatched = m.literalTitles[row.SessionID] || (len(m.words) > 0 && inTitle == len(m.words))
		if m.text != "" && !hit.TitleMatched && row.SessionID != m.text && weightMatched < leastWeightMatched*weightSearched {
			continue
		}
		scored = append(scored, hit)
	}
	tier := func(hit scoredHit) int {
		switch {
		case m.text != "" && hit.SessionID == m.text:
			return 0
		case hit.TitleMatched:
			return 1
		}
		return 2
	}
	slices.SortStableFunc(scored, func(a, b scoredHit) int {
		if order := tier(a) - tier(b); order != 0 {
			return order
		}
		switch {
		case a.score > b.score:
			return -1
		case a.score < b.score:
			return 1
		}
		return b.UpdatedAt.Compare(a.UpdatedAt)
	})
	hits := make([]Hit, len(scored))
	for i, hit := range scored {
		hits[i] = hit.Hit
	}
	return hits
}

// wordWeights is how much each word says, more the fewer chats hold it and
// nothing when none does, and how many messages a chat holds on average.
func (m matches) wordWeights(rows []store.SessionSummaryRow, messages map[string]int64) (weights []float64, averageLength float64) {
	holding := make([]int, len(m.words))
	for _, row := range rows {
		for word := range m.places[row.SessionID] {
			holding[word]++
		}
	}
	total := int64(0)
	for _, count := range messages {
		total += count
	}
	averageLength = max(1, float64(total)/float64(max(1, len(messages))))
	chats := float64(max(len(messages), len(rows)))
	weights = make([]float64, len(m.words))
	for word, count := range holding {
		if count > 0 {
			weights[word] = math.Log(1 + (chats-float64(count)+0.5)/(float64(count)+0.5))
		}
	}
	return weights, averageLength
}

func hitOfRow(row store.SessionSummaryRow) Hit {
	return Hit{SessionID: row.SessionID, DisplayName: row.DisplayName, Harness: row.Harness, WorkingDir: row.WorkingDir,
		State: row.State, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt}
}

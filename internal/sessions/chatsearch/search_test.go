package chatsearch

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge-server/internal/store/storetest"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/projects"
	"github.com/kayushkin/llm-bridge-server/postgresstorage/postgrestest"
	"github.com/kayushkin/llm-bridge/msg"
)

// chats is a server's chats and people's messages, and the service that
// searches them.
type chats struct {
	*testing.T
	*Service
	projects *projects.Store
	core     *sql.DB // the store's database, to set when a chat began
	eventID  int64
}

// places is Places over fixed lists.
type places map[string][]string

func (p places) named(name string) ([]string, error) {
	if ids, found := p[name]; found {
		return ids, nil
	}
	return nil, &UnknownPlaceError{Message: "no " + name}
}
func (p places) SessionsFiledUnder(project string) ([]string, error)     { return p.named(project) }
func (p places) SessionsThatChanged(repository string) ([]string, error) { return p.named(repository) }
func (p places) InstancesOn(machine string) ([]string, error)            { return p.named(machine) }

func newChats(t *testing.T) *chats {
	t.Helper()
	module, err := projects.Module()
	if err != nil {
		t.Fatal(err)
	}
	messages := projects.New(postgrestest.NewDatabase(t, module).Open(module))
	coreModule, err := store.Module()
	if err != nil {
		t.Fatal(err)
	}
	core := storetest.NewDatabase(t)
	return &chats{T: t, projects: messages, core: core.Open(coreModule), Service: &Service{
		Store: core.OpenStore(), Places: places{}, Messages: func() PersonMessages { return messages },
	}}
}

// start is a chat a person began at the time with the messages, a minute
// apart.
func (c *chats) start(session store.Session, at time.Time, messages ...string) {
	c.Helper()
	if session.Harness == "" {
		session.Harness = "claude_code"
	}
	if session.Type == "" {
		session.Type = msg.SessionTypeInteractive
	}
	session.State = "idle"
	if err := c.Store.CreateSession(&session); err != nil {
		c.Fatal(err)
	}
	if _, err := c.core.Exec(`UPDATE sessions SET created_at = $1, updated_at = $1 WHERE bridge_id = $2`, at, session.SessionID); err != nil {
		c.Fatal(err)
	}
	c.write(session.SessionID, at, messages...)
}

func (c *chats) write(sessionID string, at time.Time, messages ...string) {
	c.Helper()
	var responses []projects.PersonResponse
	for i, text := range messages {
		c.eventID++
		responses = append(responses, projects.PersonResponse{SessionID: sessionID, EventID: c.eventID, SenderPrincipalID: "principal_000001",
			SenderBasis: projects.PersonResponseSenderRecorded, SummaryKind: projects.PersonResponseSummaryNoReply, Text: text,
			SentAt: at.Add(time.Duration(i) * time.Minute).Unix()})
	}
	if _, err := c.projects.RecordPersonResponses(responses, nil, projects.PersonResponseReaderPosition{ReadThroughEventID: c.eventID}); err != nil {
		c.Fatal(err)
	}
}

func (c *chats) goal(sessionID, goal string) {
	c.Helper()
	if err := c.Store.ApplySessionBriefUpdate(store.SessionBriefUpdate{SessionID: sessionID,
		Revision: msg.SessionBriefRevision{ID: "sbrev_" + sessionID, OverallGoal: goal}}); err != nil {
		c.Fatal(err)
	}
}

func (c *chats) find(request Request) []Hit {
	c.Helper()
	hits, err := c.Search(context.Background(), request)
	if err != nil {
		c.Fatalf("searching %+v: %v", request, err)
	}
	return hits
}

func (c *chats) expect(request Request, want ...string) {
	c.Helper()
	if got := idsOf(c.find(request)); !slices.Equal(got, want) {
		c.Errorf("searching %+v found %v, want %v", request, got, want)
	}
}

func idsOf(hits []Hit) []string {
	ids := []string{}
	for _, hit := range hits {
		ids = append(ids, hit.SessionID)
	}
	return ids
}

var noon = time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

func TestATitleMatchComesBeforeAGoalAndAGoalBeforeAMessage(t *testing.T) {
	c := newChats(t)
	c.start(store.Session{SessionID: "br_message", DisplayName: "Morning"}, noon.Add(3*time.Hour), "the lantern flickers, does the lantern need oil?")
	c.start(store.Session{SessionID: "br_goal", DisplayName: "Evening"}, noon.Add(2*time.Hour), "hello")
	c.goal("br_goal", "Fix the lanterns")
	c.start(store.Session{SessionID: "br_title", DisplayName: "Lantern repair"}, noon, "hello")
	c.start(store.Session{SessionID: "br_other", DisplayName: "Boats"}, noon, "nothing here")

	c.expect(Request{Text: "lantern"}, "br_title", "br_goal", "br_message")
	c.expect(Request{Text: "that chat about the lantern"}, "br_title", "br_goal", "br_message")
	c.expect(Request{Text: "antern re"}, "br_title")
	c.expect(Request{Text: "br_other"}, "br_other")
	c.expect(Request{Text: "submarine"})
	c.expect(Request{Text: "it's a %_\\ ' \" & | ! ( :* test"})

	hits := c.find(Request{Text: "lantern oil"})
	if hits[0].SessionID != "br_message" || hits[0].Excerpt == nil || hits[0].Excerpt.Text == "" || hits[0].MatchCount != 2 {
		t.Errorf("the chat with both words = %+v, want br_message first, its message quoted and 2 matches", hits[0])
	}
}

// A rename moves the chat's words; a goal or message written later is found
// at once, since no pass has to run.
func TestAChangeIsFoundAsSoonAsItIsWritten(t *testing.T) {
	c := newChats(t)
	c.start(store.Session{SessionID: "br_renamed", DisplayName: "Untitled"}, noon)
	c.expect(Request{Text: "harpsichord"})
	if err := c.Store.UpdateSessionDisplayName("br_renamed", "Harpsichord tuning"); err != nil {
		t.Fatal(err)
	}
	c.expect(Request{Text: "harpsichord"}, "br_renamed")
	c.expect(Request{Text: "untitled"})
	c.write("br_renamed", noon, "try the mandolin instead")
	c.expect(Request{Text: "mandolins"}, "br_renamed")
}

func TestOnlyChatsAreSearchedUnlessEverySessionIsAskedFor(t *testing.T) {
	c := newChats(t)
	c.start(store.Session{SessionID: "br_chat", DisplayName: "Kiln plans"}, noon, "x")
	c.start(store.Session{SessionID: "br_worker", DisplayName: "Kiln worker", Type: msg.SessionTypeAutonomous}, noon.Add(time.Hour))
	c.start(store.Session{SessionID: "br_one_shot", DisplayName: "Kiln prompt", Type: msg.SessionTypeAutonomous, Purpose: "oneshot"}, noon)
	c.expect(Request{Text: "kiln"}, "br_chat")
	c.expect(Request{Text: "kiln", EverySession: true}, "br_worker", "br_chat")
}

func TestEachFilterNarrowsAndWithoutWordsListsNewestFirst(t *testing.T) {
	c := newChats(t)
	c.start(store.Session{SessionID: "br_a", DisplayName: "Kiln one", InstanceID: "i_attic"}, noon, "x")
	c.start(store.Session{SessionID: "br_b", DisplayName: "Kiln two", InstanceID: "i_cellar", Harness: "codex"}, noon.Add(time.Hour), "x")
	c.start(store.Session{SessionID: "br_c", DisplayName: "Boats", InstanceID: "i_cellar"}, noon.Add(2*time.Hour), "x")
	c.Places = places{"Pottery": {"br_a", "br_b"}, "kiln-firmware": {"br_b", "br_c"}, "attic": {"i_attic"}, "cellar": {"i_cellar"}, "Empty": {}}

	c.expect(Request{})
	c.expect(Request{Projects: []string{"Pottery"}}, "br_b", "br_a")
	c.expect(Request{Projects: []string{"Pottery"}, Repositories: []string{"kiln-firmware"}}, "br_b")
	c.expect(Request{Projects: []string{"Empty"}})
	c.expect(Request{Projects: []string{"Empty", "Pottery"}, Text: "one"}, "br_a")
	c.expect(Request{Machines: []string{"cellar"}}, "br_c", "br_b")
	c.expect(Request{Machines: []string{"attic", "cellar"}, Text: "kiln"}, "br_b", "br_a")
	c.expect(Request{Machines: []string{"Empty"}, Text: "kiln"})
	c.expect(Request{Harnesses: []string{"codex"}}, "br_b")
	c.expect(Request{Text: "kiln", Limit: 1}, "br_b")
	if _, err := c.Search(context.Background(), Request{Projects: []string{"Nowhere"}}); err == nil {
		t.Error("a project nothing holds was searched, want an error naming it")
	}
}

func TestADateFilterKeepsTheChatsAPersonWroteInThen(t *testing.T) {
	c := newChats(t)
	day := 24 * time.Hour
	c.start(store.Session{SessionID: "br_june", DisplayName: "June"}, noon, "x")
	c.start(store.Session{SessionID: "br_june_and_august", DisplayName: "June and August"}, noon.Add(time.Hour), "x")
	c.write("br_june_and_august", noon.Add(61*day), "back again")
	c.start(store.Session{SessionID: "br_august", DisplayName: "August"}, noon.Add(62*day), "x")
	if err := c.Store.UpdateSessionDisplayName("br_june", "June, renamed in September"); err != nil {
		t.Fatal(err)
	}
	c.expect(Request{Since: noon.Add(60 * day)}, "br_august", "br_june_and_august")
	c.expect(Request{Until: noon.Add(30 * day)}, "br_june", "br_june_and_august")
	c.expect(Request{Since: noon.Add(10 * day), Until: noon.Add(50 * day)})
	c.expect(Request{Text: "june", Since: noon.Add(60 * day), Until: noon.Add(62 * day)}, "br_june_and_august")

	// No person writes in a job, so it counts from its start to its last change.
	c.start(store.Session{SessionID: "br_job", DisplayName: "Job", Type: msg.SessionTypeAutonomous}, noon.Add(20*day))
	c.expect(Request{EverySession: true, Since: noon.Add(10 * day), Until: noon.Add(50 * day)}, "br_job")
	c.expect(Request{EverySession: true, Since: noon.Add(30 * day), Until: noon.Add(50 * day)})
}

func TestASearchFindsOnlyWhatItsCallerMaySee(t *testing.T) {
	c := newChats(t)
	for number, owner := range []string{"principal_000001", "principal_000002"} {
		c.start(store.Session{SessionID: fmt.Sprintf("br_%d", number+1), DisplayName: "Kiln", PrincipalID: owner}, noon, "the kiln")
	}
	if err := c.Store.RecordSessionPeerOrigin(store.SessionPeerOrigin{SessionID: "br_1", PeerPrincipalID: "principal_000009", RemotePrincipalID: "principal_000008"}); err != nil {
		t.Fatal(err)
	}
	c.expect(Request{Text: "kiln", OwnedByPrincipalID: "principal_000002"}, "br_2")
	c.expect(Request{Text: "br_1", OwnedByPrincipalID: "principal_000002"})
	c.expect(Request{Harnesses: []string{"claude_code"}, OwnedByPrincipalID: "principal_000002"}, "br_2")
	c.expect(Request{Text: "kiln", OwnedThroughPeerPrincipalID: "principal_000009"}, "br_1")
}

// A search splits its words in the bridge core module and looks them up in
// the projects module, each of which has its own copy of search_words.
func TestBothModulesSplitTextAlike(t *testing.T) {
	c := newChats(t)
	text := "Don't re-deploy llm-bridge-server@main; see ~/scratch/notes_v2.md (or dash/e2e): crème brûlée, 'quoted' \"names\", C++ & 50% off!"
	words, err := c.Store.SearchWords(context.Background(), text)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(words, "bridg") || !slices.Contains(words, "e2e") || !slices.Contains(words, "brûlée") {
		t.Errorf("words = %q, want each part of a name on its own and accents kept", words)
	}
	c.start(store.Session{SessionID: "br_text", DisplayName: "Text"}, noon, text)
	queries := make([]string, len(words))
	for i, word := range words {
		queries[i] = wordQuery(word)
	}
	found, err := c.projects.PersonMessageWordMatches(context.Background(), queries)
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != len(words) {
		t.Errorf("the message holds %d of the %d words its own text splits into: %q", len(found), len(words), words)
	}
}

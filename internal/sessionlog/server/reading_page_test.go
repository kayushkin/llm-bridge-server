package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/sessionlog/store"
)

// seedPrompts stores one prompt per count, each followed by that many tool calls, and
// returns the event of every prompt.
func seedPrompts(t *testing.T, s *store.Store, sessionID string, toolCalls ...int) []int64 {
	t.Helper()
	prompts := make([]int64, len(toolCalls))
	for i, calls := range toolCalls {
		turn := "turn-" + itoa(int64(i))
		prompts[i] = ingestJSON(t, s, sessionID, "user_message", map[string]any{"turn_id": turn, "message_id": "m-" + turn, "result": map[string]any{"text": "do " + turn}})
		for call := range calls {
			ingestJSON(t, s, sessionID, "tool_call", map[string]any{"turn_id": turn, "tool_call": map[string]any{"tool_id": turn + "-" + itoa(int64(call)), "name": "Bash", "input": map[string]any{}}})
		}
	}
	return prompts
}

func boundedPage(t *testing.T, srv *Server, sessionID string, bounds pageBounds) TurnModel {
	t.Helper()
	page, err := srv.storedTail(sessionID, bounds, payloadPreview)
	if err != nil {
		t.Fatal(err)
	}
	return page
}

func turnIDs(page TurnModel) []string {
	ids := make([]string, len(page.Turns))
	for i, turn := range page.Turns {
		ids[i] = turn.ID
	}
	return ids
}

func TestAPageEndsAtThePromptThatWouldPassItsEntryBound(t *testing.T) {
	srv, s := newTestServer(t)
	seedPrompts(t, s, "chat", 2, 2, 2, 2)

	for _, check := range []struct {
		maximumEntries int
		want           []string
	}{
		{0, []string{"turn-0", "turn-1", "turn-2", "turn-3"}},
		{12, []string{"turn-0", "turn-1", "turn-2", "turn-3"}},
		{11, []string{"turn-1", "turn-2", "turn-3"}},
		{6, []string{"turn-2", "turn-3"}},
		{5, []string{"turn-3"}},
		{1, []string{"turn-3"}}, // the newest prompt comes whole, however long
	} {
		page := boundedPage(t, srv, "chat", pageBounds{turns: 30, maximumEntries: check.maximumEntries})
		if got := turnIDs(page); !slices.Equal(got, check.want) {
			t.Errorf("at most %d entries: turns %v, want %v", check.maximumEntries, got, check.want)
		}
		if wantMore := len(check.want) < 4; page.More != wantMore {
			t.Errorf("at most %d entries: more = %v, want %v", check.maximumEntries, page.More, wantMore)
		}
	}
}

// Following each page's oldest entry back must read every turn once.
func TestBoundedPagesCoverTheSessionWithoutGapsOrRepeats(t *testing.T) {
	srv, s := newTestServer(t)
	seedPrompts(t, s, "chat", 1, 7, 0, 3, 2, 5, 1)

	var read []string
	bounds := pageBounds{turns: 30, maximumEntries: 5}
	for range 10 {
		page := boundedPage(t, srv, "chat", bounds)
		read = append(turnIDs(page), read...)
		if !page.More {
			break
		}
		oldest, before := int64(0), page.PrecedingEntryEventID
		for _, entry := range page.Entries {
			if oldest == 0 || entry.EventID < oldest {
				oldest = entry.EventID
			}
		}
		if before == 0 || before >= oldest {
			t.Fatalf("the entry before the page is event %d, the page's oldest is %d", before, oldest)
		}
		bounds.before = oldest
	}
	want := []string{"turn-0", "turn-1", "turn-2", "turn-3", "turn-4", "turn-5", "turn-6"}
	if !slices.Equal(read, want) {
		t.Fatalf("read %v, want %v", read, want)
	}
}

func TestAPageNamesTheNewestEntryBeforeIt(t *testing.T) {
	srv, s := newTestServer(t)
	answer := func(turn string) int64 {
		return ingestJSON(t, s, "chat", "result", map[string]any{"turn_id": turn, "message_id": "answer-" + turn, "result": map[string]any{"text": "done"}})
	}
	seedPrompts(t, s, "chat", 0, 0)
	boundedPage(t, srv, "chat", pageBounds{turns: 30})
	// The second turn's stored copy is now out of date: the page must not name the
	// entry that was newest when that copy was built.
	newest := answer("turn-1")
	ingestJSON(t, s, "chat", "user_message", map[string]any{"turn_id": "turn-2", "message_id": "m-turn-2", "result": map[string]any{"text": "do turn-2"}})
	if page := boundedPage(t, srv, "chat", pageBounds{turns: 1}); page.PrecedingEntryEventID != newest {
		t.Fatalf("before the newest prompt: event %d, want %d", page.PrecedingEntryEventID, newest)
	}
	// An event of the older turn that comes after the newest prompt is not before it: a
	// reader who holds everything up to the prompt would be told it is missing something.
	answer("turn-1")
	if page := boundedPage(t, srv, "chat", pageBounds{turns: 1}); page.PrecedingEntryEventID != newest {
		t.Fatalf("after a late event: event %d, want %d", page.PrecedingEntryEventID, newest)
	}
	if whole := boundedPage(t, srv, "chat", pageBounds{turns: 30}); whole.More || whole.PrecedingEntryEventID != 0 {
		t.Fatalf("a page of the whole session has nothing before it: more=%v, event %d", whole.More, whole.PrecedingEntryEventID)
	}
}

// A session's first event is a status of its own, before the first prompt. The chat
// offered to load it, and a click drew nothing (reported 2026-12-28).
func TestAPageOffersNoOlderTurnsWhenNoneOfThemHoldsAnEntry(t *testing.T) {
	srv, s := newTestServer(t)
	status := func(turn string) {
		ingestJSON(t, s, "chat", "session_status", map[string]any{"turn_id": turn, "status": map[string]any{"state": "active"}})
	}
	status("before-the-first-prompt")
	first := seedPrompts(t, s, "chat", 3)[0]
	status("between-prompts")
	status("between-prompts-again")
	ingestJSON(t, s, "chat", "user_message", map[string]any{"turn_id": "last", "message_id": "m-last", "result": map[string]any{"text": "do last"}})

	newest := boundedPage(t, srv, "chat", pageBounds{turns: 30, maximumEntries: 1})
	if !slices.Equal(turnIDs(newest), []string{"last"}) || !newest.More || newest.PrecedingEntryEventID <= first {
		t.Fatalf("a prompt sits behind the empty turns: turns %v, more %v, entry before %d", turnIDs(newest), newest.More, newest.PrecedingEntryEventID)
	}
	for name, bounds := range map[string]pageBounds{
		"by entries": {turns: 30, maximumEntries: 1, before: newest.PrecedingEntryEventID + 1},
		"by prompts": {turns: 2},
	} {
		page := boundedPage(t, srv, "chat", bounds)
		if page.More || page.PrecedingEntryEventID != 0 {
			t.Errorf("%s: turns %v, more %v, entry before %d; want nothing older", name, turnIDs(page), page.More, page.PrecedingEntryEventID)
		}
	}
}

func getJSON(t *testing.T, srv *Server, path string, wantStatus int, into any) {
	t.Helper()
	response := httptest.NewRecorder()
	srv.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
	if response.Code != wantStatus {
		t.Fatalf("GET %s = %d %s, want %d", path, response.Code, response.Body.String(), wantStatus)
	}
	if into == nil {
		return
	}
	if err := json.Unmarshal(response.Body.Bytes(), into); err != nil {
		t.Fatal(err)
	}
}

func TestTheEntriesParameterBoundsMessagesAndTheBundle(t *testing.T) {
	srv, s := newTestServer(t)
	seedPrompts(t, s, "short", 1, 1)
	seedPrompts(t, s, "long", 1, 9)

	var messages MessagesResponse
	getJSON(t, srv, "/api/v1/sessions/long/messages?limit=30&payload=preview&entries=4", http.StatusOK, &messages)
	if got := turnIDs(messages.Model); !slices.Equal(got, []string{"turn-1"}) || !messages.Model.More {
		t.Fatalf("a chat that is opened gets its newest prompt whole: turns %v, more %v", got, messages.Model.More)
	}

	var bundle map[string]TurnModel
	getJSON(t, srv, "/api/v1/sessions/bundle?ids=short,long&payload=preview&entries=4", http.StatusOK, &bundle)
	if _, warmed := bundle["long"]; warmed || len(bundle["short"].Turns) != 2 {
		t.Fatalf("the bundle warms the chat that fits and leaves out the one that does not: %+v", bundle)
	}

	for _, bad := range []string{"0", "-1", "many"} {
		getJSON(t, srv, "/api/v1/sessions/short/messages?entries="+bad, http.StatusBadRequest, nil)
		getJSON(t, srv, "/api/v1/sessions/bundle?ids=short&entries="+bad, http.StatusBadRequest, nil)
	}
}

// The OTel notice that some tool finished names no tool and holds no output.
func TestAPageLeavesOutToolResultsThatSayNothing(t *testing.T) {
	srv, s := newTestServer(t)
	seedPrompts(t, s, "chat", 1)
	otel := map[string]any{"source": "otel"}
	empty := ingestJSON(t, s, "chat", "tool_result", map[string]any{"turn_id": "turn-0", "tool_result": map[string]any{"name": "Bash"}, "extensions": otel})
	named := ingestJSON(t, s, "chat", "tool_result", map[string]any{"turn_id": "turn-0", "tool_result": map[string]any{"tool_id": "turn-0-0", "name": "Bash"}, "extensions": otel})
	harness := ingestJSON(t, s, "chat", "tool_result", map[string]any{"turn_id": "turn-0", "tool_result": map[string]any{"name": "Bash"}})

	page := boundedPage(t, srv, "chat", pageBounds{turns: 30})
	var held []int64
	for _, entry := range page.Entries {
		held = append(held, entry.EventID)
	}
	if slices.Contains(held, empty) || !slices.Contains(held, named) || !slices.Contains(held, harness) {
		t.Fatalf("held events %v; want %d left out, %d and %d kept", held, empty, named, harness)
	}
	for _, turn := range page.Turns {
		for _, id := range turn.EntryIDs {
			if _, present := page.Entries[id]; !present {
				t.Fatalf("turn %s names entry %s, which the page does not hold", turn.ID, id)
			}
		}
	}
}

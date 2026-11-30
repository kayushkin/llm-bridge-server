package messages

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/ownership"
)

// A list route answers a limit above its maximum with a 400 naming the
// maximum. It used to drop such a limit to the route's default (500, or 1000
// for days), so a caller paging until a short page read the default-sized
// page as the last one and stopped with rows unread.
func TestEveryListRouteRefusesALimitAboveItsMaximumAndTakesTheMaximum(t *testing.T) {
	ts := newTestServer(t)
	importSample(ts)
	routes := []struct {
		path    string
		maximum int
	}{
		{"/messages?", 5000},
		{"/conversations?", 5000},
		{"/conversation-days?", 10000},
		{"/superseded-messages?", 5000},
		{"/conversation-merges?", 5000},
	}
	for _, route := range routes {
		ts.call("GET", route.path, nil, http.StatusOK, nil)
		ts.call("GET", fmt.Sprintf("%slimit=%d", route.path, route.maximum), nil, http.StatusOK, nil)
		ts.call("GET", fmt.Sprintf("%slimit=%d", route.path, route.maximum+1), nil, http.StatusBadRequest, nil)
	}
}

// The error names the maximum, so the caller knows what to send instead.
func TestARefusedLimitNamesTheMaximum(t *testing.T) {
	store := newTestStore(t)
	_, err := store.ListConversationDays(context.Background(), ownership.OwnedBy(aliceID), DayFilter{Limit: 10001})
	if err == nil || !strings.Contains(err.Error(), "at most 10000") {
		t.Fatalf("ListConversationDays(10001) error = %v, want one naming 10000", err)
	}
}

// GET /conversation-days/{id} returns every message of the day, not only the
// first page of 5000.
func TestADayWithMoreMessagesThanOnePageComesBackWhole(t *testing.T) {
	ts := newTestServer(t)
	batch := sampleBatch()
	const extra = 5001
	start := at("2016-03-01T01:00:00Z")
	for index := range extra {
		batch.Messages = append(batch.Messages, ImportMessage{BodySource: "platform", ConversationSource: "skype", ConversationSourceRef: "chat-carol",
			SentAt: start + int64(index), SenderHandle: "carol_s", Kind: "text", Body: "bulk", Source: "skype", SourceRef: fmt.Sprintf("bulk-%d", index), SourceHash: "a"})
	}
	var run Import
	ts.call("POST", "/imports", ImportStart{Importer: "test"}, http.StatusCreated, &run)
	ts.call("POST", "/imports/"+run.ID+"/batches", batch, http.StatusOK, nil)
	ts.call("POST", "/conversation-days/journal-entries", []JournalEntryLink{
		{JournalSource: "skype", JournalSourceRef: "chat-carol/2016-03-01", JournalEntryID: "entry_000007"},
	}, http.StatusOK, nil)
	var days []ConversationDay
	ts.call("GET", "/conversation-days?journal_entry=entry_000007", nil, http.StatusOK, &days)
	if len(days) != 1 {
		t.Fatalf("days = %+v", days)
	}
	var day ConversationDayWithMessages
	ts.call("GET", "/conversation-days/"+days[0].ID, nil, http.StatusOK, &day)
	if len(day.Messages) != extra+1 || day.MessageCount != extra+1 {
		t.Fatalf("day has %d messages (count %d), want %d", len(day.Messages), day.MessageCount, extra+1)
	}
}

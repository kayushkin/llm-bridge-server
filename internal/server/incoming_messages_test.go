package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/chatlinks"
	"github.com/kayushkin/llm-bridge-server/internal/incomingmessages"
	"github.com/kayushkin/llm-bridge-server/postgresstorage"
	"github.com/kayushkin/llm-bridge-server/postgresstorage/postgrestest"
	"github.com/kayushkin/llm-bridge/msg"
)

func newIncomingMessagesFeed(t *testing.T) *incomingmessages.Feed {
	t.Helper()
	module, err := incomingmessages.Module()
	if err != nil {
		t.Fatal(err)
	}
	database := postgrestest.NewDatabase(t, module)
	feed := incomingmessages.New(database.Open(module, postgresstorage.ScanTimestampsInUTC))
	listening, stop := context.WithCancel(context.Background())
	t.Cleanup(stop)
	go feed.Listen(listening)
	return feed
}

// botDirectMessage is a message to the test bot in the linked conversation,
// as multichat sends it.
func botDirectMessage(eventID, body string) string {
	encoded, _ := json.Marshal(incomingmessages.ChatMessageReceived{EventID: eventID, Platform: "discord", Body: body,
		ReceivingAccountID: "message_account_000002", PlatformChannelID: "dm-1", PlatformMessageID: strings.TrimPrefix(eventID, "discord:"),
		SenderPlatformUserID: testCarolDiscordUserID, SenderDisplayName: "Carol", Timestamp: time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)})
	return string(encoded)
}

func deliverAsInternalService(t *testing.T, srv *Server, body string) incomingmessages.Acceptance {
	t.Helper()
	recorder := httptest.NewRecorder()
	asInternalService(srv).ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/incoming-messages/chat_message_received", strings.NewReader(body)))
	if recorder.Code != http.StatusOK {
		t.Fatalf("deliver: %d %s", recorder.Code, recorder.Body)
	}
	var acceptance incomingmessages.Acceptance
	if err := json.Unmarshal(recorder.Body.Bytes(), &acceptance); err != nil {
		t.Fatal(err)
	}
	return acceptance
}

// multichat retries a delivery it could not confirm, so the same message can
// arrive twice: it is kept once, and the second answer says it was a repeat.
func TestAnIncomingMessageSentTwiceIsAcceptedOnce(t *testing.T) {
	srv, _ := testServer(t)
	feed := newIncomingMessagesFeed(t)
	srv.EnableIncomingMessages(feed)

	first := deliverAsInternalService(t, srv, botDirectMessage("discord:10", "hi"))
	second := deliverAsInternalService(t, srv, botDirectMessage("discord:10", "hi"))
	if first.Repeat || !second.Repeat || first.Position != second.Position || first.Position == 0 {
		t.Fatalf("first %+v, second %+v; want one position, the second a repeat", first, second)
	}
	kept, err := feed.ReadAfter(context.Background(), incomingmessages.ChatMessageReceivedKind, 0, 10)
	if err != nil || len(kept) != 1 {
		t.Fatalf("kept %d messages (%v); want 1", len(kept), err)
	}
	if string(kept[0].Body) != botDirectMessage("discord:10", "hi") {
		t.Fatalf("kept body %s; want it as sent", kept[0].Body)
	}

	// A body that is not a message of the kind is refused and keeps nothing.
	for _, body := range []string{`{"event_id":"discord:11","sender":"x"}`, `{"platform":"discord"}`, `not json`} {
		recorder := httptest.NewRecorder()
		asInternalService(srv).ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/incoming-messages/chat_message_received", strings.NewReader(body)))
		if recorder.Code != http.StatusBadRequest {
			t.Errorf("body %s: %d %s; want 400", body, recorder.Code, recorder.Body)
		}
	}
	recorder := httptest.NewRecorder()
	asInternalService(srv).ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/incoming-messages/messaging.inbound", strings.NewReader(botDirectMessage("discord:12", "x"))))
	if recorder.Code != http.StatusNotFound {
		t.Errorf("an unknown kind: %d; want 404", recorder.Code)
	}
}

// Only a principal holding can_deliver_incoming_messages on the kind may
// deliver it; holding none allows nothing, and an administrator needs none.
func TestDeliveringIncomingMessagesNeedsTheGrant(t *testing.T) {
	gated := newGatedTestServer(t, map[string]map[string][]string{
		firstTestPrincipalID:  {},
		secondTestPrincipalID: {"can_deliver_incoming_messages/incoming_message_kind": {"chat_message_received"}},
	})
	gated.server.EnableIncomingMessages(newIncomingMessagesFeed(t))
	var message map[string]any
	json.Unmarshal([]byte(botDirectMessage("discord:20", "hi")), &message)

	if response := gated.requestAs(t, gated.loginAs(t, firstTestPrincipalID), "POST", "/incoming-messages/chat_message_received", message); response.Code != http.StatusForbidden || errorCodeOf(t, response) != "not_granted" {
		t.Fatalf("no grant: %d %s", response.Code, response.Body.String())
	}
	if response := gated.requestAs(t, gated.loginAs(t, secondTestPrincipalID), "POST", "/incoming-messages/chat_message_received", message); response.Code != http.StatusOK {
		t.Fatalf("granted: %d %s", response.Code, response.Body.String())
	}
	if response := gated.requestAs(t, gated.loginAs(t, administratorTestPrincipalID), "POST", "/incoming-messages/chat_message_received", message); response.Code != http.StatusOK {
		t.Fatalf("administrator: %d %s", response.Code, response.Body.String())
	}
	if response := gated.requestAs(t, gated.loginAs(t, secondTestPrincipalID), "GET", "/incoming-messages/chat_message_received", nil); response.Code != http.StatusForbidden {
		t.Fatalf("a deliverer reading the feed: %d; want 403, an operator route", response.Code)
	}
}

// followChatLinks runs the chat links' reader until the returned function
// stops it and it has returned, as a server restart would.
func followChatLinks(t *testing.T, test *chatLinkTest, feed *incomingmessages.Feed) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	var finished sync.WaitGroup
	finished.Add(1)
	go func() {
		defer finished.Done()
		if err := test.srv.chatLinkService.FollowIncomingMessages(ctx, feed, nil); err != nil {
			t.Error(err)
		}
	}()
	stop := func() {
		cancel()
		finished.Wait()
	}
	t.Cleanup(stop)
	return stop
}

func waitForChatLinkMessages(t *testing.T, test *chatLinkTest, linkID string, want int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		messages, err := test.st.ChatLinkMessages(linkID)
		if err != nil {
			t.Fatal(err)
		}
		if len(messages) == want {
			return
		}
		if len(messages) > want || time.Now().After(deadline) {
			t.Fatalf("the link holds %d messages; want %d", len(messages), want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// The chat links' reader keeps its position with what it keeps, so after a
// restart it goes on from there: a message that arrived while it was stopped
// is kept, and none it kept before is kept again.
func TestTheChatLinkReaderResumesFromItsPositionAfterARestart(t *testing.T) {
	test := newChatLinkTest(t)
	feed := newIncomingMessagesFeed(t)
	test.srv.EnableIncomingMessages(feed)
	link := test.createLink(t)

	// Sent before the reader ever ran: the first start begins after it.
	deliverAsInternalService(t, test.srv, botDirectMessage("discord:1", "before the reader existed"))
	stop := followChatLinks(t, test, feed)
	waitForPosition(t, test, 1)
	deliverAsInternalService(t, test.srv, botDirectMessage("discord:2", "while it runs"))
	waitForChatLinkMessages(t, test, link.ID, 1)
	stop()

	deliverAsInternalService(t, test.srv, botDirectMessage("discord:3", "while it is stopped"))
	deliverAsInternalService(t, test.srv, botDirectMessage("discord:4", "also while it is stopped"))
	followChatLinks(t, test, feed)
	waitForChatLinkMessages(t, test, link.ID, 3)
	waitForPosition(t, test, 4)

	messages, err := test.st.ChatLinkMessages(link.ID)
	if err != nil {
		t.Fatal(err)
	}
	var bodies []string
	for _, message := range messages {
		if message.Direction != msg.ChatLinkInbound || message.State != msg.ChatLinkMessagePending {
			t.Errorf("message %s is %s %s; want inbound and pending", message.ID, message.Direction, message.State)
		}
		bodies = append(bodies, message.Body)
	}
	if strings.Join(bodies, "|") != "while it runs|while it is stopped|also while it is stopped" {
		t.Fatalf("kept %q", bodies)
	}
}

func waitForPosition(t *testing.T, test *chatLinkTest, want int64) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		position, saved, err := test.st.IncomingMessageReaderPosition(chatlinks.IncomingMessagesReaderName)
		if err != nil {
			t.Fatal(err)
		}
		if saved && position == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the chat links' position is %d (saved %v); want %d", position, saved, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

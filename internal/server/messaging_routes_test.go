package server

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/incomingmessages"
	"github.com/kayushkin/llm-bridge-server/internal/inprocesshttp"
	"github.com/kayushkin/llm-bridge-server/internal/messaging/api"
	messagingconfig "github.com/kayushkin/llm-bridge-server/internal/messaging/config"
	messagingdb "github.com/kayushkin/llm-bridge-server/internal/messaging/db"
	"github.com/kayushkin/llm-bridge-server/internal/messaging/matrix"
	"github.com/kayushkin/llm-bridge-server/internal/messaging/people"
	"github.com/kayushkin/llm-bridge-server/internal/messaging/service"
	"github.com/kayushkin/llm-bridge-server/internal/messaging/shortnamer"
	"github.com/kayushkin/llm-bridge-server/internal/messaging/standinsynapse"
	"github.com/kayushkin/llm-bridge-server/internal/references"
	"github.com/kayushkin/llm-bridge-server/internal/references/shortnames"
	"github.com/kayushkin/llm-bridge-server/postgresstorage"
	"github.com/kayushkin/llm-bridge-server/postgresstorage/postgrestest"
)

// messagingBenchmark runs TestMultichatInProcessMeasurements, which measures
// multichat in this server against a stand-in Synapse. It decides nothing.
var messagingBenchmark = flag.Bool("messaging-benchmark", false, "measure multichat in this server against a stand-in Synapse")

// messagingBenchmarkStandInURL names a messaging-stand-in-synapse running in
// a process of its own, as the standalone measurement uses; empty runs one
// in the test's process.
var messagingBenchmarkStandInURL = flag.String("messaging-benchmark-stand-in-url", "", "a messaging-stand-in-synapse of its own, for -messaging-benchmark")

func TestTheMessagingRoutesAreForTheOperatorAndAnswer503WhileOff(t *testing.T) {
	gated := newGatedTestServer(t, nil)
	if response := gated.requestAsPrincipal(t, firstTestPrincipalID, "GET", "/messaging/conversations", nil); response.Code != http.StatusForbidden {
		t.Errorf("a principal who is not an administrator: %d %s, want 403", response.Code, response.Body)
	}
	if response := gated.requestAsAdministrator(t, "GET", "/messaging/conversations", nil); response.Code != http.StatusServiceUnavailable || !strings.Contains(response.Body.String(), "messaging_off") {
		t.Errorf("an administrator, with multichat off: %d %s", response.Code, response.Body)
	}
	if response := gated.requestAsService(t, "GET", "/short-names/namespaces"); response.Code != http.StatusServiceUnavailable || !strings.Contains(response.Body.String(), "short_names_off") {
		t.Errorf("short names off: %d %s", response.Code, response.Body)
	}
	if response := gated.requestAsPrincipal(t, firstTestPrincipalID, "GET", "/short-names/namespaces", nil); response.Code != http.StatusForbidden {
		t.Errorf("short names to a principal who is not an administrator: %d, want 403", response.Code)
	}
	// The extension carries no login of this server; its handler checks its
	// own token.
	if response := gated.requestAs(t, nil, "GET", "/google-messages-web/health", nil); response.Code != http.StatusServiceUnavailable || !strings.Contains(response.Body.String(), "google_messages_web_off") {
		t.Errorf("the extension's health with the bridge off: %d %s", response.Code, response.Body)
	}
}

// multichatOnStandInSynapse is multichat running in a test server against a
// stand-in Synapse, as main wires it.
type multichatOnStandInSynapse struct {
	gated   *gatedTestServer
	synapse *standinsynapse.Server
	// synapseURL is where the stand-in answers.
	synapseURL string
	feed       *incomingmessages.Feed
	database   *postgrestest.Database
}

func startMultichatOnStandInSynapse(t *testing.T, rooms int, latency time.Duration, backgroundWork bool) *multichatOnStandInSynapse {
	t.Helper()
	return startMultichatOn(t, rooms, latency, backgroundWork, "")
}

// startMultichatOn is startMultichatOnStandInSynapse against the stand-in at
// standInURL when it is set.
func startMultichatOn(t *testing.T, rooms int, latency time.Duration, backgroundWork bool, standInURL string) *multichatOnStandInSynapse {
	t.Helper()
	gated := newGatedTestServer(t, nil)
	enableMessageActivityAndTimeLedgerOnTestDatabase(t, gated)
	feed := newIncomingMessagesFeed(t)
	gated.server.EnableIncomingMessages(feed)

	synapse := standinsynapse.New("chat.example.org", rooms, 20, latency)
	synapseURL := standInURL
	if synapseURL == "" {
		synapseServer := httptest.NewServer(synapse)
		t.Cleanup(func() {
			synapse.Close()
			synapseServer.Close()
		})
		synapseURL = synapseServer.URL
	}

	messagingModule, err := messagingdb.Module()
	if err != nil {
		t.Fatal(err)
	}
	shortNamesModule, err := shortnames.Module()
	if err != nil {
		t.Fatal(err)
	}
	database := postgrestest.NewDatabase(t, messagingModule, shortNamesModule)
	shortNamesStore := shortnames.New(database.Open(shortNamesModule))
	shortNamesMux := http.NewServeMux()
	shortnames.RegisterHandlers(shortNamesMux, shortNamesStore)
	gated.server.MessagingRoutes().EnableShortNames(shortNamesMux)

	// matrix.SelfUserIDs is the process's; each test starts from none.
	for account := range matrix.SelfUserIDs {
		delete(matrix.SelfUserIDs, account)
	}
	ctx, stop := context.WithCancel(context.Background())
	t.Cleanup(stop)
	owner := firstTestPrincipalID
	multichat, err := service.Start(ctx, service.Dependencies{
		Database:          database.Open(messagingModule, postgresstorage.ScanTimestampsInUTC),
		Config:            messagingconfig.Config{SynapseURL: synapseURL, MatrixToken: "made-up", ShortNamerModelRole: "balanced"},
		People:            people.InProcessDirectory{Store: gated.server.PeopleRecords(), OwnerPrincipalID: owner, Context: ctx},
		ShortNames:        shortnamer.InProcessStore{Store: shortNamesStore},
		ShortNamesService: api.InProcessService{BaseURL: inprocesshttp.BaseURL, Client: inprocesshttp.Client(shortNamesMux)},
		ShortNamerModel:   shortnamer.RoutedModel{Call: gated.server.RoutedOneShot, ModelRole: "balanced", MaxTokens: api.ShortNamerMaxTokens},
		MessageStore: api.InProcessService{BaseURL: inprocesshttp.BaseURL,
			Client: &http.Client{Transport: inprocesshttp.Transport{Handler: gated.server.MessageStoreHandlerAs(owner)}}},
		IncomingMessages:      feed,
		BackgroundWorkEnabled: backgroundWork,
		SendingEnabled:        true,
	})
	if err != nil {
		t.Fatal(err)
	}
	gated.server.MessagingRoutes().EnableMessaging(multichat)
	return &multichatOnStandInSynapse{gated: gated, synapse: synapse, synapseURL: synapseURL, feed: feed, database: database}
}

// waitForTheConversationList answers once GET /messaging/conversations
// lists every room, and how long that took.
func (running *multichatOnStandInSynapse) waitForTheConversationList(t *testing.T, rooms int) time.Duration {
	t.Helper()
	started := time.Now()
	for time.Since(started) < 2*time.Minute {
		response := running.gated.requestAsService(t, "GET", "/messaging/conversations")
		if response.Code == http.StatusOK {
			var listed []map[string]any
			if err := json.Unmarshal(response.Body.Bytes(), &listed); err != nil {
				t.Fatal(err)
			}
			if len(listed) != rooms {
				t.Fatalf("listed %d rooms, want %d", len(listed), rooms)
			}
			return time.Since(started)
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("the conversation list never answered")
	return 0
}

func TestMultichatInThisServerListsSendsKeepsWhatPeopleSendAndReacts(t *testing.T) {
	running := startMultichatOnStandInSynapse(t, 12, 0, true)
	gated := running.gated
	running.waitForTheConversationList(t, 12)
	roomID := running.synapse.RoomIDs()[1]
	escaped := url.PathEscape(roomID)

	if response := gated.requestAsService(t, "GET", "/messaging/conversations/"+escaped+"/messages?limit=5"); response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "made-up message 19") {
		t.Fatalf("messages: %d %s", response.Code, response.Body)
	}
	if response := gated.requestAsServiceWithBody(t, "POST", "/messaging/conversations/"+escaped+"/send", `{"body":"a reply"}`); response.Code != http.StatusOK {
		t.Fatalf("send: %d %s", response.Code, response.Body)
	}
	// An auto-reaction rule on the room's person reacts to what they send
	// from now on.
	person := fmt.Sprintf("@whatsapp_1555000%04d:chat.example.org", 1)
	if response := gated.requestAsServiceWithBody(t, "POST", "/messaging/auto-reactions", `{"sender_user_id":"`+person+`","room_id":"","reaction_key":"🥛"}`); response.Code/100 != 2 {
		t.Fatalf("auto-reaction rule: %d %s", response.Code, response.Body)
	}
	// The auto-reactor reads only from the newest message on its first run,
	// and its rule only what was sent after it was made.
	time.Sleep(1100 * time.Millisecond)
	event, err := running.synapse.Inject(roomID, "a person's message")
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(20 * time.Second)
	var kept []incomingmessages.Message
	for time.Now().Before(deadline) {
		if kept, err = running.feed.ReadAfter(context.Background(), incomingmessages.ChatMessageReceivedKind, 0, 10); err != nil {
			t.Fatal(err)
		}
		if len(kept) > 0 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if len(kept) != 1 || kept[0].SourceMessageID != event.EventID {
		t.Fatalf("incoming_messages holds %+v; want the one message the person sent", kept)
	}
	var received incomingmessages.ChatMessageReceived
	if err := json.Unmarshal(kept[0].Body, &received); err != nil || received.Body != "a person's message" || received.Platform != "whatsapp" || !received.IsDirectMessage {
		t.Fatalf("kept %+v, %v", received, err)
	}
	if response := gated.requestAsService(t, "GET", "/messaging/message-log?room_id="+url.QueryEscape(roomID)); !strings.Contains(response.Body.String(), "a person's message") {
		t.Fatalf("the message log: %d %s", response.Code, response.Body)
	}
	reacted := false
	for time.Now().Before(deadline) && !reacted {
		response := gated.requestAsService(t, "GET", "/messaging/auto-reactions")
		reacted = strings.Contains(response.Body.String(), `"reaction_count":1`)
		time.Sleep(50 * time.Millisecond)
	}
	if !reacted {
		t.Fatalf("the auto-reactor never reacted to the message: %s", gated.requestAsService(t, "GET", "/messaging/auto-reactions").Body)
	}
	// This server's own callers reach multichat in process, at the paths it
	// serves behind /messaging, and the standalone service's /api paths are
	// gone.
	request, _ := http.NewRequest(http.MethodGet, inprocesshttp.BaseURL+"/accounts", nil)
	response, err := gated.server.multichatInProcessClient(10 * time.Second).Do(request)
	if err != nil || response.StatusCode != http.StatusOK {
		t.Fatalf("GET /accounts in process: %v %v", response, err)
	}
	response.Body.Close()
	request, _ = http.NewRequest(http.MethodGet, inprocesshttp.BaseURL+"/api/accounts", nil)
	response, err = gated.server.multichatInProcessClient(10 * time.Second).Do(request)
	if err != nil || response.StatusCode != http.StatusNotFound {
		t.Fatalf("GET /api/accounts in process answered %v %v; the standalone service's /api prefix must not answer", response, err)
	}
	response.Body.Close()
	// reference-store reads a logged message in process.
	if record, err := gated.server.readMultichatMessageForReference(context.Background(), "message_000001", references.InProcessAsker{}); err != nil || !strings.Contains(string(record), "message_000001") {
		t.Fatalf("message_000001 for reference-store: %s, %v", record, err)
	}
}

// TestMultichatInProcessMeasurements measures what the standalone
// multichat's measurement (scratch bench-before) measures: how long the
// conversation list takes to read every room, a listing, one room's messages,
// a send, and a person's message in Synapse to a reader's pickup, as the chat
// links' reader is woken. Requests come over loopback HTTP with the service
// token, through this server's request authorization. Run with
// -messaging-benchmark.
func TestMultichatInProcessMeasurements(t *testing.T) {
	if !*messagingBenchmark {
		t.Skip("set -messaging-benchmark to measure")
	}
	const rooms, repeats = 380, 200
	running := startMultichatOn(t, rooms, 70*time.Millisecond, true, *messagingBenchmarkStandInURL)
	t.Logf("%-38s %8.2f s", "conversation list warm after start", running.waitForTheConversationList(t, rooms).Seconds())
	server := httptest.NewServer(asInternalService(running.gated.server))
	defer server.Close()
	call := func(method, path, body string) time.Duration {
		var reader io.Reader
		if body != "" {
			reader = bytes.NewReader([]byte(body))
		}
		request, _ := http.NewRequest(method, server.URL+path, reader)
		request.Header.Set("Content-Type", "application/json")
		began := time.Now()
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, response.Body)
		response.Body.Close()
		if response.StatusCode != http.StatusOK {
			t.Fatalf("%s %s: %d", method, path, response.StatusCode)
		}
		return time.Since(began)
	}
	report := func(name string, durations []time.Duration) {
		sort.Slice(durations, func(i, j int) bool { return durations[i] < durations[j] })
		at := func(p float64) time.Duration { return durations[int(p*float64(len(durations)-1))] }
		t.Logf("%-38s n=%d p50 %8.2f ms  p99 %8.2f ms  max %8.2f ms", name, len(durations),
			float64(at(0.5).Microseconds())/1000, float64(at(0.99).Microseconds())/1000, float64(durations[len(durations)-1].Microseconds())/1000)
	}
	roomID := running.synapse.RoomIDs()[1]
	escaped := url.PathEscape(roomID)
	var list, messages, sends []time.Duration
	for index := 0; index < repeats; index++ {
		list = append(list, call("GET", "/messaging/conversations", ""))
	}
	report("GET /messaging/conversations", list)
	for index := 0; index < repeats; index++ {
		messages = append(messages, call("GET", "/messaging/conversations/"+escaped+"/messages?limit=50", ""))
	}
	report("GET /messaging/conversations/{room}/messages", messages)
	for index := 0; index < repeats/2; index++ {
		sends = append(sends, call("POST", "/messaging/conversations/"+escaped+"/send", fmt.Sprintf(`{"body":"reply %d"}`, index)))
	}
	report("POST /messaging/conversations/{room}/send", sends)

	var mu sync.Mutex
	injectedAt := map[string]time.Time{}
	pickedUp := make(chan time.Duration, 1000)
	position, err := running.feed.LastPosition(context.Background(), incomingmessages.ChatMessageReceivedKind)
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	go running.feed.Follow(ctx, incomingmessages.Follower{Name: "measurement", Kind: incomingmessages.ChatMessageReceivedKind, BatchSize: 100,
		SweepInterval: time.Minute, RetryDelay: time.Second,
		Handle: func(context.Context, []incomingmessages.Message) error { return nil },
		Woken: func(wokenAt time.Time, kept []incomingmessages.Message) {
			for _, message := range kept {
				var received incomingmessages.ChatMessageReceived
				json.Unmarshal(message.Body, &received)
				mu.Lock()
				at, known := injectedAt[received.Body]
				mu.Unlock()
				if known {
					pickedUp <- wokenAt.Sub(at)
				}
			}
		}}, position)
	time.Sleep(time.Second)
	var pickups []time.Duration
	for index := 0; index < 100; index++ {
		body := fmt.Sprintf("person's message %d", index)
		mu.Lock()
		injectedAt[body] = time.Now()
		mu.Unlock()
		encoded, _ := json.Marshal(map[string]string{"body": body})
		response, err := http.Post(running.synapseURL+"/_stand_in/rooms/"+escaped+"/messages", "application/json", bytes.NewReader(encoded))
		if err != nil || response.StatusCode != http.StatusOK {
			t.Fatalf("inject: %v %v", response, err)
		}
		response.Body.Close()
		select {
		case took := <-pickedUp:
			pickups = append(pickups, took)
		case <-time.After(10 * time.Second):
			t.Fatalf("message %d was never picked up", index)
		}
	}
	report("message in Synapse to reader pickup", pickups)
}

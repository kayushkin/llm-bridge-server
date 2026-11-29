package incomingmessages

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/postgresstorage"
	"github.com/kayushkin/llm-bridge-server/postgresstorage/postgrestest"
)

func newTestFeed(t *testing.T) *Feed {
	t.Helper()
	module, err := Module()
	if err != nil {
		t.Fatal(err)
	}
	feed := New(postgrestest.NewDatabase(t, module).Open(module, postgresstorage.ScanTimestampsInUTC))
	listening, stop := context.WithCancel(context.Background())
	t.Cleanup(stop)
	go feed.Listen(listening)
	return feed
}

func chatMessageBody(eventID string) []byte {
	body, _ := json.Marshal(ChatMessageReceived{EventID: eventID, Platform: "discord", Body: "hi"})
	return body
}

func TestAMessageSentTwiceIsKeptOnce(t *testing.T) {
	feed := newTestFeed(t)
	ctx := context.Background()
	first, err := feed.Accept(ctx, ChatMessageReceivedKind, chatMessageBody("discord:1"), "principal_000007")
	if err != nil {
		t.Fatal(err)
	}
	second, err := feed.Accept(ctx, ChatMessageReceivedKind, chatMessageBody("discord:1"), "principal_000007")
	if err != nil {
		t.Fatal(err)
	}
	if first.Repeat || !second.Repeat || first.Position != second.Position {
		t.Fatalf("first %+v, second %+v", first, second)
	}
	messages, err := feed.ReadAfter(ctx, ChatMessageReceivedKind, 0, 10)
	if err != nil || len(messages) != 1 || messages[0].SourceMessageID != "discord:1" || messages[0].DeliveredBy != "principal_000007" {
		t.Fatalf("kept %+v (%v)", messages, err)
	}
	if _, err := feed.Accept(ctx, "messaging.inbound", chatMessageBody("discord:2"), ""); err == nil {
		t.Fatal("an unknown kind was kept")
	}
}

// followAll runs a follower that records every position it is handed.
func followAll(t *testing.T, feed *Feed, after int64, woken func(time.Time, []Message)) (func() []int64, func()) {
	t.Helper()
	var mu sync.Mutex
	var positions []int64
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		feed.Follow(ctx, Follower{Name: "test", Kind: ChatMessageReceivedKind, BatchSize: 100, SweepInterval: time.Minute, RetryDelay: time.Second,
			Woken: woken,
			Handle: func(_ context.Context, messages []Message) error {
				mu.Lock()
				defer mu.Unlock()
				for _, message := range messages {
					positions = append(positions, message.Position)
				}
				return nil
			}}, after)
	}()
	stop := func() { cancel(); <-done }
	t.Cleanup(stop)
	return func() []int64 {
		mu.Lock()
		defer mu.Unlock()
		return append([]int64(nil), positions...)
	}, stop
}

// Messages accepted at once, from many senders, reach a reader each exactly
// once and in position order, though the reader reads while they commit: the
// accept lock makes positions commit in the order they are handed out.
func TestMessagesAcceptedAtOnceAreEachReadOnceInOrder(t *testing.T) {
	feed := newTestFeed(t)
	read, _ := followAll(t, feed, 0, nil)
	const count = 200
	var senders sync.WaitGroup
	for index := 0; index < count; index++ {
		senders.Add(1)
		go func() {
			defer senders.Done()
			if _, err := feed.Accept(context.Background(), ChatMessageReceivedKind, chatMessageBody(fmt.Sprintf("discord:%d", index)), ""); err != nil {
				t.Error(err)
			}
		}()
	}
	senders.Wait()
	deadline := time.Now().Add(20 * time.Second)
	for len(read()) < count && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	positions := read()
	if len(positions) != count || !sort.SliceIsSorted(positions, func(i, j int) bool { return positions[i] < positions[j] }) {
		t.Fatalf("read %d positions, sorted %v; want %d in order", len(positions), sort.SliceIsSorted(positions, func(i, j int) bool { return positions[i] < positions[j] }), count)
	}
	for index, position := range positions {
		if position != int64(index+1) {
			t.Fatalf("position %d is %d; want every position once", index, position)
		}
	}
}

// A follower started after a position reads only what came after it.
func TestAFollowerResumesAfterItsPosition(t *testing.T) {
	feed := newTestFeed(t)
	for index := 1; index <= 3; index++ {
		if _, err := feed.Accept(context.Background(), ChatMessageReceivedKind, chatMessageBody(fmt.Sprintf("discord:%d", index)), ""); err != nil {
			t.Fatal(err)
		}
	}
	read, _ := followAll(t, feed, 2, nil)
	deadline := time.Now().Add(10 * time.Second)
	for len(read()) < 1 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)
	if positions := read(); len(positions) != 1 || positions[0] != 3 {
		t.Fatalf("read %v; want only 3", positions)
	}
}

// TestPickupLatency measures how long a reader takes to be handed a message
// after its Accept returns, one message at a time and then in a burst. It
// decides nothing, and runs only with INCOMING_MESSAGES_MEASURE_PICKUP set.
func TestPickupLatency(t *testing.T) {
	if os.Getenv("INCOMING_MESSAGES_MEASURE_PICKUP") == "" {
		t.Skip("set INCOMING_MESSAGES_MEASURE_PICKUP to measure")
	}
	feed := newTestFeed(t)
	// A message counts from the moment its sender calls Accept, which takes
	// in the commit, to the moment a reader is handed it. The reader can be
	// woken before Accept returns: the notification goes out at commit.
	var mu sync.Mutex
	sentAt := map[string]time.Time{}
	var latencies []time.Duration
	pickedUp := make(chan struct{}, 1000)
	followAll(t, feed, 0, func(_ time.Time, messages []Message) {
		now := time.Now()
		mu.Lock()
		for _, message := range messages {
			latencies = append(latencies, now.Sub(sentAt[message.SourceMessageID]))
		}
		mu.Unlock()
		for range messages {
			pickedUp <- struct{}{}
		}
	})
	accept := func(eventID string) {
		mu.Lock()
		sentAt[eventID] = time.Now()
		mu.Unlock()
		if _, err := feed.Accept(context.Background(), ChatMessageReceivedKind, chatMessageBody(eventID), ""); err != nil {
			t.Fatal(err)
		}
	}
	report := func(name string) {
		mu.Lock()
		defer mu.Unlock()
		sorted := append([]time.Duration(nil), latencies...)
		sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
		percentile := func(p float64) time.Duration { return sorted[int(p*float64(len(sorted)-1))] }
		t.Logf("%s: %d messages, p50 %s, p99 %s, max %s", name, len(sorted), percentile(0.50), percentile(0.99), sorted[len(sorted)-1])
		latencies = nil
	}
	for index := 0; index < 200; index++ {
		accept(fmt.Sprintf("discord:single-%d", index))
		<-pickedUp
	}
	report("one at a time")
	burstStart := time.Now()
	var senders sync.WaitGroup
	for index := 0; index < 200; index++ {
		senders.Add(1)
		go func() {
			defer senders.Done()
			accept(fmt.Sprintf("discord:burst-%d", index))
		}()
	}
	senders.Wait()
	acceptedIn := time.Since(burstStart)
	for index := 0; index < 200; index++ {
		<-pickedUp
	}
	t.Logf("burst: 200 accepted in %s, all picked up %s after the first was sent (%.0f messages a second)", acceptedIn, time.Since(burstStart), 200/time.Since(burstStart).Seconds())
	report("burst")
}

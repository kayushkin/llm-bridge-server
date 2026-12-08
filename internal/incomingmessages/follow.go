package incomingmessages

import (
	"context"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/stdlib"
)

// wakeupBroadcaster wakes every reader that subscribed. A reader that has a
// wake-up waiting gets no second one: it reads everything new when it wakes.
type wakeupBroadcaster struct {
	mu          sync.Mutex
	subscribers map[chan struct{}]bool
}

func newWakeupBroadcaster() *wakeupBroadcaster {
	return &wakeupBroadcaster{subscribers: map[chan struct{}]bool{}}
}

func (broadcaster *wakeupBroadcaster) subscribe() (chan struct{}, func()) {
	wake := make(chan struct{}, 1)
	broadcaster.mu.Lock()
	broadcaster.subscribers[wake] = true
	broadcaster.mu.Unlock()
	return wake, func() {
		broadcaster.mu.Lock()
		delete(broadcaster.subscribers, wake)
		broadcaster.mu.Unlock()
	}
}

func (broadcaster *wakeupBroadcaster) wakeAll() {
	broadcaster.mu.Lock()
	defer broadcaster.mu.Unlock()
	for wake := range broadcaster.subscribers {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
}

// Wake answers a channel that receives a value after messages of any kind
// arrive, and a function that stops it. A reader that keeps several positions
// of its own waits on it rather than following one kind; a value waiting is
// not doubled, so the reader reads all that is new when it wakes.
func (feed *Feed) Wake() (<-chan struct{}, func()) {
	return feed.wakeups.subscribe()
}

// listenRetryDelay is how long Listen waits before it connects again.
const listenRetryDelay = 5 * time.Second

// Listen holds one connection of the module's pool listening on
// NotificationChannel and wakes every reader on each notification, until ctx
// ends. A connection that fails is logged and made again; every reader is
// woken after it is, since a notification sent while it was down is lost.
func (feed *Feed) Listen(ctx context.Context) {
	for ctx.Err() == nil {
		err := feed.listenOnce(ctx)
		if ctx.Err() != nil {
			return
		}
		log.Printf("[incoming-messages] ERROR: listening on %s: %v; listening again in %s", NotificationChannel, err, listenRetryDelay)
		select {
		case <-ctx.Done():
			return
		case <-time.After(listenRetryDelay):
		}
	}
}

func (feed *Feed) listenOnce(ctx context.Context) error {
	connection, err := feed.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer connection.Close()
	return connection.Raw(func(driverConnection any) error {
		pgxConnection, ok := driverConnection.(*stdlib.Conn)
		if !ok {
			return fmt.Errorf("the module's pool is not pgx's (%T), so it cannot listen", driverConnection)
		}
		conn := pgxConnection.Conn()
		if _, err := conn.Exec(ctx, "LISTEN "+NotificationChannel); err != nil {
			return err
		}
		// Messages may have arrived while nothing listened.
		feed.wakeups.wakeAll()
		for {
			if _, err := conn.WaitForNotification(ctx); err != nil {
				// The connection is in an unknown state now; mark it bad so
				// the pool throws it away rather than hand it out.
				_ = conn.Close(context.Background())
				return err
			}
			feed.wakeups.wakeAll()
		}
	})
}

// Follower is one reader of one kind.
type Follower struct {
	// Name is the reader's name, for its log lines.
	Name string
	Kind string
	// BatchSize is the most messages handed to Handle at once.
	BatchSize int
	// SweepInterval is how often the reader reads even with no notification.
	SweepInterval time.Duration
	// RetryDelay is how long a failed read or Handle waits before the same
	// messages are tried again.
	RetryDelay time.Duration
	// Handle does the reader's work for messages, oldest first, and saves the
	// position of the last one with that work. An error leaves the position
	// where it was, and the same messages come again after RetryDelay.
	Handle func(ctx context.Context, messages []Message) error
	// Woken, when set, is called after each read that found messages, with
	// the time the reader woke; a test and the benchmark read it.
	Woken func(wokenAt time.Time, messages []Message)
}

// Follow reads kind after position and hands what it finds to the follower
// until ctx ends.
func (feed *Feed) Follow(ctx context.Context, follower Follower, position int64) {
	wake, unsubscribe := feed.wakeups.subscribe()
	defer unsubscribe()
	sweep := time.NewTicker(follower.SweepInterval)
	defer sweep.Stop()
	for {
		wokenAt := time.Now()
		messages, err := feed.ReadAfter(ctx, follower.Kind, position, follower.BatchSize)
		if err == nil && len(messages) > 0 {
			if follower.Woken != nil {
				follower.Woken(wokenAt, messages)
			}
			if err = follower.Handle(ctx, messages); err == nil {
				position = messages[len(messages)-1].Position
				// Read again at once: more may be behind this batch.
				continue
			}
		}
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			log.Printf("[incoming-messages] ERROR: %s, %s messages after %d: %v; trying again in %s", follower.Name, follower.Kind, position, err, follower.RetryDelay)
			select {
			case <-ctx.Done():
				return
			case <-time.After(follower.RetryDelay):
			}
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-wake:
		case <-sweep.C:
		}
	}
}

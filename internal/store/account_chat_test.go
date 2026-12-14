package store

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
)

func TestAccountChatReservations(t *testing.T) {
	s := newTestStore(t)
	const id = "principal_000002"
	if err := s.SetAccountChatProfile(id, AccountChatProfile{WeeklyPercent: 20, ReplyPercent: 5}); err != nil {
		t.Fatal(err)
	}
	key, err := s.ReserveAccountChat(id, "a", "first", 4)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReserveAccountChat(id, "a", "fallback", 2); !errors.Is(err, ErrChatLimit) {
		t.Fatalf("reply cap: %v", err)
	}
	if err := s.SettleAccountChat(key, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReserveAccountChat(id, "a", "fallback", 4); err != nil {
		t.Fatal(err)
	}
	var admitted atomic.Int32
	var group sync.WaitGroup
	for _, delivery := range []string{"b", "c", "d", "e", "f"} {
		group.Go(func() {
			if _, err := s.ReserveAccountChat(id, delivery, "first", 5); err == nil {
				admitted.Add(1)
			} else if !errors.Is(err, ErrChatLimit) {
				t.Error(err)
			}
		})
	}
	group.Wait()
	if admitted.Load() != 3 {
		t.Fatalf("admitted %d concurrent requests", admitted.Load())
	}
	if used, err := s.AccountChatWeek(id); err != nil || used != 20 {
		t.Fatalf("week %g %v", used, err)
	}
	if _, err := s.db.Exec("UPDATE account_chat_usage SET started_at=now()-interval '169 hours' WHERE delivery_id='a'"); err != nil {
		t.Fatal(err)
	}
	if used, err := s.AccountChatWeek(id); err != nil || used != 15 {
		t.Fatalf("after expiry %g %v", used, err)
	}
}

package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

// These tests pin what the deep search's window means — [since, until), a zero
// time leaving that side open — and how its edges are found, since an
// off-by-one there silently widens or narrows every window.

func storeAt(t *testing.T, s *Store, session, data, createdAt string) {
	t.Helper()
	if _, err := s.StoreEvent(context.Background(), session, "user_message", []byte(data)); err != nil {
		t.Fatalf("StoreEvent: %v", err)
	}
	// Backdate the row just written: StoreEvent stamps now(), and
	// the window under test needs rows spread over days, not microseconds.
	if _, err := s.writer.Exec(
		`UPDATE events SET created_at = $1::timestamp AT TIME ZONE 'UTC' WHERE id = (SELECT MAX(id) FROM events)`, createdAt,
	); err != nil {
		t.Fatalf("backdate: %v", err)
	}
}

func windowFixture(t *testing.T) *Store {
	s := newTestStore(t)
	storeAt(t, s, "s_old", `{"text":"needle early"}`, "2026-08-01 10:00:00")
	storeAt(t, s, "s_mid", `{"text":"needle midway"}`, "2026-08-15 10:00:00")
	storeAt(t, s, "s_new", `{"text":"needle late"}`, "2026-08-30 10:00:00")
	return s
}

func hitIDs(hits []SearchHit) []string {
	ids := make([]string, len(hits))
	for i, h := range hits {
		ids[i] = h.SessionID
	}
	return ids
}

func TestADeepSearchKeepsToBothSidesOfItsWindow(t *testing.T) {
	s := windowFixture(t)
	hits, err := s.deepSearchAll("needle", time.Date(2026, 8, 10, 0, 0, 0, 0, time.UTC), time.Date(2026, 8, 20, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("deep search: %v", err)
	}
	if got := hitIDs(hits); len(got) != 1 || got[0] != "s_mid" {
		t.Fatalf("want [s_mid], got %v", got)
	}
}

func TestZeroTimesLeaveTheSearchUnbounded(t *testing.T) {
	s := windowFixture(t)
	hits, err := s.deepSearchAll("needle", time.Time{}, time.Time{})
	if err != nil {
		t.Fatalf("unbounded search: %v", err)
	}
	if len(hits) != 3 {
		t.Fatalf("want all 3 sessions, got %v", hitIDs(hits))
	}
}

func TestSinceExactlyOnAnEventIncludesIt(t *testing.T) {
	// [since, until) — the left bound is inclusive, and an event stamped at
	// the boundary second must land inside, not fall out through a > vs >=.
	s := windowFixture(t)
	hits, err := s.deepSearchAll("needle", time.Date(2026, 8, 15, 10, 0, 0, 0, time.UTC), time.Date(2026, 8, 16, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("deep search: %v", err)
	}
	if got := hitIDs(hits); len(got) != 1 || got[0] != "s_mid" {
		t.Fatalf("want [s_mid] at the inclusive boundary, got %v", got)
	}
}

func TestWindowEntirelyPastTheTableIsEmptyNotUnbounded(t *testing.T) {
	// A since later than every event must answer nothing — falling back to an
	// unbounded scan here would silently hand back the whole corpus.
	s := windowFixture(t)
	hits, err := s.deepSearchAll("needle", time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), time.Time{})
	if err != nil {
		t.Fatalf("future window: %v", err)
	}
	if len(hits) != 0 {
		t.Fatalf("want no hits for a window past the table, got %v", hitIDs(hits))
	}
}

func TestUntilPastTheTableLeavesTheRightEdgeOpen(t *testing.T) {
	s := windowFixture(t)
	hits, err := s.deepSearchAll("needle", time.Date(2026, 8, 20, 0, 0, 0, 0, time.UTC), time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("open right edge: %v", err)
	}
	if got := hitIDs(hits); len(got) != 1 || got[0] != "s_new" {
		t.Fatalf("want [s_new], got %v", got)
	}
}

// Event ids may have gaps: Postgres keeps the number of a rolled-back insert.
// The window's edges must still be found, and the search must end.
func TestAWindowIsFoundAcrossGapsInTheEventIDs(t *testing.T) {
	s := windowFixture(t)
	if _, err := s.writer.Exec(`UPDATE events SET id = id * 1000`); err != nil {
		t.Fatalf("spread the ids: %v", err)
	}
	since := time.Date(2026, 8, 10, 0, 0, 0, 0, time.UTC)
	until := time.Date(2026, 8, 20, 0, 0, 0, 0, time.UTC)
	done := make(chan []SearchHit, 1)
	go func() {
		hits, err := s.deepSearchAll("needle", since, until)
		if err != nil {
			t.Errorf("deep search: %v", err)
		}
		done <- hits
	}()
	select {
	case hits := <-done:
		if got := hitIDs(hits); len(got) != 1 || got[0] != "s_mid" {
			t.Errorf("hits = %v, want [s_mid]", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the search did not end on ids with gaps")
	}
}

func TestADeepSearchStopsWhenItsCallerHasGone(t *testing.T) {
	s := windowFixture(t)
	gone, leave := context.WithCancel(context.Background())
	leave()
	if _, err := s.DeepSearch(gone, DeepSearch{Text: "needle", Limit: 10, TimeLimit: time.Minute}); !errors.Is(err, context.Canceled) {
		t.Errorf("searching for a caller that has gone: error %v, want context.Canceled", err)
	}
}

// A search out of time answers with what it read, and says how far back that
// goes rather than passing for a search of everything.
func TestADeepSearchOutOfTimeSaysItIsNotComplete(t *testing.T) {
	s := windowFixture(t)
	result, err := s.DeepSearch(context.Background(), DeepSearch{Text: "needle", Limit: 10, TimeLimit: time.Nanosecond})
	if err != nil {
		t.Fatalf("deep search: %v", err)
	}
	if result.Complete || result.ReadBackTo != nil || len(result.Hits) != 0 {
		t.Errorf("a search with no time to read = %+v, want nothing found, nothing read and not complete", result)
	}
}

func TestADeepSearchReadsNewestFirstAndStopsAtItsLimit(t *testing.T) {
	s := windowFixture(t)
	// Ids a slice apart, so each slice holds one event.
	if _, err := s.writer.Exec(`UPDATE events SET id = id * $1`, 10*deepSearchFirstSlice); err != nil {
		t.Fatalf("spread the ids: %v", err)
	}
	result, err := s.DeepSearch(context.Background(), DeepSearch{Text: "needle", Limit: 1, TimeLimit: time.Minute})
	if err != nil {
		t.Fatalf("deep search: %v", err)
	}
	if got := hitIDs(result.Hits); len(got) != 1 || got[0] != "s_new" || result.Complete {
		t.Fatalf("hits %v, complete %v; want [s_new] and more left to read", got, result.Complete)
	}
	if result.ReadBackTo == nil || !result.ReadBackTo.Equal(time.Date(2026, 8, 30, 10, 0, 0, 0, time.UTC)) {
		t.Errorf("read back to %v, want the newest event's time", result.ReadBackTo)
	}
	result, err = s.DeepSearch(context.Background(), DeepSearch{Text: "needle", Limit: 10, TimeLimit: time.Minute})
	if err != nil {
		t.Fatalf("deep search: %v", err)
	}
	if got := hitIDs(result.Hits); len(got) != 3 || got[0] != "s_new" || got[2] != "s_old" || !result.Complete {
		t.Errorf("hits %v, complete %v; want all three, newest first, and complete", got, result.Complete)
	}
}

// deepSearchAll is a deep search with time and room to read its whole window.
func (s *Store) deepSearchAll(text string, since, until time.Time) ([]SearchHit, error) {
	result, err := s.DeepSearch(context.Background(), DeepSearch{Text: text, Since: since, Until: until, Limit: 100, TimeLimit: time.Minute})
	if err == nil && !result.Complete {
		err = errors.New("the search did not read its whole window")
	}
	return result.Hits, err
}

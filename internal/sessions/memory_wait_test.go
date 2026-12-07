package sessions

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestWaitForFreeMemoryStartsAtOnceWhenEnoughIsFree(t *testing.T) {
	startedWaiting, finished := 0, 0
	err := waitForFreeMemory(context.Background(), 100, time.Second, time.Millisecond,
		func() (int64, error) { return 200, nil },
		func(int64) { startedWaiting++ }, func() { finished++ }, "br_1")
	if err != nil {
		t.Fatal(err)
	}
	if startedWaiting != 0 || finished != 0 {
		t.Fatalf("a start with enough memory must not show a wait: started %d, finished %d", startedWaiting, finished)
	}
}

func TestWaitForFreeMemoryWaitsUntilMemoryFrees(t *testing.T) {
	readings := []int64{10, 20, 150}
	var shownFree []int64
	finished := 0
	err := waitForFreeMemory(context.Background(), 100, time.Minute, time.Millisecond,
		func() (int64, error) { free := readings[0]; readings = readings[1:]; return free, nil },
		func(free int64) { shownFree = append(shownFree, free) }, func() { finished++ }, "br_1")
	if err != nil {
		t.Fatal(err)
	}
	if len(shownFree) != 1 || shownFree[0] != 10 {
		t.Fatalf("the wait must be shown once, with the first reading: %v", shownFree)
	}
	if finished != 1 {
		t.Fatalf("finished called %d times, want 1", finished)
	}
}

func TestWaitForFreeMemoryFailsAfterTheLimitNamingWhatWasFree(t *testing.T) {
	finished := 0
	err := waitForFreeMemory(context.Background(), 2<<20, 20*time.Millisecond, time.Millisecond,
		func() (int64, error) { return 1 << 20, nil },
		func(int64) {}, func() { finished++ }, "br_1")
	if err == nil {
		t.Fatal("a start that never gets memory must fail")
	}
	for _, want := range []string{"br_1", "1 MiB free", "starts at 2 MiB"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q does not say %q", err, want)
		}
	}
	if finished != 1 {
		t.Fatalf("finished called %d times, want 1", finished)
	}
}

func TestWaitForFreeMemoryEndsWhenTheCallerGoesAway(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	finished := 0
	err := waitForFreeMemory(ctx, 100, time.Minute, time.Millisecond,
		func() (int64, error) { return 10, nil },
		func(int64) { cancel() }, func() { finished++ }, "br_1")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if finished != 1 {
		t.Fatalf("finished called %d times, want 1", finished)
	}
}

func TestWaitForFreeMemoryFailsWhenMemoryCannotBeRead(t *testing.T) {
	err := waitForFreeMemory(context.Background(), 100, time.Minute, time.Millisecond,
		func() (int64, error) { return 0, errors.New("no /proc/meminfo") },
		func(int64) { t.Fatal("must not show a wait it cannot measure") }, func() {}, "br_1")
	if err == nil || !strings.Contains(err.Error(), "no /proc/meminfo") {
		t.Fatalf("err = %v", err)
	}
}

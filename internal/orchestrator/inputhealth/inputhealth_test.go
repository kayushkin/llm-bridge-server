package inputhealth

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

var start = time.Date(2026, 12, 3, 4, 0, 0, 0, time.UTC)

const staleAfter = 5 * time.Hour

func openBoard(store *readingsInMemory, now time.Time) *Board {
	return NewBoard(store, []string{"sweep", "kanban cards"}, now)
}

func reportAt(t *testing.T, board *Board, now time.Time) Report {
	t.Helper()
	report, err := board.Report(context.Background(), now, staleAfter)
	if err != nil {
		t.Fatal(err)
	}
	return report
}

// readingsInMemory keeps the readings in memory for the tests.
type readingsInMemory struct {
	readings map[string]Reading
}

func newReadingsInMemory() *readingsInMemory {
	return &readingsInMemory{readings: map[string]Reading{}}
}

func (r *readingsInMemory) UpdateInputReading(_ context.Context, name string, update func(Reading) Reading) error {
	reading, ok := r.readings[name]
	if !ok {
		reading = Reading{Name: name}
	}
	r.readings[name] = update(reading)
	return nil
}

func (r *readingsInMemory) InputReadings(context.Context) (map[string]Reading, error) {
	return r.readings, nil
}

// The four silent days: a sweep that fails on every tick is failing from its
// first failure, counted, with the error that would have named the moved
// route.
func TestRepeatedFailuresReportWhenTheyBeganAndHowManyInARow(t *testing.T) {
	board := openBoard(newReadingsInMemory(), start)
	routeGone := errors.New("bridge GET /grant-store/principals/…: status 404: 404 page not found")
	for tick := 0; tick < 3; tick++ {
		if err := board.Record(context.Background(), "sweep", routeGone, "", start.Add(time.Duration(tick)*2*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	report := reportAt(t, board, start.Add(5*time.Hour))
	if report.Healthy {
		t.Fatal("a failing sweep reported healthy")
	}
	sweep := report.Inputs[0]
	if sweep.Status != StatusFailing || sweep.ConsecutiveFailures != 3 || !sweep.FailingSince.Equal(start) {
		t.Errorf("sweep = %+v, want failing since the first failure, 3 in a row", sweep)
	}
	text := report.Text("sweep")
	if !strings.Contains(text, "WARNING sweep FAILING: failing since 12-03 04:00Z (3 tries in a row): bridge GET /grant-store") {
		t.Errorf("text does not name the failure:\n%s", text)
	}
}

// One success clears the run of failures and keeps what it found.
func TestASuccessClearsTheFailuresAndKeepsItsResult(t *testing.T) {
	board := openBoard(newReadingsInMemory(), start)
	board.Record(context.Background(), "sweep", errors.New("down"), "", start)
	board.Record(context.Background(), "sweep", nil, "checked 3 finished sessions, nothing new left behind", start.Add(2*time.Hour))
	board.Record(context.Background(), "kanban cards", nil, "", start.Add(2*time.Hour))
	report := reportAt(t, board, start.Add(3*time.Hour))
	if !report.Healthy {
		t.Fatalf("report = %+v, want healthy", report)
	}
	text := report.Text("sweep")
	if !strings.Contains(text, "every input read fine") || !strings.Contains(text, "Last sweep that worked, 12-03 06:00Z: checked 3 finished sessions") {
		t.Errorf("text = %q", text)
	}
}

// A reader that stopped altogether is stale: the dead-man case, where nothing
// fails because nothing runs.
func TestAnInputNotReadForTooLongIsStale(t *testing.T) {
	board := openBoard(newReadingsInMemory(), start)
	board.Record(context.Background(), "sweep", nil, "", start)
	board.Record(context.Background(), "kanban cards", nil, "", start.Add(5*time.Hour))
	report := reportAt(t, board, start.Add(6*time.Hour))
	if report.Healthy || report.Inputs[0].Status != StatusStale || report.Inputs[1].Status != StatusOK {
		t.Errorf("report = %+v, want the sweep stale and the cards ok", report.Inputs)
	}
}

// A new board gives each input stale_after to be read, so a first start is
// not an alarm; after that an input never read is stale.
func TestAnInputNeverReadIsStaleOnlyAfterStaleAfter(t *testing.T) {
	board := openBoard(newReadingsInMemory(), start)
	if report := reportAt(t, board, start.Add(4*time.Hour)); !report.Healthy {
		t.Errorf("a new board was unhealthy before stale_after: %+v", report.Inputs)
	}
	report := reportAt(t, board, start.Add(6*time.Hour))
	if report.Healthy || !strings.Contains(report.Inputs[0].Problem, "never read since the orchestrator started") {
		t.Errorf("report = %+v, want the never-read inputs stale", report.Inputs)
	}
}

// The board outlives a restart: a failing sweep is still failing, with its
// count, after the server starts again.
func TestTheBoardIsKeptAcrossARestart(t *testing.T) {
	store := newReadingsInMemory()
	board := openBoard(store, start)
	board.Record(context.Background(), "sweep", errors.New("down"), "", start)
	board.Record(context.Background(), "sweep", errors.New("down"), "", start.Add(2*time.Hour))
	reopened := openBoard(store, start.Add(3*time.Hour))
	sweep := reportAt(t, reopened, start.Add(3*time.Hour)).Inputs[0]
	if sweep.Status != StatusFailing || sweep.ConsecutiveFailures != 2 {
		t.Errorf("after a restart, sweep = %+v", sweep)
	}
}

func TestRecordingAnUnknownInputIsAnError(t *testing.T) {
	board := openBoard(newReadingsInMemory(), start)
	if err := board.Record(context.Background(), "kanban card", nil, "", start); err == nil {
		t.Error("a misspelled input was recorded")
	}
}

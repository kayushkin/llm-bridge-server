// Package inputhealth keeps, for each input the orchestrator reads, when it
// was last read, when it last worked, and how it last failed, so that a
// failing input is said out loud instead of looking like a quiet day.
//
// From 2026-12-03 to 2026-12-07 every sweep failed and every kanban card
// lookup returned 404 after llm-bridge-server renamed its route prefixes. The
// sweep's failures sat in the scheduler's run log and the card errors were
// dropped, so the home session saw an empty week and nobody knew for four
// days. Each read now records its outcome here; the home session's turn starts
// with what is failing or stale, and GET /orchestrator/input-health answers
// 503 while anything is, for healthcheck to alert on.
//
// The board is kept in the orchestrator module, so a restart does not forget
// a failing sweep or reset how long ago an input was last read.
package inputhealth

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/orchestrator/orchestratorstore"
)

// Reading is what the board knows about one input.
type Reading = orchestratorstore.InputReading

// ReadingStore keeps the readings: the orchestrator module, or a stand-in in
// tests.
type ReadingStore interface {
	UpdateInputReading(ctx context.Context, name string, update func(Reading) Reading) error
	InputReadings(ctx context.Context) (map[string]Reading, error)
}

// The status of one input in a report.
const (
	StatusOK      = "ok"
	StatusFailing = "failing"
	// StatusStale is an input nothing has tried to read for longer than the
	// board's stale_after: the reader itself stopped, such as a tick the
	// scheduler no longer runs.
	StatusStale = "stale"
)

// InputReport is one input's reading with its status.
type InputReport struct {
	Reading
	Status string `json:"status"`
	// Problem says what is wrong in a line; empty when the status is ok.
	Problem string `json:"problem,omitempty"`
}

// Report is every input's status at one moment.
type Report struct {
	At         time.Time     `json:"at"`
	Healthy    bool          `json:"healthy"`
	StaleAfter string        `json:"stale_after"`
	Inputs     []InputReport `json:"inputs"`
}

// Board records the inputs' readings in a ReadingStore.
type Board struct {
	store  ReadingStore
	inputs []string
	// openedAt stands in for the last attempt of an input never read, so a
	// new board gives each input the stale time to be read before calling
	// it stale.
	openedAt time.Time
}

// NewBoard keeps the readings of the named inputs in store, from now.
func NewBoard(store ReadingStore, inputs []string, now time.Time) *Board {
	return &Board{store: store, inputs: append([]string(nil), inputs...), openedAt: now}
}

// Record notes one read of input: a success when err is nil, with result as
// what it found (empty to keep the last result), or a failure. An input the
// board was not made with is an error, so a misspelled name is caught by the
// first read rather than reported as never read.
func (b *Board) Record(ctx context.Context, input string, err error, result string, at time.Time) error {
	if !slices.Contains(b.inputs, input) {
		return fmt.Errorf("input health: %q is not one of the inputs %v", input, b.inputs)
	}
	return b.store.UpdateInputReading(ctx, input, func(reading Reading) Reading {
		reading.LastAttemptAt = at
		if err == nil {
			reading.LastSuccessAt = at
			reading.FailingSince = time.Time{}
			reading.ConsecutiveFailures = 0
			reading.LastError = ""
			if result != "" {
				reading.LastResult = result
			}
			return reading
		}
		if reading.ConsecutiveFailures == 0 {
			reading.FailingSince = at
		}
		reading.ConsecutiveFailures++
		reading.LastError = err.Error()
		return reading
	})
}

// Report is every input's status at now, in the order the board was made
// with. An input is failing while its last read failed, and stale when
// nothing has tried to read it for longer than staleAfter.
func (b *Board) Report(ctx context.Context, now time.Time, staleAfter time.Duration) (Report, error) {
	if staleAfter <= 0 {
		return Report{}, fmt.Errorf("input health: the stale time must be above zero, not %s", staleAfter)
	}
	readings, err := b.store.InputReadings(ctx)
	if err != nil {
		return Report{}, err
	}
	report := Report{At: now, Healthy: true, StaleAfter: staleAfter.String()}
	for _, name := range b.inputs {
		reading, ok := readings[name]
		if !ok {
			reading = Reading{Name: name}
		}
		input := InputReport{Reading: reading, Status: StatusOK}
		lastAttempt := reading.LastAttemptAt
		if lastAttempt.IsZero() {
			lastAttempt = b.openedAt
		}
		switch {
		case reading.ConsecutiveFailures > 0:
			input.Status = StatusFailing
			input.Problem = fmt.Sprintf("failing since %s (%d tries in a row): %s", clock(reading.FailingSince), reading.ConsecutiveFailures, reading.LastError)
		case now.Sub(lastAttempt) > staleAfter:
			input.Status = StatusStale
			if reading.LastAttemptAt.IsZero() {
				input.Problem = fmt.Sprintf("never read since the orchestrator started at %s", clock(b.openedAt))
			} else {
				input.Problem = fmt.Sprintf("not read since %s, more than %s ago", clock(reading.LastAttemptAt), staleAfter)
			}
		}
		if input.Status != StatusOK {
			report.Healthy = false
		}
		report.Inputs = append(report.Inputs, input)
	}
	return report, nil
}

// Text is the report as the home session's turn reads it: one line naming
// each input that is failing or stale, then the named input's last result
// (the sweep's receipt), so that a quiet sweep can be told from one that did
// not look.
func (r Report) Text(resultOf string) string {
	var b strings.Builder
	var problems []InputReport
	for _, input := range r.Inputs {
		if input.Status != StatusOK {
			problems = append(problems, input)
		}
	}
	if len(problems) == 0 {
		b.WriteString("## INPUTS: every input read fine.\n")
	} else {
		fmt.Fprintf(&b, "## INPUTS: WARNING, %d of %d failing or stale. What follows leaves out what they would have said; tell the person.\n", len(problems), len(r.Inputs))
		for _, input := range problems {
			fmt.Fprintf(&b, "- WARNING %s %s: %s\n", input.Name, strings.ToUpper(input.Status), input.Problem)
		}
	}
	for _, input := range r.Inputs {
		if input.Name == resultOf && input.LastResult != "" {
			fmt.Fprintf(&b, "Last %s that worked, %s: %s\n", input.Name, clock(input.LastSuccessAt), input.LastResult)
		}
	}
	return b.String()
}

func clock(t time.Time) string {
	return t.UTC().Format("01-02 15:04Z")
}

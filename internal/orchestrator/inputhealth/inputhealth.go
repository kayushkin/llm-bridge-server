// Package inputhealth keeps, for each input orchestratord reads, when it was
// last read, when it last worked, and how it last failed, so that a failing
// input is said out loud instead of looking like a quiet day.
//
// From 2026-12-03 to 2026-12-07 every sweep failed and every kanban card
// lookup returned 404 after llm-bridge-server renamed its route prefixes. The
// sweep's failures sat in the scheduler's run log and the card errors were
// dropped, so the home session saw an empty week and nobody knew for four
// days. Each read now records its outcome here; the home session's turn starts
// with what is failing or stale, and GET /input-health answers 503 while
// anything is, for healthcheck to alert on.
//
// The board is kept in a JSON file, so a restart does not forget a failing
// sweep or reset how long ago an input was last read.
package inputhealth

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Reading is what the board knows about one input.
type Reading struct {
	Name          string    `json:"name"`
	LastAttemptAt time.Time `json:"last_attempt_at,omitzero"`
	LastSuccessAt time.Time `json:"last_success_at,omitzero"`
	// FailingSince is the first failure of the current run of failures; zero
	// while the input works.
	FailingSince        time.Time `json:"failing_since,omitzero"`
	ConsecutiveFailures int       `json:"consecutive_failures"`
	LastError           string    `json:"last_error,omitempty"`
	// LastResult says in a line what the last successful read found, when
	// the reader has something to say: the sweep's receipt.
	LastResult string `json:"last_result,omitempty"`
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

// Board records the inputs' readings and keeps them in a file.
type Board struct {
	path       string
	inputs     []string
	staleAfter time.Duration
	// openedAt stands in for the last attempt of an input never read, so a
	// new board gives each input staleAfter to be read before calling it
	// stale.
	openedAt time.Time

	mu       sync.Mutex
	readings map[string]Reading
}

// Open loads the board at path for the named inputs. An input not read within
// staleAfter is stale. A missing file is an empty board.
func Open(path string, inputs []string, staleAfter time.Duration, now time.Time) (*Board, error) {
	if staleAfter <= 0 {
		return nil, fmt.Errorf("stale_after must be a positive duration, not %s", staleAfter)
	}
	board := &Board{path: path, inputs: append([]string(nil), inputs...), staleAfter: staleAfter, openedAt: now, readings: map[string]Reading{}}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return board, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the input health board: %w", err)
	}
	var stored []Reading
	if err := json.Unmarshal(data, &stored); err != nil {
		return nil, fmt.Errorf("read the input health board at %s: %w", path, err)
	}
	for _, reading := range stored {
		board.readings[reading.Name] = reading
	}
	return board, nil
}

// Record notes one read of input: a success when err is nil, with result as
// what it found (empty to keep the last result), or a failure. An input the
// board was not opened with is an error, so a misspelled name is caught by
// the first read rather than reported as never read.
func (b *Board) Record(input string, err error, result string, at time.Time) error {
	if !b.known(input) {
		return fmt.Errorf("input health: %q is not one of the inputs %v", input, b.inputs)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	reading := b.readings[input]
	reading.Name = input
	reading.LastAttemptAt = at
	if err == nil {
		reading.LastSuccessAt = at
		reading.FailingSince = time.Time{}
		reading.ConsecutiveFailures = 0
		reading.LastError = ""
		if result != "" {
			reading.LastResult = result
		}
	} else {
		if reading.ConsecutiveFailures == 0 {
			reading.FailingSince = at
		}
		reading.ConsecutiveFailures++
		reading.LastError = err.Error()
	}
	b.readings[input] = reading
	return b.persist()
}

func (b *Board) known(input string) bool {
	for _, name := range b.inputs {
		if name == input {
			return true
		}
	}
	return false
}

// persist writes the board. Caller holds the lock.
func (b *Board) persist() error {
	readings := make([]Reading, 0, len(b.readings))
	for _, reading := range b.readings {
		readings = append(readings, reading)
	}
	sort.Slice(readings, func(i, j int) bool { return readings[i].Name < readings[j].Name })
	data, err := json.MarshalIndent(readings, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(b.path), 0o755); err != nil {
		return fmt.Errorf("write the input health board: %w", err)
	}
	temporary := b.path + ".tmp"
	if err := os.WriteFile(temporary, data, 0o644); err != nil {
		return fmt.Errorf("write the input health board: %w", err)
	}
	if err := os.Rename(temporary, b.path); err != nil {
		return fmt.Errorf("write the input health board: %w", err)
	}
	return nil
}

// Report is every input's status at now, in the order the board was opened
// with. An input is failing while its last read failed, and stale when
// nothing has tried to read it for longer than staleAfter.
func (b *Board) Report(now time.Time) Report {
	b.mu.Lock()
	defer b.mu.Unlock()
	report := Report{At: now, Healthy: true, StaleAfter: b.staleAfter.String()}
	for _, name := range b.inputs {
		reading, ok := b.readings[name]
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
		case now.Sub(lastAttempt) > b.staleAfter:
			input.Status = StatusStale
			if reading.LastAttemptAt.IsZero() {
				input.Problem = fmt.Sprintf("never read since orchestratord started at %s", clock(b.openedAt))
			} else {
				input.Problem = fmt.Sprintf("not read since %s, more than %s ago", clock(reading.LastAttemptAt), b.staleAfter)
			}
		}
		if input.Status != StatusOK {
			report.Healthy = false
		}
		report.Inputs = append(report.Inputs, input)
	}
	return report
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

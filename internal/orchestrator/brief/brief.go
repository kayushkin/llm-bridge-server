// Package brief assembles the small, bounded status summary a Orchestrator pass
// reads. The whole point is that this stays tiny: the premium agent reads this
// brief, never raw session transcripts (see DESIGN.md "Context control").
package brief

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/orchestrator/bridgeclient"
	"github.com/kayushkin/llm-bridge-server/internal/orchestrator/todos"
)

// Caps keep the brief bounded no matter how much upstream state exists.
// MaxFinished is exported so a sweep can say when its list was cut.
const (
	MaxFinished = 20
	maxTodos    = 15
)

type Completion struct {
	SessionID   string `json:"session_id"`
	DisplayName string `json:"display_name"`
	Harness     string `json:"harness"`
	FromState   string `json:"from_state"`
	ToState     string `json:"to_state"`
}

// NewSessionFromState is the FromState of a completion whose session orchestrator
// never saw before it finished: created after the last sweep, done before this one.
const NewSessionFromState = "new"

// DetectCompletions lists the sessions that finished since the last sweep and
// that wakesOrchestrator admits. lastState is what that sweep recorded for a
// session, and lastSweptAt when it ran.
//
// Two kinds count. A session the last sweep saw in a running state and that is
// now terminal. And a session the last sweep never saw, created after it, that is
// already terminal — with sweeps two hours apart that is most of them, and
// counting only the first kind is what kept the orchestrator asleep: a session
// born and finished between sweeps was never seen running, so it never counted.
// A session not seen before and created BEFORE the last sweep is not counted:
// that is the first sweep's view of a box full of finished sessions, not news.
// A created_at that does not parse is an error, not a guess.
func DetectCompletions(sessions []bridgeclient.Session, wakesOrchestrator func(bridgeclient.Session) bool, lastState func(sessionID string) (string, bool), lastSweptAt time.Time) ([]Completion, error) {
	var finished []Completion
	for _, session := range sessions {
		if !session.Terminal() || !wakesOrchestrator(session) {
			continue
		}
		previous, known := lastState(session.SessionID)
		var fromState string
		switch {
		case known && !(bridgeclient.Session{State: previous}).Terminal():
			fromState = previous
		case !known:
			createdAt, err := time.Parse(time.RFC3339Nano, session.CreatedAt)
			if err != nil {
				return nil, fmt.Errorf("session %s created_at %q: %w", session.SessionID, session.CreatedAt, err)
			}
			if !createdAt.After(lastSweptAt) {
				continue
			}
			fromState = NewSessionFromState
		default:
			continue
		}
		finished = append(finished, Completion{
			SessionID:   session.SessionID,
			DisplayName: session.DisplayName,
			Harness:     session.Harness,
			FromState:   fromState,
			ToState:     session.State,
		})
	}
	return finished, nil
}

type TodoLine struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Priority int    `json:"priority"`
	Status   string `json:"status"`
}

type Brief struct {
	GeneratedAt   time.Time    `json:"generated_at"`
	ActiveCount   int          `json:"active_count"`
	NewlyFinished []Completion `json:"newly_finished"`
	OpenTodos     []TodoLine   `json:"open_todos"`
	TodoTotal     int          `json:"todo_total"`
	Truncated     bool         `json:"truncated"`
}

// Assemble builds a bounded brief from the current sessions, the completions
// detected this sweep, and the open todos.
func Assemble(sessions []bridgeclient.Session, finished []Completion, openTodos []todos.Todo, now time.Time) Brief {
	b := Brief{GeneratedAt: now}

	for _, s := range sessions {
		if !s.Terminal() {
			b.ActiveCount++
		}
	}

	if len(finished) > MaxFinished {
		finished = finished[:MaxFinished]
		b.Truncated = true
	}
	b.NewlyFinished = finished

	// Highest priority first, then most recently touched. A bigger number is a
	// more important todo, which is the convention the rest of the box already
	// runs on: the issues store's own "priority" sort is priority DESC, and the
	// reminder digest marks anything at 3 or above urgent. Nothing sets a todo
	// to 0 on purpose — it is the zero value every machine-generated card
	// carries — so ordering the other way fills this brief with exactly the rows
	// nobody chose a priority for.
	sort.Slice(openTodos, func(i, j int) bool {
		if openTodos[i].Priority != openTodos[j].Priority {
			return openTodos[i].Priority > openTodos[j].Priority
		}
		return openTodos[i].UpdatedAt.After(openTodos[j].UpdatedAt)
	})
	b.TodoTotal = len(openTodos)
	if len(openTodos) > maxTodos {
		openTodos = openTodos[:maxTodos]
		b.Truncated = true
	}
	for _, t := range openTodos {
		b.OpenTodos = append(b.OpenTodos, TodoLine{
			ID: t.ID, Title: t.Title, Priority: t.Priority, Status: t.Status,
		})
	}
	return b
}

// Text renders the brief as compact human-readable lines. This is what a
// Orchestrator pass would receive as context.
func (b Brief) Text() string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "Orchestrator brief @ %s\n", b.GeneratedAt.Format(time.RFC3339))
	fmt.Fprintf(&sb, "active sessions: %d\n", b.ActiveCount)

	fmt.Fprintf(&sb, "newly finished (%d):\n", len(b.NewlyFinished))
	if len(b.NewlyFinished) == 0 {
		sb.WriteString("  (none this sweep)\n")
	}
	for _, c := range b.NewlyFinished {
		name := c.DisplayName
		if name == "" {
			name = c.SessionID
		}
		fmt.Fprintf(&sb, "  - %s [%s] %s->%s\n", name, c.Harness, c.FromState, c.ToState)
	}

	fmt.Fprintf(&sb, "open todos (showing %d of %d):\n", len(b.OpenTodos), b.TodoTotal)
	for _, t := range b.OpenTodos {
		fmt.Fprintf(&sb, "  - P%d %s\n", t.Priority, t.Title)
	}
	if b.Truncated {
		sb.WriteString("(brief truncated to stay bounded)\n")
	}
	return sb.String()
}

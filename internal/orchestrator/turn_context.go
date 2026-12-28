package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/config"
	"github.com/kayushkin/llm-bridge-server/internal/orchestrator/agentsummary"
	"github.com/kayushkin/llm-bridge-server/internal/orchestrator/bridgeclient"
	"github.com/kayushkin/llm-bridge-server/internal/orchestrator/changes"
	"github.com/kayushkin/llm-bridge-server/internal/orchestrator/orchestratorstore"
	"github.com/kayushkin/llm-bridge-server/internal/orchestrator/todos"
)

// liveContextParts are the parts the home session is told about, in the
// order it reads them. The module also holds convo_current and
// convo_summary from the one-shot runs, and sweeps, the part that showed the
// sweep sessions' reports until 2026-12-07; nothing records those any more.
var liveContextParts = []string{"agents", "tasks", "leftovers", "machines"}

// turnSessionsPerCategory is how many sessions of each kind the agents part
// is assembled from. RenderForTurn holds the part to its budget and counts
// what it leaves out, so the cap only bounds the reads.
const turnSessionsPerCategory = 100

// inlineBytes is how much a home session turn is handed.
func (s *Service) inlineBytes() int {
	return s.settings.Integer(config.SettingOrchestratorHomeSessionInlineBytes)
}

// partBudgets is each part's share of what a turn takes; the rest is the
// heading, the input health lines and each part's own heading line.
func (s *Service) partBudgets() (agents, tasks, leftovers, machines int) {
	inline := s.inlineBytes()
	return inline * 46 / 100, inline * 13 / 100, inline * 12 / 100, inline * 14 / 100
}

// contextParts computes the current value of each live context part,
// records it, and returns it; a part that could not be read carries its
// error, which the home session is shown. Each read's outcome goes on the
// input health board. ranOrchestrator is true for a home session turn.
//
// The parts are computed only when a home session turn, a sweep or a person
// asks. Until 2026-09-16 a 120 s timer read the whole session table each
// time, about 46 GB of JSON a day for a history nobody read between turns. A
// version is recorded only when a part's content changed, so a quiet turn
// adds nothing.
func (s *Service) contextParts(ctx context.Context, note string, ranOrchestrator bool) []changes.Part {
	agents := changes.Part{Name: "agents", Title: "Agent info (sessions, one line each)"}
	tasks := changes.Part{Name: "tasks", Title: "Task info (open todos: counts and the top ten)"}
	leftovers := changes.Part{Name: "leftovers", Title: "Leftovers (what finished sessions left unlanded)"}
	machines := changes.Part{Name: "machines", Title: "Machines and subscriptions (how loaded each machine is, by which sessions, and how much of each subscription is used)"}
	agentsBudget, tasksBudget, leftoversBudget, machinesBudget := s.partBudgets()
	readAt := time.Now()

	// The reads do not depend on each other, and this runs before every home
	// session turn, so they run at once.
	var (
		wait        sync.WaitGroup
		sessions    []bridgeclient.Session
		sessionsErr error
		peers       agentsummary.Peers
		openTodos   []todos.Todo
		todosErr    error
	)
	wait.Add(4)
	go func() {
		defer wait.Done()
		sessions, sessionsErr = s.bridge.SessionsChangedSince(ctx, agentsummary.Options{}.WindowStart(time.Now()))
	}()
	go func() { defer wait.Done(); peers = agentsummary.ReadPeers(ctx, s.bridge) }()
	go func() { defer wait.Done(); openTodos, todosErr = s.todos.Todos(ctx) }()
	go func() {
		defer wait.Done()
		machines.Content, machines.Err = s.machinesPart(ctx, machinesBudget, readAt)
	}()
	wait.Wait()
	s.recordInput(ctx, inputSessions, sessionsErr, "", readAt)
	s.recordInput(ctx, inputPeers, peers.Err, "", readAt)
	s.recordInput(ctx, inputTodos, todosErr, "", readAt)

	agents.Content, agents.Err = s.agentsPart(ctx, sessions, sessionsErr, peers, agentsBudget, readAt)
	if todosErr == nil {
		tasks.Content = renderTodosForTurn(openTodos, tasksBudget, time.Now())
	} else {
		tasks.Err = todosErr
	}
	open, openErr := s.store.Leftovers(ctx, orchestratorstore.LeftoverOpen)
	dismissed, dismissedErr := s.store.Leftovers(ctx, orchestratorstore.LeftoverDismissed)
	if err := errors.Join(openErr, dismissedErr); err != nil {
		leftovers.Err = err
	} else {
		leftovers.Content = renderLeftovers(open, len(dismissed), leftoversBudget, s.callForTheHomeSession("/leftovers"))
	}

	parts := []changes.Part{agents, tasks, leftovers, machines}
	for _, part := range parts {
		if part.Err != nil {
			log.Printf("[orchestrator] context part %s: %v", part.Name, part.Err)
			continue
		}
		if _, _, err := s.store.RecordContextPart(ctx, part.Name, part.Title, part.Content, estimatedTokens(part.Content), ranOrchestrator, note, time.Now()); err != nil {
			log.Printf("[orchestrator] ERROR recording context part %s: %v", part.Name, err)
		}
	}
	return parts
}

// agentsPart is the agents part from the sessions read: every session but
// the orchestrator's own, here and on each connected server.
func (s *Service) agentsPart(ctx context.Context, sessions []bridgeclient.Session, sessionsErr error, peers agentsummary.Peers, budget int, readAt time.Time) (string, error) {
	if sessionsErr != nil {
		return "", sessionsErr
	}
	isOwn, err := s.ownSessions(ctx)
	if err != nil {
		return "", err
	}
	remarks, err := s.openRemarksBySession(ctx)
	if err != nil {
		return "", err
	}
	// The home session and the old sweep sessions are left out: the home
	// session's own state changes every turn.
	others := sessions[:0:0]
	for _, session := range sessions {
		if !isOwn(session.SessionID) {
			others = append(others, session)
		}
	}
	summary := agentsummary.Assemble(ctx, others, peers, s.cards, s.bridge, remarks, time.Now(), agentsummary.Options{PerCategory: turnSessionsPerCategory})
	s.recordInput(ctx, inputChatBriefs, errorFromText(summary.BriefsError), "", readAt)
	s.recordInput(ctx, inputKanbanCards, errorFromText(summary.CardsError), "", readAt)
	return summary.RenderForTurn(budget, s.callForTheHomeSession("/agent-summary?format=text&per_category=100")), nil
}

// errorFromText turns an error kept as text back into an error; nil for none.
func errorFromText(text string) error {
	if text == "" {
		return nil
	}
	return errors.New(text)
}

// currentContextParts is the newest version of each live part.
func (s *Service) currentContextParts(ctx context.Context) ([]orchestratorstore.ContextPartState, error) {
	current, err := s.store.CurrentContextParts(ctx)
	if err != nil {
		return nil, err
	}
	byPart := map[string]orchestratorstore.ContextPartState{}
	for _, part := range current {
		byPart[part.Part] = part
	}
	live := []orchestratorstore.ContextPartState{}
	for _, name := range liveContextParts {
		if part, ok := byPart[name]; ok {
			live = append(live, part)
		}
	}
	return live, nil
}

func estimatedTokens(text string) int { return (len(text) + 3) / 4 }

// Todos the tasks part names one by one.
const (
	todosDueSoonShown = 5
	todosShown        = 10
	todosDueSoonHours = 48
)

// renderTodosForTurn is the tasks part: how many todos are open, by priority,
// how many are overdue or due soon, and ten by name with their ids — those
// due soonest first, then the highest priority — held to budget bytes. Until
// 2026-12-07 the part listed every open todo, about 66k tokens for 1,049 of
// them, which no turn could take.
func renderTodosForTurn(openTodos []todos.Todo, budget int, now time.Time) string {
	byPriority := map[int]int{}
	var dueSoon []todos.Todo
	overdue := 0
	for _, todo := range openTodos {
		byPriority[todo.Priority]++
		due, ok := todoDue(todo)
		if !ok {
			continue
		}
		if due.Before(now) {
			overdue++
		}
		if due.Before(now.Add(todosDueSoonHours * time.Hour)) {
			dueSoon = append(dueSoon, todo)
		}
	}
	var priorities []int
	for priority := range byPriority {
		priorities = append(priorities, priority)
	}
	sort.Sort(sort.Reverse(sort.IntSlice(priorities)))
	counts := make([]string, 0, len(priorities))
	for _, priority := range priorities {
		counts = append(counts, fmt.Sprintf("P%d %d", priority, byPriority[priority]))
	}
	var b strings.Builder
	fmt.Fprintf(&b, "## TODOS: %d open (%s); %d overdue, %d due within %d h. A bigger number is more important.\n", len(openTodos), strings.Join(counts, ", "), overdue, len(dueSoon), todosDueSoonHours)

	sort.SliceStable(dueSoon, func(i, j int) bool {
		first, _ := todoDue(dueSoon[i])
		second, _ := todoDue(dueSoon[j])
		return first.Before(second)
	})
	ranked := append([]todos.Todo{}, openTodos...)
	sort.SliceStable(ranked, func(i, j int) bool { return ranked[i].Priority > ranked[j].Priority })
	shown := map[string]bool{}
	var lines []string
	for _, todo := range dueSoon {
		if len(lines) == todosDueSoonShown {
			break
		}
		shown[todo.ID] = true
		lines = append(lines, todoLine(todo))
	}
	for _, todo := range ranked {
		if len(lines) == todosShown {
			break
		}
		if !shown[todo.ID] {
			shown[todo.ID] = true
			lines = append(lines, todoLine(todo))
		}
	}
	for i, line := range lines {
		if b.Len()+len(line) > budget-100 {
			fmt.Fprintf(&b, "+%d more of the ten not shown, to keep this part short.\n", len(lines)-i)
			break
		}
		b.WriteString(line)
	}
	return b.String()
}

func todoLine(todo todos.Todo) string {
	var b strings.Builder
	title := strings.TrimSpace(strings.ReplaceAll(todo.Title, "\n", " "))
	if len(title) > 110 {
		title = title[:109] + "…"
	}
	fmt.Fprintf(&b, "- P%d %s", todo.Priority, title)
	if todo.DueAt != "" {
		fmt.Fprintf(&b, " due:%s", todo.DueAt[:min(10, len(todo.DueAt))])
	}
	fmt.Fprintf(&b, " [todo:%s]\n", todo.ID)
	return b.String()
}

// todoDue is when the todo is due, and false for none or one that does not
// parse (the issues store writes RFC 3339; a date alone is read as that day,
// UTC).
func todoDue(todo todos.Todo) (time.Time, bool) {
	if todo.DueAt == "" {
		return time.Time{}, false
	}
	if due, err := time.Parse(time.RFC3339, todo.DueAt); err == nil {
		return due, true
	}
	if due, err := time.Parse("2006-01-02", todo.DueAt); err == nil {
		return due, true
	}
	return time.Time{}, false
}

// textForTurn is what a turn reads: any warnings, which inputs are failing
// or stale with the last sweep's receipt, then the changes, held to the
// inline bytes. The parts are held to shares of it and a part whose changes
// run longer than it is sent whole, so the cut is a guard that says what it
// cut and where the rest is. A turn is never pointed at a file: from
// 2026-12-04 to 12-07 the home session got four such files and read none.
func (s *Service) textForTurn(ctx context.Context, warnings []string, delivery changes.Changes) string {
	var b strings.Builder
	for _, warning := range warnings {
		b.WriteString(warning + "\n")
	}
	report, err := s.inputReport(ctx)
	if err != nil {
		fmt.Fprintf(&b, "## INPUTS: WARNING, the input health board could not be read, so nothing here says which inputs failed: %v\n", err)
	} else {
		b.WriteString(report.Text(inputSweep))
	}
	b.WriteString("\n")
	b.WriteString(delivery.Text())
	return capTurnText(b.String(), s.inlineBytes(), s.callForTheHomeSession("/context")+" | jq -r '.[].latest.content'")
}

// capTurnText cuts text at the last line that fits in limit, with a closing
// line that says so and names the call that reads the whole parts.
func capTurnText(text string, limit int, wholePartsCall string) string {
	if len(text) <= limit {
		return text
	}
	note := fmt.Sprintf("WARNING: the changes ran past the %d bytes a turn takes and were cut here. The whole parts: %s\n", limit, wholePartsCall)
	keep := max(limit-len(note), 0)
	cut := text[:keep]
	if newline := strings.LastIndex(cut, "\n"); newline >= 0 {
		cut = cut[:newline+1]
	}
	return cut + note
}

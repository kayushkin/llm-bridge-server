// Package orchestrator is the orchestrator: one premium agent that knows the
// state of every session, todo and task on this server, dispatches workers,
// and interrupts sparingly. Until 2026-12 it was a service of its own,
// orchestratord; it runs here now, switched by orchestrator.enabled.
//
// The orchestrator does not call a model itself. It lives in one long-lived
// session, its home session (homesession), which it creates once and reuses.
// It keeps four context parts (agents, tasks, leftovers, machines) and hands
// the home session what changed in them at the start of every turn through a
// hook that calls POST /orchestrator/home-session/changes.
// Its sweep (the orchestrator_sweep background work task, every two hours)
// works out in code what each finished chat left behind in git, keeps one
// leftover per problem, and sends the home session a message only when a
// leftover is new. Its machine watch (orchestrator_machine_watch, every five
// minutes) sends one only when the sessions on a machine keep it busy while
// another machine is not, and the home session decides whether to move one.
//
// It reads every other part of the server through the server's own routes,
// in process, as the internal service, and keeps its records in the
// orchestrator module (orchestratorstore). README.md is the contract.
package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/config"
	"github.com/kayushkin/llm-bridge-server/internal/harnesscatalog"
	"github.com/kayushkin/llm-bridge-server/internal/orchestrator/aftermath"
	"github.com/kayushkin/llm-bridge-server/internal/orchestrator/agentsummary"
	"github.com/kayushkin/llm-bridge-server/internal/orchestrator/bridgeclient"
	"github.com/kayushkin/llm-bridge-server/internal/orchestrator/brief"
	"github.com/kayushkin/llm-bridge-server/internal/orchestrator/changes"
	"github.com/kayushkin/llm-bridge-server/internal/orchestrator/homesession"
	"github.com/kayushkin/llm-bridge-server/internal/orchestrator/inputhealth"
	"github.com/kayushkin/llm-bridge-server/internal/orchestrator/issuecards"
	"github.com/kayushkin/llm-bridge-server/internal/orchestrator/orchestratorstore"
	"github.com/kayushkin/llm-bridge-server/internal/orchestrator/persona"
	"github.com/kayushkin/llm-bridge-server/internal/orchestrator/todos"
	"github.com/kayushkin/llm-bridge/servicesettings"
)

// Dependencies is what the orchestrator reads from the server it runs in.
type Dependencies struct {
	// Settings is the server's settings registry; every orchestrator setting
	// is read from it at the time of use.
	Settings *servicesettings.Registry
	// Store keeps the orchestrator's records.
	Store *orchestratorstore.Store
	// HTTPClientToThisServer carries a call to any route of this server to
	// its handler in this process, as the internal service.
	HTTPClientToThisServer func(timeout time.Duration) (string, *http.Client)
	// BridgeURLForSessions is this server's address as a session on it
	// reaches it, which the persona and the hook name.
	BridgeURLForSessions string
}

// callTimeout bounds each call the orchestrator makes to the server's own
// routes; reading a connected server's sessions through its connection is the
// slowest of them.
const callTimeout = 2 * time.Minute

// Service is the orchestrator.
type Service struct {
	settings  *servicesettings.Registry
	store     *orchestratorstore.Store
	bridge    *bridgeclient.Client
	todos     *todos.Client
	cards     *issuecards.Client
	aftermath *aftermath.Client
	home      *homesession.Manager
	delivered *changes.Cursor
	health    *inputhealth.Board
	// bridgeURLForSessions is this server's address as the home session
	// reaches it, with no trailing slash.
	bridgeURLForSessions string
}

// The inputs the orchestrator reads, as the input health board names them.
const (
	inputSweep        = "sweep"
	inputSessions     = "bridge sessions"
	inputPeers        = "peer connections"
	inputChatBriefs   = "chat briefs"
	inputKanbanCards  = "kanban cards"
	inputTodos        = "todos"
	inputGitLeftovers = "git leftovers"
	inputMachineLoad  = "machine load"
	inputUsageLimits  = "usage limits"
	inputHomeSession  = "home session"
)

var inputs = []string{inputSweep, inputSessions, inputPeers, inputChatBriefs, inputKanbanCards, inputTodos, inputGitLeftovers, inputMachineLoad, inputUsageLimits, inputHomeSession}

// New makes the orchestrator. It reads nothing and starts nothing: the
// server calls Start once it is listening.
func New(dependencies Dependencies) *Service {
	baseURL, client := dependencies.HTTPClientToThisServer(callTimeout)
	bridge := bridgeclient.New(baseURL, client)
	service := &Service{
		settings:             dependencies.Settings,
		store:                dependencies.Store,
		bridge:               bridge,
		todos:                todos.New(baseURL+"/issues/items", client),
		cards:                issuecards.New(baseURL+"/issues", client),
		aftermath:            aftermath.New(baseURL+"/git-activity", baseURL+"/repos", client),
		delivered:            changes.NewCursor(dependencies.Store),
		health:               inputhealth.NewBoard(dependencies.Store, inputs, time.Now()),
		bridgeURLForSessions: strings.TrimRight(dependencies.BridgeURLForSessions, "/"),
	}
	service.home = homesession.New(bridge, dependencies.Store, service.homeSessionOptions)
	return service
}

// Enabled says whether orchestrator.enabled is on.
func (s *Service) Enabled() bool { return s.settings.Boolean(config.SettingOrchestratorEnabled) }

// homeSessionOptions reads how the home session is made from the settings,
// with the model its role names now. A setting the session needs that is
// empty is an error naming it.
func (s *Service) homeSessionOptions(ctx context.Context) (homesession.Options, error) {
	principalID := strings.TrimSpace(s.settings.String(config.SettingOrchestratorHomeSessionPrincipalID))
	if principalID == "" {
		return homesession.Options{}, fmt.Errorf("%s is empty, so the orchestrator has no principal to run its home session as", config.SettingOrchestratorHomeSessionPrincipalID)
	}
	role := s.settings.ModelRole(config.SettingOrchestratorHomeSessionModelRole)
	if role == "" {
		return homesession.Options{}, fmt.Errorf("%s is empty, so the orchestrator has no model for its home session", config.SettingOrchestratorHomeSessionModelRole)
	}
	model, err := s.bridge.ModelOfRole(ctx, role)
	if err != nil {
		return homesession.Options{}, fmt.Errorf("the model of the %q role (%s): %w", role, config.SettingOrchestratorHomeSessionModelRole, err)
	}
	instanceID := s.settings.StringMap(config.SettingOneShotInstanceByProvider)[model.Provider]
	if instanceID == "" {
		return homesession.Options{}, fmt.Errorf("%s names no instance for model %s (provider %q)", config.SettingOneShotInstanceByProvider, model.ID, model.Provider)
	}
	instance, err := s.bridge.LocalHomeInstance(ctx, instanceID)
	if err != nil {
		return homesession.Options{}, err
	}
	if !slices.Contains(harnesscatalog.HarnessSupportedProviders[instance.HarnessType], model.Provider) {
		return homesession.Options{}, fmt.Errorf("home session instance %s (%s) does not list provider %q", instance.ID, instance.HarnessType, model.Provider)
	}
	return homesession.Options{
		Persona: persona.Addresses{
			BridgeURL:              s.bridgeURLForSessions,
			HomeSessionPrincipalID: principalID,
			HomeSessionDirectory:   s.settings.String(config.SettingOrchestratorHomeSessionDirectory),
			ChangelogPath:          s.settings.String(config.SettingOrchestratorChangelogPath),
		},
		InstanceID:  instance.ID,
		Harness:     instance.HarnessType,
		Model:       model.ID,
		Effort:      s.settings.String(config.SettingOrchestratorHomeSessionEffort),
		PersonaName: s.settings.String(config.SettingOrchestratorPersonaName),
	}, nil
}

// Start finds or creates the home session and records one reading of the
// context parts, in the background, when the orchestrator is on, so a
// restart does not wait for the first turn to find out the session is gone.
// A failure is logged; the next call that needs the session asks again.
func (s *Service) Start() {
	if !s.Enabled() {
		log.Printf("[orchestrator] %s is off: /orchestrator/ answers 503 and the sweep does nothing", config.SettingOrchestratorEnabled)
		return
	}
	go func() {
		ctx := context.Background()
		session, err := s.home.Ensure(ctx)
		if err != nil {
			log.Printf("[orchestrator] ERROR home session not ready at start: %v", err)
			return
		}
		ceiling, err := s.store.HomeSessionCeilingUSD(ctx)
		if err != nil {
			log.Printf("[orchestrator] ERROR home session %s: read its ceiling: %v", session.SessionID, err)
			return
		}
		log.Printf("[orchestrator] home session %s ready (spend $%.4f, ceiling $%.4f, 0 is none)", session.SessionID, session.SpendUSD, ceiling)
		s.contextParts(ctx, "startup", false)
	}()
}

// ErrOff is a call to the orchestrator while orchestrator.enabled is off.
var ErrOff = fmt.Errorf("%s is off", config.SettingOrchestratorEnabled)

// errAutonomousModeOff is an autonomous message while autonomous mode is off.
var errAutonomousModeOff = errors.New(`autonomous mode is off; only trigger "user" may message the home session`)

// errWeekLimitReached is a message after the week's spend reached its limit.
var errWeekLimitReached = errors.New("weekly spend limit reached")

// errHomeSessionUnavailable wraps a home session that could not be found,
// created, read or sent to.
var errHomeSessionUnavailable = errors.New("the home session could not be reached")

// triggerUser is the trigger of a message a person sent. Every other trigger
// ("cron") is autonomous.
const triggerUser = "user"

// SendToHomeSession sends message into the home session as a person's own,
// held to the weekly limit, and answers the session's id. The server hands
// an approved request or patch from a connected server to it this way.
func (s *Service) SendToHomeSession(ctx context.Context, message string) (string, error) {
	if !s.Enabled() {
		return "", ErrOff
	}
	sessionID, _, err := s.sendHeldToTheLimits(ctx, message, triggerUser)
	return sessionID, err
}

// HomeSessionID is the home session's id, "" while the orchestrator is off or
// has none yet. It makes no session.
func (s *Service) HomeSessionID(ctx context.Context) (string, error) {
	if !s.Enabled() {
		return "", nil
	}
	home, _, err := s.store.HomeSession(ctx)
	return home.SessionID, err
}

// sendHeldToTheLimits sends message into the home session. Autonomous mode
// gates every trigger but "user", and the weekly limit, read fresh from the
// session, gates them all.
func (s *Service) sendHeldToTheLimits(ctx context.Context, message, trigger string) (sessionID, messageID string, err error) {
	settings, err := s.store.Settings(ctx)
	if err != nil {
		return "", "", err
	}
	if trigger != triggerUser && !settings.Enabled {
		return "", "", errAutonomousModeOff
	}
	// A fresh reading of the session's spend before the gate.
	if _, err := s.home.Ensure(ctx); err != nil {
		return "", "", fmt.Errorf("%w: %w", errHomeSessionUnavailable, err)
	}
	week, err := s.store.Week(ctx)
	if err != nil {
		return "", "", fmt.Errorf("read the week's spend: %w", err)
	}
	if settings.WeekLimitUSD > 0 && week.SpentUSD >= settings.WeekLimitUSD {
		return "", "", fmt.Errorf("%w: spent $%.2f of $%.2f", errWeekLimitReached, week.SpentUSD, settings.WeekLimitUSD)
	}
	sessionID, messageID, err = s.home.Send(ctx, message)
	if err != nil {
		return sessionID, "", fmt.Errorf("%w: %w", errHomeSessionUnavailable, err)
	}
	return sessionID, messageID, nil
}

// recordInput notes one read of an input on the health board. A board that
// cannot be written is logged: the read itself happened either way.
func (s *Service) recordInput(ctx context.Context, input string, err error, result string, at time.Time) {
	if recordErr := s.health.Record(ctx, input, err, result, at); recordErr != nil {
		log.Printf("[orchestrator] ERROR input health: %v", recordErr)
	}
}

// inputReport is the input board as of now.
func (s *Service) inputReport(ctx context.Context) (inputhealth.Report, error) {
	return s.health.Report(ctx, time.Now(), s.settings.Duration(config.SettingOrchestratorInputStaleAfter))
}

// ownSessions answers whether a session is the home session or a sweep
// session from before the sweep moved into code: the orchestrator's own
// sessions, which its view of the server leaves out.
func (s *Service) ownSessions(ctx context.Context) (func(sessionID string) bool, error) {
	home, onRecord, err := s.store.HomeSession(ctx)
	if err != nil {
		return nil, err
	}
	sweeps, err := s.store.SweepSessionsBeforeCode(ctx)
	if err != nil {
		return nil, err
	}
	own := map[string]bool{}
	if onRecord {
		own[home.SessionID] = true
	}
	for _, sweep := range sweeps {
		own[sweep.SessionID] = true
	}
	return func(sessionID string) bool { return own[sessionID] }, nil
}

// sweepRead is what one read of the sessions found: the brief, with the
// chats that finished since the last committed sweep, and the snapshot that
// commitSweep records as the next sweep's starting point.
type sweepRead struct {
	brief     brief.Brief
	snapshot  map[string]string
	startedAt time.Time
}

// readSweep gathers the sessions changed since the last committed sweep and
// the todos, and works out which chats finished, without moving the cursor.
func (s *Service) readSweep(ctx context.Context) (sweepRead, error) {
	// Taken before the session read, so a session created during the read is
	// after this sweep's time and still counts as new at the next one.
	startedAt := time.Now()
	sweptAt, err := s.store.SweptAt(ctx)
	if err != nil {
		return sweepRead{}, err
	}
	lastStates, err := s.store.SessionStates(ctx)
	if err != nil {
		return sweepRead{}, err
	}
	isOwn, err := s.ownSessions(ctx)
	if err != nil {
		return sweepRead{}, err
	}
	// Every session that changed since the last sweep, and every unfinished
	// one: a completion is a session whose state moved to finished since
	// then, and the cursor needs no session that did not move.
	sessions, err := s.bridge.SessionsChangedSince(ctx, sweptAt)
	s.recordInput(ctx, inputSessions, err, "", startedAt)
	if err != nil {
		return sweepRead{}, err
	}
	openTodos, err := s.todos.Todos(ctx)
	s.recordInput(ctx, inputTodos, err, "", startedAt)
	if err != nil {
		// The brief still says what finished without them; the board says
		// they could not be read.
		openTodos = nil
	}
	// Only a chat finishing counts, and not the home session, which is a
	// chat too and finishes a turn every time it answers. Autoworkers finish
	// in every two-hour window (measured 2026-09-28: 12 of 12 windows,
	// against 2 of 12 for chats); the orchestrator still sees every session
	// in its agents part.
	wakesOrchestrator := func(session bridgeclient.Session) bool {
		return !isOwn(session.SessionID) && agentsummary.Categorize(session) == agentsummary.CatChat
	}
	lastState := func(sessionID string) (string, bool) {
		state, ok := lastStates[sessionID]
		return state, ok
	}
	finished, err := brief.DetectCompletions(sessions, wakesOrchestrator, lastState, sweptAt)
	if err != nil {
		return sweepRead{}, err
	}
	snapshot := make(map[string]string, len(sessions))
	for _, session := range sessions {
		snapshot[session.SessionID] = session.State
	}
	return sweepRead{brief: brief.Assemble(sessions, finished, openTodos, time.Now()), snapshot: snapshot, startedAt: startedAt}, nil
}

// commitSweep moves the cursor to what read saw, so each finished chat is
// swept once.
func (s *Service) commitSweep(ctx context.Context, read sweepRead) error {
	return s.store.RecordSweep(ctx, read.snapshot, read.startedAt)
}

// openRemarksBySession is every open remark, by session, for the agents
// part.
func (s *Service) openRemarksBySession(ctx context.Context) (map[string][]agentsummary.Remark, error) {
	remarks, err := s.store.Remarks(ctx, nil, false)
	if err != nil {
		return nil, err
	}
	bySession := map[string][]agentsummary.Remark{}
	for _, remark := range remarks {
		bySession[remark.SessionID] = append(bySession[remark.SessionID], agentsummary.Remark{ID: remark.ID, Text: remark.Text})
	}
	return bySession, nil
}

// callForTheHomeSession is a curl command the home session runs against one
// of the orchestrator's own routes, with the session's own token.
func (s *Service) callForTheHomeSession(path string) string {
	return fmt.Sprintf(`curl -s %s"%s/orchestrator%s"`, persona.SessionPrincipalAuthorization, s.bridgeURLForSessions, path)
}

// unique is ids without repeats, sorted.
func unique(ids []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

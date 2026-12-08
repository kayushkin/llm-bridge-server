package goalruns

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/access/requestcaller"
	"github.com/kayushkin/llm-bridge-server/internal/config"
	"github.com/kayushkin/llm-bridge-server/internal/httpjson"
	"github.com/kayushkin/llm-bridge-server/internal/httproutes"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/projects"
	"github.com/kayushkin/llm-bridge/msg"
)

// Mount registers the goal run routes.
func (s *Service) Mount(mux httproutes.Mux) {
	mux.HandleFunc("POST /sessions/{id}/goal-runs", s.HandleStartGoalRun)
	mux.HandleFunc("GET /sessions/{id}/goal-runs", s.HandleListSessionGoalRuns)
	mux.HandleFunc("PATCH /sessions/{id}/goal-runs/{goal_run_id}", s.HandleUpdateGoalRun)
	mux.HandleFunc("POST /sessions/{id}/goal-runs/{goal_run_id}/pause", s.HandlePauseGoalRun)
	mux.HandleFunc("POST /sessions/{id}/goal-runs/{goal_run_id}/resume", s.HandleResumeGoalRun)
	mux.HandleFunc("POST /sessions/{id}/goal-runs/{goal_run_id}/stop", s.HandleStopGoalRun)
	mux.HandleFunc("POST /sessions/{id}/goal-runs/{goal_run_id}/mark-undone", s.HandleMarkGoalRunUndone)
	mux.HandleFunc("GET /goal-runs", s.HandleListGoalRuns)
	mux.HandleFunc("GET /goal-runs/{goal_run_id}", s.HandleGetGoalRun)
}

// objectiveMaximumCharacters bounds an objective: it goes into every message
// that sends the agent back.
const objectiveMaximumCharacters = 8000

// refusal is a request the routes turn down, with its status and code.
type refusal struct {
	status  int
	code    string
	message string
}

func (r *refusal) Error() string { return r.message }

func refuse(status int, code, format string, arguments ...any) *refusal {
	return &refusal{status: status, code: code, message: fmt.Sprintf(format, arguments...)}
}

// writeError answers err: a refusal as itself, anything else as a 500.
func writeError(w http.ResponseWriter, err error) {
	var refused *refusal
	if errors.As(err, &refused) {
		httpjson.WriteJSONError(w, refused.status, refused.code, refused.message)
		return
	}
	log.Printf("[goal-runs] ERROR %v", err)
	httpjson.WriteJSONError(w, http.StatusInternalServerError, "goal_run_failed", err.Error())
}

func decodeBody(r *http.Request, target any) error {
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return refuse(http.StatusBadRequest, "invalid_body", "the body is not the expected JSON: %v", err)
	}
	return nil
}

// HandleStartGoalRun serves POST /sessions/{id}/goal-runs.
func (s *Service) HandleStartGoalRun(w http.ResponseWriter, r *http.Request) {
	var request msg.StartGoalRunRequest
	if err := decodeBody(r, &request); err != nil {
		writeError(w, err)
		return
	}
	startedBy, _ := requestcaller.PrincipalIdentityOfRequest(r)
	view, err := s.start(r.PathValue("id"), request, startedBy)
	if err != nil {
		writeError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	if err := json.NewEncoder(w).Encode(view); err != nil {
		log.Printf("[goal-runs] %s: ERROR write the started run: %v", view.Run.ID, err)
	}
}

func (s *Service) start(sessionID string, request msg.StartGoalRunRequest, startedBy string) (msg.GoalRunView, error) {
	if s.Settings.ModelRole(config.SettingGoalRunCheckerModelRole) == "" {
		return msg.GoalRunView{}, refuse(http.StatusConflict, "goal_runs_off", "%s is empty, so nothing would check the run", config.SettingGoalRunCheckerModelRole)
	}
	run, rules, err := runFromRequest(sessionID, request, startedBy)
	if err != nil {
		return msg.GoalRunView{}, err
	}
	unlock := s.lockSession(sessionID)
	defer unlock()
	if err := s.checkSessionTakesRuns(sessionID); err != nil {
		return msg.GoalRunView{}, err
	}
	goal, err := s.openProjectGoal(request.ProjectGoalID)
	if err != nil {
		return msg.GoalRunView{}, err
	}
	totalUSD, _, err := s.Store.SessionSpend(sessionID)
	if err != nil {
		return msg.GoalRunView{}, fmt.Errorf("read the session's spend: %w", err)
	}
	run.SpendAtStartUSD = totalUSD
	created, err := s.Store.CreateGoalRun(run)
	if errors.Is(err, store.ErrGoalRunAlreadyOpen) {
		return msg.GoalRunView{}, refuse(http.StatusConflict, "goal_run_already_open", "session %s already has a goal run that has not ended; stop it or wait for it to finish", sessionID)
	}
	if err != nil {
		return msg.GoalRunView{}, err
	}
	if err := s.linkSessionToProjectGoal(created); err != nil {
		return msg.GoalRunView{}, s.abandon(created, "linking the session to "+created.ProjectGoalID+" failed", err)
	}
	if err := s.send(created, firstMessage(created, rules, goal), "goal-run:"+created.ID+":start"); err != nil {
		return msg.GoalRunView{}, s.abandon(created, "sending the objective to the session failed", err)
	}
	return s.viewOf(created)
}

// runFromRequest checks a start request and builds the run it asks for, with
// the level's continuation limit when the request names none.
func runFromRequest(sessionID string, request msg.StartGoalRunRequest, startedBy string) (msg.GoalRun, persistenceRules, error) {
	objective := strings.TrimSpace(request.Objective)
	if objective == "" || len([]rune(objective)) > objectiveMaximumCharacters {
		return msg.GoalRun{}, persistenceRules{}, refuse(http.StatusBadRequest, "invalid_objective", "objective must be 1 to %d characters", objectiveMaximumCharacters)
	}
	rules, err := rulesOf(request.Persistence)
	if err != nil {
		return msg.GoalRun{}, persistenceRules{}, refuse(http.StatusBadRequest, "invalid_persistence", "%v", err)
	}
	if err := checkLimits(request.MaximumCostUSD, request.MaximumContinuations, request.MaximumDurationMinutes); err != nil {
		return msg.GoalRun{}, persistenceRules{}, err
	}
	continuations := request.MaximumContinuations
	if continuations == 0 {
		continuations = rules.continuations
	}
	return msg.GoalRun{
		SessionID: sessionID, ProjectGoalID: request.ProjectGoalID, Objective: objective, Persistence: request.Persistence,
		MaximumCostUSD: request.MaximumCostUSD, MaximumContinuations: continuations, MaximumDurationMinutes: request.MaximumDurationMinutes,
		State: msg.GoalRunActive, StartedBy: startedBy,
	}, rules, nil
}

// checkLimits refuses a spending limit that is not positive, and a
// continuation or time limit below zero (zero means the level's own limit for
// continuations, and no limit for time).
func checkLimits(maximumCostUSD float64, maximumContinuations, maximumDurationMinutes int) error {
	if maximumCostUSD <= 0 {
		return refuse(http.StatusBadRequest, "invalid_maximum_cost", "maximum_cost_usd must be more than 0: every goal run has a spending limit")
	}
	if maximumContinuations < 0 || maximumDurationMinutes < 0 {
		return refuse(http.StatusBadRequest, "invalid_limit", "maximum_continuations and maximum_duration_minutes must not be negative")
	}
	return nil
}

// checkSessionTakesRuns refuses a session that does not exist or that its
// parent harness drives, which this server cannot send into.
func (s *Service) checkSessionTakesRuns(sessionID string) error {
	session, err := s.Store.GetSession(sessionID)
	if errors.Is(err, sql.ErrNoRows) {
		return refuse(http.StatusNotFound, "unknown_session", "session %s does not exist", sessionID)
	}
	if err != nil {
		return fmt.Errorf("read session %s: %w", sessionID, err)
	}
	if session.ControlledBy == msg.ControlledByHarness {
		return refuse(http.StatusConflict, "target_not_bridge_controlled", "session %s is a harness subagent; its parent drives it", sessionID)
	}
	return nil
}

// openProjectGoal reads the project goal a new run would serve, which must be
// open. An empty id serves none.
func (s *Service) openProjectGoal(projectGoalID string) (projectGoalContext, error) {
	if projectGoalID == "" {
		return projectGoalContext{}, nil
	}
	goals := s.ProjectGoals()
	if goals == nil {
		return projectGoalContext{}, refuse(http.StatusServiceUnavailable, "project_store_off", "the projects module is not open, so no run can serve a project goal")
	}
	goal, err := goals.Goal(projectGoalID)
	if errors.Is(err, projects.ErrNotFound) {
		return projectGoalContext{}, refuse(http.StatusBadRequest, "unknown_project_goal", "project-store has no goal %s", projectGoalID)
	}
	if err != nil {
		return projectGoalContext{}, fmt.Errorf("read %s: %w", projectGoalID, err)
	}
	if goal.State != projects.GoalOpen {
		return projectGoalContext{}, refuse(http.StatusConflict, "project_goal_not_open", "%s is %s; only an open goal can be served", projectGoalID, goal.State)
	}
	return projectGoalContext{id: goal.ID, statement: goal.Statement, doneWhen: goal.DoneWhen}, nil
}

// linkSessionToProjectGoal records on the goal that the session works toward
// it. A link that already exists is kept.
func (s *Service) linkSessionToProjectGoal(run msg.GoalRun) error {
	if run.ProjectGoalID == "" {
		return nil
	}
	_, err := s.ProjectGoals().AddGoalLink(projects.GoalLink{
		GoalID: run.ProjectGoalID, EntityType: projects.EntitySession, EntityRef: run.SessionID,
		Label: run.SessionID, Note: "works toward it through " + run.ID, CreatedBy: run.ID,
	})
	if errors.Is(err, projects.ErrConflict) {
		return nil
	}
	return err
}

// abandon stops a run whose start failed after it was written, so it does not
// hold the session, and returns the failure for the caller.
func (s *Service) abandon(run msg.GoalRun, what string, cause error) error {
	if err := s.settle(run, msg.GoalRunStopped, what+": "+cause.Error(), nil); err != nil {
		return fmt.Errorf("%s (%w), and stopping %s failed too: %w", what, cause, run.ID, err)
	}
	return refuse(http.StatusBadGateway, "goal_run_not_started", "%s: %v", what, cause)
}

// HandleListSessionGoalRuns serves GET /sessions/{id}/goal-runs: the
// session's runs with their checks, newest first.
func (s *Service) HandleListSessionGoalRuns(w http.ResponseWriter, r *http.Request) {
	runs, err := s.Store.ListGoalRuns(store.GoalRunFilter{SessionID: r.PathValue("id")})
	if err != nil {
		writeError(w, err)
		return
	}
	views := make([]msg.GoalRunView, 0, len(runs))
	for _, run := range runs {
		view, err := s.viewOf(run)
		if err != nil {
			writeError(w, err)
			return
		}
		views = append(views, view)
	}
	httpjson.WriteJSON(w, views)
}

// HandleListGoalRuns serves GET /goal-runs?state=&session_id=&project_goal_id=&limit=
// (project_goal_id may repeat): the
// runs of the caller's sessions, newest first, without their checks.
func (s *Service) HandleListGoalRuns(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	filter := store.GoalRunFilter{SessionID: query.Get("session_id"), State: msg.GoalRunState(query.Get("state")), ProjectGoalIDs: query["project_goal_id"]}
	if filter.State != "" && !stateKnown(filter.State) {
		httpjson.WriteJSONError(w, http.StatusBadRequest, "invalid_state", fmt.Sprintf("state %q is not one of %v", filter.State, msg.GoalRunStates))
		return
	}
	if limit := query.Get("limit"); limit != "" {
		parsed, err := strconv.Atoi(limit)
		if err != nil || parsed < 1 {
			httpjson.WriteJSONError(w, http.StatusBadRequest, "invalid_limit", "limit must be a positive whole number")
			return
		}
		filter.Limit = parsed
	}
	filter.OwnedByPrincipalID, filter.OwnedThroughPeerPrincipalID = requestcaller.SessionScopeFilterOfRequest(r)
	runs, err := s.Store.ListGoalRuns(filter)
	if err != nil {
		writeError(w, err)
		return
	}
	httpjson.WriteJSON(w, runs)
}

// HandleGetGoalRun serves GET /goal-runs/{goal_run_id}: one run with its
// checks, 404 when it is not one of the caller's sessions'.
func (s *Service) HandleGetGoalRun(w http.ResponseWriter, r *http.Request) {
	filter := store.GoalRunFilter{ID: r.PathValue("goal_run_id")}
	filter.OwnedByPrincipalID, filter.OwnedThroughPeerPrincipalID = requestcaller.SessionScopeFilterOfRequest(r)
	runs, err := s.Store.ListGoalRuns(filter)
	if errors.Is(err, store.ErrGoalRunNotFound) || (err == nil && len(runs) == 0) {
		httpjson.WriteJSONError(w, http.StatusNotFound, "unknown_goal_run", "no goal run "+filter.ID)
		return
	}
	if err != nil {
		writeError(w, err)
		return
	}
	view, err := s.viewOf(runs[0])
	if err != nil {
		writeError(w, err)
		return
	}
	httpjson.WriteJSON(w, view)
}

func stateKnown(state msg.GoalRunState) bool {
	for _, known := range msg.GoalRunStates {
		if known == state {
			return true
		}
	}
	return false
}

func (s *Service) viewOf(run msg.GoalRun) (msg.GoalRunView, error) {
	checks, err := s.Store.GoalRunChecks(run.ID)
	if err != nil {
		return msg.GoalRunView{}, err
	}
	return msg.GoalRunView{Run: run, Checks: checks}, nil
}

// runOfPath reads the run the path names and checks it belongs to the
// session the path names; the route's rule already checked the caller may
// act on that session.
func (s *Service) runOfPath(r *http.Request) (msg.GoalRun, error) {
	run, err := s.Store.GoalRun(r.PathValue("goal_run_id"))
	if errors.Is(err, store.ErrGoalRunNotFound) || (err == nil && run.SessionID != r.PathValue("id")) {
		return msg.GoalRun{}, refuse(http.StatusNotFound, "unknown_goal_run", "session %s has no goal run %s", r.PathValue("id"), r.PathValue("goal_run_id"))
	}
	return run, err
}

// changeRun runs one change to the run a path names under the session's lock
// and answers with the run as the change left it.
func (s *Service) changeRun(w http.ResponseWriter, r *http.Request, change func(msg.GoalRun) (msg.GoalRun, error)) {
	unlock := s.lockSession(r.PathValue("id"))
	defer unlock()
	run, err := s.runOfPath(r)
	if err != nil {
		writeError(w, err)
		return
	}
	changed, err := change(run)
	if err != nil {
		writeError(w, err)
		return
	}
	view, err := s.viewOf(changed)
	if err != nil {
		writeError(w, err)
		return
	}
	httpjson.WriteJSON(w, view)
}

// HandleUpdateGoalRun serves PATCH: the objective, the level or a limit. A
// stopped run cannot change. A raised limit does not restart a run that
// reached one; resume does.
func (s *Service) HandleUpdateGoalRun(w http.ResponseWriter, r *http.Request) {
	var request msg.UpdateGoalRunRequest
	if err := decodeBody(r, &request); err != nil {
		writeError(w, err)
		return
	}
	s.changeRun(w, r, func(run msg.GoalRun) (msg.GoalRun, error) {
		if run.State == msg.GoalRunStopped {
			return msg.GoalRun{}, refuse(http.StatusConflict, "goal_run_stopped", "%s is stopped and cannot change", run.ID)
		}
		updated, err := applyUpdate(run, request)
		if err != nil {
			return msg.GoalRun{}, err
		}
		return s.Store.SaveGoalRun(updated, nil)
	})
}

func applyUpdate(run msg.GoalRun, request msg.UpdateGoalRunRequest) (msg.GoalRun, error) {
	if request.Objective != nil {
		run.Objective = strings.TrimSpace(*request.Objective)
		if run.Objective == "" || len([]rune(run.Objective)) > objectiveMaximumCharacters {
			return msg.GoalRun{}, refuse(http.StatusBadRequest, "invalid_objective", "objective must be 1 to %d characters", objectiveMaximumCharacters)
		}
	}
	if request.Persistence != nil {
		if _, err := rulesOf(*request.Persistence); err != nil {
			return msg.GoalRun{}, refuse(http.StatusBadRequest, "invalid_persistence", "%v", err)
		}
		run.Persistence = *request.Persistence
	}
	if request.MaximumCostUSD != nil {
		run.MaximumCostUSD = *request.MaximumCostUSD
	}
	if request.MaximumContinuations != nil {
		run.MaximumContinuations = *request.MaximumContinuations
	}
	if request.MaximumDurationMinutes != nil {
		run.MaximumDurationMinutes = *request.MaximumDurationMinutes
	}
	if err := checkLimits(run.MaximumCostUSD, run.MaximumContinuations, run.MaximumDurationMinutes); err != nil {
		return msg.GoalRun{}, err
	}
	if run.MaximumContinuations == 0 {
		return msg.GoalRun{}, refuse(http.StatusBadRequest, "invalid_limit", "maximum_continuations must be at least 1 on an existing run")
	}
	return run, nil
}

// HandlePauseGoalRun serves pause: the run stops sending the agent back. A
// turn already running goes on; stop the session to end it.
func (s *Service) HandlePauseGoalRun(w http.ResponseWriter, r *http.Request) {
	s.changeRun(w, r, func(run msg.GoalRun) (msg.GoalRun, error) {
		if run.State != msg.GoalRunActive {
			return msg.GoalRun{}, refuse(http.StatusConflict, "goal_run_not_active", "%s is %s; only an active run can pause", run.ID, run.State)
		}
		run.State, run.StateReason = msg.GoalRunPaused, "The person paused the run."
		return s.Store.SaveGoalRun(run, nil)
	})
}

// HandleStopGoalRun serves stop: the run ends and frees the session for
// another.
func (s *Service) HandleStopGoalRun(w http.ResponseWriter, r *http.Request) {
	s.changeRun(w, r, func(run msg.GoalRun) (msg.GoalRun, error) {
		if run.State == msg.GoalRunComplete || run.State == msg.GoalRunStopped {
			return msg.GoalRun{}, refuse(http.StatusConflict, "goal_run_ended", "%s has already ended (%s)", run.ID, run.State)
		}
		now := time.Now().UTC()
		run.State, run.StateReason, run.FinishedAt = msg.GoalRunStopped, "The person stopped the run.", &now
		return s.Store.SaveGoalRun(run, nil)
	})
}

// HandleResumeGoalRun serves resume, with an optional note: a paused, blocked
// or limited run becomes active and the agent is sent back to work. A limit
// still reached is refused, naming it; raise it with PATCH first.
func (s *Service) HandleResumeGoalRun(w http.ResponseWriter, r *http.Request) {
	var request msg.GoalRunNoteRequest
	if err := decodeBody(r, &request); err != nil {
		writeError(w, err)
		return
	}
	s.changeRun(w, r, func(run msg.GoalRun) (msg.GoalRun, error) {
		switch run.State {
		case msg.GoalRunPaused, msg.GoalRunBlocked, msg.GoalRunLimitReached:
		case msg.GoalRunActive, msg.GoalRunComplete, msg.GoalRunStopped:
			return msg.GoalRun{}, refuse(http.StatusConflict, "goal_run_not_resumable", "%s is %s; only a paused, blocked or limited run resumes", run.ID, run.State)
		}
		rules, err := rulesOf(run.Persistence)
		if err != nil {
			return msg.GoalRun{}, err
		}
		return s.reactivate(run, "The person resumed the run.", resumeMessage(run, rules, request.Note), "resume")
	})
}

// HandleMarkGoalRunUndone serves mark-undone, with the person's note on what
// is missing: a complete run becomes active, the project goal it serves opens
// again, and the agent is sent back with the note.
func (s *Service) HandleMarkGoalRunUndone(w http.ResponseWriter, r *http.Request) {
	var request msg.GoalRunNoteRequest
	if err := decodeBody(r, &request); err != nil {
		writeError(w, err)
		return
	}
	note := strings.TrimSpace(request.Note)
	s.changeRun(w, r, func(run msg.GoalRun) (msg.GoalRun, error) {
		if run.State != msg.GoalRunComplete {
			return msg.GoalRun{}, refuse(http.StatusConflict, "goal_run_not_complete", "%s is %s; only a complete run can be marked undone", run.ID, run.State)
		}
		if note == "" {
			return msg.GoalRun{}, refuse(http.StatusBadRequest, "note_required", "say what is missing in note: the agent is sent back with it")
		}
		rules, err := rulesOf(run.Persistence)
		if err != nil {
			return msg.GoalRun{}, err
		}
		goal, err := s.projectGoalContextOf(run.ProjectGoalID)
		if err != nil {
			return msg.GoalRun{}, err
		}
		reopened, err := s.reactivate(run, "The person marked the run undone: "+note, undoneMessage(run, rules, note, goal), "undone")
		if err != nil {
			return msg.GoalRun{}, err
		}
		if err := s.reopenProjectGoal(reopened); err != nil {
			return msg.GoalRun{}, fmt.Errorf("%s is active again and the agent was sent back, but opening %s again failed: %w", reopened.ID, reopened.ProjectGoalID, err)
		}
		return reopened, nil
	})
}

// reactivate makes a run active, refusing when a limit is still reached, and
// sends the agent the message. A send that fails leaves the run blocked with
// the reason, and is the answer.
func (s *Service) reactivate(run msg.GoalRun, reason, message, requestKind string) (msg.GoalRun, error) {
	spentUSD, err := s.spentByRun(run)
	if err != nil {
		return msg.GoalRun{}, err
	}
	if limit := limitReachedReason(run, spentUSD, time.Now()); limit != "" {
		return msg.GoalRun{}, refuse(http.StatusConflict, "limit_still_reached", "%s Raise the limit with PATCH first.", limit)
	}
	run.State, run.StateReason, run.FinishedAt, run.NeedsPersonStreak, run.SpentUSD = msg.GoalRunActive, reason, nil, 0, spentUSD
	saved, err := s.Store.SaveGoalRun(run, nil)
	if errors.Is(err, store.ErrGoalRunAlreadyOpen) {
		return msg.GoalRun{}, refuse(http.StatusConflict, "goal_run_already_open", "session %s has another goal run that has not ended", run.SessionID)
	}
	if err != nil {
		return msg.GoalRun{}, err
	}
	clientRequestID := fmt.Sprintf("goal-run:%s:%s:%d", saved.ID, requestKind, saved.UpdatedAt.UnixMilli())
	if err := s.send(saved, message, clientRequestID); err != nil {
		if settleErr := s.settle(saved, msg.GoalRunBlocked, "Sending the agent back failed: "+err.Error(), nil); settleErr != nil {
			return msg.GoalRun{}, fmt.Errorf("sending the agent back failed (%w), and blocking %s failed too: %w", err, saved.ID, settleErr)
		}
		return msg.GoalRun{}, refuse(http.StatusBadGateway, "send_failed", "sending the agent back failed: %v", err)
	}
	return saved, nil
}

// reopenProjectGoal opens the project goal a run serves again, when it is
// still reached. A goal the person already moved is left as they left it.
func (s *Service) reopenProjectGoal(run msg.GoalRun) error {
	if run.ProjectGoalID == "" {
		return nil
	}
	goals := s.ProjectGoals()
	if goals == nil {
		return errors.New("the projects module is not open")
	}
	goal, err := goals.Goal(run.ProjectGoalID)
	if err != nil {
		return err
	}
	if goal.State != projects.GoalReached {
		return nil
	}
	open := projects.GoalOpen
	_, err = goals.UpdateGoal(run.ProjectGoalID, projects.GoalFields{State: &open}, run.ID)
	return err
}

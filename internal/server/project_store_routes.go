package server

import (
	"context"
	"log"
	"net/http"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/httpjson"

	"github.com/kayushkin/llm-bridge-server/internal/config"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/projects"
)

// Projects and the session filer, moved in from the standalone project-store:
// the same routes under /projects/, answered from the Postgres module.

// EnableProjects serves the store's routes from handlers. main calls it
// once the module is provisioned, migrated and open; until then, and on a
// server with no Postgres URL, the routes answer 503.
func (s *Server) EnableProjects(handlers *projects.Handlers) {
	s.projectStore.Store(handlers)
}

// projectGoalStore is the projects module's store, nil until EnableProjects.
func (s *Server) projectGoalStore() *projects.Store {
	handlers := s.projectStore.Load()
	if handlers == nil {
		return nil
	}
	return handlers.Store
}

// projectStoreRoute answers one route with the store's handler for it.
func (s *Server) projectStoreRoute(route func(*projects.Handlers, http.ResponseWriter, *http.Request)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		handlers := s.projectStore.Load()
		if handlers == nil {
			httpjson.WriteJSONError(w, http.StatusServiceUnavailable, "project_store_off",
				config.PostgresURLEnvironmentVariable+" is not set, so this server keeps no projects")
			return
		}
		route(handlers, w, r)
	}
}

// RunProjectStoreSessionFiler waits interval, then runs a filing pass when
// isOn answers true, until ctx ends. It is what the scheduler job that called
// the standalone store's POST /session-filings/run did, in this process; main
// passes projects.session_filer.enabled as isOn, read before each pass. A
// pass that fails, or fails to judge some session, is logged and the next
// pass tries again, as the next run of the job would.
func (s *Server) RunProjectStoreSessionFiler(ctx context.Context, interval time.Duration, isOn func() bool) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(interval):
		}
		if !isOn() {
			continue
		}
		handlers := s.projectStore.Load()
		if handlers == nil || handlers.SessionFiler == nil {
			log.Printf("[project-store session filer] ERROR: no session filer is open, so no pass ran")
			continue
		}
		report, err := handlers.SessionFiler.Run(ctx, projects.SessionFilerRunRequest{})
		if err != nil {
			log.Printf("[project-store session filer] ERROR: the pass failed: %v", err)
			continue
		}
		log.Printf("[project-store session filer] pass: %d chats changed since %s, %d judged, %d failed, %d left for the next pass",
			report.ChatSessions, time.Unix(report.Since, 0).UTC().Format(time.RFC3339), len(report.Judged), len(report.Failed), report.Remaining)
		for _, failure := range report.Failed {
			log.Printf("[project-store session filer] ERROR: could not judge %s: %s", failure.SessionID, failure.Error)
		}
	}
}

// sessionTeamsCheckInterval is how often the server looks whether the open
// chats are due for another look by a model.
const sessionTeamsCheckInterval = time.Minute

// RunProjectStoreSessionTeamPasses checks every minute whether the open chats
// changed since a model last looked at them and that look is old enough, and
// has one look again, while isOn answers true, until ctx ends. interval is
// read before each look. A look that fails is logged, and the next one waits
// as long as after any other.
func (s *Server) RunProjectStoreSessionTeamPasses(ctx context.Context, interval func() time.Duration, isOn func() bool) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(sessionTeamsCheckInterval):
		}
		if !isOn() {
			continue
		}
		handlers := s.projectStore.Load()
		if handlers == nil || handlers.SessionTeams == nil {
			log.Printf("[project-store session teams] ERROR: session teams are not open, so no model looked at the open chats")
			continue
		}
		pass, looked, err := handlers.SessionTeams.RunWhenChanged(ctx, interval())
		if err != nil {
			log.Printf("[project-store session teams] ERROR: the look at the open chats failed: %v", err)
			continue
		}
		if looked {
			log.Printf("[project-store session teams] %s looked at %d open chats and said something new of %d", pass.Model, pass.ChatsShown, pass.ChatsChanged)
		}
	}
}

// RunProjectStorePersonResponses waits interval, then runs a pass of the
// recorder of a person's responses and of their summarizer, and records the
// earlier chats those responses name, when isOn answers true, until ctx ends;
// main passes projects.person_responses.enabled as isOn, read before each
// pass. A pass that fails is logged and the next one
// reads on from where the last write ended.
func (s *Server) RunProjectStorePersonResponses(ctx context.Context, interval time.Duration, isOn func() bool) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(interval):
		}
		if !isOn() {
			continue
		}
		handlers := s.projectStore.Load()
		if handlers == nil || handlers.PersonResponses == nil {
			log.Printf("[project-store person responses] ERROR: no recorder is open, so no pass ran")
			continue
		}
		report, err := handlers.PersonResponses.Pass(ctx)
		if err != nil {
			log.Printf("[project-store person responses] ERROR: the pass failed: %v", err)
			continue
		}
		s.recordNamedChats(ctx, handlers.Store)
		recorder, summarizer := report.Recorder, report.Summarizer
		if recorder.Recorded > 0 || summarizer.Pending > 0 || !recorder.CaughtUp {
			log.Printf("[project-store person responses] pass: read events %d to %d of %d, %d user messages, %d recorded; %d summarized, %d kept whole, %d with no reply, %d failed, %d waiting for a model role",
				recorder.ReadFromEventID, recorder.ReadThroughEventID, recorder.NewestEventID, recorder.UserMessages, recorder.Recorded,
				summarizer.Summarized, summarizer.Verbatim, summarizer.NoReply, summarizer.Failed, summarizer.WaitingForAModelRole)
		}
		for _, failure := range summarizer.Errors {
			log.Printf("[project-store person responses] ERROR: %s", failure)
		}
	}
}

// RunProjectStoreRollupRefresher works out every live project's rollup at
// once, then again every interval, until ctx ends, so GET /projects/rollups
// answers from memory. main starts it unless projects.rollup_refresh_interval
// is 0. A refresh that fails, or fails for some project, is logged, and the
// next one tries again.
func (s *Server) RunProjectStoreRollupRefresher(ctx context.Context, interval time.Duration) {
	for {
		handlers := s.projectStore.Load()
		if handlers == nil || handlers.Rollups == nil {
			log.Printf("[project-store rollups] ERROR: no rollup cache is open, so nothing was worked out")
		} else if answer, err := handlers.Rollups.Refresh(ctx); err != nil {
			if ctx.Err() != nil {
				return
			}
			log.Printf("[project-store rollups] ERROR: the refresh failed: %v", err)
		} else {
			for _, slot := range answer.Rollups {
				if slot.Error != "" {
					log.Printf("[project-store rollups] ERROR: could not work out %s: %s", slot.ProjectID, slot.Error)
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(interval):
		}
	}
}

// registerProjectStoreRoutes mounts the store. The patterns are written out,
// because the route classification test reads them from string literals.
func (s *Server) registerProjectStoreRoutes() {
	s.mux.HandleFunc("GET /projects/health", s.projectStoreRoute((*projects.Handlers).Health))
	s.mux.HandleFunc("GET /projects/vocabulary", s.projectStoreRoute((*projects.Handlers).Vocabulary))
	s.mux.HandleFunc("GET /projects/projects", s.projectStoreRoute((*projects.Handlers).ListProjects))
	s.mux.HandleFunc("POST /projects/projects", s.projectStoreRoute((*projects.Handlers).CreateProject))
	s.mux.HandleFunc("GET /projects/digest", s.projectStoreRoute((*projects.Handlers).Digest))
	s.mux.HandleFunc("GET /projects/projects/{id}", s.projectStoreRoute((*projects.Handlers).GetProject))
	s.mux.HandleFunc("PATCH /projects/projects/{id}", s.projectStoreRoute((*projects.Handlers).PatchProject))
	s.mux.HandleFunc("GET /projects/projects/{id}/rollup", s.projectStoreRoute((*projects.Handlers).ProjectRollup))
	s.mux.HandleFunc("GET /projects/rollups", s.projectStoreRoute((*projects.Handlers).ProjectRollups))
	s.mux.HandleFunc("GET /projects/projects/{id}/changes", s.projectStoreRoute((*projects.Handlers).ProjectChanges))
	s.mux.HandleFunc("GET /projects/projects/{id}/links", s.projectStoreRoute((*projects.Handlers).ProjectLinks))
	s.mux.HandleFunc("POST /projects/projects/{id}/links", s.projectStoreRoute((*projects.Handlers).AddLink))
	s.mux.HandleFunc("DELETE /projects/projects/{id}/links/{link_id}", s.projectStoreRoute((*projects.Handlers).DeleteLink))
	s.mux.HandleFunc("GET /projects/links", s.projectStoreRoute((*projects.Handlers).FindLinks))
	s.mux.HandleFunc("GET /projects/projects/{id}/activity", s.projectStoreRoute((*projects.Handlers).ProjectActivity))
	s.mux.HandleFunc("POST /projects/projects/{id}/next-steps", s.projectStoreRoute((*projects.Handlers).AddNextStep))
	s.mux.HandleFunc("GET /projects/projects/{id}/suggestions", s.projectStoreRoute((*projects.Handlers).ListSuggestions))
	s.mux.HandleFunc("POST /projects/projects/{id}/suggestions", s.projectStoreRoute((*projects.Handlers).RequestSuggestions))
	s.mux.HandleFunc("POST /projects/suggestions/{suggestion_id}/accept", s.projectStoreRoute((*projects.Handlers).AcceptSuggestion))
	s.mux.HandleFunc("POST /projects/suggestions/{suggestion_id}/dismiss", s.projectStoreRoute((*projects.Handlers).DismissSuggestion))
	s.mux.HandleFunc("GET /projects/projects/{id}/goals", s.projectStoreRoute((*projects.Handlers).ListProjectGoals))
	s.mux.HandleFunc("POST /projects/projects/{id}/goals", s.projectStoreRoute((*projects.Handlers).CreateGoal))
	s.mux.HandleFunc("GET /projects/goals", s.projectStoreRoute((*projects.Handlers).ListGoals))
	s.mux.HandleFunc("GET /projects/goals/{goal_id}", s.projectStoreRoute((*projects.Handlers).GetGoal))
	s.mux.HandleFunc("PATCH /projects/goals/{goal_id}", s.projectStoreRoute((*projects.Handlers).PatchGoal))
	s.mux.HandleFunc("GET /projects/goals/{goal_id}/changes", s.projectStoreRoute((*projects.Handlers).GoalChanges))
	s.mux.HandleFunc("GET /projects/goals/{goal_id}/links", s.projectStoreRoute((*projects.Handlers).GoalLinks))
	s.mux.HandleFunc("POST /projects/goals/{goal_id}/links", s.projectStoreRoute((*projects.Handlers).AddGoalLink))
	s.mux.HandleFunc("DELETE /projects/goals/{goal_id}/links/{link_id}", s.projectStoreRoute((*projects.Handlers).DeleteGoalLink))
	s.mux.HandleFunc("GET /projects/goal-links", s.projectStoreRoute((*projects.Handlers).FindGoalLinks))
	s.mux.HandleFunc("GET /projects/decisions", s.projectStoreRoute((*projects.Handlers).ListDecisions))
	s.mux.HandleFunc("POST /projects/decisions", s.projectStoreRoute((*projects.Handlers).RecordDecision))
	s.mux.HandleFunc("POST /projects/decisions/capture/run", s.projectStoreRoute((*projects.Handlers).RunDecisionCapture))
	s.mux.HandleFunc("GET /projects/decisions/{decision_id}", s.projectStoreRoute((*projects.Handlers).GetDecision))
	s.mux.HandleFunc("POST /projects/decisions/{decision_id}/reverse", s.projectStoreRoute((*projects.Handlers).ReverseDecision))
	s.mux.HandleFunc("GET /projects/session-filings", s.projectStoreRoute((*projects.Handlers).ListSessionFilings))
	s.mux.HandleFunc("GET /projects/session-filings/sessions-with-nothing-to-file", s.projectStoreRoute((*projects.Handlers).ListSessionsWithNothingToFile))
	s.mux.HandleFunc("POST /projects/session-filings/run", s.projectStoreRoute((*projects.Handlers).RunSessionFiler))
	s.mux.HandleFunc("POST /projects/session-filings/{session_filing_id}/accept", s.projectStoreRoute((*projects.Handlers).AcceptSessionFiling))
	s.mux.HandleFunc("POST /projects/session-filings/{session_filing_id}/dismiss", s.projectStoreRoute((*projects.Handlers).DismissSessionFiling))
	s.mux.HandleFunc("GET /projects/session-teams", s.projectStoreRoute((*projects.Handlers).ListSessionTeams))
	s.mux.HandleFunc("POST /projects/session-teams/decisions", s.projectStoreRoute((*projects.Handlers).DecideSessionTeam))
	s.mux.HandleFunc("POST /projects/session-teams/run", s.projectStoreRoute((*projects.Handlers).RunSessionTeamPass))
	s.mux.HandleFunc("GET /projects/person-responses", s.projectStoreRoute((*projects.Handlers).ListPersonResponses))
	s.mux.HandleFunc("POST /projects/person-responses/run", s.projectStoreRoute((*projects.Handlers).RunPersonResponses))
	s.mux.HandleFunc("POST /projects/person-responses/session-written", s.projectStoreRoute((*projects.Handlers).MarkSessionWrittenResponses))
	s.mux.HandleFunc("GET /projects/sessions/{session_id}/context", s.projectStoreRoute((*projects.Handlers).SessionProjectContext))
}

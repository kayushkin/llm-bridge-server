package server

import (
	"context"
	"errors"
	"net/http"

	"github.com/kayushkin/llm-bridge-server/internal/config"
	"github.com/kayushkin/llm-bridge-server/internal/httpjson"
	"github.com/kayushkin/llm-bridge-server/internal/httproutes"
	"github.com/kayushkin/llm-bridge-server/internal/orchestrator"
	"github.com/kayushkin/llm-bridge-server/internal/orchestrator/orchestratorstore"
)

// The orchestrator (internal/orchestrator): one agent that tracks all work
// on this server from its home session. Its routes answer 503 until main has
// opened its module, and while orchestrator.enabled is off.

// EnableOrchestrator serves /orchestrator/ from orchestratorStore and starts
// the orchestrator when orchestrator.enabled is on. main calls it once the
// module is provisioned, migrated and open, after the server listens.
func (s *Server) EnableOrchestrator(orchestratorStore *orchestratorstore.Store) {
	service := orchestrator.New(orchestrator.Dependencies{
		Settings:               s.settings,
		Store:                  orchestratorStore,
		HTTPClientToThisServer: s.HTTPClientToThisServer,
		BridgeURLForSessions:   httproutes.PublicBaseURL(s.cfg.ListenAddr),
	})
	s.orchestrator.Store(service)
	service.Start()
}

// orchestratorRoute answers one route with the orchestrator's handler for it.
func (s *Server) orchestratorRoute(route func(*orchestrator.Service, http.ResponseWriter, *http.Request)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		service := s.orchestrator.Load()
		if service == nil {
			httpjson.WriteJSONError(w, http.StatusServiceUnavailable, "orchestrator_off",
				config.PostgresURLEnvironmentVariable+" is not set, so this server keeps no orchestrator")
			return
		}
		if !service.Enabled() {
			httpjson.WriteJSONError(w, http.StatusServiceUnavailable, "orchestrator_off",
				config.SettingOrchestratorEnabled+" is off; PUT /settings/"+config.SettingOrchestratorEnabled+" {\"value\":\"true\"} turns the orchestrator on")
			return
		}
		route(service, w, r)
	}
}

// registerOrchestratorRoutes mounts the orchestrator. The patterns are
// written out, because the route classification test reads them from string
// literals.
func (s *Server) registerOrchestratorRoutes() {
	s.mux.HandleFunc("GET /orchestrator/brief", s.orchestratorRoute((*orchestrator.Service).HandleBrief))
	s.mux.HandleFunc("GET /orchestrator/agent-summary", s.orchestratorRoute((*orchestrator.Service).HandleAgentSummary))
	s.mux.HandleFunc("GET /orchestrator/task-history/{item}", s.orchestratorRoute((*orchestrator.Service).HandleTaskHistory))
	s.mux.HandleFunc("GET /orchestrator/home-session", s.orchestratorRoute((*orchestrator.Service).HandleHomeSession))
	s.mux.HandleFunc("POST /orchestrator/home-session/changes", s.orchestratorRoute((*orchestrator.Service).HandleTakeChanges))
	s.mux.HandleFunc("GET /orchestrator/home-session/changes", s.orchestratorRoute((*orchestrator.Service).HandlePeekChanges))
	s.mux.HandleFunc("POST /orchestrator/home-session/messages", s.orchestratorRoute((*orchestrator.Service).HandleHomeSessionMessage))
	s.mux.HandleFunc("POST /orchestrator/sweeps", s.orchestratorRoute((*orchestrator.Service).HandleRunSweep))
	s.mux.HandleFunc("GET /orchestrator/sweeps", s.orchestratorRoute((*orchestrator.Service).HandleListSweeps))
	s.mux.HandleFunc("POST /orchestrator/machine-watch", s.orchestratorRoute((*orchestrator.Service).HandleWatchMachines))
	s.mux.HandleFunc("GET /orchestrator/machine-busy-spells", s.orchestratorRoute((*orchestrator.Service).HandleListMachineBusySpells))
	s.mux.HandleFunc("GET /orchestrator/leftovers", s.orchestratorRoute((*orchestrator.Service).HandleListLeftovers))
	s.mux.HandleFunc("POST /orchestrator/leftovers/{id}/dismiss", s.orchestratorRoute((*orchestrator.Service).HandleDismissLeftover))
	s.mux.HandleFunc("GET /orchestrator/input-health", s.orchestratorRoute((*orchestrator.Service).HandleInputHealth))
	s.mux.HandleFunc("GET /orchestrator/remarks", s.orchestratorRoute((*orchestrator.Service).HandleListRemarks))
	s.mux.HandleFunc("POST /orchestrator/remarks", s.orchestratorRoute((*orchestrator.Service).HandleAddRemark))
	s.mux.HandleFunc("POST /orchestrator/remarks/{id}/close", s.orchestratorRoute((*orchestrator.Service).HandleCloseRemark))
	s.mux.HandleFunc("GET /orchestrator/runs", s.orchestratorRoute((*orchestrator.Service).HandleOneShotRuns))
	s.mux.HandleFunc("GET /orchestrator/cost", s.orchestratorRoute((*orchestrator.Service).HandleCost))
	s.mux.HandleFunc("GET /orchestrator/context", s.orchestratorRoute((*orchestrator.Service).HandleContext))
	s.mux.HandleFunc("POST /orchestrator/context/snapshot", s.orchestratorRoute((*orchestrator.Service).HandleContextSnapshot))
	s.mux.HandleFunc("GET /orchestrator/context/{part}/history", s.orchestratorRoute((*orchestrator.Service).HandleContextHistory))
	s.mux.HandleFunc("GET /orchestrator/context/{part}/version/{id}", s.orchestratorRoute((*orchestrator.Service).HandleContextVersion))
	s.mux.HandleFunc("GET /orchestrator/config", s.orchestratorRoute((*orchestrator.Service).HandleGetConfig))
	s.mux.HandleFunc("PUT /orchestrator/config", s.orchestratorRoute((*orchestrator.Service).HandlePutConfig))
	s.mux.HandleFunc("POST /orchestrator/config/reset-week", s.orchestratorRoute((*orchestrator.Service).HandleResetWeek))
}

// errOrchestratorNotOpen is a handoff to the orchestrator before main opened
// its module.
var errOrchestratorNotOpen = errors.New("the orchestrator's module is not open on this server")

// orchestratorForPeers is the orchestrator as the peers service hands it an
// approved request or patch, read at the time of the handoff.
type orchestratorForPeers struct {
	server *Server
}

func (handoff orchestratorForPeers) SendToHomeSession(ctx context.Context, message string) (string, error) {
	service := handoff.server.orchestrator.Load()
	if service == nil {
		return "", errOrchestratorNotOpen
	}
	return service.SendToHomeSession(ctx, message)
}

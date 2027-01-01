package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/access/principals"
	"github.com/kayushkin/llm-bridge-server/internal/access/requestcaller"
	"github.com/kayushkin/llm-bridge-server/internal/automation/operations/operationroutes"
	"github.com/kayushkin/llm-bridge-server/internal/config"
	"github.com/kayushkin/llm-bridge-server/internal/httpjson"
	"github.com/kayushkin/llm-bridge-server/internal/machines"
	"github.com/kayushkin/llm-bridge-server/internal/sessions"
	"github.com/kayushkin/llm-bridge-server/internal/sessions/sessionreview"
	"github.com/kayushkin/llm-bridge/msg"
)

// The session review (internal/sessions/sessionreview): finished chat turns
// judged by the evidence they left, failures grouped across chats, change
// proposals a person decides, and a later check of each applied change.

// sessionReviewModule is the review's service and the handlers that answer
// its routes.
type sessionReviewModule struct {
	service  *sessionreview.Service
	handlers *sessionreview.Handlers
}

// EnableSessionReview serves /session-review/ from reviewStore and starts the
// turn-end review. main calls it once the module is provisioned, migrated and
// open; until then the routes answer 503 and no turn is reviewed.
func (s *Server) EnableSessionReview(reviewStore *sessionreview.Store) {
	service := &sessionreview.Service{
		Store:    reviewStore,
		Chats:    s.store,
		Turns:    func() sessionreview.FinishedTurns { return s.harness.SessionEvents() },
		Models:   sessionReviewOperations{server: s},
		People:   sessionReviewPeople{server: s},
		Timings:  func() sessionreview.SessionTimings { return s.harness.SessionEvents() },
		Sources:  sessionReviewSources{server: s},
		Settings: sessionReviewSettings{server: s},
		Now:      time.Now,
	}
	s.sessionReview.Store(&sessionReviewModule{service: service, handlers: sessionreview.NewHandlers(service)})
}

// StartSessionTimeProfiles runs the session review's time profiler until ctx
// ends, a pass a minute while session_review.time_profiles.enabled is on. With
// no session review module it does nothing.
func (s *Server) StartSessionTimeProfiles(ctx context.Context) {
	module := s.sessionReview.Load()
	if module == nil {
		return
	}
	go module.service.RunTimeProfiles(ctx)
}

// turnReviewer is the session review's turn-end pass as the session core
// calls it; nil while the module is off.
func (s *Server) turnReviewer() sessions.TurnReviewer {
	module := s.sessionReview.Load()
	if module == nil {
		return nil
	}
	return module.service
}

// sessionReviewRoute answers one route with the review's handler for it.
func (s *Server) sessionReviewRoute(route func(*sessionreview.Handlers, http.ResponseWriter, *http.Request)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		module := s.sessionReview.Load()
		if module == nil {
			httpjson.WriteJSONError(w, http.StatusServiceUnavailable, "session_review_off",
				config.PostgresURLEnvironmentVariable+" is not set, so this server keeps no session reviews")
			return
		}
		route(module.handlers, w, r)
	}
}

// registerSessionReviewRoutes mounts the review. The patterns are written
// out, because the route classification test reads them from string literals.
func (s *Server) registerSessionReviewRoutes() {
	s.mux.HandleFunc("GET /session-review/vocabulary", s.sessionReviewRoute((*sessionreview.Handlers).Vocabulary))
	s.mux.HandleFunc("GET /session-review/time", s.sessionReviewRoute((*sessionreview.Handlers).Time))
	s.mux.HandleFunc("GET /session-review/turn-reviews", s.sessionReviewRoute((*sessionreview.Handlers).ListTurnReviews))
	s.mux.HandleFunc("GET /session-review/turn-reviews/{id}", s.sessionReviewRoute((*sessionreview.Handlers).GetTurnReview))
	s.mux.HandleFunc("POST /session-review/runs", s.sessionReviewRoute((*sessionreview.Handlers).StartRun))
	s.mux.HandleFunc("GET /session-review/runs", s.sessionReviewRoute((*sessionreview.Handlers).ListRuns))
	s.mux.HandleFunc("GET /session-review/runs/{id}", s.sessionReviewRoute((*sessionreview.Handlers).GetRun))
	s.mux.HandleFunc("GET /session-review/proposals", s.sessionReviewRoute((*sessionreview.Handlers).ListProposals))
	s.mux.HandleFunc("GET /session-review/proposals/{id}", s.sessionReviewRoute((*sessionreview.Handlers).GetProposal))
	s.mux.HandleFunc("POST /session-review/proposals/{id}/draft", s.sessionReviewRoute((*sessionreview.Handlers).FileDraft))
	s.mux.HandleFunc("POST /session-review/proposals/{id}/no-change", s.sessionReviewRoute((*sessionreview.Handlers).FileNoChange))
	s.mux.HandleFunc("POST /session-review/proposals/{id}/accept", s.sessionReviewRoute((*sessionreview.Handlers).AcceptProposal))
	s.mux.HandleFunc("POST /session-review/proposals/{id}/dismiss", s.sessionReviewRoute((*sessionreview.Handlers).DismissProposal))
	s.mux.HandleFunc("POST /session-review/proposals/{id}/applied", s.sessionReviewRoute((*sessionreview.Handlers).RecordApplied))
}

// sessionReviewOperations is this server's operations as the review submits
// and reads them: as the internal service, since no person asks for a turn's
// review, held to the size POST /operations takes.
type sessionReviewOperations struct {
	server *Server
}

func (operations sessionReviewOperations) Submit(ctx context.Context, intent msg.OperationIntent) (msg.OperationReceipt, error) {
	encoded, err := json.Marshal(intent)
	if err != nil {
		return msg.OperationReceipt{}, err
	}
	if len(encoded) > operationroutes.MaximumOperationIntentBytes {
		return msg.OperationReceipt{}, &sessionreview.Refusal{Status: http.StatusRequestEntityTooLarge, Code: "operation_intent_too_large",
			Message: fmt.Sprintf("the operation intent is %d bytes; an intent is at most %d", len(encoded), operationroutes.MaximumOperationIntentBytes)}
	}
	receipt, _, refusal := operations.server.operationRoutes.SubmitOperation(ctx, requestcaller.Caller{}, intent)
	if refusal != nil {
		return msg.OperationReceipt{}, &sessionreview.Refusal{Status: refusal.Status, Code: refusal.Code, Message: refusal.Message}
	}
	return receipt, nil
}

func (operations sessionReviewOperations) Read(_ context.Context, operationID string) (msg.OperationReceipt, error) {
	coordinator := operations.server.operations
	if coordinator == nil {
		return msg.OperationReceipt{}, errOperationsOff
	}
	operation, err := coordinator.Store().Get(operationID)
	if err != nil {
		return msg.OperationReceipt{}, err
	}
	return operation.Receipt, nil
}

// sessionReviewPeople answers principal-store's facts for a decision.
type sessionReviewPeople struct {
	server *Server
}

func (people sessionReviewPeople) Person(ctx context.Context, principalID string) (sessionreview.PersonFacts, error) {
	directory := people.server.principalStore
	if directory == nil {
		return sessionreview.PersonFacts{}, errors.New("principal-store is not enabled on this server")
	}
	principal, err := directory.Get(ctx, principalID, false)
	if errors.Is(err, principals.ErrNotFound) {
		return sessionreview.PersonFacts{}, sessionreview.ErrPrincipalUnknown
	}
	if err != nil {
		return sessionreview.PersonFacts{}, fmt.Errorf("reading %s: %w", principalID, err)
	}
	return sessionreview.PersonFacts{IsHuman: principal.Kind == principals.KindHuman, Disabled: principal.DisabledAt != 0}, nil
}

// sessionReviewSettings reads the review's stored settings as they are now.
type sessionReviewSettings struct {
	server *Server
}

func (settings sessionReviewSettings) TurnModelRole() string {
	return settings.server.settings.ModelRole(config.SettingSessionReviewTurnModelRole)
}

func (settings sessionReviewSettings) ProposalModelRole() string {
	return settings.server.settings.ModelRole(config.SettingSessionReviewProposalModelRole)
}

func (settings sessionReviewSettings) OrganizationID() string {
	return settings.server.settings.String(config.SettingSessionReviewOrganizationID)
}

func (settings sessionReviewSettings) TimeProfilesEnabled() bool {
	return settings.server.settings.Boolean(config.SettingSessionReviewTimeProfilesEnabled)
}

// sessionReviewSources is harness-store, the machines' reports of their
// repository copies and repo-store as the time profiler reads them.
type sessionReviewSources struct {
	server *Server
}

func (sources sessionReviewSources) harnessStore() (*machines.Store, error) {
	if sources.server.harnessStore == nil {
		return nil, errors.New("harness-store is not open in this server")
	}
	return sources.server.harnessStore, nil
}

func (sources sessionReviewSources) MachineOfInstance(instanceID string) (string, error) {
	if instanceID == "" {
		return "", nil
	}
	harnessStore, err := sources.harnessStore()
	if err != nil {
		return "", err
	}
	instance, err := harnessStore.GetInstance(instanceID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return instance.MachineID, nil
}

func (sources sessionReviewSources) RepositoryCopies() ([]sessionreview.RepositoryFolder, map[string]string, error) {
	reports, err := sources.server.Machines().MatchedRepositoryCopies()
	if err != nil {
		return nil, nil, err
	}
	folders := []sessionreview.RepositoryFolder{}
	repositoriesFolders := map[string]string{}
	for machineID, report := range reports {
		repositoriesFolders[machineID] = report.RepositoriesFolder
		for _, repositoryCopy := range report.Copies {
			folders = append(folders, sessionreview.RepositoryFolder{MachineID: machineID, Path: repositoryCopy.Path, RepositoryID: repositoryCopy.RepoID})
		}
	}
	return folders, repositoriesFolders, nil
}

func (sources sessionReviewSources) RepositoryNames() (map[int64]string, error) {
	repositories, err := sources.server.repoStoreRepositoriesIncludingRetired()
	if err != nil {
		return nil, err
	}
	names := make(map[int64]string, len(repositories))
	for _, repository := range repositories {
		names[repository.ID] = repository.Name
	}
	return names, nil
}

func (sources sessionReviewSources) MachineNames() (map[string]string, error) {
	harnessStore, err := sources.harnessStore()
	if err != nil {
		return nil, err
	}
	listed, err := harnessStore.ListMachines()
	if err != nil {
		return nil, err
	}
	names := make(map[string]string, len(listed))
	for _, machine := range listed {
		names[machine.ID] = machine.Name
	}
	return names, nil
}

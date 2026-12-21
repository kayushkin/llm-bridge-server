package server

import (
	"database/sql"
	"errors"
	"net/http"

	"github.com/kayushkin/llm-bridge-server/internal/access/requestcaller"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/items"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/projects"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/workrequests"
)

func (s *Server) EnableWorkRequests(db *sql.DB) {
	s.workRequests.Store(&workrequests.Service{
		AgentWork: workrequests.AgentWork{
			Operations: issuesModelOperations{server: s},
			Target:     s.workAgentTarget,
			Source:     s.workAgentSource,
			Apply:      s.applyWorkAgentResult,
		},
		DB: db, Principal: s.principalStore.Get, Session: s.store.GetSession,
		IssueAccess: s.workRequestIssueAccess,
		Project: func(id string) (projects.Project, error) {
			store, err := s.projectStoreForReference()
			if err != nil {
				return projects.Project{}, err
			}
			return store.Project(id)
		},
	})
}

// Unplaced issues are operator-only, like /issues/items. For cards, issues
// checks current board grants, even when the request predates a grant change.
func (s *Server) workRequestIssueAccess(caller requestcaller.Caller, id string) (bool, bool, error) {
	issues, err := loaded(&s.referenceReadable.issueItems, "issues")
	if err != nil {
		return false, false, err
	}
	if _, err := issues.GetItem(id); err != nil {
		if errors.Is(err, items.ErrItemNotFound) {
			return false, false, sql.ErrNoRows
		}
		return false, false, err
	}
	if caller.IsAdministrator {
		return true, true, nil
	}
	handlers := s.kanbanStore.Load()
	if handlers == nil || handlers.api == nil {
		return false, false, errKanbanStoreOff
	}
	return handlers.api.CardAccessOfPrincipal(caller.PrincipalID, id)
}

func (s *Server) registerWorkRequestRoutes() {
	handle := func(method workrequests.Handler, success int) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			s.workRequests.Load().Serve(w, r, method, success)
		}
	}
	s.mux.HandleFunc("POST /work-requests", handle((*workrequests.Service).Create, http.StatusCreated))
	s.mux.HandleFunc("GET /work-requests", handle((*workrequests.Service).List, http.StatusOK))
	s.mux.HandleFunc("GET /work-requests/{id}", handle((*workrequests.Service).Get, http.StatusOK))
	s.mux.HandleFunc("PATCH /work-requests/{id}", handle((*workrequests.Service).Update, http.StatusOK))
	s.mux.HandleFunc("GET /work-requests/{id}/history", handle((*workrequests.Service).History, http.StatusOK))
	s.mux.HandleFunc("POST /work-requests/{id}/run-agent", handle((*workrequests.Service).RunAgent, http.StatusOK))
}

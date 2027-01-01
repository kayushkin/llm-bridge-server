// Package goalruns keeps a session working toward an objective: at each turn
// end it asks a model whether the agent's report shows the objective done,
// and by the run's persistence level sends the agent back to work, stops for
// the person, or finishes, marking the project goal the run serves reached.
// llm-bridge msg/goal_run.go has the record; the README beside this file has
// the routes and rules.
package goalruns

import (
	"context"
	"sync"

	"github.com/kayushkin/llm-bridge-server/internal/agents/models/modelrouting"
	"github.com/kayushkin/llm-bridge-server/internal/harness"
	"github.com/kayushkin/llm-bridge-server/internal/sessions/messagesender"
	"github.com/kayushkin/llm-bridge-server/internal/sessions/sessionanswer"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/projects"
	"github.com/kayushkin/llm-bridge/msg"
	"github.com/kayushkin/llm-bridge/servicesettings"
)

// Dependencies is what goal runs read from the server that composes them.
type Dependencies struct {
	Harness       *harness.Manager
	Store         *store.Store
	Settings      *servicesettings.Registry
	OneShotRouter func() *modelrouting.Router
	Sessions      SessionMessenger
	// ProjectGoals is the projects module's store, nil until it is open.
	ProjectGoals func() *projects.Store
}

// SessionMessenger sends into a session as this server does. It is an
// interface because the sessions package, which implements it, imports this
// one.
type SessionMessenger interface {
	SendMessageFromThisServer(ctx context.Context, sessionID string, req msg.SendMessageRequest, sender messagesender.SenderIDs) sessionanswer.Answer
}

// Service runs goal runs and answers their routes.
type Service struct {
	Dependencies
	// sessionLocks holds one lock per session, so a turn end and a route
	// never change one session's run at the same time.
	sessionLocks      map[string]*sync.Mutex
	sessionLocksGuard sync.Mutex
}

func (s *Service) lockSession(sessionID string) func() {
	s.sessionLocksGuard.Lock()
	if s.sessionLocks == nil {
		s.sessionLocks = map[string]*sync.Mutex{}
	}
	lock, found := s.sessionLocks[sessionID]
	if !found {
		lock = &sync.Mutex{}
		s.sessionLocks[sessionID] = lock
	}
	s.sessionLocksGuard.Unlock()
	lock.Lock()
	return lock.Unlock
}

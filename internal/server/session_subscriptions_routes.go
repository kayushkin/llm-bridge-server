package server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"

	"github.com/kayushkin/llm-bridge-server/internal/access/principals"
	"github.com/kayushkin/llm-bridge-server/internal/httpjson"
	"github.com/kayushkin/llm-bridge-server/internal/sessions/messagesender"
	"github.com/kayushkin/llm-bridge-server/internal/sessions/sessionanswer"
	"github.com/kayushkin/llm-bridge-server/internal/sessionsubscriptions"
	"github.com/kayushkin/llm-bridge/msg"
)

// A session's subscriptions: it waits for a message on the incoming messages
// feed, and the server sends each one that matches into it
// (internal/sessionsubscriptions).

// EnableSessionSubscriptions keeps the subscriptions in db, the
// session_subscriptions module's pool, and serves their routes. main calls it
// once the feed is enabled; until then the routes answer 503. It sends
// nothing until SessionSubscriptions().Run runs.
func (s *Server) EnableSessionSubscriptions(db *sql.DB) error {
	feed := s.IncomingMessagesFeed()
	if feed == nil {
		return errors.New("session subscriptions: the incoming_messages module is not open")
	}
	s.sessionSubscriptions.Store(sessionsubscriptions.New(sessionsubscriptions.Dependencies{
		DB:          db,
		Feed:        feed,
		ReadSession: s.store.GetSession,
		SendToSession: func(ctx context.Context, sessionID, message string) sessionanswer.Answer {
			return s.sessions.SendMessageFromThisServer(ctx, sessionID, msg.SendMessageRequest{Message: message}, messagesender.SenderIDs{})
		},
		PrincipalIsAdministrator: s.principalIsAdministrator,
	}))
	return nil
}

// SessionSubscriptions is the subscriptions service, or nil while its module
// is not open.
func (s *Server) SessionSubscriptions() *sessionsubscriptions.Service {
	return s.sessionSubscriptions.Load()
}

// principalIsAdministrator asks principal-store whether the principal is an
// administrator now: marked one, and not disabled.
func (s *Server) principalIsAdministrator(ctx context.Context, principalID string) (bool, error) {
	if s.principalStore == nil {
		return false, errors.New("principal-store is not open")
	}
	principal, err := s.principalStore.Get(ctx, principalID, false)
	if errors.Is(err, principals.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("principal-store, about %s: %w", principalID, err)
	}
	return principal.IsAdministrator && principal.DisabledAt == 0, nil
}

// sessionSubscriptionsRoute answers one route with the service's handler.
func (s *Server) sessionSubscriptionsRoute(route func(*sessionsubscriptions.Service, http.ResponseWriter, *http.Request)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		service := s.sessionSubscriptions.Load()
		if service == nil {
			httpjson.WriteJSONError(w, http.StatusServiceUnavailable, "session_subscriptions_off", "the session_subscriptions module is not open on this server")
			return
		}
		route(service, w, r)
	}
}

// registerSessionSubscriptionsRoutes mounts the routes. The patterns are
// written out, because the route classification test reads them from string
// literals.
func (s *Server) registerSessionSubscriptionsRoutes() {
	s.mux.HandleFunc("POST /sessions/{id}/subscriptions", s.sessionSubscriptionsRoute((*sessionsubscriptions.Service).HandleCreate))
	s.mux.HandleFunc("GET /sessions/{id}/subscriptions", s.sessionSubscriptionsRoute((*sessionsubscriptions.Service).HandleList))
	s.mux.HandleFunc("POST /sessions/{id}/subscriptions/{subscription_id}/end", s.sessionSubscriptionsRoute((*sessionsubscriptions.Service).HandleEnd))
}

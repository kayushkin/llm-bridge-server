package server

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/kayushkin/llm-bridge-server/internal/access/grantcheck"
	"github.com/kayushkin/llm-bridge-server/internal/access/grants"
	"github.com/kayushkin/llm-bridge-server/internal/access/requestcaller"
	"github.com/kayushkin/llm-bridge-server/internal/httpjson"
	"github.com/kayushkin/llm-bridge-server/internal/incomingmessages"
)

// What other services hand this server: multichat's chat messages, kept in
// the incoming_messages module and read by the chat links and the scheduler's
// event triggers.

// EnableIncomingMessages serves POST and GET /incoming-messages/{kind} from
// feed. main calls it once the module is open; until then the routes answer
// 503.
func (s *Server) EnableIncomingMessages(feed *incomingmessages.Feed) {
	s.incomingMessages.Store(&incomingmessages.Handlers{Feed: feed, AuthorizeDelivery: s.authorizeIncomingMessageDelivery})
}

// IncomingMessagesFeed is the incoming_messages module, or nil while it is not
// open.
func (s *Server) IncomingMessagesFeed() *incomingmessages.Feed {
	handlers := s.incomingMessages.Load()
	if handlers == nil {
		return nil
	}
	return handlers.Feed
}

// authorizeIncomingMessageDelivery lets the service token, an administrator,
// and a principal holding can_deliver_incoming_messages on the kind (or on
// every kind) deliver it. Holding none allows nothing, whatever the kind of
// principal: a message delivered here starts agent sessions.
func (s *Server) authorizeIncomingMessageDelivery(r *http.Request, kind string) (string, *incomingmessages.DeliveryRefusal) {
	caller, identified := requestcaller.FromRequest(r)
	if !identified || caller.PrincipalID == "" {
		// The service token acting as itself.
		return "", nil
	}
	if caller.IsAdministrator {
		return caller.PrincipalID, nil
	}
	granted, err := s.grantChecker.GrantedResourcesOf(r.Context(), grantcheck.SubjectOfCaller(caller), grants.RelationCanDeliverIncomingMessages, grants.ResourceTypeIncomingMessageKind)
	switch {
	case errors.Is(err, grants.ErrNotFound):
		return "", &incomingmessages.DeliveryRefusal{Status: http.StatusBadRequest, Code: "unknown_principal", Message: err.Error()}
	case err != nil:
		return "", &incomingmessages.DeliveryRefusal{Status: http.StatusBadGateway, Code: "grant_store_unavailable", Message: err.Error()}
	}
	if !granted.RequiresAGrantAndNames(kind) {
		return "", &incomingmessages.DeliveryRefusal{Status: http.StatusForbidden, Code: "not_granted", Message: fmt.Sprintf(
			"delivering %s messages needs %s on %s %s or *; %s", kind, grants.RelationCanDeliverIncomingMessages, grants.ResourceTypeIncomingMessageKind, kind, granted.Describe())}
	}
	return caller.PrincipalID, nil
}

// incomingMessagesRoute answers one route with the handler for it.
func (s *Server) incomingMessagesRoute(route func(*incomingmessages.Handlers, http.ResponseWriter, *http.Request)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		handlers := s.incomingMessages.Load()
		if handlers == nil {
			httpjson.WriteJSONError(w, http.StatusServiceUnavailable, "incoming_messages_off", "the incoming_messages module is not open on this server")
			return
		}
		route(handlers, w, r)
	}
}

// registerIncomingMessagesRoutes mounts the routes. The patterns are written
// out, because the route classification test reads them from string literals.
func (s *Server) registerIncomingMessagesRoutes() {
	s.mux.HandleFunc("POST /incoming-messages/{kind}", s.incomingMessagesRoute((*incomingmessages.Handlers).Deliver))
	s.mux.HandleFunc("GET /incoming-messages/{kind}", s.incomingMessagesRoute((*incomingmessages.Handlers).List))
}

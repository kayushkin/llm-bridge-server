package server

import (
	"net/http"

	"github.com/kayushkin/llm-bridge-server/internal/httpjson"
	"github.com/kayushkin/llm-bridge-server/internal/incomingmessages"
)

// What this server keeps of the messages people send: multichat's sync
// worker and bot accounts, in this process, keep each one in the
// incoming_messages module, read by the chat links, the scheduler's event
// triggers and multichat's auto-reactor.

// EnableIncomingMessages serves GET /incoming-messages/{kind} from feed. main
// calls it once the module is open; until then the route answers 503.
func (s *Server) EnableIncomingMessages(feed *incomingmessages.Feed) {
	s.incomingMessages.Store(&incomingmessages.Handlers{Feed: feed})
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
	s.mux.HandleFunc("GET /incoming-messages/{kind}", s.incomingMessagesRoute((*incomingmessages.Handlers).List))
}

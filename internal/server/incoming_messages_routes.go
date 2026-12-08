package server

import (
	"context"
	"errors"
	"net/http"

	"github.com/kayushkin/llm-bridge-server/internal/httpjson"
	"github.com/kayushkin/llm-bridge-server/internal/incomingmessages"
	"github.com/kayushkin/llm-bridge-server/internal/sessions/stoppedworking"
)

// What services hand this server's feed: multichat's sync worker and bot
// accounts keep each message a person sends, the session core each session
// that stops working, and the scheduler each run that finishes. The chat
// links, the scheduler's event triggers, multichat's auto-reactor and the
// sessions' subscriptions read them.

// EnableIncomingMessages serves GET /incoming-messages/{kind} from feed. main
// calls it once the module is open; until then the route answers 503.
func (s *Server) EnableIncomingMessages(feed *incomingmessages.Feed) {
	s.incomingMessages.Store(&incomingmessages.Handlers{Feed: feed})
}

// StartHandingOverSessionStops hands the feed a session_stopped_working
// message each time a session stops working, until ctx ends. main calls it
// once the feed is enabled and before any session starts.
func (s *Server) StartHandingOverSessionStops(ctx context.Context) error {
	feed := s.IncomingMessagesFeed()
	if feed == nil {
		return errors.New("session stops: the incoming_messages module is not open")
	}
	stops := stoppedworking.New(stoppedworking.Dependencies{ReadSession: s.store.GetSession, Accept: feed.Accept})
	go stops.Run(ctx)
	s.harness.SetSessionStatusObserver(stops.Observe)
	return nil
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

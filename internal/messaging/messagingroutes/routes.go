// Package messagingroutes mounts multichat at /messaging/, gmessages-web-bridge's
// extension API at /google-messages-web/ and the short names module at
// /short-names/ on this server's mux, each with the paths it always had behind
// its prefix. Who reaches each route is decided by the route access table
// (routeaccess, messaging_route_rules.go), as for every route; the patterns
// are written out because the classification test reads them from string
// literals. Until a module is enabled its routes answer 503.
package messagingroutes

import (
	"net/http"
	"sync/atomic"

	"github.com/kayushkin/llm-bridge-server/internal/httpjson"
	"github.com/kayushkin/llm-bridge-server/internal/httproutes"
)

// Where each module is mounted.
const (
	MessagingMountPrefix         = "/messaging"
	GoogleMessagesWebMountPrefix = "/google-messages-web"
	ShortNamesMountPrefix        = "/short-names"
)

// Routes holds the handlers of the three modules once they are open.
type Routes struct {
	messaging         atomic.Pointer[http.Handler]
	googleMessagesWeb atomic.Pointer[http.Handler]
	// googleMessagesOperator is gmessages-web-bridge's routes for the operator,
	// mounted among multichat's because they are about the same rooms.
	googleMessagesOperator atomic.Pointer[http.Handler]
	shortNames             atomic.Pointer[http.Handler]
}

// EnableMessaging serves /messaging/ from multichat's handler, rooted at /.
func (routes *Routes) EnableMessaging(handler http.Handler) { routes.messaging.Store(&handler) }

// EnableGoogleMessagesWeb serves /google-messages-web/ from the extension
// API's handler, rooted at /, and gmessages-web-bridge's routes under
// /messaging/ from its operator handler, rooted there.
func (routes *Routes) EnableGoogleMessagesWeb(extension, operator http.Handler) {
	routes.googleMessagesWeb.Store(&extension)
	routes.googleMessagesOperator.Store(&operator)
}

// EnableShortNames serves /short-names/ from the short names module's
// handler, rooted at /.
func (routes *Routes) EnableShortNames(handler http.Handler) { routes.shortNames.Store(&handler) }

// Messaging answers multichat's routes rooted at /, or 503 messaging_off
// while it is not open. This server's own callers of multichat reach it
// through this, with no socket.
func (routes *Routes) Messaging() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		answer(&routes.messaging, "messaging_off", "multichat is not open in this server: messaging.synapse_url is not set").ServeHTTP(w, r)
	})
}

func answer(handler *atomic.Pointer[http.Handler], offCode, offReason string) http.Handler {
	loaded := handler.Load()
	if loaded == nil {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			httpjson.WriteJSONError(w, http.StatusServiceUnavailable, offCode, offReason)
		})
	}
	return *loaded
}

func (routes *Routes) messagingRoute() http.Handler {
	return http.StripPrefix(MessagingMountPrefix, routes.Messaging())
}

func (routes *Routes) googleMessagesWebRoute() http.Handler {
	return googleMessagesRoute(GoogleMessagesWebMountPrefix, &routes.googleMessagesWeb)
}

func (routes *Routes) googleMessagesOperatorRoute() http.Handler {
	return googleMessagesRoute(MessagingMountPrefix, &routes.googleMessagesOperator)
}

func googleMessagesRoute(prefix string, handler *atomic.Pointer[http.Handler]) http.Handler {
	return http.StripPrefix(prefix, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		answer(handler, "google_messages_web_off", "gmessages-web-bridge is not open in this server: google_messages_web.appservice_listen_address is not set").ServeHTTP(w, r)
	}))
}

func (routes *Routes) shortNamesRoute() http.Handler {
	return http.StripPrefix(ShortNamesMountPrefix, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		answer(&routes.shortNames, "short_names_off", "the short names module is not open in this server").ServeHTTP(w, r)
	}))
}

// Mount registers every route of the three modules on mux.
func (routes *Routes) Mount(mux httproutes.Mux) {
	messaging := routes.messagingRoute()
	mux.Handle("GET /messaging/health", messaging)
	mux.Handle("GET /messaging/inbound-platforms", messaging)
	mux.Handle("GET /messaging/contacts", messaging)
	mux.Handle("GET /messaging/contacts/unified", messaging)
	mux.Handle("GET /messaging/contacts/links/sources", messaging)
	mux.Handle("POST /messaging/contacts/links", messaging)
	mux.Handle("POST /messaging/contacts/links/remove", messaging)
	mux.Handle("POST /messaging/contacts/links/phone-match", messaging)
	mux.Handle("GET /messaging/contacts/tags", messaging)
	mux.Handle("POST /messaging/contacts/tags", messaging)
	mux.Handle("DELETE /messaging/contacts/tags", messaging)
	mux.Handle("GET /messaging/contacts/tags/bulk", messaging)
	mux.Handle("GET /messaging/tags", messaging)
	mux.Handle("POST /messaging/tags", messaging)
	mux.Handle("DELETE /messaging/tags", messaging)
	mux.Handle("GET /messaging/search", messaging)
	mux.Handle("GET /messaging/conversations", messaging)
	mux.Handle("POST /messaging/conversations/new", messaging)
	mux.Handle("POST /messaging/conversations/tags", messaging)
	mux.Handle("DELETE /messaging/conversations/tags", messaging)
	mux.Handle("GET /messaging/conversations/tags/bulk", messaging)
	mux.Handle("GET /messaging/conversations/visibility-settings", messaging)
	mux.Handle("PUT /messaging/conversations/visibility-settings", messaging)
	mux.Handle("GET /messaging/conversations/links", messaging)
	mux.Handle("POST /messaging/conversations/links", messaging)
	mux.Handle("POST /messaging/conversations/links/remove", messaging)
	mux.Handle("GET /messaging/conversations/short-names", messaging)
	mux.Handle("GET /messaging/conversations/short-names/resolve", messaging)
	mux.Handle("GET /messaging/conversations/{room_id}/messages", messaging)
	mux.Handle("GET /messaging/conversations/{room_id}/members", messaging)
	mux.Handle("POST /messaging/conversations/{room_id}/send", messaging)
	mux.Handle("POST /messaging/conversations/{room_id}/send-file", messaging)
	mux.Handle("POST /messaging/conversations/{room_id}/reactions", messaging)
	mux.Handle("DELETE /messaging/conversations/{room_id}/reactions/{reaction_event_id}", messaging)
	mux.Handle("PUT /messaging/conversations/{room_id}/visibility", messaging)
	mux.Handle("PUT /messaging/conversations/{room_id}/short-name", messaging)
	mux.Handle("POST /messaging/messages/send", messaging)
	mux.Handle("GET /messaging/accounts", messaging)
	mux.Handle("GET /messaging/message-store/accounts", messaging)
	mux.Handle("GET /messaging/message-store/accounts/{account_id}", messaging)
	mux.Handle("POST /messaging/message-store/accounts/{account_id}/conversations/{conversation_id}/messages", messaging)
	mux.Handle("GET /messaging/message-store/conversations", messaging)
	mux.Handle("GET /messaging/message-store/conversations/{conversation_id}", messaging)
	mux.Handle("GET /messaging/message-store/messages", messaging)
	mux.Handle("GET /messaging/discord-signup-store/auto-reactions", messaging)
	mux.Handle("POST /messaging/discord-signup-store/auto-reactions", messaging)
	mux.Handle("PATCH /messaging/discord-signup-store/auto-reactions/{id}", messaging)
	mux.Handle("DELETE /messaging/discord-signup-store/auto-reactions/{id}", messaging)
	mux.Handle("GET /messaging/discord-signup-store/guilds", messaging)
	mux.Handle("GET /messaging/discord-signup-store/guilds/{guild_id}/members/search", messaging)
	mux.Handle("GET /messaging/awaiting-reply", messaging)
	mux.Handle("GET /messaging/awaiting-reply/settings", messaging)
	mux.Handle("PUT /messaging/awaiting-reply/settings", messaging)
	mux.Handle("POST /messaging/awaiting-reply/clears", messaging)
	mux.Handle("GET /messaging/auto-reactions", messaging)
	mux.Handle("POST /messaging/auto-reactions", messaging)
	mux.Handle("PATCH /messaging/auto-reactions/{id}", messaging)
	mux.Handle("DELETE /messaging/auto-reactions/{id}", messaging)
	mux.Handle("GET /messaging/message-log", messaging)
	mux.Handle("GET /messaging/message-log/{ref}", messaging)
	mux.Handle("GET /messaging/discord/status", messaging)
	mux.Handle("POST /messaging/discord/direct-messages/open", messaging)
	mux.Handle("GET /messaging/google-messages/phone-numbers", messaging)
	mux.Handle("GET /messaging/emoji", messaging)
	mux.Handle("POST /messaging/emoji/discord/refresh", messaging)
	mux.Handle("POST /messaging/emoji/discord/nitro-check", messaging)
	mux.Handle("POST /messaging/emoji/discord/server-sweep", messaging)
	mux.Handle("PUT /messaging/emoji/favorites", messaging)
	mux.Handle("PUT /messaging/emoji/settings", messaging)
	mux.Handle("GET /messaging/media/{server_name}/{media_id}", messaging)
	mux.Handle("POST /messaging/short-names/assign", messaging)

	googleMessagesOperator := routes.googleMessagesOperatorRoute()
	mux.Handle("GET /messaging/conversations/{room_id}/image-saving", googleMessagesOperator)
	mux.Handle("PUT /messaging/conversations/{room_id}/image-saving", googleMessagesOperator)
	mux.Handle("PUT /messaging/google-messages/image-saving-settings", googleMessagesOperator)
	mux.Handle("POST /messaging/google-messages/withheld-images/{withheld_image_id}/approve", googleMessagesOperator)
	mux.Handle("GET /messaging/google-messages/extension-health", googleMessagesOperator)

	googleMessagesWeb := routes.googleMessagesWebRoute()
	mux.Handle("GET /google-messages-web/health", googleMessagesWeb)
	mux.Handle("GET /google-messages-web/extension/package.tar.gz", googleMessagesWeb)
	mux.Handle("GET /google-messages-web/extension/version", googleMessagesWeb)
	mux.Handle("POST /google-messages-web/extension/conversations", googleMessagesWeb)
	mux.Handle("POST /google-messages-web/extension/messages/unknown", googleMessagesWeb)
	mux.Handle("POST /google-messages-web/extension/messages", googleMessagesWeb)
	mux.Handle("GET /google-messages-web/extension/work", googleMessagesWeb)
	mux.Handle("POST /google-messages-web/extension/outbox/{outbox_id}/result", googleMessagesWeb)
	mux.Handle("POST /google-messages-web/extension/withheld-images/{withheld_image_id}/result", googleMessagesWeb)
	mux.Handle("PUT /google-messages-web/extension/tab-report", googleMessagesWeb)
	mux.Handle("POST /google-messages-web/extension/log", googleMessagesWeb)
	mux.Handle("PUT /google-messages-web/extension/pause", googleMessagesWeb)
	mux.Handle("GET /google-messages-web/conversations", googleMessagesWeb)

	shortNames := routes.shortNamesRoute()
	mux.Handle("GET /short-names/health", shortNames)
	mux.Handle("GET /short-names/namespaces", shortNames)
	mux.Handle("GET /short-names/namespaces/{name}", shortNames)
	mux.Handle("PUT /short-names/namespaces/{name}", shortNames)
	mux.Handle("GET /short-names/short-names", shortNames)
	mux.Handle("GET /short-names/short-names/resolve", shortNames)
	mux.Handle("GET /short-names/short-names/{id}", shortNames)
	mux.Handle("POST /short-names/short-names", shortNames)
}

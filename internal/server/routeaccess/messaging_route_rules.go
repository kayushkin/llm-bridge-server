package routeaccess

import (
	"fmt"

	"github.com/kayushkin/llm-bridge-server/internal/access/grants"
)

// The rules and descriptions of multichat's routes at /messaging/,
// gmessages-web-bridge's extension API at /google-messages-web/ and the short
// names module at /short-names/ (internal/messaging/messagingroutes). They are
// added to RouteAccessRules, routeDescriptions and the README's group order at
// start, so the shared tables gain them in one place.

// messagingRoute is the rule of every multichat route. multichat is one
// Matrix login, the operator's, with no owner on a row: whoever reaches it
// reads every chat the operator is in and sends as the operator on every
// bridged platform.
var messagingRoute = operatorRoute("multichat is the operator's one Matrix login, with no owner on a row: whoever reaches it reads every chat the operator is in and sends as the operator on every platform")

// messagingCapabilityRoutes are the multichat routes a principal that is not
// an administrator may call with a can_use_messaging grant on the capability
// named, rather than only the operator. Every other multichat route stays
// operator only.
var messagingCapabilityRoutes = map[string]string{
	"GET /messaging/conversations":                    grants.MessagingCapabilityListConversations,
	"GET /messaging/conversations/{room_id}/messages": grants.MessagingCapabilityReadMessages,
	"POST /messaging/messages/send":                   grants.MessagingCapabilitySendMessages,
}

// messagingCapabilityRoute is the rule of a route in messagingCapabilityRoutes.
func messagingCapabilityRoute(capability string) RouteAccessRule {
	return administratorOrGrantHolderRoute(
		RequiredGrant{Relation: grants.RelationCanUseMessaging, ResourceType: grants.ResourceTypeMessagingCapability, ResourceID: capability},
		"multichat answers and sends as the operator's one Matrix login; a principal that is not an administrator reaches this route only with a can_use_messaging grant on "+capability)
}

// googleMessagesWebExtensionRoute is the rule of the extension API. The
// Chrome extension on the operator's Mac carries no login of this server;
// the handler checks its own bearer (google_messages_web.extension_token) on
// every route but health, as the standalone service did.
var googleMessagesWebExtensionRoute = OpenRoute("the Chrome extension on the Mac carries no login of this server; the handler checks the extension token on every route but health")

// shortNamesRoute is the rule of every short names route: the names have no
// owner, and a rename sends a bookmark to another chat.
var shortNamesRoute = operatorRoute("the short names have no owner on a row: whoever reaches them can point a typed name at any record")

const (
	routeGroupMessaging         routeGroup = "multichat (messaging), mounted in this process"
	routeGroupGoogleMessagesWeb routeGroup = "gmessages-web-bridge's extension API, mounted in this process"
	routeGroupShortNames        routeGroup = "short-name-store (short names), mounted in this process"
)

var messagingRouteSummaries = map[string]string{
	"GET /messaging/health":                                                   "`{\"status\":\"ok\"}`",
	"GET /messaging/inbound-platforms":                                        "Every platform multichat knows (`matrix.KnownPlatforms`), in the order the bridges were added",
	"GET /messaging/contacts":                                                 "Every bridge puppet in Synapse's user list, Telegram contacts merged by phone number",
	"GET /messaging/contacts/unified":                                         "Contacts grouped by people-store person, names from the people records",
	"GET /messaging/contacts/links/sources":                                   "Who may link an account to a person",
	"POST /messaging/contacts/links":                                          "Link a bridge account to a person, or two accounts to one person",
	"POST /messaging/contacts/links/remove":                                   "Take a bridge account off its person, and refuse it to the automatic linkers",
	"POST /messaging/contacts/links/phone-match":                              "Run the phone-number linking pass now",
	"GET /messaging/contacts/tags":                                            "A contact's tags (`contact`)",
	"POST /messaging/contacts/tags":                                           "Tag a contact",
	"DELETE /messaging/contacts/tags":                                         "Take a tag off a contact (`contact`, `tag`)",
	"GET /messaging/contacts/tags/bulk":                                       "Every contact's tags",
	"GET /messaging/tags":                                                     "Every tag",
	"POST /messaging/tags":                                                    "Make a tag",
	"DELETE /messaging/tags":                                                  "Delete a tag and take it off every contact and room (`id`)",
	"GET /messaging/search":                                                   "Messages matching `q` in each room's last 50, grouped by room",
	"GET /messaging/conversations":                                            "Every joined room, from memory, newest first",
	"POST /messaging/conversations/new":                                       "Open a new direct-message room on every call; for starting a conversation, never for sending",
	"POST /messaging/conversations/tags":                                      "Tag a room",
	"DELETE /messaging/conversations/tags":                                    "Take a tag off a room (`room`, `tag`)",
	"GET /messaging/conversations/tags/bulk":                                  "Every room's tags",
	"GET /messaging/conversations/visibility-settings":                        "The auto-hide rule",
	"PUT /messaging/conversations/visibility-settings":                        "Replace the auto-hide rule",
	"GET /messaging/conversations/links":                                      "Every link of rooms that are one conversation",
	"POST /messaging/conversations/links":                                     "Link rooms into one conversation",
	"POST /messaging/conversations/links/remove":                              "Take a room out of its link",
	"GET /messaging/conversations/short-names":                                "Every room's current short name",
	"GET /messaging/conversations/short-names/resolve":                        "What room a short name (`path`) names, the short names module's answer unchanged",
	"GET /messaging/conversations/{room_id}/messages":                         "A room's messages from Synapse, with reactions; `from` pages back",
	"GET /messaging/conversations/{room_id}/members":                          "A room's members",
	"POST /messaging/conversations/{room_id}/send":                            "Send text into a room, as the operator on its platform",
	"POST /messaging/conversations/{room_id}/send-file":                       "Send a file with a caption into a room, as the operator",
	"POST /messaging/conversations/{room_id}/reactions":                       "React to a message, as the operator",
	"DELETE /messaging/conversations/{room_id}/reactions/{reaction_event_id}": "Take back a reaction the operator's Matrix account made",
	"PUT /messaging/conversations/{room_id}/visibility":                       "Hide, show, or leave a room to the auto-hide rule",
	"PUT /messaging/conversations/{room_id}/short-name":                       "Name a room in the short names module",
	"POST /messaging/messages/send":                                           "Send to a person's direct-message room by puppet id, or as a bot account by `account_id`",
	"GET /messaging/accounts":                                                 "The operator's own accounts and the bot accounts, with each bot's connection",
	"GET /messaging/message-store/accounts":                                   "message-store's accounts, passed through as the owner of these chat accounts",
	"GET /messaging/message-store/accounts/{account_id}":                      "One message-store account, passed through",
	"POST /messaging/message-store/accounts/{account_id}/conversations/{conversation_id}/messages": "Send as a bot account into a message-store conversation, and file what was sent",
	"GET /messaging/message-store/conversations":                                                   "message-store's conversations, passed through",
	"GET /messaging/message-store/conversations/{conversation_id}":                                 "One message-store conversation, passed through",
	"GET /messaging/message-store/messages":                                                        "message-store's messages, passed through",
	"GET /messaging/discord-signup-store/auto-reactions":                                           "The Event-Manager bot's reaction rules, passed through to discord-signup-store",
	"POST /messaging/discord-signup-store/auto-reactions":                                          "Make one of the bot's reaction rules, passed through",
	"PATCH /messaging/discord-signup-store/auto-reactions/{id}":                                    "Change one of the bot's reaction rules, passed through",
	"DELETE /messaging/discord-signup-store/auto-reactions/{id}":                                   "Delete one of the bot's reaction rules, passed through",
	"GET /messaging/discord-signup-store/guilds":                                                   "The bot's Discord servers, passed through",
	"GET /messaging/discord-signup-store/guilds/{guild_id}/members/search":                         "Search one server's members, passed through",
	"GET /messaging/awaiting-reply":                                                                "Conversations holding a message the operator has not answered, by person",
	"GET /messaging/awaiting-reply/settings":                                                       "Who and what the awaiting-reply list counts",
	"PUT /messaging/awaiting-reply/settings":                                                       "Replace the awaiting-reply settings",
	"POST /messaging/awaiting-reply/clears":                                                        "Mark a room read up to a message, or dismissed",
	"GET /messaging/auto-reactions":                                                                "Every auto-reaction rule",
	"POST /messaging/auto-reactions":                                                               "Make an auto-reaction rule; it reacts only to messages sent after it",
	"PATCH /messaging/auto-reactions/{id}":                                                         "Change a rule's emoji or switch it on or off",
	"DELETE /messaging/auto-reactions/{id}":                                                        "Delete a rule and its claims",
	"GET /messaging/message-log":                                                                   "Logged messages newest first, by `platform`, `network_id`, `room_id`, `sender_user_id`, `q`, `deleted`, `include_edits`, `before` and `limit`",
	"GET /messaging/message-log/{ref}":                                                             "One logged message by its ref (message_026563)",
	"GET /messaging/discord/status":                                                                "The Discord bridge's account, servers and channels, with logged counts",
	"POST /messaging/discord/direct-messages/open":                                                 "Open the room for a Discord DM the bridge knows, sending nothing",
	"GET /messaging/conversations/{room_id}/image-saving":                                          "Whether a Google Messages room's images are saved, and the ones withheld until the operator approves them",
	"PUT /messaging/conversations/{room_id}/image-saving":                                          "Choose for a Google Messages room: `save`, `ask` (save none until approved) or `default`",
	"PUT /messaging/google-messages/image-saving-settings":                                         "Whether the Google Messages rooms left on `default` save images",
	"POST /messaging/google-messages/withheld-images/{withheld_image_id}/approve":                  "Have the extension read one withheld image from the page and save it",
	"GET /messaging/google-messages/extension-health":                                              "503 with the reason when no Google Messages tab has asked for work in 30 minutes",
	"GET /messaging/google-messages/phone-numbers":                                                 "The phone number mautrix-gmessages records for each puppet",
	"GET /messaging/emoji":                                                                         "The custom emoji catalog, favorites, settings and the Nitro check",
	"POST /messaging/emoji/discord/refresh":                                                        "Fetch the bridged servers' custom emoji with the Event-Manager bot",
	"POST /messaging/emoji/discord/nitro-check":                                                    "Ask Discord, at most once a day, whether the account has Nitro",
	"POST /messaging/emoji/discord/server-sweep":                                                   "List the custom emoji of every other server the account is in, one every 30 seconds",
	"PUT /messaging/emoji/favorites":                                                               "Replace the favorite emoji",
	"PUT /messaging/emoji/settings":                                                                "Replace the emoji settings",
	"GET /messaging/media/{server_name}/{media_id}":                                                "The file behind an mxc:// URI, through Synapse's authenticated media API",
	"POST /messaging/short-names/assign":                                                           "Ask a model for a short name for each room with none, check each and write those that pass; `dry_run=true` writes nothing",
}

var googleMessagesWebRouteSummaries = map[string]string{
	"GET /google-messages-web/health":                                                "`{\"status\":\"ok\"}`, with no token",
	"GET /google-messages-web/extension/package.tar.gz":                              "The extension's files and a config.json naming this server's public address",
	"GET /google-messages-web/extension/version":                                     "The embedded extension's manifest version",
	"POST /google-messages-web/extension/conversations":                              "The conversation list the page shows: ids and names",
	"POST /google-messages-web/extension/messages/unknown":                           "Which of these page message ids are not in Matrix yet, and whether the conversation's images are saved",
	"POST /google-messages-web/extension/messages":                                   "Messages the page shows, posted into each conversation's room once",
	"GET /google-messages-web/extension/work":                                        "Whether the extension is paused, the replies to type, each claimed once, and the approved images to read",
	"POST /google-messages-web/extension/outbox/{outbox_id}/result":                  "How typing a reply ended: sent, failed or unconfirmed",
	"POST /google-messages-web/extension/withheld-images/{withheld_image_id}/result": "The bytes of an image the operator approved, or why the page did not give them",
	"PUT /google-messages-web/extension/tab-report":                                  "What the extension says about its tab each minute, for the health check",
	"POST /google-messages-web/extension/log":                                        "A line for this server's log from the extension",
	"PUT /google-messages-web/extension/pause":                                       "Pause the extension for at most 15 minutes, in memory",
	"GET /google-messages-web/conversations":                                         "Every conversation and its room",
}

var shortNamesRouteSummaries = map[string]string{
	"GET /short-names/health":              "`{status, counts}`",
	"GET /short-names/namespaces":          "Every namespace",
	"GET /short-names/namespaces/{name}":   "One namespace and its reserved first segments",
	"PUT /short-names/namespaces/{name}":   "Make or replace a namespace; reserving a segment a name starts with is 409",
	"GET /short-names/short-names":         "Names by `namespace`, `entity_type`, `entity_id`, `include_superseded`, `limit` and `offset`",
	"GET /short-names/short-names/resolve": "What a `namespace` and `path` name, and that record's current name",
	"GET /short-names/short-names/{id}":    "One name by id (short_name_000001)",
	"POST /short-names/short-names":        "Give a record a name and make it current; a path another record holds is 409",
}

func init() {
	for _, module := range []struct {
		rule      RouteAccessRule
		group     routeGroup
		summaries map[string]string
	}{
		{messagingRoute, routeGroupMessaging, messagingRouteSummaries},
		{googleMessagesWebExtensionRoute, routeGroupGoogleMessagesWeb, googleMessagesWebRouteSummaries},
		{shortNamesRoute, routeGroupShortNames, shortNamesRouteSummaries},
	} {
		for pattern, summary := range module.summaries {
			if _, taken := RouteAccessRules[pattern]; taken {
				panic(fmt.Sprintf("route %s has two access rules", pattern))
			}
			rule := module.rule
			if capability, narrowed := messagingCapabilityRoutes[pattern]; narrowed && module.group == routeGroupMessaging {
				rule = messagingCapabilityRoute(capability)
			}
			RouteAccessRules[pattern] = rule
			if _, taken := routeDescriptions[pattern]; taken {
				panic(fmt.Sprintf("route %s has two descriptions", pattern))
			}
			routeDescriptions[pattern] = routeDescription{module.group, summary}
		}
	}
	for pattern := range messagingCapabilityRoutes {
		if _, summarized := messagingRouteSummaries[pattern]; !summarized {
			panic(fmt.Sprintf("messagingCapabilityRoutes names %s, which is not a multichat route", pattern))
		}
	}
	routeGroupsInReadmeOrder = append(routeGroupsInReadmeOrder, routeGroupMessaging, routeGroupGoogleMessagesWeb, routeGroupShortNames)
}

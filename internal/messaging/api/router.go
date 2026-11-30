package api

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/messaging/bridgedatabases"
	"github.com/kayushkin/llm-bridge-server/internal/messaging/contactlinks"
	"github.com/kayushkin/llm-bridge-server/internal/messaging/people"

	"github.com/kayushkin/llm-bridge-server/internal/messaging/config"
	"github.com/kayushkin/llm-bridge-server/internal/messaging/db"
	"github.com/kayushkin/llm-bridge-server/internal/messaging/discordbridge"
	"github.com/kayushkin/llm-bridge-server/internal/messaging/discordemoji"
	"github.com/kayushkin/llm-bridge-server/internal/messaging/matrix"
	"github.com/kayushkin/llm-bridge-server/internal/messaging/shortnamer"
	"github.com/kayushkin/llm-bridge/servicesettings"
)

type Router struct {
	// bots is nil when multichat holds no bot accounts (MESSAGE_STORE_URL
	// unset); POST /messages/send with an account_id is then a 503.
	bots       BotAccounts
	db         *sql.DB
	matrix     *matrix.Client
	mux        *http.ServeMux
	tgDBPath   string // path to mautrix-telegram SQLite DB (for phone lookups)
	metaDBPath string // path to mautrix-meta SQLite DB (for FB vs IG distinction)
	// discordDBPath is the mautrix-discord SQLite file GET /discord/status
	// reads; empty makes that route a 503 naming DISCORD_DB.
	discordDBPath string
	// discordConfigPath is the bridge's config.yaml, read for its bot's id and
	// command prefix when a send has to open a room for a Discord DM.
	discordConfigPath string
	// people reaches people-store, which owns every person and the accounts
	// attached to them; bridgeDatabases are where the phone-number matcher
	// reads numbers.
	people          people.Client
	bridgeDatabases contactlinks.BridgeDatabases
	// discordEmojiRefresher fetches the bridged servers' custom emoji;
	// discordEmojiTeacher adds one to the bridge before we react with it.
	discordEmojiRefresher discordemoji.Refresher
	discordEmojiTeacher   discordemoji.Teacher
	discordNitroChecker   discordemoji.NitroChecker
	discordServerSweeper  *discordemoji.ServerSweeper

	// llmBridgeURL is where the short-name pass asks a model to name chats.
	// Empty makes POST /short-names/assign a 503 naming the missing setting.
	llmBridgeURL string
	httpClient   *http.Client

	// apiToken is the bearer every route but /auth/login and /health asks
	// for. Empty turns authentication off: see ServeHTTP.
	apiToken        string
	openAIAPIKey    string
	anthropicAPIKey string

	// shortNameAssigner names chats in short-name-store at shortNameStoreURL.
	shortNameAssigner *shortnamer.Assigner
	shortNameStoreURL string

	// messageStoreURL is where message-store answers the /message-store/
	// routes (message_store.go). Empty makes them a 503 naming MESSAGE_STORE_URL.
	messageStoreURL string

	// discordSignupStoreURL is where discord-signup-store answers the
	// /discord-signup-store/ routes. Empty makes them a 503.
	discordSignupStoreURL string

	// settings is what GET /settings describes: every environment variable
	// the server reads.
	settings *servicesettings.Registry
}

// SettingsPath is where servicesettings.Handler is mounted, under the /api
// prefix main strips.
const SettingsPath = "/settings"

// NewRouter panics on a nil settings registry, at boot: the registry is an
// argument rather than an option so that no caller can build a router without
// GET /settings.
func NewRouter(db *sql.DB, matrixClient *matrix.Client, loaded config.Config, settings *servicesettings.Registry) *Router {
	if settings == nil {
		panic("multichat: a settings registry is required; GET /settings describes the service from it")
	}
	r := &Router{
		db:                db,
		matrix:            matrixClient,
		mux:               http.NewServeMux(),
		tgDBPath:          loaded.TelegramBridgeDatabasePath,
		metaDBPath:        loaded.MetaBridgeDatabasePath,
		discordDBPath:     loaded.DiscordBridgeDatabasePath,
		discordConfigPath: loaded.DiscordBridgeConfigPath,
		people:            people.Client{BaseURL: loaded.PeopleStoreURL, HTTPClient: &http.Client{Timeout: 10 * time.Second}},
		bridgeDatabases: contactlinks.BridgeDatabases{
			GoogleMessages: loaded.GoogleMessagesBridgeDatabasePath,
			WhatsApp:       loaded.WhatsAppBridgeDatabasePath,
			Signal:         loaded.SignalBridgeDatabasePath,
			Telegram:       loaded.TelegramBridgeDatabasePath,
		},
		llmBridgeURL:    strings.TrimRight(loaded.LLMBridgeServerURL, "/"),
		httpClient:      &http.Client{Timeout: 10 * time.Second},
		apiToken:        loaded.APIToken,
		openAIAPIKey:    loaded.OpenAIAPIKey,
		anthropicAPIKey: loaded.AnthropicAPIKey,
		settings:        settings,
	}
	r.discordEmojiRefresher = discordemoji.Refresher{
		HTTPClient:        r.httpClient,
		AuthStoreURL:      loaded.AuthStoreURL,
		AuthStoreToken:    loaded.AuthStoreToken,
		BotCredentialID:   loaded.DiscordEmojiBotCredentialID,
		DiscordAPIBaseURL: discordemoji.DiscordAPIBaseURL,
	}
	r.discordServerSweeper = &discordemoji.ServerSweeper{
		HTTPClient: r.httpClient, DiscordAPIBaseURL: discordemoji.DiscordAPIBaseURL,
		Interval: discordemoji.ServerSweepInterval, StaleAfter: discordemoji.ServerSweepStaleAfter,
		Now: time.Now, Sleep: time.Sleep,
	}
	r.discordNitroChecker = discordemoji.NitroChecker{HTTPClient: r.httpClient, DiscordAPIBaseURL: discordemoji.DiscordAPIBaseURL}
	r.discordEmojiTeacher = discordemoji.Teacher{HTTPClient: r.httpClient, CDNBaseURL: discordemoji.DiscordCDNBaseURL, Now: time.Now}
	r.shortNameStoreURL = loaded.ShortNameStoreURL
	r.messageStoreURL = strings.TrimRight(loaded.MessageStoreURL, "/")
	r.discordSignupStoreURL = strings.TrimRight(loaded.DiscordSignupStoreURL, "/")
	r.shortNameAssigner = &shortnamer.Assigner{
		Store: shortnamer.StoreClient{BaseURL: loaded.ShortNameStoreURL, HTTPClient: r.httpClient},
		Model: shortnamer.OneShotModel{
			BridgeURL:          r.llmBridgeURL,
			ServiceTokenHeader: shortnamer.BridgeServiceTokenHeader,
			ServiceToken:       loaded.LLMBridgeServiceToken,
			ModelRole:          loaded.ShortNamerModelRole,
			MaxTokens:          shortNamerMaxTokens,
			// One call names 40 rooms, and the bridge may try a second model.
			HTTPClient: &http.Client{Timeout: 5 * time.Minute},
		},
		ModelRole: loaded.ShortNamerModelRole,
	}
	r.setupRoutes()
	return r
}

func (r *Router) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
	if req.Method == "OPTIONS" {
		return
	}

	// Token auth — skip for login and health
	if req.URL.Path != "/auth/login" && req.URL.Path != "/health" {
		authToken := r.apiToken
		if authToken != "" {
			token := ""
			if auth := req.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
				token = strings.TrimPrefix(auth, "Bearer ")
			}
			if token == "" {
				if c, err := req.Cookie("multichat_token"); err == nil {
					token = c.Value
				}
			}
			if token != authToken {
				r.writeError(w, 401, "Unauthorized")
				return
			}
		}
	}

	r.mux.ServeHTTP(w, req)
}

func (r *Router) setupRoutes() {
	r.mux.HandleFunc("/health", r.healthHandler)
	r.mux.HandleFunc("/contacts", r.contactsHandler)
	r.mux.HandleFunc("/search", r.searchHandler)
	r.mux.HandleFunc("/tags", r.tagsHandler)
	r.mux.HandleFunc("/contacts/tags", r.contactTagsHandler)
	r.mux.HandleFunc("/contacts/tags/bulk", r.bulkContactTagsHandler)
	r.mux.HandleFunc("/conversations", r.conversationsHandler)
	r.mux.HandleFunc("/conversations/new", r.newConversationHandler)
	r.mux.HandleFunc("/conversations/tags", r.conversationTagsHandler)
	r.mux.HandleFunc("/conversations/tags/bulk", r.bulkConversationTagsHandler)
	r.mux.HandleFunc("/conversations/visibility-settings", r.conversationVisibilitySettingsHandler)
	r.mux.HandleFunc("/conversations/links", r.conversationLinksHandler)
	r.mux.HandleFunc("/conversations/links/remove", r.unlinkConversationHandler)
	r.mux.HandleFunc("/conversations/short-names", r.roomShortNamesHandler)
	r.mux.HandleFunc("/conversations/short-names/resolve", r.resolveRoomShortNameHandler)
	r.mux.HandleFunc("/conversations/", r.conversationSubHandler)
	r.mux.HandleFunc("/messages/send", r.sendDirectMessageHandler)
	r.mux.HandleFunc("/accounts", r.accountsHandler)
	r.mux.HandleFunc(messageStoreMount, r.messageStoreHandler)
	r.mux.HandleFunc(discordSignupStoreMount, r.discordSignupStoreHandler)
	r.mux.HandleFunc("/awaiting-reply", r.awaitingReplyHandler)
	r.mux.HandleFunc("/awaiting-reply/settings", r.awaitingReplySettingsHandler)
	r.mux.HandleFunc("/awaiting-reply/clears", r.awaitingReplyClearsHandler)
	r.mux.HandleFunc("/auto-reactions", r.autoReactionsHandler)
	r.mux.HandleFunc("/auto-reactions/", r.autoReactionHandler)
	r.mux.HandleFunc("/inbound-platforms", r.inboundPlatformsHandler)
	r.mux.HandleFunc("/message-log", r.messageLogHandler)
	r.mux.HandleFunc("/message-log/", r.loggedMessageHandler)
	r.mux.HandleFunc("/discord/status", r.discordStatusHandler)
	r.mux.HandleFunc("/google-messages/phone-numbers", r.googleMessagesPhoneNumbersHandler)
	r.mux.HandleFunc("/discord/direct-messages/open", r.openDiscordDirectMessageHandler)
	r.mux.HandleFunc("/emoji", r.emojiHandler)
	r.mux.HandleFunc("/emoji/discord/refresh", r.refreshDiscordEmojiHandler)
	r.mux.HandleFunc("/emoji/favorites", r.emojiFavoritesHandler)
	r.mux.HandleFunc("/emoji/settings", r.emojiSettingsHandler)
	r.mux.HandleFunc("/emoji/discord/nitro-check", r.discordNitroCheckHandler)
	r.mux.HandleFunc("/emoji/discord/server-sweep", r.discordServerSweepHandler)
	r.mux.HandleFunc("/media/", r.mediaHandler)
	r.mux.HandleFunc("/short-names/assign", r.assignShortNamesHandler)
	r.setupContactLinkRoutes()
	// Behind the same bearer as every other route. Nothing is Editable, so
	// PUT /settings/{key} is not mounted and answers 404.
	r.mux.Handle(SettingsPath, servicesettings.Handler(r.settings, SettingsPath))
}

func (r *Router) healthHandler(w http.ResponseWriter, req *http.Request) {
	r.writeJSON(w, map[string]string{"status": "ok"})
}

func (r *Router) contactsHandler(w http.ResponseWriter, req *http.Request) {
	if r.matrix == nil {
		r.writeError(w, 503, "Matrix client not configured")
		return
	}
	contacts, err := r.matrix.ListContacts()
	if err != nil {
		r.writeError(w, 500, err.Error())
		return
	}

	// Load Telegram phone numbers for merging
	tgPhones := map[string]string{}    // phone -> telegram display name
	tgIDToPhone := map[string]string{} // telegram ID -> phone
	if r.tgDBPath != "" {
		if tgDB, err := bridgedatabases.OpenReadOnly(r.tgDBPath); err == nil {
			rows, _ := tgDB.Query("SELECT id, displayname, phone FROM puppet WHERE phone IS NOT NULL AND phone != ''")
			if rows != nil {
				for rows.Next() {
					var id int64
					var name, phone string
					rows.Scan(&id, &name, &phone)
					name = strings.TrimSuffix(name, " (Telegram)")
					tgPhones[phone] = name
					tgIDToPhone[strconv.FormatInt(id, 10)] = phone
				}
				rows.Close()
			}
			tgDB.Close()
		}
	}

	// Index telegram contacts by phone
	tgByPhone := map[string]*matrix.Contact{}
	for i := range contacts {
		if contacts[i].Platform == "telegram" {
			if phone, ok := tgIDToPhone[contacts[i].TelegramID]; ok {
				contacts[i].Phone = phone
				tgByPhone[phone] = &contacts[i]
			}
		}
	}

	// Merge: for WhatsApp contacts whose phone matches a Telegram contact, merge them
	var merged []matrix.Contact
	waPhonesSeen := map[string]bool{}
	for _, c := range contacts {
		if c.Platform == "whatsapp" {
			phone := c.TelegramID // WhatsApp ID is the phone number
			if tgContact, ok := tgByPhone[phone]; ok {
				// Already have this person from Telegram with a better name
				tgContact.Platforms = append(tgContact.Platforms, "whatsapp")
				waPhonesSeen[phone] = true
				continue
			}
			waPhonesSeen[phone] = true
			// Use telegram phone book name if available
			if name, ok := tgPhones[phone]; ok && name != "" {
				c.DisplayName = name
			}
			c.Phone = phone
		}
		merged = append(merged, c)
	}

	// Resolve meta contacts to facebook/instagram using meta bridge DB
	if r.metaDBPath != "" {
		if metaDB, err := bridgedatabases.OpenReadOnly(r.metaDBPath); err == nil {
			// Map login ID → platform
			loginPlatform := map[string]string{}
			rows, _ := metaDB.Query(`SELECT id, json_extract(metadata, '$.platform') FROM user_login`)
			if rows != nil {
				for rows.Next() {
					var id, platform string
					rows.Scan(&id, &platform)
					loginPlatform[id] = platform
				}
				rows.Close()
			}
			// Build map: other_user_id → platform (via portal → receiver → login)
			ghostPlatform := map[string]string{}
			rows, _ = metaDB.Query(`SELECT p.other_user_id, json_extract(ul.metadata, '$.platform') FROM portal p JOIN user_login ul ON p.receiver = ul.id WHERE p.other_user_id IS NOT NULL`)
			if rows != nil {
				for rows.Next() {
					var ghostID, platform string
					rows.Scan(&ghostID, &platform)
					ghostPlatform[ghostID] = platform
				}
				rows.Close()
			}
			metaDB.Close()

			for i := range merged {
				if merged[i].Platform == "meta" {
					id := merged[i].TelegramID
					if p, ok := loginPlatform[id]; ok {
						merged[i].Platform = p
					} else if p, ok := ghostPlatform[id]; ok {
						merged[i].Platform = p
					} else {
						// Default unresolved meta contacts to facebook (primary account)
						merged[i].Platform = "facebook"
					}
				}
			}
		}
	}

	// Set platforms for non-merged contacts
	for i := range merged {
		if len(merged[i].Platforms) == 0 {
			merged[i].Platforms = []string{merged[i].Platform}
		}
	}

	r.writeJSON(w, merged)
}

func (r *Router) conversationsHandler(w http.ResponseWriter, req *http.Request) {
	if r.matrix == nil {
		r.writeError(w, 503, "Matrix client not configured")
		return
	}
	convos, err := r.listConversations()
	if err != nil {
		r.writeError(w, 500, err.Error())
		return
	}
	if err := r.markHiddenConversations(convos); err != nil {
		r.writeError(w, 500, err.Error())
		return
	}
	r.writeJSON(w, convos)
}

// listConversations reads the conversation list with what the bridge
// databases say now: which Meta rooms are Facebook or Instagram, and which
// Discord rooms are direct messages.
func (r *Router) listConversations() ([]matrix.Conversation, error) {
	// Build meta platform map from bridge DB
	var metaPlatforms matrix.MetaPlatformMap
	if r.metaDBPath != "" {
		if metaDB, err := bridgedatabases.OpenReadOnly(r.metaDBPath); err == nil {
			metaPlatforms = make(matrix.MetaPlatformMap)
			// Map login ID → platform
			loginPlatform := map[string]string{}
			rows, _ := metaDB.Query(`SELECT id, json_extract(metadata, '$.platform') FROM user_login`)
			if rows != nil {
				for rows.Next() {
					var id, platform string
					rows.Scan(&id, &platform)
					loginPlatform[id] = platform
				}
				rows.Close()
			}
			// Map portal mxid → platform via receiver (DMs)
			rows, _ = metaDB.Query(`SELECT mxid, receiver FROM portal WHERE mxid IS NOT NULL AND receiver != ''`)
			if rows != nil {
				for rows.Next() {
					var mxid, receiver string
					rows.Scan(&mxid, &receiver)
					if p, ok := loginPlatform[receiver]; ok {
						metaPlatforms[mxid] = p
					}
				}
				rows.Close()
			}
			// Fallback for groups (empty receiver) — use user_portal login_id
			rows, _ = metaDB.Query(`SELECT p.mxid, up.login_id FROM portal p JOIN user_portal up ON p.id = up.portal_id AND p.receiver = up.portal_receiver WHERE p.mxid IS NOT NULL AND p.receiver = ''`)
			if rows != nil {
				for rows.Next() {
					var mxid, loginID string
					rows.Scan(&mxid, &loginID)
					if _, exists := metaPlatforms[mxid]; !exists {
						if p, ok := loginPlatform[loginID]; ok {
							metaPlatforms[mxid] = p
						}
					}
				}
				rows.Close()
			}
			metaDB.Close()
		}
	}

	discordPortals, err := r.discordPortals()
	if err != nil {
		return nil, err
	}

	return r.matrix.ListConversations(metaPlatforms, discordPortals)
}

// discordPortals reads the Discord bridge's rooms from DISCORD_DB: each
// room's channel, and which are DMs. nil when no bridge database is set.
func (r *Router) discordPortals() (map[string]matrix.DiscordPortal, error) {
	if r.discordDBPath == "" {
		return nil, nil
	}
	bridge, err := discordbridge.Open(r.discordDBPath)
	if err != nil {
		return nil, err
	}
	defer bridge.Close()
	portals, err := discordbridge.PortalsByRoomID(bridge)
	if err != nil {
		return nil, fmt.Errorf("read Discord rooms from DISCORD_DB: %w", err)
	}
	return portals, nil
}

func (r *Router) newConversationHandler(w http.ResponseWriter, req *http.Request) {
	if req.Method != "POST" {
		r.writeError(w, 405, "Method not allowed")
		return
	}
	if r.matrix == nil {
		r.writeError(w, 503, "Matrix client not configured")
		return
	}
	var body struct {
		UserID string `json:"user_id"`
	}
	if err := json.NewDecoder(req.Body).Decode(&body); err != nil || body.UserID == "" {
		r.writeError(w, 400, "Missing user_id")
		return
	}
	roomID, err := r.matrix.CreateDM(body.UserID)
	if err != nil {
		r.writeError(w, 500, err.Error())
		return
	}
	r.writeJSON(w, map[string]string{"room_id": roomID})
}

func (r *Router) conversationSubHandler(w http.ResponseWriter, req *http.Request) {
	path := strings.TrimPrefix(req.URL.Path, "/conversations/")
	parts := strings.SplitN(path, "/", 2)
	if len(parts) < 2 {
		r.writeError(w, 404, "Not found")
		return
	}
	roomID := parts[0]
	action := parts[1]

	switch {
	case action == "messages":
		r.messagesHandler(w, req, roomID)
	case action == "members":
		r.membersHandler(w, req, roomID)
	case action == "send":
		r.sendHandler(w, req, roomID)
	case action == "reactions":
		r.postReactionHandler(w, req, roomID)
	case strings.HasPrefix(action, "reactions/"):
		r.takeBackReactionHandler(w, req, roomID, strings.TrimPrefix(action, "reactions/"))
	case action == "send-file":
		r.sendFileHandler(w, req, roomID)
	case action == "visibility":
		r.conversationVisibilityHandler(w, req, roomID)
	case action == "short-name":
		r.roomShortNameHandler(w, req, roomID)
	default:
		r.writeError(w, 404, "Not found")
	}
}

func (r *Router) membersHandler(w http.ResponseWriter, req *http.Request, roomID string) {
	if r.matrix == nil {
		r.writeError(w, 503, "Matrix client not configured")
		return
	}
	members, err := r.matrix.GetRoomMembers(roomID)
	if err != nil {
		r.writeError(w, 500, err.Error())
		return
	}
	r.writeJSON(w, members)
}

func (r *Router) sendHandler(w http.ResponseWriter, req *http.Request, roomID string) {
	if req.Method != "POST" {
		r.writeError(w, 405, "Method not allowed")
		return
	}
	if r.matrix == nil {
		r.writeError(w, 503, "Matrix client not configured")
		return
	}
	var body struct {
		Body string `json:"body"`
	}
	if err := json.NewDecoder(req.Body).Decode(&body); err != nil || body.Body == "" {
		r.writeError(w, 400, "Missing body")
		return
	}
	eventID, err := r.matrix.SendMessage(roomID, body.Body)
	if err != nil {
		r.writeError(w, 500, err.Error())
		return
	}
	r.writeJSON(w, map[string]string{"event_id": eventID})
}

func (r *Router) messagesHandler(w http.ResponseWriter, req *http.Request, roomID string) {
	if r.matrix == nil {
		r.writeError(w, 503, "Matrix client not configured")
		return
	}

	limit := 50
	if l := req.URL.Query().Get("limit"); l != "" {
		if n, err := strconv.Atoi(l); err == nil && n > 0 && n <= 200 {
			limit = n
		}
	}
	from := req.URL.Query().Get("from")

	page, err := r.matrix.GetMessagePage(roomID, limit, from)
	if err != nil {
		r.writeError(w, 500, err.Error())
		return
	}
	eventIDs := make([]string, len(page.Messages))
	for i, m := range page.Messages {
		eventIDs[i] = m.EventID
	}
	own, err := r.ownSenders()
	if err != nil {
		r.writeError(w, 502, err.Error())
		return
	}
	reactions, err := db.ReactionsTo(r.db, eventIDs, own)
	if err != nil {
		r.writeError(w, 500, err.Error())
		return
	}
	out := conversationMessagePage{End: page.End, HasMore: page.HasMore}
	if page.Messages != nil {
		out.Messages = make([]conversationMessage, len(page.Messages))
		for i, m := range page.Messages {
			groups := reactions[m.EventID]
			if groups == nil {
				groups = []db.MessageReactionGroup{}
			}
			out.Messages[i] = conversationMessage{Message: m, Reactions: groups}
		}
	}
	r.writeJSON(w, out)
}

// conversationMessage is one message of GET /conversations/{room_id}/messages:
// the Matrix event and its current reactions from the reaction log (only
// those logged since the log began).
type conversationMessage struct {
	matrix.Message
	Reactions []db.MessageReactionGroup `json:"reactions"`
}

// conversationMessagePage is matrix.MessagePage with each message's reactions.
type conversationMessagePage struct {
	Messages []conversationMessage `json:"messages"`
	End      string                `json:"end,omitempty"`
	HasMore  bool                  `json:"has_more"`
}

func (r *Router) writeJSON(w http.ResponseWriter, data interface{}) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(data)
}

func (r *Router) writeError(w http.ResponseWriter, code int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"error": message})
}

// loadMetaPlatforms builds a map of Matrix room IDs to platform names from the meta bridge DB
func (r *Router) loadMetaPlatforms() matrix.MetaPlatformMap {
	if r.metaDBPath == "" {
		return nil
	}
	metaDB, err := bridgedatabases.OpenReadOnly(r.metaDBPath)
	if err != nil {
		return nil
	}
	defer metaDB.Close()
	metaPlatforms := make(matrix.MetaPlatformMap)
	loginPlatform := map[string]string{}
	rows, _ := metaDB.Query(`SELECT id, json_extract(metadata, '$.platform') FROM user_login`)
	if rows != nil {
		for rows.Next() {
			var id, platform string
			rows.Scan(&id, &platform)
			loginPlatform[id] = platform
		}
		rows.Close()
	}
	rows, _ = metaDB.Query(`SELECT mxid, receiver FROM portal WHERE mxid IS NOT NULL AND receiver != ''`)
	if rows != nil {
		for rows.Next() {
			var mxid, receiver string
			rows.Scan(&mxid, &receiver)
			if p, ok := loginPlatform[receiver]; ok {
				metaPlatforms[mxid] = p
			}
		}
		rows.Close()
	}
	rows, _ = metaDB.Query(`SELECT p.mxid, up.login_id FROM portal p JOIN user_portal up ON p.id = up.portal_id AND p.receiver = up.portal_receiver WHERE p.mxid IS NOT NULL AND p.receiver = ''`)
	if rows != nil {
		for rows.Next() {
			var mxid, loginID string
			rows.Scan(&mxid, &loginID)
			if _, exists := metaPlatforms[mxid]; !exists {
				if p, ok := loginPlatform[loginID]; ok {
					metaPlatforms[mxid] = p
				}
			}
		}
		rows.Close()
	}
	return metaPlatforms
}

// --- New features: stats, search, alerts, AI summary, unified contacts, escalation ---

func (r *Router) searchHandler(w http.ResponseWriter, req *http.Request) {
	q := strings.ToLower(strings.TrimSpace(req.URL.Query().Get("q")))
	if q == "" {
		r.writeError(w, 400, "q parameter required")
		return
	}
	convos, _ := r.matrix.ListConversations(r.loadMetaPlatforms(), nil)
	type Result struct {
		RoomID   string `json:"room_id"`
		RoomName string `json:"room_name"`
		Platform string `json:"platform"`
		Sender   string `json:"sender_name"`
		Body     string `json:"body"`
		Time     int64  `json:"timestamp"`
		EventID  string `json:"event_id"`
	}
	type Group struct {
		RoomID   string   `json:"room_id"`
		RoomName string   `json:"room_name"`
		Platform string   `json:"platform"`
		Results  []Result `json:"results"`
	}
	groupMap := map[string]*Group{}
	for _, c := range convos {
		msgs, err := r.matrix.GetMessages(c.RoomID, 50)
		if err != nil {
			continue
		}
		for _, m := range msgs {
			if strings.Contains(strings.ToLower(m.Body), q) {
				if _, ok := groupMap[c.RoomID]; !ok {
					groupMap[c.RoomID] = &Group{RoomID: c.RoomID, RoomName: c.Name, Platform: c.Platform}
				}
				groupMap[c.RoomID].Results = append(groupMap[c.RoomID].Results, Result{
					RoomID: c.RoomID, RoomName: c.Name, Platform: c.Platform,
					Sender: m.SenderName, Body: m.Body, Time: m.Timestamp, EventID: m.EventID,
				})
			}
		}
	}
	groups := make([]Group, 0, len(groupMap))
	total := 0
	for _, g := range groupMap {
		groups = append(groups, *g)
		total += len(g.Results)
	}
	r.writeJSON(w, map[string]interface{}{"groups": groups, "total": total, "query": q})
}

// --- AI API helpers ---

// --- Tags ---

// GET /tags — list all tags
// POST /tags — create a tag { name, color? }
// DELETE /tags?id=N — delete a tag
func (r *Router) tagsHandler(w http.ResponseWriter, req *http.Request) {
	switch req.Method {
	case "GET":
		rows, err := r.db.Query(`SELECT id, name, color FROM tags ORDER BY name`)
		if err != nil {
			r.writeError(w, 500, err.Error())
			return
		}
		defer rows.Close()
		type Tag struct {
			ID    int64  `json:"id"`
			Name  string `json:"name"`
			Color string `json:"color"`
		}
		var tags []Tag
		for rows.Next() {
			var t Tag
			rows.Scan(&t.ID, &t.Name, &t.Color)
			tags = append(tags, t)
		}
		if tags == nil {
			tags = []Tag{}
		}
		r.writeJSON(w, tags)

	case "POST":
		var body struct {
			Name  string `json:"name"`
			Color string `json:"color"`
		}
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil || body.Name == "" {
			r.writeError(w, 400, "name required")
			return
		}
		if body.Color == "" {
			body.Color = "#f5d40c"
		}
		id, err := db.CreateTag(r.db, body.Name, body.Color)
		if errors.Is(err, db.ErrTagExists) {
			r.writeError(w, 409, "Tag already exists")
			return
		}
		if err != nil {
			r.writeError(w, 500, err.Error())
			return
		}
		r.writeJSON(w, map[string]interface{}{"id": id, "name": body.Name, "color": body.Color})

	case "DELETE":
		id := req.URL.Query().Get("id")
		if id == "" {
			r.writeError(w, 400, "id required")
			return
		}
		tagID, err := strconv.ParseInt(id, 10, 64)
		if err != nil {
			r.writeError(w, 400, "id must be a number")
			return
		}
		if err := db.DeleteTagAndAssignments(r.db, tagID); err != nil {
			r.writeError(w, 500, err.Error())
			return
		}
		r.writeJSON(w, map[string]string{"status": "deleted"})

	default:
		r.writeError(w, 405, "Method not allowed")
	}
}

// GET /contacts/tags?contact=USER_ID — get tags for a contact
// POST /contacts/tags — assign tag { contact_user_id, tag_id }
// DELETE /contacts/tags?contact=USER_ID&tag=TAG_ID — remove tag from contact
func (r *Router) contactTagsHandler(w http.ResponseWriter, req *http.Request) {
	switch req.Method {
	case "GET":
		contactID := req.URL.Query().Get("contact")
		if contactID == "" {
			r.writeError(w, 400, "contact required")
			return
		}
		rows, err := r.db.Query(`SELECT t.id, t.name, t.color FROM tags t JOIN contact_tags ct ON t.id = ct.tag_id WHERE ct.contact_user_id = $1 ORDER BY t.name`, contactID)
		if err != nil {
			r.writeError(w, 500, err.Error())
			return
		}
		defer rows.Close()
		type Tag struct {
			ID    int64  `json:"id"`
			Name  string `json:"name"`
			Color string `json:"color"`
		}
		var tags []Tag
		for rows.Next() {
			var t Tag
			rows.Scan(&t.ID, &t.Name, &t.Color)
			tags = append(tags, t)
		}
		if tags == nil {
			tags = []Tag{}
		}
		r.writeJSON(w, tags)

	case "POST":
		var body struct {
			ContactUserID string `json:"contact_user_id"`
			TagID         int64  `json:"tag_id"`
		}
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil || body.ContactUserID == "" || body.TagID == 0 {
			r.writeError(w, 400, "contact_user_id and tag_id required")
			return
		}
		_, err := r.db.Exec(`INSERT INTO contact_tags (contact_user_id, tag_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`, body.ContactUserID, body.TagID)
		if err != nil {
			r.writeError(w, 500, err.Error())
			return
		}
		r.writeJSON(w, map[string]string{"status": "assigned"})

	case "DELETE":
		contactID := req.URL.Query().Get("contact")
		tagID := req.URL.Query().Get("tag")
		if contactID == "" || tagID == "" {
			r.writeError(w, 400, "contact and tag required")
			return
		}
		r.db.Exec(`DELETE FROM contact_tags WHERE contact_user_id = $1 AND tag_id = $2`, contactID, tagID)
		r.writeJSON(w, map[string]string{"status": "removed"})

	default:
		r.writeError(w, 405, "Method not allowed")
	}
}

// bulkContactTagsHandler returns ALL contact→tag mappings in one call
// GET /contacts/tags/bulk → { "contact_user_id": [tag1, tag2], ... }
func (r *Router) bulkContactTagsHandler(w http.ResponseWriter, req *http.Request) {
	rows, err := r.db.Query(`SELECT ct.contact_user_id, t.id, t.name, t.color FROM contact_tags ct JOIN tags t ON ct.tag_id = t.id ORDER BY ct.contact_user_id, t.name`)
	if err != nil {
		r.writeError(w, 500, err.Error())
		return
	}
	defer rows.Close()
	type Tag struct {
		ID    int64  `json:"id"`
		Name  string `json:"name"`
		Color string `json:"color"`
	}
	result := map[string][]Tag{}
	for rows.Next() {
		var contactID string
		var t Tag
		rows.Scan(&contactID, &t.ID, &t.Name, &t.Color)
		result[contactID] = append(result[contactID], t)
	}
	r.writeJSON(w, result)
}

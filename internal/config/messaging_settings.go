package config

import (
	"github.com/kayushkin/llm-bridge/msg"
	"github.com/kayushkin/llm-bridge/servicesettings"
)

// Keys of multichat's and gmessages-web-bridge's settings in this server, and
// short-name-store's (which has none of its own). multichat keeps its records
// in the messaging module, gmessages-web-bridge in google_messages_web and
// the short names in short_names, all of database.postgres_url. Synapse and
// the mautrix bridges run outside, in Docker; these say where. Each is read
// once, at start; messaging.background_work.enabled is stored, so a change
// to it applies at the next start.
const (
	SettingMessagingSynapseURL                       = "messaging.synapse_url"
	SettingMessagingMatrixToken                      = "messaging.matrix_token"
	SettingMessagingOwnerPrincipalID                 = "messaging.owner_principal_id"
	SettingMessagingBackgroundWorkEnabled            = "messaging.background_work.enabled"
	SettingMessagingSendingEnabled                   = "messaging.sending.enabled"
	SettingMessagingTelegramBridgeDatabasePath       = "messaging.telegram_bridge_database_path"
	SettingMessagingTelegramSelfUserID               = "messaging.telegram_self_user_id"
	SettingMessagingMetaBridgeDatabasePath           = "messaging.meta_bridge_database_path"
	SettingMessagingDiscordBridgeDatabasePath        = "messaging.discord_bridge_database_path"
	SettingMessagingDiscordBridgeConfigPath          = "messaging.discord_bridge_config_path"
	SettingMessagingWhatsAppBridgeDatabasePath       = "messaging.whatsapp_bridge_database_path"
	SettingMessagingGoogleMessagesBridgeDatabasePath = "messaging.google_messages_bridge_database_path"
	SettingMessagingSignalBridgeDatabasePath         = "messaging.signal_bridge_database_path"
	SettingMessagingDiscordEmojiBotCredentialID      = "messaging.discord_emoji_bot_credential_id"
	SettingMessagingShortNamerModelRole              = "messaging.short_namer_model_role"
	SettingMessagingDiscordSignupStoreURL            = "messaging.discord_signup_store_url"

	SettingGoogleMessagesWebAppserviceListenAddress = "google_messages_web.appservice_listen_address"
	SettingGoogleMessagesWebHomeserverURL           = "google_messages_web.homeserver_url"
	SettingGoogleMessagesWebHomeserverDomain        = "google_messages_web.homeserver_domain"
	SettingGoogleMessagesWebOperatorMatrixUserID    = "google_messages_web.operator_matrix_user_id"
	SettingGoogleMessagesWebPublicBaseURL           = "google_messages_web.public_base_url"
	SettingGoogleMessagesWebAppserviceToken         = "google_messages_web.appservice_token"
	SettingGoogleMessagesWebHomeserverToken         = "google_messages_web.homeserver_token"
	SettingGoogleMessagesWebExtensionToken          = "google_messages_web.extension_token"
)

// The secrets of these settings, which never reach a process this server
// spawns: the Matrix token acts as the operator on every bridged platform,
// and the appservice and extension tokens can post texts as anyone in the
// Google Messages rooms and read what the operator sends.
const (
	MessagingMatrixTokenEnvironmentVariable             = "LLMBRIDGE_MESSAGING_MATRIX_TOKEN"
	GoogleMessagesWebAppserviceTokenEnvironmentVariable = "LLMBRIDGE_GOOGLE_MESSAGES_WEB_APPSERVICE_TOKEN"
	GoogleMessagesWebHomeserverTokenEnvironmentVariable = "LLMBRIDGE_GOOGLE_MESSAGES_WEB_HOMESERVER_TOKEN"
	GoogleMessagesWebExtensionTokenEnvironmentVariable  = "LLMBRIDGE_GOOGLE_MESSAGES_WEB_EXTENSION_TOKEN"
)

// messagingSecretEnvironmentVariableNames are the secrets above.
func messagingSecretEnvironmentVariableNames() []string {
	return []string{MessagingMatrixTokenEnvironmentVariable, GoogleMessagesWebAppserviceTokenEnvironmentVariable,
		GoogleMessagesWebHomeserverTokenEnvironmentVariable, GoogleMessagesWebExtensionTokenEnvironmentVariable}
}

// messagingSettingDefinitions declares the settings above.
func messagingSettingDefinitions() []servicesettings.Definition {
	const (
		wiring   = msg.ServiceSettingKindWiring
		path     = msg.ServiceSettingKindPath
		secret   = msg.ServiceSettingKindSecret
		behavior = msg.ServiceSettingKindBehavior
		text     = msg.ServiceSettingValueTypeString
		boolean  = msg.ServiceSettingValueTypeBoolean
	)
	return []servicesettings.Definition{
		{Key: SettingMessagingSynapseURL, EnvironmentVariable: "LLMBRIDGE_MESSAGING_SYNAPSE_URL", Kind: wiring, ValueType: text,
			Description: "Synapse's client API, which multichat reads and sends through. Empty leaves multichat off: /messaging/ answers 503 messaging_off. Set, messaging.matrix_token and messaging.owner_principal_id are required. Was multichat's SYNAPSE_URL."},
		{Key: SettingMessagingMatrixToken, EnvironmentVariable: MessagingMatrixTokenEnvironmentVariable, Kind: secret, ValueType: text,
			Description: "The access token of the Matrix account the bridges are logged in as, which multichat acts as. Whoever holds it reads and sends as the operator on every bridged platform. Was multichat's MATRIX_TOKEN."},
		{Key: SettingMessagingOwnerPrincipalID, EnvironmentVariable: "LLMBRIDGE_MESSAGING_OWNER_PRINCIPAL_ID", Kind: wiring, ValueType: text,
			Description: "The principal whose chat accounts these are: multichat reads and writes the people records and message-store's records as this principal. principal-store's id (principal_000001)."},
		{Key: SettingMessagingBackgroundWorkEnabled, EnvironmentVariable: "LLMBRIDGE_MESSAGING_BACKGROUND_WORK_ENABLED", Kind: behavior, ValueType: boolean, Editable: true, Default: "false",
			Description: "Whether multichat's background work runs: the sync worker (it logs every message, accepts bridge invites, invites bridge bots and keeps each message a person sends in incoming_messages), the auto-reactor, the bot accounts' Discord connections and the linking passes. Off, the routes answer and the conversation list is kept, and nothing writes to Matrix or connects to Discord. Off by default, since it needs messaging.synapse_url and the Matrix stack; turning it on is refused while messaging.sending.enabled is off. Read at start: a change applies at the next restart."},
		{Key: SettingMessagingSendingEnabled, EnvironmentVariable: "LLMBRIDGE_MESSAGING_SENDING_ENABLED", Kind: behavior, ValueType: boolean, Default: "true",
			Description: "Whether multichat may change anything on Synapse: send a message or file, react, redact, open a room or join one. Off, every such request is refused in this process before it leaves, and the route that asked answers the error; reading conversations and messages still works. Off is for a server that reads the operator's chats beside another that sends, such as a landing rehearsal; background work needs it on."},
		{Key: SettingMessagingTelegramBridgeDatabasePath, EnvironmentVariable: "LLMBRIDGE_MESSAGING_TELEGRAM_BRIDGE_DATABASE_PATH", Kind: path, ValueType: text,
			Description: "mautrix-telegram's SQLite file, read for phone numbers. Was TELEGRAM_DB."},
		{Key: SettingMessagingTelegramSelfUserID, EnvironmentVariable: "LLMBRIDGE_MESSAGING_TELEGRAM_SELF_USER_ID", Kind: behavior, ValueType: text,
			Description: "Our own Telegram user id: the bridge does not record which puppet is us. Was TELEGRAM_SELF_USER_ID."},
		{Key: SettingMessagingMetaBridgeDatabasePath, EnvironmentVariable: "LLMBRIDGE_MESSAGING_META_BRIDGE_DATABASE_PATH", Kind: path, ValueType: text,
			Description: "mautrix-meta's SQLite file, read for our own login and Messenger against Instagram. Was META_DB."},
		{Key: SettingMessagingDiscordBridgeDatabasePath, EnvironmentVariable: "LLMBRIDGE_MESSAGING_DISCORD_BRIDGE_DATABASE_PATH", Kind: path, ValueType: text,
			Description: "mautrix-discord's SQLite file: portals, message ids, the account and emoji. multichat writes one table of it (discord_file) to teach the bridge an emoji, so it must be writable by this server's user. Was DISCORD_DB."},
		{Key: SettingMessagingDiscordBridgeConfigPath, EnvironmentVariable: "LLMBRIDGE_MESSAGING_DISCORD_BRIDGE_CONFIG_PATH", Kind: path, ValueType: text,
			Description: "mautrix-discord's config.yaml, read for its bot and command prefix when a send opens a room for a Discord DM. Was DISCORD_CONFIG."},
		{Key: SettingMessagingWhatsAppBridgeDatabasePath, EnvironmentVariable: "LLMBRIDGE_MESSAGING_WHATSAPP_BRIDGE_DATABASE_PATH", Kind: path, ValueType: text,
			Description: "mautrix-whatsapp's SQLite file, read for our own ids and phone numbers. Was WHATSAPP_DB."},
		{Key: SettingMessagingGoogleMessagesBridgeDatabasePath, EnvironmentVariable: "LLMBRIDGE_MESSAGING_GOOGLE_MESSAGES_BRIDGE_DATABASE_PATH", Kind: path, ValueType: text,
			Description: "mautrix-gmessages' SQLite file, read for our own participant ids and phone numbers. Was GMESSAGES_DB."},
		{Key: SettingMessagingSignalBridgeDatabasePath, EnvironmentVariable: "LLMBRIDGE_MESSAGING_SIGNAL_BRIDGE_DATABASE_PATH", Kind: path, ValueType: text,
			Description: "mautrix-signal's SQLite file, read for our own ids and phone numbers. Was SIGNAL_DB."},
		{Key: SettingMessagingDiscordEmojiBotCredentialID, EnvironmentVariable: "LLMBRIDGE_MESSAGING_DISCORD_EMOJI_BOT_CREDENTIAL_ID", Kind: wiring, ValueType: text,
			Description: "The auth-store credential holding the Discord bot token the emoji refresh reads servers' custom emoji with, read from auth_store.url with auth_store.token. Was DISCORD_EMOJI_BOT_CREDENTIAL_ID."},
		{Key: SettingMessagingShortNamerModelRole, EnvironmentVariable: "LLMBRIDGE_MESSAGING_SHORT_NAMER_MODEL_ROLE", Kind: behavior, ValueType: text, Default: "balanced",
			Description: "The model-store role the short-name pass (POST /messaging/short-names/assign) asks, through this server's one-shot router. Was SHORT_NAMER_MODEL_ROLE."},
		{Key: SettingMessagingDiscordSignupStoreURL, EnvironmentVariable: "LLMBRIDGE_MESSAGING_DISCORD_SIGNUP_STORE_URL", Kind: wiring, ValueType: text,
			Description: "discord-signup-store, which stays outside: /messaging/discord-signup-store/ passes the Event-Manager bot's reaction rules through to it. Empty makes those routes 503. Was DISCORD_SIGNUP_STORE_URL."},

		{Key: SettingGoogleMessagesWebAppserviceListenAddress, EnvironmentVariable: "LLMBRIDGE_GOOGLE_MESSAGES_WEB_APPSERVICE_LISTEN_ADDRESS", Kind: wiring, ValueType: text,
			Description: "Where this server listens for Synapse's appservice transactions for gmessages-web-bridge: a second listener, on the gateway of the Docker network Synapse runs on (172.20.0.1:8327 here), so Synapse's container can reach it and the internet cannot. The registration's url must name it. Empty leaves gmessages-web-bridge off, and /google-messages-web/ answers 503; set, every other google_messages_web setting is required. Was GMESSAGES_WEB_BRIDGE_APPSERVICE_ADDR."},
		{Key: SettingGoogleMessagesWebHomeserverURL, EnvironmentVariable: "LLMBRIDGE_GOOGLE_MESSAGES_WEB_HOMESERVER_URL", Kind: wiring, ValueType: text,
			Description: "Synapse's client API, as gmessages-web-bridge reaches it. Was GMESSAGES_WEB_BRIDGE_HOMESERVER_URL."},
		{Key: SettingGoogleMessagesWebHomeserverDomain, EnvironmentVariable: "LLMBRIDGE_GOOGLE_MESSAGES_WEB_HOMESERVER_DOMAIN", Kind: wiring, ValueType: text,
			Description: "The Matrix server name that ends every user id. Was GMESSAGES_WEB_BRIDGE_HOMESERVER_DOMAIN."},
		{Key: SettingGoogleMessagesWebOperatorMatrixUserID, EnvironmentVariable: "LLMBRIDGE_GOOGLE_MESSAGES_WEB_OPERATOR_MATRIX_USER_ID", Kind: wiring, ValueType: text,
			Description: "The Matrix account multichat reads and sends as: it is invited to every room, and only its messages are sent on as texts. Was GMESSAGES_WEB_BRIDGE_OPERATOR_MATRIX_USER_ID."},
		{Key: SettingGoogleMessagesWebPublicBaseURL, EnvironmentVariable: "LLMBRIDGE_GOOGLE_MESSAGES_WEB_PUBLIC_BASE_URL", Kind: wiring, ValueType: text,
			Description: "The address the Chrome extension on the Mac uses for the extension API, written into the extension package's config.json: a public address forwarded to this server's /google-messages-web/. Was GMESSAGES_WEB_BRIDGE_PUBLIC_BASE_URL."},
		{Key: SettingGoogleMessagesWebAppserviceToken, EnvironmentVariable: GoogleMessagesWebAppserviceTokenEnvironmentVariable, Kind: secret, ValueType: text,
			Description: "The as_token of gmessages-web-bridge's Synapse registration, which this server sends to Synapse. Was GMESSAGES_WEB_BRIDGE_AS_TOKEN."},
		{Key: SettingGoogleMessagesWebHomeserverToken, EnvironmentVariable: GoogleMessagesWebHomeserverTokenEnvironmentVariable, Kind: secret, ValueType: text,
			Description: "The hs_token of that registration, which Synapse sends with each transaction. Was GMESSAGES_WEB_BRIDGE_HS_TOKEN."},
		{Key: SettingGoogleMessagesWebExtensionToken, EnvironmentVariable: GoogleMessagesWebExtensionTokenEnvironmentVariable, Kind: secret, ValueType: text,
			Description: "The bearer the Chrome extension sends; every extension route but /google-messages-web/health asks for it. Was GMESSAGES_WEB_BRIDGE_EXTENSION_TOKEN."},
	}
}

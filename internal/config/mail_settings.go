package config

import (
	"github.com/kayushkin/llm-bridge/msg"
	"github.com/kayushkin/llm-bridge/servicesettings"
)

// Keys of mailstack's settings in this server. mailstack keeps its records in
// the mail module of database.postgres_url, fetches Gmail and Outlook tokens
// from auth-store with this server's auth_store.url and auth_store.token, and
// keeps attachment bytes in the file-store module; it has no address, token
// or path of its own. mail.provider_connections.enabled is read once, at
// start; the three switches of mail that belongs to tickets are stored
// settings, read at each use.
const (
	SettingMailProviderConnectionsEnabled = "mail.provider_connections.enabled"
	SettingMailTicketIntakeEnabled        = "mail.ticket_intake.enabled"
	SettingMailReplyDraftsEnabled         = "mail.reply_drafts.enabled"
	SettingMailOutboundEnabled            = "mail.outbound.enabled"
)

// mailSettingDefinitions declares the settings above.
func mailSettingDefinitions() []servicesettings.Definition {
	return []servicesettings.Definition{
		{Key: SettingMailProviderConnectionsEnabled, EnvironmentVariable: "LLMBRIDGE_MAIL_PROVIDER_CONNECTIONS_ENABLED", Kind: msg.ServiceSettingKindBehavior, ValueType: msg.ServiceSettingValueTypeBoolean, Default: "false",
			Description: "Whether mailstack's Gmail, Outlook and IMAP accounts reach their mail providers, with tokens from auth-store (auth_store.url, auth_store.token) and IMAP logins from the mail module. Off, every read or change on such an account answers 503 mail_provider_connections_off, nothing asks auth-store for a token and no mail is fetched; local accounts answer either way. This setting sends no mail; see mail.outbound.enabled. On with no auth_store.token refuses to start. Read at start."},
		{Key: SettingMailTicketIntakeEnabled, EnvironmentVariable: "LLMBRIDGE_MAIL_TICKET_INTAKE_ENABLED", Kind: msg.ServiceSettingKindBehavior, ValueType: msg.ServiceSettingValueTypeBoolean, Editable: true, Default: "false",
			Description: "Whether mailstack links stored messages to the cards their threads belong to (/mail/api/ticket-intake). Off, the default, a pass and every decision on a waiting message answer 503 mail_ticket_intake_off and no card is touched; the ledger can still be read. On, nothing happens until something calls POST /mail/api/ticket-intake/process, whose first call must say where in the outbox to start: nothing here runs on a timer."},
		{Key: SettingMailReplyDraftsEnabled, EnvironmentVariable: "LLMBRIDGE_MAIL_REPLY_DRAFTS_ENABLED", Kind: msg.ServiceSettingKindBehavior, ValueType: msg.ServiceSettingValueTypeBoolean, Editable: true, Default: "false",
			Description: "Whether replies to a card's messages may be drafted, revised, taken over, discarded or handed off to a person's own mail client (/mail/api/reply-drafts). Off, the default, each of those answers 503 mail_reply_drafts_off; drafts that exist can still be read. A draft sends nothing on any setting."},
		{Key: SettingMailOutboundEnabled, EnvironmentVariable: "LLMBRIDGE_MAIL_OUTBOUND_ENABLED", Kind: msg.ServiceSettingKindBehavior, ValueType: msg.ServiceSettingValueTypeBoolean, Editable: true, Default: "false",
			Description: "Whether a person holding can_send_mail on an account may authorize a reviewed reply to be sent from it, retry one that did not leave, or have the provider asked about one whose send is uncertain (/mail/api/reply-drafts/{id}/authorize, /mail/api/outbound). Off, the default, each answers 503 mail_outbound_off and no provider is reached. On, a server with no outbound transport still answers 503 mail_outbound_no_transport, and this build has none: turning this on sends nothing until a transport is built in. Nothing is ever sent on a timer or by an agent."},
	}
}

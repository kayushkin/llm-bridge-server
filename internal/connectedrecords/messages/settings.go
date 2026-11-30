package messages

import (
	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/recordsaccess"
	"github.com/kayushkin/llm-bridge/msg"
	"github.com/kayushkin/llm-bridge/servicesettings"
)

// The store runs inside llm-bridge-server, whose settings are its own. These
// are the settings of the importer commands, clients of the store over HTTP.
//
// Every store an importer calls (message-store itself, photo-store,
// journal-store, people-store) and multichat answer inside llm-bridge-server,
// each under its own prefix. An importer reaches them through recordsaccess's
// three settings: LLM_BRIDGE_URL, LLM_BRIDGE_SERVICE_PRINCIPAL_TOKEN (an
// administrator's bridge credential) and LLM_BRIDGE_RECORDS_OWNER_PRINCIPAL_ID
// (whose messages it imports).

// Keys of the importers' own settings, beside recordsaccess's.
const (
	// SettingAuthStoreURL and SettingAuthStoreToken are where
	// message-import-discord-bot reads a bot's Discord token, and the bearer
	// token it sends there.
	SettingAuthStoreURL   = "auth_store_url"
	SettingAuthStoreToken = "auth_store_token"
)

// ImporterSettingDefinitions declares every variable an importer command
// reads. An importer that reads more adds its own definitions here, so the
// settings test sees them.
func ImporterSettingDefinitions() []servicesettings.Definition {
	return append(recordsaccess.SettingDefinitions(), AuthStoreURLDefinition(), AuthStoreTokenDefinition())
}

// AuthStoreURLDefinition is where auth-store answers: message-import-discord-bot
// reads a bot's Discord token there at the start of each run.
func AuthStoreURLDefinition() servicesettings.Definition {
	return servicesettings.Definition{Key: SettingAuthStoreURL, EnvironmentVariable: "AUTH_STORE_URL", Kind: msg.ServiceSettingKindWiring, ValueType: msg.ServiceSettingValueTypeString, Default: "http://127.0.0.1:8303",
		Description: "Where auth-store answers: message-import-discord-bot reads the bot's Discord token there (provider discord)."}
}

// AuthStoreTokenDefinition is the bearer token auth-store asks for. Only
// message-import-discord-bot needs it, and it refuses to start without one.
func AuthStoreTokenDefinition() servicesettings.Definition {
	return servicesettings.Definition{Key: SettingAuthStoreToken, EnvironmentVariable: "AUTH_STORE_TOKEN", Kind: msg.ServiceSettingKindSecret, ValueType: msg.ServiceSettingValueTypeString,
		Description: "The bearer token auth-store asks for. message-import-discord-bot sends it and never prints it."}
}

// NewImporterSettingsRegistry reads an importer's settings. It owns no
// prefix: the variables it reads are other services' too.
func NewImporterSettingsRegistry(importer string, environment servicesettings.Environment) (*servicesettings.Registry, error) {
	return servicesettings.New(importer, nil, ImporterSettingDefinitions(), environment)
}

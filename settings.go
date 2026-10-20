package gmessageswebbridge

import (
	"net/http"
	"os"
	"path/filepath"

	"github.com/kayushkin/llm-bridge/msg"
	"github.com/kayushkin/llm-bridge/servicesettings"
)

// ServiceName is this service's name in its own settings description, as
// healthcheck and the repo know it.
const ServiceName = "gmessages-web-bridge"

// OwnedEnvironmentVariablePrefix is the prefix of the variables that are this
// service's alone. A set variable carrying it that SettingDefinitions does not
// declare stops the service from starting.
const OwnedEnvironmentVariablePrefix = "GMESSAGES_WEB_BRIDGE_"

// Keys of the settings, as GET /settings names them.
const (
	SettingExtensionListenAddress  = "extension_listen_address"
	SettingAppserviceListenAddress = "appservice_listen_address"
	SettingDataDirectory           = "data_directory"
	SettingHomeserverURL           = "homeserver_url"
	SettingHomeserverDomain        = "homeserver_domain"
	SettingOperatorMatrixUserID    = "operator_matrix_user_id"
	SettingPublicBaseURL           = "public_base_url"
	SettingAppserviceToken         = "appservice_token"
	SettingHomeserverToken         = "homeserver_token"
	SettingExtensionToken          = "extension_token"
)

// DefaultDataDirectory is where the database lives with nothing set. With no
// home directory it is empty, and OpenStore refuses an empty directory.
func DefaultDataDirectory() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".local", "share", "gmessages-web-bridge")
}

// SettingDefinitions declares every environment variable this process reads,
// once. GET /settings describes the service from it, and a test holds every
// os.Getenv in the repo to it.
func SettingDefinitions() []servicesettings.Definition {
	return []servicesettings.Definition{
		{Key: SettingExtensionListenAddress, EnvironmentVariable: "GMESSAGES_WEB_BRIDGE_EXTENSION_ADDR", Kind: msg.ServiceSettingKindWiring, ValueType: msg.ServiceSettingValueTypeString, Required: true,
			Description: "The address the extension API listens on. nginx on the dash vhost forwards /gmessages-web-bridge/ here, so it should stay on 127.0.0.1."},
		{Key: SettingAppserviceListenAddress, EnvironmentVariable: "GMESSAGES_WEB_BRIDGE_APPSERVICE_ADDR", Kind: msg.ServiceSettingKindWiring, ValueType: msg.ServiceSettingValueTypeString, Required: true,
			Description: "The address Synapse sends appservice transactions to. Synapse runs in Docker on multichat_matrix_net, so this is that network's gateway address; registration.yaml's url must name the same address."},
		{Key: SettingDataDirectory, EnvironmentVariable: "GMESSAGES_WEB_BRIDGE_DATA_DIR", Kind: msg.ServiceSettingKindPath, ValueType: msg.ServiceSettingValueTypeString, Default: DefaultDataDirectory(),
			Description: "The directory that holds gmessages-web-bridge.db, which maps Messages for web conversations and messages to Matrix rooms and events. A new directory starts with no mappings, so every conversation would get a second room."},
		{Key: SettingHomeserverURL, EnvironmentVariable: "GMESSAGES_WEB_BRIDGE_HOMESERVER_URL", Kind: msg.ServiceSettingKindWiring, ValueType: msg.ServiceSettingValueTypeString, Required: true,
			Description: "Synapse's client API, as this process reaches it."},
		{Key: SettingHomeserverDomain, EnvironmentVariable: "GMESSAGES_WEB_BRIDGE_HOMESERVER_DOMAIN", Kind: msg.ServiceSettingKindWiring, ValueType: msg.ServiceSettingValueTypeString, Required: true,
			Description: "The Matrix server name that ends every user id, such as chat.kayushkin.com."},
		{Key: SettingOperatorMatrixUserID, EnvironmentVariable: "GMESSAGES_WEB_BRIDGE_OPERATOR_MATRIX_USER_ID", Kind: msg.ServiceSettingKindWiring, ValueType: msg.ServiceSettingValueTypeString, Required: true,
			Description: "The Matrix account multichat reads and sends as. It is invited to every room, and only its messages are sent on as texts."},
		{Key: SettingPublicBaseURL, EnvironmentVariable: "GMESSAGES_WEB_BRIDGE_PUBLIC_BASE_URL", Kind: msg.ServiceSettingKindWiring, ValueType: msg.ServiceSettingValueTypeString, Required: true,
			Description: "The address the Chrome extension on the Mac uses for the extension API, written into the extension package's config.json."},
		{Key: SettingAppserviceToken, EnvironmentVariable: "GMESSAGES_WEB_BRIDGE_AS_TOKEN", Kind: msg.ServiceSettingKindSecret, ValueType: msg.ServiceSettingValueTypeString, Required: true,
			Description: "The as_token in registration.yaml, which this process sends to Synapse."},
		{Key: SettingHomeserverToken, EnvironmentVariable: "GMESSAGES_WEB_BRIDGE_HS_TOKEN", Kind: msg.ServiceSettingKindSecret, ValueType: msg.ServiceSettingValueTypeString, Required: true,
			Description: "The hs_token in registration.yaml, which Synapse sends with each transaction."},
		{Key: SettingExtensionToken, EnvironmentVariable: "GMESSAGES_WEB_BRIDGE_EXTENSION_TOKEN", Kind: msg.ServiceSettingKindSecret, ValueType: msg.ServiceSettingValueTypeString, Required: true,
			Description: "The bearer token the Chrome extension sends. Anyone holding it can post texts into the rooms and read what the operator sends, so it lives only in the unit's secrets drop-in and the extension's token.txt."},
	}
}

// NewSettingsRegistry reads this service's settings from environment and
// refuses to start without every required one.
func NewSettingsRegistry(environment servicesettings.Environment) (*servicesettings.Registry, error) {
	registry, err := servicesettings.New(ServiceName, []string{OwnedEnvironmentVariablePrefix}, SettingDefinitions(), environment)
	if err != nil {
		return nil, err
	}
	if err := registry.CheckRequired(); err != nil {
		return nil, err
	}
	return registry, nil
}

// RegisterSettingsHandler serves the registry at GET /settings.
func RegisterSettingsHandler(mux *http.ServeMux, registry *servicesettings.Registry) {
	mux.Handle("GET /settings", servicesettings.Handler(registry, "/settings"))
}

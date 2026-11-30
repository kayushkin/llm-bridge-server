// Package commandlineaccess is how a command-line tool outside
// llm-bridge-server reaches the multichat that runs inside it: at the
// bridge's /messaging address (the paths the standalone service served under
// /api, with no /api), with a bridge credential of an administrator as the
// bearer, because every multichat route is an operator route.
//
// The two settings are the ones the job binaries under
// internal/automation/workers read for the bridge (LLM_BRIDGE_URL and
// LLM_BRIDGE_SERVICE_PRINCIPAL_TOKEN), so a scheduler job sets them once for
// every tool it runs. A tool declares SettingDefinitions in its own settings
// and calls Read once it has its registry.
package commandlineaccess

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/kayushkin/llm-bridge-server/internal/automation/workers/shared/bridgeauth"
	"github.com/kayushkin/llm-bridge-server/internal/messaging/messagingroutes"
	"github.com/kayushkin/llm-bridge/msg"
	"github.com/kayushkin/llm-bridge/servicesettings"
)

// Keys of the two settings in a tool's registry.
const (
	SettingBridgeURL                   = "llm_bridge_url"
	SettingBridgeServicePrincipalToken = "llm_bridge_service_principal_token"
)

// BridgeURLEnvironmentVariable is where a tool reads llm-bridge-server's
// address.
const BridgeURLEnvironmentVariable = "LLM_BRIDGE_URL"

// DefaultBridgeURL is where llm-bridge-server answers on this host with
// LLM_BRIDGE_URL unset, as for the job binaries.
const DefaultBridgeURL = "http://localhost:8160"

// SettingDefinitions declares the bridge's address and the credential a tool
// sends multichat. The token is not marked required, so a registry shared by
// tools that do not call multichat still builds; Read refuses it empty.
func SettingDefinitions() []servicesettings.Definition {
	return []servicesettings.Definition{
		{Key: SettingBridgeURL, EnvironmentVariable: BridgeURLEnvironmentVariable, Kind: msg.ServiceSettingKindWiring, ValueType: msg.ServiceSettingValueTypeString, Default: DefaultBridgeURL,
			Description: "Where llm-bridge-server answers. multichat runs inside it and is reached at its " + messagingroutes.MessagingMountPrefix + " path."},
		{Key: SettingBridgeServicePrincipalToken, EnvironmentVariable: bridgeauth.ServicePrincipalTokenEnvironmentVariable, Kind: msg.ServiceSettingKindSecret, ValueType: msg.ServiceSettingValueTypeString,
			Description: "A bridge credential of an administrator (a service principal token from POST /service-principal-tokens), sent as the bearer on every call to multichat, whose routes are operator routes. Never printed."},
	}
}

// Access is where a tool calls multichat and the bearer it sends.
type Access struct {
	// MultichatURL is the bridge's /messaging address, with no trailing
	// slash; a route's path follows it, as in MultichatURL+"/conversations".
	MultichatURL string
	// Token is the bearer for every call to MultichatURL.
	Token string
}

// Read reads the two settings from a tool's registry, refusing an unset token
// or a bridge address that is not a URL with a host.
func Read(settings *servicesettings.Registry) (Access, error) {
	bridgeURL := settings.String(SettingBridgeURL)
	parsed, err := url.Parse(bridgeURL)
	if err != nil || parsed.Host == "" {
		return Access{}, fmt.Errorf("%s is %q, which is not a URL with a host", BridgeURLEnvironmentVariable, bridgeURL)
	}
	token := settings.String(SettingBridgeServicePrincipalToken)
	if token == "" {
		return Access{}, fmt.Errorf("%s is not set: multichat runs in llm-bridge-server and answers only an administrator's bridge credential", bridgeauth.ServicePrincipalTokenEnvironmentVariable)
	}
	return Access{MultichatURL: MultichatURLUnderBridge(bridgeURL), Token: token}, nil
}

// MultichatURLUnderBridge is where multichat answers under a bridge address.
func MultichatURLUnderBridge(bridgeURL string) string {
	return strings.TrimRight(bridgeURL, "/") + messagingroutes.MessagingMountPrefix
}

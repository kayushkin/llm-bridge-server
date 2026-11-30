package commandlineaccess

import (
	"strings"
	"testing"

	"github.com/kayushkin/llm-bridge/servicesettings"
)

func registryOf(t *testing.T, environment map[string]string) *servicesettings.Registry {
	t.Helper()
	registry, err := servicesettings.New("a-tool", nil, SettingDefinitions(), servicesettings.MapEnvironment(environment))
	if err != nil {
		t.Fatal(err)
	}
	return registry
}

func TestMultichatIsTheBridgesMessagingPathWithItsCredential(t *testing.T) {
	access, err := Read(registryOf(t, map[string]string{
		"LLM_BRIDGE_URL": "http://bridge.example:8160/", "LLM_BRIDGE_SERVICE_PRINCIPAL_TOKEN": "llm-bridge-service-principal-token-v1.tool",
		// The standalone service's variable is someone else's now, and is read by nothing here.
		"MULTICHAT_URL": "http://localhost:8402",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if access.MultichatURL != "http://bridge.example:8160/messaging" || access.Token != "llm-bridge-service-principal-token-v1.tool" {
		t.Fatalf("access = %+v", access)
	}
	if defaulted, err := Read(registryOf(t, map[string]string{"LLM_BRIDGE_SERVICE_PRINCIPAL_TOKEN": "t"})); err != nil || defaulted.MultichatURL != DefaultBridgeURL+"/messaging" {
		t.Fatalf("with LLM_BRIDGE_URL unset: %+v, %v", defaulted, err)
	}
}

func TestAnUnsetTokenOrAnAddressWithNoHostIsRefused(t *testing.T) {
	if _, err := Read(registryOf(t, nil)); err == nil || !strings.Contains(err.Error(), "LLM_BRIDGE_SERVICE_PRINCIPAL_TOKEN is not set") {
		t.Fatalf("no token: %v", err)
	}
	if _, err := Read(registryOf(t, map[string]string{"LLM_BRIDGE_URL": "localhost:8160", "LLM_BRIDGE_SERVICE_PRINCIPAL_TOKEN": "t"})); err == nil || !strings.Contains(err.Error(), "not a URL with a host") {
		t.Fatalf("no host: %v", err)
	}
}

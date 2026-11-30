package recordsaccess

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/kayushkin/llm-bridge/servicesettings"
)

const testToken = "llm-bridge-service-principal-token-v1.importer-0123456789"

func restoreDefaultTransport(t *testing.T) {
	originalTransport, originalClientTransport := http.DefaultTransport, http.DefaultClient.Transport
	t.Cleanup(func() {
		http.DefaultTransport, http.DefaultClient.Transport = originalTransport, originalClientTransport
	})
}

type seenRequest struct {
	authorization, owner, path string
}

func recordingServer(t *testing.T) (*httptest.Server, chan seenRequest) {
	seen := make(chan seenRequest, 8)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen <- seenRequest{authorization: r.Header.Get("Authorization"), owner: r.URL.Query().Get("owner_principal_id"), path: r.URL.Path}
		w.Write([]byte(`{}`))
	}))
	t.Cleanup(server.Close)
	return server, seen
}

func TestTheBridgeGetsTheBearerAndAStoreUnderItTheOwner(t *testing.T) {
	restoreDefaultTransport(t)
	bridge, seenByBridge := recordingServer(t)
	somethingElse, seenElsewhere := recordingServer(t)

	settings, err := servicesettings.New("test", nil, SettingDefinitions(), servicesettings.MapEnvironment(map[string]string{
		"LLM_BRIDGE_URL": bridge.URL + "/", "LLM_BRIDGE_SERVICE_PRINCIPAL_TOKEN": testToken, RecordsOwnerEnvironmentVariable: "principal_000004",
	}))
	if err != nil {
		t.Fatal(err)
	}
	access, err := Open(settings)
	if err != nil {
		t.Fatal(err)
	}
	if access.StoreURL(PeoplePath) != bridge.URL+"/people" {
		t.Fatalf("people answers at %s", access.StoreURL(PeoplePath))
	}

	if _, err := http.Post(access.StoreURL(PeoplePath)+"/suggestions?kind=x", "application/json", strings.NewReader(`{}`)); err != nil {
		t.Fatal(err)
	}
	if got := <-seenByBridge; got.authorization != "Bearer "+testToken || got.owner != "principal_000004" || got.path != "/people/suggestions" {
		t.Fatalf("a store under the bridge got %+v", got)
	}
	if _, err := (&http.Client{}).Get(access.StoreURL(ModelsPath) + "/api/models"); err != nil {
		t.Fatal(err)
	}
	if got := <-seenByBridge; got.authorization != "Bearer "+testToken || got.owner != "" {
		t.Fatalf("model-store keeps no owner, and got %+v", got)
	}
	if _, err := http.Get(access.Multichat().MultichatURL + "/conversations"); err != nil {
		t.Fatal(err)
	}
	if got := <-seenByBridge; got.authorization != "Bearer "+testToken || got.owner != "" {
		t.Fatalf("multichat got %+v", got)
	}
	if _, err := http.Get(somethingElse.URL + "/people/persons"); err != nil {
		t.Fatal(err)
	}
	if got := <-seenElsewhere; got.authorization != "" || got.owner != "" {
		t.Fatalf("a service that is not the bridge must see neither the token nor the owner, got %+v", got)
	}
	if _, err := http.Get(access.StoreURL(JournalPath) + "/entries?owner_principal_id=principal_000004"); err != nil {
		t.Fatal(err)
	}
	if got := <-seenByBridge; got.owner != "principal_000004" {
		t.Fatalf("the same owner named by the caller: %+v", got)
	}
	if _, err := http.Get(access.StoreURL(JournalPath) + "/entries?owner_principal_id=principal_000005"); err == nil {
		t.Fatal("a call naming another owner must be refused, not sent")
	}
}

func TestReadRefusesWhatAProgramCannotRunWithout(t *testing.T) {
	for name, environment := range map[string]map[string]string{
		"no token":         {RecordsOwnerEnvironmentVariable: "principal_000004"},
		"no owner":         {"LLM_BRIDGE_SERVICE_PRINCIPAL_TOKEN": testToken},
		"an owner by name": {"LLM_BRIDGE_SERVICE_PRINCIPAL_TOKEN": testToken, RecordsOwnerEnvironmentVariable: "operator"},
		"a bad address":    {"LLM_BRIDGE_URL": "localhost", "LLM_BRIDGE_SERVICE_PRINCIPAL_TOKEN": testToken, RecordsOwnerEnvironmentVariable: "principal_000004"},
	} {
		settings, err := servicesettings.New("test", nil, SettingDefinitions(), servicesettings.MapEnvironment(environment))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Read(settings); err == nil {
			t.Fatalf("%s: Read should refuse", name)
		}
	}
}

// TestEveryPathIsAPrefixTheBridgeServes holds each path here to the README
// route table, which the route access table generates, so a renamed prefix
// cannot leave every program calling one the bridge no longer serves.
func TestEveryPathIsAPrefixTheBridgeServes(t *testing.T) {
	readme, err := os.ReadFile("../../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range append(append([]string(nil), ConnectedRecordsPaths...), ModelsPath) {
		if !strings.Contains(string(readme), "| `"+path+"/") {
			t.Errorf("README's route table has no route under %s/", path)
		}
	}
}

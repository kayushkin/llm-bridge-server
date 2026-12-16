package orchestrator

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/config"
	"github.com/kayushkin/llm-bridge-server/internal/orchestrator/bridgeclient"
	"github.com/kayushkin/llm-bridge-server/internal/orchestrator/changes"
	"github.com/kayushkin/llm-bridge-server/internal/productiondefaults"
	"github.com/kayushkin/llm-bridge/msg"
	"github.com/kayushkin/llm-bridge/servicesettings"
)

func TestHomeSessionUsesTheLocalInstanceOfItsModelsProvider(t *testing.T) {
	t.Setenv(productiondefaults.AllowInTestsEnvironmentVariable, "1")
	settings, err := config.NewSettingsRegistry(servicesettings.MapEnvironment(map[string]string{
		"LLMBRIDGE_ORCHESTRATOR_HOME_SESSION_PRINCIPAL_ID": "principal_000001",
		"LLMBRIDGE_ORCHESTRATOR_HOME_SESSION_MODEL_ROLE":   "orchestrator",
		"LLMBRIDGE_ONESHOT_INSTANCE_BY_PROVIDER":           "openai:codex-test",
	}))
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name                 string
		harness              msg.Harness
		transport            msg.Transport
		enabled, wantSuccess bool
	}{
		{"local Codex", msg.HarnessCodex, msg.TransportLocal, true, true},
		{"wrong provider", msg.HarnessClaudeCode, msg.TransportLocal, true, false},
		{"remote", msg.HarnessCodex, msg.TransportRunner, true, false},
		{"disabled", msg.HarnessCodex, msg.TransportLocal, false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			mux := http.NewServeMux()
			mux.HandleFunc("GET /models/api/roles/orchestrator", func(w http.ResponseWriter, r *http.Request) {
				writeJSONWithStatus(w, http.StatusOK, bridgeclient.Model{ID: "model-test", Provider: "openai"})
			})
			mux.HandleFunc("GET /instances/codex-test", func(w http.ResponseWriter, r *http.Request) {
				writeJSONWithStatus(w, http.StatusOK, msg.Instance{ID: "codex-test", Enabled: test.enabled, HarnessType: test.harness, Machine: &msg.Machine{Transport: test.transport}})
			})
			server := httptest.NewServer(mux)
			defer server.Close()
			service := Service{settings: settings, bridge: bridgeclient.New(server.URL, server.Client())}
			options, err := service.homeSessionOptions(t.Context())
			if (err == nil) != test.wantSuccess {
				t.Fatalf("unexpected home session result: %+v, %v", options, err)
			}
			if test.wantSuccess && (options.InstanceID != "codex-test" || options.Harness != msg.HarnessCodex || options.Model != "model-test") {
				t.Fatalf("wrong destination: %+v", options)
			}
		})
	}
}

func TestCodexChangesCarryTheWholeTurnContext(t *testing.T) {
	request := httptest.NewRequest(http.MethodPost, "/orchestrator/home-session/changes?format=codex", nil)
	response := httptest.NewRecorder()
	const contextText = "## INPUTS\nline two\n"
	writeChanges(response, request, changes.Changes{}, contextText)
	var answer struct {
		Output struct {
			Event   string `json:"hookEventName"`
			Context string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &answer); err != nil {
		t.Fatal(err)
	}
	if answer.Output.Event != "UserPromptSubmit" || answer.Output.Context != contextText {
		t.Fatalf("unexpected hook output: %s", response.Body.String())
	}
}

package sessions

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/config"
	"github.com/kayushkin/llm-bridge-server/internal/orchestrator/homesession"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

func TestCodexHomeSessionAddsTurnHookBesidePermissionGate(t *testing.T) {
	service := Service{Dependencies: Dependencies{Cfg: &config.Config{ListenAddr: "localhost:0"}}}
	for _, origin := range []string{homesession.Origin, "frontend"} {
		session := &store.Session{SessionID: "br_test", Origin: origin, Harness: msg.HarnessCodex}
		if err := service.InjectHookSettings(session); err != nil {
			t.Fatal(err)
		}
		var hooks struct {
			Events map[string]json.RawMessage `json:"codex_hooks"`
		}
		if err := json.Unmarshal(session.HarnessConfig, &hooks); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(hooks.Events["PreToolUse"]), PermissionGateURLEnvironmentVariable) {
			t.Fatalf("missing permission gate for %s", origin)
		}
		command := string(hooks.Events["UserPromptSubmit"])
		if origin == homesession.Origin {
			for _, want := range []string{homesession.ChangesPath + "?format=codex", "$LLM_BRIDGE_SESSION_ID", "$LLM_BRIDGE_PRINCIPAL_TOKEN"} {
				if !strings.Contains(command, want) {
					t.Errorf("turn hook lacks %s: %s", want, command)
				}
			}
		} else if command != "" {
			t.Fatalf("ordinary chat received a home session hook: %s", command)
		}
	}
}

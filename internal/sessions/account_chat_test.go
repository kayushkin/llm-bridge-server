package sessions

import (
	"encoding/json"
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

func TestAccountPromptIncludesHostAndSpeaker(t *testing.T) {
	for h, key := range map[msg.Harness]string{msg.HarnessClaudeCode: "append_system_prompt", msg.HarnessCodex: "system_prompt"} {
		session := &store.Session{Purpose: store.AccountAgentPurpose, Harness: h, HarnessConfig: json.RawMessage(`{"` + key + `":"host","account_instructions":"speaker"}`)}
		if err := appendAccountInstructions(session); err != nil {
			t.Fatal(err)
		}
		var cfg map[string]string
		if err := json.Unmarshal(session.HarnessConfig, &cfg); err != nil {
			t.Fatal(err)
		}
		if cfg[key] != "host\n\nspeaker" || len(cfg) != 1 {
			t.Fatalf("%s got %v", h, cfg)
		}
		if err := appendAccountInstructions(session); err == nil {
			t.Fatal("accepted missing account prompt")
		}
	}
}

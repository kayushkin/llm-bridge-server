package server

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/agents/models"
	"github.com/kayushkin/llm-bridge/msg"
)

// usedUpPlans is usage-store with these usage providers' subscriptions used up.
type usedUpPlans map[string]bool

func (plans usedUpPlans) ExhaustedWindow(_ context.Context, usageProvider string) (string, error) {
	if plans[usageProvider] {
		return "seven_day at 100%", nil
	}
	return "", nil
}

// A session whose creator named no harness runs on the first model of what it
// asked for, or of the default role, whose subscription has room, and each
// harness runs its own model of a role that lists two makers'.
func TestASessionWithNoHarnessFollowsTheModelAndTheSubscriptions(t *testing.T) {
	h := newHandoffTest(t, `{"model":"test-claude"}`)
	setRole := func(role string, ids ...string) {
		t.Helper()
		if err := h.server.modelStore.SetRoleModels(role, ids); err != nil {
			t.Fatal(err)
		}
	}
	setRole(models.RoleDefault, "test-claude", "test-codex")
	setRole(models.RoleBalanced, "test-codex", "test-claude-small")
	plans := usedUpPlans{}
	h.server.oneShotRouter.Limits = plans
	h.server.oneShotRouter.InstanceByProvider = func() map[string]string {
		return map[string]string{"anthropic": h.claudeCodeID, "openai": codexInstanceID}
	}
	starts := func(harnessConfig, instanceID, harness, model string) {
		t.Helper()
		session := postCreateSession(t, h.server, msg.CreateSessionRequest{Type: msg.SessionTypeInteractive, Purpose: msg.PurposeChat, Origin: "test",
			InstanceID: instanceID, HarnessConfig: json.RawMessage(harnessConfig)})
		t.Cleanup(func() { _ = h.server.harness.KillAndWaitForCleanup(session.SessionID, 10*time.Second) })
		var pinned struct{ Model string }
		if err := json.Unmarshal(session.HarnessConfig, &pinned); err != nil {
			t.Fatal(err)
		}
		if string(session.Harness) != harness || pinned.Model != model {
			t.Fatalf("a session with %s on instance %q runs %s on %s, want %s on %s", harnessConfig, instanceID, pinned.Model, session.Harness, model, harness)
		}
	}
	// The harness's own default model is test-claude, so a session that names
	// nothing shows which harness was chosen and not which model.
	starts(`{}`, "", "claude_code", "test-claude")
	starts(`{"model":"default"}`, "", "claude_code", "test-claude")
	starts(`{"model":"balanced"}`, "", "codex", "test-codex")
	starts(`{"model":"test-codex"}`, "", "codex", "test-codex")
	starts(`{"model":"balanced"}`, h.claudeCodeID, "claude_code", "test-claude-small")
	starts(`{"model":"default"}`, codexInstanceID, "codex", "test-codex")

	preferences := func() msg.BridgePrefs {
		response := doJSON(t, h.server, "GET", "/bridge-prefs", nil)
		return decodeJSON[msg.BridgePrefs](t, response)
	}
	if got := preferences(); got.LastHarness != "claude_code" || got.NewChatPlacement != msg.NewChatPlacementFirstMessage {
		t.Fatalf("the first chat is offered %+v", got)
	}

	plans["anthropic"] = true
	starts(`{"model":"default"}`, "", "codex", "test-codex")
	starts(`{"model":"balanced"}`, "", "codex", "test-codex")
	starts(`{"model":"test-claude"}`, "", "claude_code", "test-claude")
	if got := preferences(); got.LastHarness != "codex" {
		t.Fatalf("with Claude's plan used up the first chat is offered %+v", got)
	}
	plans["codex"] = true
	starts(`{"model":"default"}`, "", "claude_code", "test-claude")

	setRole(models.RoleBalanced, "test-codex")
	for body, says := range map[string]string{
		`{"harness_config":{"model":"balanced"},"instance_id":"` + h.claudeCodeID + `"}`: "runs only models of anthropic",
		`{"harness_config":{"model":"no-such-model"}}`:                                   "no-such-model",
	} {
		response := doJSON(t, h.server, "POST", "/sessions", json.RawMessage(strings.Replace(body, "{", `{"type":"interactive","purpose":"chat","origin":"test",`, 1)))
		answer, _ := io.ReadAll(response.Body)
		response.Body.Close()
		if response.StatusCode != 422 || !strings.Contains(string(answer), says) {
			t.Fatalf("%s answered %d %s, want 422 that says %q", body, response.StatusCode, answer, says)
		}
	}
}

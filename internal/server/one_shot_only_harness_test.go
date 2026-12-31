package server

import (
	"encoding/json"
	"io"
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/agents/models"
	"github.com/kayushkin/llm-bridge-server/internal/harnesscatalog"

	"github.com/kayushkin/llm-bridge/msg"
)

// A one-shot-only harness has no session mode, so a session on it would spawn
// a wrapper that exits at once. The request is refused at the door instead,
// with the reason, before any row is written.
func TestCreateSession_RefusesAOneShotOnlyHarness(t *testing.T) {
	original := harnesscatalog.OneShotOnlyHarnesses
	harnesscatalog.OneShotOnlyHarnesses = map[msg.Harness]string{msg.HarnessMock: "test wrapper has no session mode"}
	t.Cleanup(func() { harnesscatalog.OneShotOnlyHarnesses = original })
	srv, _, instanceID := testServerWithInstance(t, msg.HarnessMock)
	resp := doJSON(t, srv, "POST", "/sessions", msg.CreateSessionRequest{
		Harness: msg.HarnessMock, InstanceID: instanceID,
		Type: msg.SessionTypeInteractive, Purpose: msg.PurposeChat, Origin: "frontend",
	})
	if resp.StatusCode != 400 {
		t.Fatalf("status = %d, want 400", resp.StatusCode)
	}
	body, _ := io.ReadAll(resp.Body)
	var envelope struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		t.Fatalf("body is not a JSON error: %s", body)
	}
	if envelope.Error.Code != "harness_has_no_sessions" || envelope.Error.Message != harnesscatalog.OneShotOnlyHarnesses[msg.HarnessMock] {
		t.Errorf("error = %+v", envelope.Error)
	}
}

// Databricks was one-shot-only until its wrapper learned text chat. A session on
// it runs on a model service of the workspace, which model-store must hold
// first.
func TestCreateSession_TakesADatabricksTextChat(t *testing.T) {
	srv, _, instanceID := testServerWithInstance(t, msg.HarnessDatabricks)
	if err := srv.modelStore.AddProvider(models.Provider{ID: "databricks", Name: "Databricks"}); err != nil {
		t.Fatal(err)
	}
	if err := srv.modelStore.AddModel(models.Model{ID: "test.ai.chat", Name: "test.ai.chat", Provider: "databricks", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	resp := doJSON(t, srv, "POST", "/sessions", msg.CreateSessionRequest{
		Harness: msg.HarnessDatabricks, InstanceID: instanceID,
		Type: msg.SessionTypeInteractive, Purpose: msg.PurposeChat, Origin: "frontend",
		HarnessConfig: json.RawMessage(`{"model":"test.ai.chat"}`),
	})
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 && resp.StatusCode != 201 {
		t.Fatalf("status = %d, want the session created: %s", resp.StatusCode, body)
	}
}

// Every one-shot-only harness is one this gateway surfaces; a stale entry
// would refuse sessions on a harness nobody can pick.
func TestOneShotOnlyHarnessesAreEnabled(t *testing.T) {
	for harness, reason := range harnesscatalog.OneShotOnlyHarnesses {
		if !harnesscatalog.IsValidHarness(harness) {
			t.Errorf("oneShotOnlyHarnesses names %q, which this gateway does not surface", harness)
		}
		if reason == "" {
			t.Errorf("oneShotOnlyHarnesses gives %q no reason", harness)
		}
	}
}

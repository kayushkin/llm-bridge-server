package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/agents/models"
	"github.com/kayushkin/llm-bridge/msg"
)

func TestCreditRefusalRetriesOnceOnCodexInTheSameChat(t *testing.T) {
	binary := buildMockHarnessOnPath(t)
	if err := os.Symlink(binary, filepath.Join(filepath.Dir(binary), msg.HarnessBinaryName(msg.HarnessCodex))); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MOCK_HARNESS_NAME", "codex")
	srv, st, originalID := testServerWithInstance(t, msg.HarnessClaudeCode)
	if err := srv.harnessStore.CreateInstance(&msg.Instance{ID: "codex-here", MachineID: "m_test", Name: "codex", HarnessType: msg.HarnessCodex, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := srv.modelStore.AddProvider(models.Provider{ID: "openai", Name: "OpenAI"}); err != nil {
		t.Fatal(err)
	}
	if err := srv.modelStore.AddModel(models.Model{ID: "test-codex", Name: "test-codex", Provider: "openai", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := srv.modelStore.SetRole(models.RoleDefault, "test-codex"); err != nil {
		t.Fatal(err)
	}
	srv.oneShotRouter.InstanceByProvider = func() map[string]string { return map[string]string{"openai": "codex-here"} }
	request := msg.CreateSessionRequest{Type: msg.SessionTypeInteractive, Purpose: msg.PurposeChat, Origin: "peer-message"}
	automatic := postCreateSession(t, srv, request)
	if automatic.Harness != msg.HarnessCodex || automatic.InstanceID != "codex-here" {
		t.Fatalf("default placement: %+v", automatic)
	}

	request.InstanceID = originalID
	request.HarnessConfig = json.RawMessage(`{"model":"mock-model","permission_mode":"default"}`)
	budget := 3.0
	request.MaxBudget = &budget
	session := postCreateSession(t, srv, request)
	if session.Harness != msg.HarnessClaudeCode {
		t.Fatalf("instance selection: %s", session.Harness)
	}
	id := session.SessionID
	if err := st.SetHarnessSessionID(id, "old-thread"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := srv.harness.KillAndWaitForCleanup(id, 10*time.Second); err != nil {
			t.Error(err)
		}
	})
	const prompt = "Review the attached patch."
	publish := func(event msg.Event) {
		event.Harness = msg.HarnessClaudeCode
		event.BridgeSessionID = id
		event.Timestamp = time.Now()
		if _, err := srv.harness.BroadcastEvent(&event); err != nil {
			t.Fatal(err)
		}
	}
	publish(msg.Event{Type: msg.EventUserMessage, Result: &msg.ResultEvent{Text: prompt}})
	publish(msg.Event{Type: msg.EventBlock, Raw: json.RawMessage(`{"message":{"model":"<synthetic>"}}`)})
	refusal := msg.Event{Type: msg.EventError, Harness: msg.HarnessClaudeCode, Error: &msg.ErrorEvent{Code: "EXECUTION_ERROR", Message: "Claude Code error"}, Raw: json.RawMessage(`{"api_error_status":429,"api_error_code":"credits_required","num_turns":1}`)}
	publish(refusal)
	deadline := time.Now().Add(10 * time.Second)
	for !answered(t, srv, id) {
		if time.Now().After(deadline) {
			t.Fatal("Codex never answered")
		}
		time.Sleep(10 * time.Millisecond)
	}
	waitForSessionState(t, st, id, "idle", 10*time.Second)
	// Late telemetry must not retry the same refusal a second time.
	srv.sessions.OnTurnEnd(id, &msg.Event{Harness: msg.HarnessClaudeCode, Type: msg.EventError,
		Error: &msg.ErrorEvent{Code: "api_error", StatusCode: 429, Message: "Usage credits are required for this model."}}, msg.SessionError)
	moved, err := st.GetSession(id)
	if err != nil {
		t.Fatal(err)
	}
	if moved.InstanceID != "codex-here" || moved.Harness != msg.HarnessCodex || moved.HarnessSessionID == "old-thread" || moved.MaxBudgetUSD != budget ||
		!strings.Contains(string(moved.HarnessConfig), `"model":"test-codex"`) || !strings.Contains(string(moved.HarnessConfig), `"permission_mode":"default"`) {
		t.Fatalf("after retry: %+v %s", moved, moved.HarnessConfig)
	}
	placement, ok, err := st.SessionPlacementOf(id)
	if err != nil || !ok || placement.InstanceID != moved.InstanceID || placement.MachineID != "m_test" || !strings.Contains(placement.Reason, "credits") {
		t.Fatalf("placement: %+v %v", placement, err)
	}
	events, err := srv.harness.SessionEvents().ListEventsSinceID(id, 0)
	if err != nil {
		t.Fatal(err)
	}
	var messages, answers int
	var report string
	for _, entry := range events {
		var ev msg.Event
		if err := json.Unmarshal(entry.Data, &ev); err != nil {
			t.Fatal(err)
		}
		if ev.Type == msg.EventUserMessage {
			messages++
			report = ev.Result.Text
		}
		if ev.Type == msg.EventResult && ev.Result.Text == "Mock response to: "+report {
			answers++
		}
	}
	if messages != 2 || answers != 1 {
		t.Fatalf("messages %d, exact replies %d", messages, answers)
	}
	if !strings.HasPrefix(report, `<bridge-report kind="handoff">`) || !strings.Contains(report, prompt) || !strings.Contains(report, "limit without usage credits") {
		t.Fatalf("the message was sent again as %q", report)
	}
}

func TestCreditRefusalWithoutCodexKeepsTheOriginalChat(t *testing.T) {
	srv, st, instance := testServerWithInstance(t, msg.HarnessClaudeCode)
	original := postCreateSession(t, srv, msg.CreateSessionRequest{
		Type: msg.SessionTypeInteractive, Purpose: msg.PurposeChat, Origin: "test", InstanceID: instance,
	})
	id := original.SessionID
	events := srv.harness.Subscribe(id)
	defer srv.harness.Unsubscribe(id, events)
	for _, event := range []msg.Event{
		{Type: msg.EventUserMessage, Result: &msg.ResultEvent{Text: "test"}},
		{Type: msg.EventError, Error: &msg.ErrorEvent{Code: "credits_required"}},
	} {
		event.BridgeSessionID = id
		event.Timestamp = time.Now()
		if _, err := srv.harness.BroadcastEvent(&event); err != nil {
			t.Fatal(err)
		}
	}
	deadline := time.After(5 * time.Second)
	for {
		select {
		case stored, ok := <-events:
			if !ok {
				t.Fatal("event stream closed")
			}
			ev := stored.Event
			if ev.System == nil || ev.System.Subtype != msg.SystemSubtypeSessionHandoffFailed {
				continue
			}
			if !strings.Contains(ev.System.Message, "no enabled Codex") {
				t.Fatalf("notice: %q", ev.System.Message)
			}
			session, err := st.GetSession(id)
			if err != nil || session.InstanceID != instance || session.State != string(msg.SessionError) || string(session.HarnessConfig) != string(original.HarnessConfig) {
				t.Fatalf("session after refusal: %+v, %v", session, err)
			}
			return
		case <-deadline:
			t.Fatal("no retry failure notice")
		}
	}
}

// answered says whether the session's log holds a result that is no error.
func answered(t *testing.T, srv *Server, id string) bool {
	t.Helper()
	events, err := srv.harness.SessionEvents().ListEventsSinceID(id, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range events {
		var event msg.Event
		if err := json.Unmarshal(entry.Data, &event); err != nil {
			t.Fatal(err)
		}
		if event.Type == msg.EventResult && !event.Result.IsError {
			return true
		}
	}
	return false
}

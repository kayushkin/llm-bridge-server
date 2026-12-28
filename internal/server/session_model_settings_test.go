package server

import (
	"encoding/json"
	"io"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/agents/models"
	"github.com/kayushkin/llm-bridge/msg"
)

// The effort and the persistent mode of a session are ones its model takes,
// whichever way the model or the setting changed. sessions/settings_for_model.go
// says the rules.

// newModelSettingsTest is a handoffTest whose harnesses said what their models
// take: test-claude has every effort and persistent mode, and
// test-claude-small and test-codex have neither.
func newModelSettingsTest(t *testing.T, harnessConfig string) *handoffTest {
	t.Helper()
	h := newHandoffTest(t, `{"model":"test-claude"}`)
	efforts := func(values ...string) []msg.HarnessModelEffort {
		var levels []msg.HarnessModelEffort
		for _, value := range values {
			levels = append(levels, msg.HarnessModelEffort{Value: value})
		}
		return levels
	}
	readAt := time.Now()
	for _, list := range []msg.HarnessModelList{
		{Harness: msg.HarnessClaudeCode, Models: []msg.HarnessModel{
			{ID: "test-claude", Name: "Test Claude", Efforts: efforts("low", "medium", "high", "xhigh"), SupportsPersistent: true},
			{ID: "test-claude-small", Name: "Test Claude Small", Efforts: efforts("low", "medium", "high"), DefaultEffort: "medium"},
		}},
		{Harness: msg.HarnessCodex, Models: []msg.HarnessModel{{ID: "test-codex", Name: "Test Codex", Efforts: efforts("low", "high")}}},
	} {
		list.ProgramVersion, list.ReadAt = "1.0.0", &readAt
		if err := h.store.RecordHarnessModelList(list); err != nil {
			t.Fatal(err)
		}
	}
	h.sessionID = h.create(harnessConfig, 201)
	return h
}

// create asks for a session with this harness_config, and answers its id, or
// the refusal when the status is one.
func (h *handoffTest) create(harnessConfig string, status int) string {
	h.Helper()
	response := doJSON(h.T, h.server, "POST", "/sessions", msg.CreateSessionRequest{Type: msg.SessionTypeInteractive, Purpose: msg.PurposeChat, Origin: "test",
		InstanceID: h.claudeCodeID, HarnessConfig: json.RawMessage(harnessConfig)})
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)
	if response.StatusCode != status {
		h.Fatalf("create with %s: %d %s, want %d", harnessConfig, response.StatusCode, body, status)
	}
	if status != 201 {
		return string(body)
	}
	var created msg.ManagedSession
	if err := json.Unmarshal(body, &created); err != nil {
		h.Fatal(err)
	}
	h.Cleanup(func() { _ = h.server.harness.KillAndWaitForCleanup(created.SessionID, 10*time.Second) })
	return created.SessionID
}

// config changes the session's settings and answers the refusal, if any.
func (h *handoffTest) config(request string, status int) string {
	h.Helper()
	response := doJSON(h.T, h.server, "POST", "/sessions/"+h.sessionID+"/config", json.RawMessage(request))
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)
	if response.StatusCode != status {
		h.Fatalf("config %s: %d %s, want %d", request, response.StatusCode, body, status)
	}
	return string(body)
}

// has checks the model, effort and persistent mode pinned on the session.
func (h *handoffTest) has(model, effort string, persistent bool) {
	h.Helper()
	session, err := h.store.GetSession(h.sessionID)
	if err != nil {
		h.Fatal(err)
	}
	var pinned struct {
		Model, Effort string
		Persistent    *bool
	}
	if err := json.Unmarshal(session.HarnessConfig, &pinned); err != nil {
		h.Fatal(err)
	}
	if pinned.Model != model || pinned.Effort != effort || (pinned.Persistent != nil) != persistent {
		h.Fatalf("the session has %s, want model %s, effort %q, persistent %v", session.HarnessConfig, model, effort, persistent)
	}
}

// toldHarness waits for the newest change of settings the running harness
// was told, which must be this one. A null in it says nothing.
func (h *handoffTest) toldHarness(want map[string]any) {
	h.Helper()
	var last string
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		for _, event := range h.eventsOf(msg.EventSystem) {
			if config, told := strings.CutPrefix(event.System.Message, "Configuration updated: "); told {
				last = config
			}
		}
		var told map[string]any
		if json.Unmarshal([]byte(last), &told) == nil {
			maps.DeleteFunc(told, func(_ string, value any) bool { return value == nil })
			if maps.Equal(told, want) {
				return
			}
		}
	}
	h.Fatalf("the harness was last told %s, want %v", last, want)
}

func (h *handoffTest) refusedSetting(refusal string, says ...string) {
	h.Helper()
	for _, part := range append(says, "setting_not_taken_by_model") {
		if !strings.Contains(refusal, part) {
			h.Fatalf("refused with %s, want it to say %q", refusal, part)
		}
	}
}

func TestASessionStartsWithSettingsItsModelTakes(t *testing.T) {
	h := newModelSettingsTest(t, `{"model":"test-claude","effort":"xhigh","persistent":true}`)
	h.has("test-claude", "xhigh", true)
	if setting := effectiveSettingOf(t, h.server, h.sessionID, msg.EffectiveSettingPersistent); setting.Value != true || setting.Layer != msg.EffectiveLayerSession {
		t.Fatalf("the effective config: %+v", setting)
	}

	h.sessionID = h.create(`{"model":"test-claude-small","effort":"xhigh"}`, 201)
	h.has("test-claude-small", "high", false)
	h.sessionID = h.create(`{"model":"test-claude-small","effort":"ludicrous"}`, 201)
	h.has("test-claude-small", "medium", false)
	h.sessionID = h.create(`{"model":"test-claude","persistent":false}`, 201)
	h.has("test-claude", "", false)
	if setting := effectiveSettingOf(t, h.server, h.sessionID, msg.EffectiveSettingPersistent); setting.Value != false || setting.Layer != msg.EffectiveLayerNone {
		t.Fatalf("the effective config: %+v", setting)
	}

	h.refusedSetting(h.create(`{"model":"test-claude-small","persistent":true}`, 422), "Test Claude Small has no persistent mode", "Test Claude does")
	h.refusedSetting(h.create(`{"model":"test-claude","effort":"persistent"}`, 422), "persistent is a mode and not an effort")
	// Nobody knows what a model outside the list takes: any effort, but no persistent mode.
	if err := h.server.modelStore.AddModel(models.Model{ID: "test-claude-unlisted", Name: "Unlisted", Provider: "anthropic", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	h.sessionID = h.create(`{"model":"test-claude-unlisted","effort":"xhigh"}`, 201)
	h.has("test-claude-unlisted", "xhigh", false)
	h.refusedSetting(h.create(`{"model":"test-claude-unlisted","persistent":true}`, 422))
}

func TestPersistentModeGoesOnAndOffWhileTheSessionRuns(t *testing.T) {
	h := newModelSettingsTest(t, `{"model":"test-claude","effort":"high"}`)
	h.send("Hello.")
	h.config(`{"persistent":true}`, 200)
	h.has("test-claude", "high", true)
	h.toldHarness(map[string]any{"persistent": true})
	h.config(`{"effort":"xhigh"}`, 200)
	h.has("test-claude", "xhigh", true)
	h.config(`{"persistent":false}`, 200)
	h.has("test-claude", "xhigh", false)
	h.toldHarness(map[string]any{"persistent": false})
	if changes := h.runChanges(); len(changes) != 0 {
		t.Fatalf("a change of settings on the same model wrote a line about its model: %+v", changes)
	}

	h.refusedSetting(h.config(`{"effort":"ludicrous"}`, 400), "low, medium, high, xhigh")
	h.refusedSetting(h.config(`{"effort":"persistent"}`, 400))
	h.refusedSetting(h.config(`{"model":"test-claude-small","persistent":true}`, 400))
	h.has("test-claude", "xhigh", false)
}

func TestSettingsFollowTheSessionToAnotherModel(t *testing.T) {
	changes := []string{
		"Persistent mode went off: Test Claude Small does not have it.",
		"The effort went from xhigh to high: Test Claude Small has no xhigh.",
	}
	told := map[string]any{"model": "test-claude-small", "effort": "high", "persistent": false}
	for name, change := range map[string]func(h *handoffTest){
		"the model menu": func(h *handoffTest) { h.config(`{"model":"test-claude-small"}`, 200) },
		"a handoff":      func(h *handoffTest) { h.handOff(msg.HandoffSessionRequest{Model: "test-claude-small"}) },
	} {
		t.Run(name, func(t *testing.T) {
			h := newModelSettingsTest(t, `{"model":"test-claude","effort":"xhigh","persistent":true}`)
			h.send("Hello.")
			change(h)
			h.has("test-claude-small", "high", false)
			h.toldHarness(told)
			lines := h.runChanges()
			if len(lines) != 1 || !slices.Equal(lines[0].RunChange.SettingChanges, changes) || !strings.HasSuffix(lines[0].Message, strings.Join(changes, " ")) {
				t.Fatalf("the chat's lines: %+v", lines)
			}
		})
	}

	// A new chat sends its model and its saved default effort together.
	h := newModelSettingsTest(t, `{"model":"test-claude"}`)
	h.config(`{"model":"test-claude-small","effort":"xhigh"}`, 200)
	h.has("test-claude-small", "high", false)
}

func TestPersistentModeEndsWhereAnotherAgentTakesOver(t *testing.T) {
	h := newModelSettingsTest(t, `{"model":"test-claude","effort":"xhigh","persistent":true}`)
	h.send("Hello.")
	h.inConversation("claude-conversation")

	fork := h.fork()
	fork.has("test-claude", "xhigh", false)
	h.has("test-claude", "xhigh", true)

	h.handOff(msg.HandoffSessionRequest{InstanceID: codexInstanceID})
	h.has("test-codex", "", false)
	lines := h.runChanges()
	last := lines[len(lines)-1]
	if last.Subtype != msg.SystemSubtypeSessionHandedOff || !slices.Equal(last.RunChange.SettingChanges, []string{"Persistent mode went off: Test Codex does not have it."}) {
		t.Fatalf("the line about the handoff: %+v %+v", last, last.RunChange)
	}
}

func TestHarnessesAnswerTheModelsTheirProgramsOffer(t *testing.T) {
	h := newModelSettingsTest(t, `{"model":"test-claude"}`)
	response := doJSON(t, h.server, "GET", "/harnesses", nil)
	defer response.Body.Close()
	var harnesses []msg.HarnessInfo
	if err := json.NewDecoder(response.Body).Decode(&harnesses); err != nil {
		t.Fatal(err)
	}
	listed := map[string]int{}
	for _, harness := range harnesses {
		if harness.ModelList != nil {
			listed[harness.Name] = len(harness.ModelList.Models)
		}
	}
	if len(listed) != 2 || listed[string(msg.HarnessClaudeCode)] != 2 || listed[string(msg.HarnessCodex)] != 1 {
		t.Fatalf("models listed: %v", listed)
	}
}

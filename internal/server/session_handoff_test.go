package server

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/agents/models"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

// handoffTest is a server with Claude Code and Codex on one machine, both
// played by the mock harness, and a chat on Claude Code.
type handoffTest struct {
	*testing.T
	server       *Server
	store        *store.Store
	claudeCodeID string
	sessionID    string
}

const codexInstanceID = "codex-here"

func newHandoffTest(t *testing.T, harnessConfig string) *handoffTest {
	t.Helper()
	mock := buildMockHarnessOnPath(t)
	for _, played := range []msg.Harness{msg.HarnessClaudeCode, msg.HarnessCodex} {
		script := fmt.Sprintf("#!/bin/sh\nMOCK_HARNESS_NAME=%s exec %s \"$@\"\n", played, mock)
		if err := os.WriteFile(filepath.Join(filepath.Dir(mock), msg.HarnessBinaryName(played)), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	srv, st, claudeCodeID := testServerWithInstance(t, msg.HarnessClaudeCode)
	if err := srv.harnessStore.CreateInstance(&msg.Instance{ID: codexInstanceID, MachineID: "m_test", Name: "codex", HarnessType: msg.HarnessCodex, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	for provider, modelIDs := range map[string][]string{"anthropic": {"test-claude", "test-claude-small"}, "openai": {"test-codex"}} {
		if err := srv.modelStore.AddProvider(models.Provider{ID: provider, Name: provider}); err != nil {
			t.Fatal(err)
		}
		for _, id := range modelIDs {
			if err := srv.modelStore.AddModel(models.Model{ID: id, Name: id, Provider: provider, Enabled: true}); err != nil {
				t.Fatal(err)
			}
		}
	}
	prefs := doJSON(t, srv, "PUT", "/bridge-prefs", msg.BridgePrefs{Defaults: map[string]msg.HarnessDefaults{
		string(msg.HarnessClaudeCode): {Model: "test-claude"}, string(msg.HarnessCodex): {Model: "test-codex"},
	}})
	prefs.Body.Close()
	if prefs.StatusCode != 200 {
		t.Fatalf("set the harness defaults: %d", prefs.StatusCode)
	}
	session := postCreateSession(t, srv, msg.CreateSessionRequest{Type: msg.SessionTypeInteractive, Purpose: msg.PurposeChat, Origin: "test",
		InstanceID: claudeCodeID, HarnessConfig: json.RawMessage(harnessConfig)})
	t.Cleanup(func() {
		if err := srv.harness.KillAndWaitForCleanup(session.SessionID, 10*time.Second); err != nil {
			t.Error(err)
		}
	})
	return &handoffTest{T: t, server: srv, store: st, claudeCodeID: claudeCodeID, sessionID: session.SessionID}
}

// send sends a message and waits for the answer to it.
func (h *handoffTest) send(text string) {
	h.Helper()
	answers := len(h.eventsOf(msg.EventResult))
	response := doJSON(h.T, h.server, "POST", "/sessions/"+h.sessionID+"/send", msg.SendMessageRequest{Message: text})
	defer response.Body.Close()
	if response.StatusCode >= 300 {
		body, _ := io.ReadAll(response.Body)
		h.Fatalf("send: %d %s", response.StatusCode, body)
	}
	h.waitForAnswer(answers + 1)
}

func (h *handoffTest) waitForAnswer(count int) {
	h.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for len(h.eventsOf(msg.EventResult)) < count {
		if time.Now().After(deadline) {
			h.Fatalf("no answer number %d", count)
		}
		time.Sleep(10 * time.Millisecond)
	}
	waitForSessionState(h.T, h.store, h.sessionID, "idle", 10*time.Second)
}

func (h *handoffTest) eventsOf(eventType msg.EventType) []msg.Event {
	h.Helper()
	stored, err := h.server.harness.SessionEvents().ListEventsSinceID(h.sessionID, 0)
	if err != nil {
		h.Fatal(err)
	}
	var events []msg.Event
	for _, entry := range stored {
		var event msg.Event
		if err := json.Unmarshal(entry.Data, &event); err != nil {
			h.Fatal(err)
		}
		if event.Type == eventType {
			events = append(events, event)
		}
	}
	return events
}

// runChanges are the lines in the chat that say what it runs on changed.
func (h *handoffTest) runChanges() []msg.SystemEvent {
	h.Helper()
	var changes []msg.SystemEvent
	for _, event := range h.eventsOf(msg.EventSystem) {
		if event.System.RunChange != nil {
			changes = append(changes, *event.System)
		}
	}
	return changes
}

// lastPrompt is the prompt the newest process of the session was started with.
func (h *handoffTest) lastPrompt() string {
	h.Helper()
	infos := h.eventsOf(msg.EventSessionInfo)
	if len(infos) == 0 {
		h.Fatal("no process reported its prompt")
	}
	return infos[len(infos)-1].Info.SystemPrompt
}

func (h *handoffTest) handOff(request msg.HandoffSessionRequest) msg.HandoffSessionResponse {
	h.Helper()
	response := doJSON(h.T, h.server, "POST", "/sessions/"+h.sessionID+"/handoff", request)
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)
	if response.StatusCode != 200 {
		h.Fatalf("handoff: %d %s", response.StatusCode, body)
	}
	var answer msg.HandoffSessionResponse
	if err := json.Unmarshal(body, &answer); err != nil {
		h.Fatal(err)
	}
	return answer
}

func (h *handoffTest) refuses(sessionID string, request any, status int, code string) {
	h.Helper()
	response := doJSON(h.T, h.server, "POST", "/sessions/"+sessionID+"/handoff", request)
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)
	if response.StatusCode != status || !strings.Contains(string(body), `"`+code+`"`) {
		h.Fatalf("handoff %+v: %d %s, want %d %s", request, response.StatusCode, body, status, code)
	}
}

func (h *handoffTest) options() msg.SessionHandoffOptions {
	h.Helper()
	response := doJSON(h.T, h.server, "GET", "/sessions/"+h.sessionID+"/handoff-options", nil)
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)
	var options msg.SessionHandoffOptions
	if response.StatusCode != 200 {
		h.Fatalf("handoff options: %d %s", response.StatusCode, body)
	}
	if err := json.Unmarshal(body, &options); err != nil {
		h.Fatal(err)
	}
	return options
}

func (h *handoffTest) publish(event msg.Event) {
	h.Helper()
	event.Harness, event.BridgeSessionID, event.Timestamp = msg.HarnessClaudeCode, h.sessionID, time.Now()
	if _, err := h.server.harness.BroadcastEvent(&event); err != nil {
		h.Fatal(err)
	}
}

// refuseMessageForUsageLimit writes what a message sent at a used-up
// subscription leaves in the log.
func (h *handoffTest) refuseMessageForUsageLimit(text, limitType string) {
	h.Helper()
	h.publish(msg.Event{Type: msg.EventUserMessage, Result: &msg.ResultEvent{Text: text}})
	h.publish(msg.Event{Type: msg.EventSystem, System: &msg.SystemEvent{Subtype: "rate_limit", RateLimitStatus: msg.RateLimitRejected,
		RateLimitType: limitType, RateLimitResetsAt: time.Now().Add(time.Hour).Unix()}})
	h.publish(msg.Event{Type: msg.EventError, Error: &msg.ErrorEvent{Code: "EXECUTION_ERROR", Message: "You've hit your limit"}})
	waitForSessionState(h.T, h.store, h.sessionID, "error", 10*time.Second)
}

func TestHandoffToAnotherHarnessKeepsTheChatAndTellsItWhatWasSaid(t *testing.T) {
	h := newHandoffTest(t, `{"model":"test-claude","permission_mode":"default"}`)
	h.send("The launch code word is heron.")
	if err := h.store.SetHarnessSessionID(h.sessionID, "claude-conversation"); err != nil {
		t.Fatal(err)
	}

	answer := h.handOff(msg.HandoffSessionRequest{InstanceID: codexInstanceID})
	session, handoff := answer.Session, answer.Handoff
	if session.SessionID != h.sessionID || session.InstanceID != codexInstanceID || session.Harness != msg.HarnessCodex ||
		session.State != "idle" || session.HarnessSessionID != "" || !strings.Contains(string(session.HarnessConfig), `"model":"test-codex"`) {
		t.Fatalf("the session after its handoff: %+v %s", session, session.HarnessConfig)
	}
	if session.Status == nil || session.Status.Reason != msg.ReasonHandedOff {
		t.Fatalf("its status: %+v", session.Status)
	}
	if handoff == nil || handoff.From.Model != "test-claude" || handoff.To.Model != "test-codex" || handoff.To.MachineName != "test-machine" ||
		handoff.Cause != msg.SessionHandoffRequested || handoff.FromHarnessSessionID != "claude-conversation" {
		t.Fatalf("the handoff's record: %+v", handoff)
	}
	changes := h.runChanges()
	if len(changes) != 1 || changes[0].Subtype != msg.SystemSubtypeSessionHandedOff || changes[0].RunChange.HandoffID != handoff.ID ||
		changes[0].RunChange.To != handoff.To || changes[0].RunChange.From != handoff.From {
		t.Fatalf("the chat's lines: %+v", changes)
	}

	h.send("Say the code word.")
	prompt := h.lastPrompt()
	for _, told := range []string{"The launch code word is heron.", "Mock response to: The launch code word is heron.", "Claude Code on test-machine with the model test-claude"} {
		if !strings.Contains(prompt, told) {
			t.Errorf("Codex was not told %q:\n%s", told, prompt)
		}
	}
	if strings.Contains(prompt, "Say the code word.") {
		t.Errorf("the new message is in the prompt as well:\n%s", prompt)
	}
	placement, recorded, err := h.store.SessionPlacementOf(h.sessionID)
	if err != nil || !recorded || placement.InstanceID != codexInstanceID || !strings.Contains(placement.Reason, "handed off") {
		t.Fatalf("placement: %+v %v %v", placement, recorded, err)
	}
}

// Claude Code can carry on a conversation it left, so going back to it resumes
// that conversation, told only what it missed.
func TestHandoffBackToClaudeCodeResumesTheConversationItLeft(t *testing.T) {
	h := newHandoffTest(t, `{"model":"test-claude"}`)
	h.send("First, on Claude Code.")
	if err := h.store.SetHarnessSessionID(h.sessionID, "claude-conversation"); err != nil {
		t.Fatal(err)
	}
	h.handOff(msg.HandoffSessionRequest{InstanceID: codexInstanceID})
	h.send("Second, on Codex.")
	for _, option := range h.options().Options {
		if option.CarriesOnEarlierConversation != (option.RunsOn.InstanceID == h.claudeCodeID) {
			t.Errorf("option %+v", option)
		}
	}

	answer := h.handOff(msg.HandoffSessionRequest{InstanceID: h.claudeCodeID, Model: "test-claude-small"})
	if answer.Session.HarnessSessionID != "claude-conversation" || answer.Handoff.ResumedHarnessSessionID != "claude-conversation" ||
		answer.Handoff.To.Model != "test-claude-small" {
		t.Fatalf("back on Claude Code: %+v, %+v", answer.Session, answer.Handoff)
	}
	handoffs, err := h.store.SessionHandoffs(h.sessionID)
	if err != nil || len(handoffs) != 2 {
		t.Fatalf("handoffs: %+v %v", handoffs, err)
	}
	carried := handoffs[1].CarriedContext
	if !strings.Contains(carried, "Second, on Codex.") || strings.Contains(carried, "First, on Claude Code.") {
		t.Fatalf("Claude Code is told what it already has, or not what it missed:\n%s", carried)
	}
	if !strings.Contains(handoffs[0].CarriedContext, "First, on Claude Code.") {
		t.Fatalf("Codex was told:\n%s", handoffs[0].CarriedContext)
	}
}

func TestHandoffToAnotherModelStaysWhereItIs(t *testing.T) {
	h := newHandoffTest(t, `{"model":"test-claude"}`)
	h.send("Hello.")
	answer := h.handOff(msg.HandoffSessionRequest{Model: "test-claude-small"})
	if answer.Handoff != nil || answer.Session.InstanceID != h.claudeCodeID || !strings.Contains(string(answer.Session.HarnessConfig), `"model":"test-claude-small"`) {
		t.Fatalf("after changing the model: %+v", answer)
	}
	changes := h.runChanges()
	if len(changes) != 1 || changes[0].Subtype != msg.SystemSubtypeSessionModelChanged || changes[0].RunChange.From.Model != "test-claude" ||
		changes[0].RunChange.To.Model != "test-claude-small" {
		t.Fatalf("the chat's lines: %+v", changes)
	}
	h.refuses(h.sessionID, msg.HandoffSessionRequest{Model: "test-claude-small"}, 400, "nothing_changes")
	h.refuses(h.sessionID, msg.HandoffSessionRequest{Model: "test-codex"}, 400, "model_not_on_harness")
	h.refuses(h.sessionID, msg.HandoffSessionRequest{}, 400, "nothing_changes")

	// The chat's own model menu writes the same line, once.
	for range 2 {
		response := doJSON(t, h.server, "POST", "/sessions/"+h.sessionID+"/config", msg.ConfigSessionRequest{Model: "test-claude"})
		response.Body.Close()
		if response.StatusCode != 200 {
			t.Fatalf("config: %d", response.StatusCode)
		}
	}
	if changes := h.runChanges(); len(changes) != 2 || changes[1].RunChange.To.Model != "test-claude" {
		t.Fatalf("after the model menu: %+v", changes)
	}
}

func TestModelChosenBeforeTheFirstMessageIsNoChange(t *testing.T) {
	h := newHandoffTest(t, `{"model":"test-claude"}`)
	response := doJSON(t, h.server, "POST", "/sessions/"+h.sessionID+"/config", msg.ConfigSessionRequest{Model: "test-claude-small"})
	response.Body.Close()
	if changes := h.runChanges(); response.StatusCode != 200 || len(changes) != 0 {
		t.Fatalf("%d, the chat's lines: %+v", response.StatusCode, changes)
	}
}

func TestHandoffAtAUsageLimitSendsTheUnansweredMessageAgain(t *testing.T) {
	h := newHandoffTest(t, `{"model":"test-claude"}`)
	h.send("Hello.")
	h.refuseMessageForUsageLimit("Please sort the list.", "five_hour")

	options := h.options()
	if options.UsageLimit == nil || options.UsageLimit.LimitType != "five_hour" || options.UsageLimitIsForModelOnly || !options.HasUnansweredMessage || options.RefusedBecause != "" {
		t.Fatalf("options at the limit: %+v", options)
	}
	for _, option := range options.Options {
		if limited := option.UsageLimitReached != ""; limited != (option.RunsOn.Harness == msg.HarnessClaudeCode) {
			t.Errorf("option %+v", option)
		}
	}

	answers := len(h.eventsOf(msg.EventResult))
	answer := h.handOff(msg.HandoffSessionRequest{InstanceID: codexInstanceID, ResendUnansweredMessage: true})
	if answer.ResendError != "" || answer.Handoff.Cause != msg.SessionHandoffUsageLimit {
		t.Fatalf("%+v", answer)
	}
	h.waitForAnswer(answers + 1)
	messages := h.eventsOf(msg.EventUserMessage)
	report := messages[len(messages)-1].Result.Text
	if len(messages) != 3 || !strings.HasPrefix(report, `<bridge-report kind="handoff">`) || !strings.Contains(report, "Please sort the list.") ||
		!strings.Contains(report, "five hour limit") {
		t.Fatalf("messages %d, the last: %s", len(messages), report)
	}
	prompt := h.lastPrompt()
	if !strings.Contains(prompt, "Hello.") || strings.Contains(prompt, "Please sort the list.") {
		t.Fatalf("Codex was told:\n%s", prompt)
	}
	session, err := h.store.GetSession(h.sessionID)
	if err != nil || session.Status == nil || session.Status.RateLimit != nil {
		t.Fatalf("the limit of the harness it left still shows: %+v %v", session.Status, err)
	}
	h.refuses(h.sessionID, msg.HandoffSessionRequest{InstanceID: h.claudeCodeID, Model: "test-claude", ResendUnansweredMessage: true}, 409, "no_unanswered_message")
}

// A limit on one model alone leaves the harness's other models.
func TestModelLimitIsOfferedAnotherModelOnTheSameHarness(t *testing.T) {
	h := newHandoffTest(t, `{"model":"test-claude"}`)
	h.refuseMessageForUsageLimit("Please sort the list.", "seven_day_opus")
	if options := h.options(); !options.UsageLimitIsForModelOnly || !options.HasUnansweredMessage {
		t.Fatalf("options at the model's limit: %+v", options)
	}
	answer := h.handOff(msg.HandoffSessionRequest{Model: "test-claude-small", ResendUnansweredMessage: true})
	if answer.ResendError != "" || answer.Handoff != nil {
		t.Fatalf("%+v", answer)
	}
	h.waitForAnswer(1)
	messages := h.eventsOf(msg.EventUserMessage)
	if len(messages) != 2 || !strings.Contains(messages[1].Result.Text, "test-claude-small") {
		t.Fatalf("messages: %+v", messages)
	}
}

func TestHandoffRefusals(t *testing.T) {
	h := newHandoffTest(t, `{"model":"test-claude","allowed_tools":["Read"]}`)
	h.refuses("br_missing", msg.HandoffSessionRequest{InstanceID: codexInstanceID}, 404, "session_not_found")
	h.refuses(h.sessionID, msg.HandoffSessionRequest{InstanceID: "missing"}, 404, "instance_not_found")
	h.refuses(h.sessionID, map[string]any{"instance": codexInstanceID}, 400, "invalid_body")
	h.refuses(h.sessionID, msg.HandoffSessionRequest{InstanceID: codexInstanceID, ResendUnansweredMessage: true}, 409, "no_unanswered_message")
	// A restriction Codex would not keep must not fall away unsaid.
	h.refuses(h.sessionID, msg.HandoffSessionRequest{InstanceID: codexInstanceID}, 409, "setting_does_not_translate")
	for _, option := range h.options().Options {
		if option.RunsOn.InstanceID == codexInstanceID && !strings.Contains(option.UnavailableBecause, "allowed_tools") {
			t.Errorf("the option does not say why: %+v", option)
		}
	}

	response := doJSON(t, h.server, "POST", "/sessions/"+h.sessionID+"/send", msg.SendMessageRequest{Message: "please hang"})
	response.Body.Close()
	waitForSessionState(t, h.store, h.sessionID, string(msg.SessionToolRunning), 10*time.Second)
	h.refuses(h.sessionID, msg.HandoffSessionRequest{InstanceID: codexInstanceID}, 409, "session_busy")
	if options := h.options(); !strings.Contains(options.RefusedBecause, "working") {
		t.Errorf("options while it works: %+v", options)
	}
}

func TestForkIsNotedInTheChatItLeft(t *testing.T) {
	h := newHandoffTest(t, `{"model":"test-claude"}`)
	h.send("Hello.")
	if err := h.store.SetHarnessSessionID(h.sessionID, "claude-conversation"); err != nil {
		t.Fatal(err)
	}
	response := doJSON(t, h.server, "POST", "/sessions/"+h.sessionID+"/fork", msg.ForkSessionRequest{DisplayName: "fork", Type: msg.SessionTypeInteractive})
	defer response.Body.Close()
	var forked store.Session
	if err := json.NewDecoder(response.Body).Decode(&forked); err != nil {
		t.Fatalf("fork: %d %v", response.StatusCode, err)
	}
	t.Cleanup(func() { _ = h.server.harness.KillAndWaitForCleanup(forked.SessionID, 10*time.Second) })
	changes := h.runChanges()
	if len(changes) != 1 || changes[0].Subtype != msg.SystemSubtypeSessionForked || changes[0].RunChange.ForkedSessionID != forked.SessionID ||
		changes[0].RunChange.To.Model != "test-claude" {
		t.Fatalf("the chat's lines: %+v", changes)
	}
}

// A fork copies the harness conversation of a chat that was handed off, and
// that conversation alone does not say what came before the handoff.
func TestForkOfAHandedOffChatIsToldWhatWasSaidBeforeTheHandoff(t *testing.T) {
	h := newHandoffTest(t, `{"model":"test-claude"}`)
	h.send("The launch code word is heron.")
	h.handOff(msg.HandoffSessionRequest{InstanceID: codexInstanceID})
	h.send("Say the code word.")
	if err := h.store.SetHarnessSessionID(h.sessionID, "codex-thread"); err != nil {
		t.Fatal(err)
	}
	response := doJSON(t, h.server, "POST", "/sessions/"+h.sessionID+"/fork", msg.ForkSessionRequest{DisplayName: "fork", Type: msg.SessionTypeInteractive})
	defer response.Body.Close()
	var forked store.Session
	if err := json.NewDecoder(response.Body).Decode(&forked); err != nil {
		t.Fatalf("fork: %d %v", response.StatusCode, err)
	}
	t.Cleanup(func() { _ = h.server.harness.KillAndWaitForCleanup(forked.SessionID, 10*time.Second) })
	if forked.Harness != msg.HarnessCodex || forked.InstanceID != codexInstanceID {
		t.Fatalf("the fork runs on %s %s", forked.Harness, forked.InstanceID)
	}
	fork := &handoffTest{T: t, server: h.server, store: h.store, claudeCodeID: h.claudeCodeID, sessionID: forked.SessionID}
	fork.send("Go on from here.")
	if prompt := fork.lastPrompt(); !strings.Contains(prompt, "The launch code word is heron.") {
		t.Fatalf("the fork was not told what was said before the handoff:\n%s", prompt)
	}
}

// The conversation a chat left at a handoff is still on disk, and a discovery
// pass keeps finding it. What it says about itself is not about the chat now.
func TestAConversationLeftAtAHandoffRepairsNothing(t *testing.T) {
	h := newHandoffTest(t, `{"model":"test-claude"}`)
	h.send("Hello.")
	if err := h.store.SetHarnessSessionID(h.sessionID, "claude-conversation"); err != nil {
		t.Fatal(err)
	}
	h.handOff(msg.HandoffSessionRequest{InstanceID: codexInstanceID})
	before, err := h.store.GetSession(h.sessionID)
	if err != nil {
		t.Fatal(err)
	}
	found := msg.StoredSession{HarnessSessionID: "claude-conversation", Harness: msg.HarnessClaudeCode, Prompt: "Hello.", Project: "/work/left-behind"}
	if h.server.sessions.FillOrRepairDiscoveredSessionMetadata("[test]", h.sessionID, found) {
		t.Error("the conversation it left changed the chat")
	}
	after, err := h.store.GetSession(h.sessionID)
	if err != nil {
		t.Fatal(err)
	}
	if after.WorkingDir != before.WorkingDir || after.DisplayName != before.DisplayName {
		t.Errorf("the chat was (%q, %q) and is (%q, %q)", before.DisplayName, before.WorkingDir, after.DisplayName, after.WorkingDir)
	}
}

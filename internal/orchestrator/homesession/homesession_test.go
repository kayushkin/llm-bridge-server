package homesession

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/orchestrator/bridgeclient"
	"github.com/kayushkin/llm-bridge-server/internal/orchestrator/orchestratorstore"
	"github.com/kayushkin/llm-bridge-server/internal/orchestrator/persona"
	"github.com/kayushkin/llm-bridge-server/postgresstorage"
	"github.com/kayushkin/llm-bridge-server/postgresstorage/postgrestest"
	"github.com/kayushkin/llm-bridge/msg"
)

// fakeBridge is the slice of llm-bridge-server the home session uses.
type fakeBridge struct {
	mu       sync.Mutex
	sessions map[string]*fakeSession
	created  []map[string]any
	renamed  []string
	sent     []string
	// failReads answers every GET /sessions/{id} with this status when set.
	failReads int
	// failReadsBody is the body sent with failReads; empty means
	// "bridge is restarting".
	failReadsBody string
	// failFolder answers every PUT /sessions/{id}/folder with a 500 when set.
	failFolder bool
	next       int
}

type fakeSession struct {
	ID         string
	Harness    string
	InstanceID string
	Spend      float64
	MaxBudget  float64
	Model      string
	Effort     string
	Directory  string
	Folder     string
}

func (f *fakeBridge) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/sessions":
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		f.created = append(f.created, body)
		f.next++
		id := fmt.Sprintf("br_%d", f.next)
		model, _ := body["harness_config"].(map[string]any)["model"].(string)
		effort, _ := body["harness_config"].(map[string]any)["effort"].(string)
		directory, _ := body["working_dir"].(string)
		f.sessions[id] = &fakeSession{ID: id, Model: model, Effort: effort, Directory: directory,
			Harness: body["harness"].(string), InstanceID: body["instance_id"].(string)}
		f.write(w, f.sessions[id])
	case len(parts) == 2 && r.Method == http.MethodGet:
		if f.failReads != 0 {
			body := f.failReadsBody
			if body == "" {
				body = "bridge is restarting"
			}
			http.Error(w, body, f.failReads)
			return
		}
		session, ok := f.sessions[parts[1]]
		if !ok {
			http.Error(w, "session not found", http.StatusNotFound)
			return
		}
		f.write(w, session)
	case len(parts) == 3 && parts[2] == "rename":
		var body struct {
			DisplayName string `json:"display_name"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		f.renamed = append(f.renamed, parts[1]+"="+body.DisplayName)
		w.Write([]byte(`{}`))
	case r.Method == http.MethodPut && len(parts) == 3 && parts[2] == "folder":
		if f.failFolder {
			http.Error(w, "database is down", http.StatusInternalServerError)
			return
		}
		var body msg.SetSessionFolderRequest
		json.NewDecoder(r.Body).Decode(&body)
		f.sessions[parts[1]].Folder = body.Folder
		w.WriteHeader(http.StatusNoContent)
	case len(parts) == 3 && parts[2] == "config":
		var body struct {
			MaxBudget *float64 `json:"max_budget"`
			Model     string   `json:"model"`
			Effort    string   `json:"effort"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		if body.MaxBudget != nil {
			f.sessions[parts[1]].MaxBudget = *body.MaxBudget
		}
		if body.Model != "" {
			f.sessions[parts[1]].Model = body.Model
		}
		if body.Effort != "" {
			f.sessions[parts[1]].Effort = body.Effort
		}
		w.Write([]byte(`{}`))
	case len(parts) == 3 && parts[2] == "send":
		var body struct {
			Message string `json:"message"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		f.sent = append(f.sent, parts[1]+": "+body.Message)
		w.Write([]byte(`{"status":"sent","message_id":"msg_1"}`))
	default:
		http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusTeapot)
	}
}

func (f *fakeBridge) write(w http.ResponseWriter, s *fakeSession) {
	json.NewEncoder(w).Encode(map[string]any{
		"harness": s.Harness, "instance_id": s.InstanceID,
		"session_id": s.ID, "spend_usd": s.Spend, "max_budget_usd": s.MaxBudget,
		"harness_config": map[string]any{"model": s.Model, "effort": s.Effort},
		"working_dir":    s.Directory,
	})
}

func newManager(t *testing.T, limit float64) (*Manager, *fakeBridge, *orchestratorstore.Store) {
	t.Helper()
	fake := &fakeBridge{sessions: map[string]*fakeSession{}}
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	module, err := orchestratorstore.Module()
	if err != nil {
		t.Fatal(err)
	}
	stateStore := orchestratorstore.New(postgrestest.NewDatabase(t, module).Open(module, postgresstorage.ScanTimestampsInUTC))
	if _, err := stateStore.UpdateSettings(context.Background(), nil, &limit); err != nil {
		t.Fatal(err)
	}
	options := Options{
		Persona: persona.Addresses{
			BridgeURL: "http://localhost:8160", HomeSessionPrincipalID: "principal_000001",
			HomeSessionDirectory: filepath.Join(t.TempDir(), "home-session"), ChangelogPath: filepath.Join(t.TempDir(), "changelog.md"),
		},
		Harness: msg.HarnessClaudeCode, InstanceID: "claude-test",
		Model: "claude-fable-5-1", Effort: "low", PersonaName: "Claxon",
	}
	manager := New(bridgeclient.New(server.URL, server.Client()), stateStore, fixedOptions(options))
	return manager, fake, stateStore
}

func fixedOptions(options Options) func(context.Context) (Options, error) {
	return func(context.Context) (Options, error) { return options, nil }
}

func optionsOf(t *testing.T, manager *Manager) Options {
	t.Helper()
	options, err := manager.options(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return options
}

func homeSessionOf(t *testing.T, store *orchestratorstore.Store) (orchestratorstore.HomeSession, bool) {
	t.Helper()
	record, ok, err := store.HomeSession(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return record, ok
}

func weekOf(t *testing.T, store *orchestratorstore.Store) orchestratorstore.WeekSpend {
	t.Helper()
	week, err := store.Week(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return week
}

func TestEnsureCreatesTheHomeSessionOnceAndReusesIt(t *testing.T) {
	manager, fake, stateStore := newManager(t, 50)
	first, err := manager.Ensure(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(fake.created) != 1 {
		t.Fatalf("created %d sessions, want 1", len(fake.created))
	}
	request := fake.created[0]
	for key, want := range map[string]any{
		"harness": "claude_code", "principal_id": "principal_000001", "type": "interactive",
		"purpose": "chat", "origin": "orchestrator", "working_dir": optionsOf(t, manager).Directory(),
	} {
		if request[key] != want {
			t.Errorf("create %s = %v, want %v", key, request[key], want)
		}
	}
	if model := request["harness_config"].(map[string]any)["model"]; model != "claude-fable-5-1" {
		t.Errorf("create harness_config.model = %v", model)
	}
	if effort := request["harness_config"].(map[string]any)["effort"]; effort != "low" {
		t.Errorf("create harness_config.effort = %v, want low", effort)
	}
	if len(fake.renamed) != 1 || fake.renamed[0] != first.SessionID+"=Claxon" {
		t.Errorf("renamed = %v, want the new session named %q by rename, so the renamer leaves it", fake.renamed, "Claxon")
	}
	if got := fake.sessions[first.SessionID].MaxBudget; got != 50 {
		t.Errorf("ceiling = %v, want the week's 50", got)
	}
	record, ok := homeSessionOf(t, stateStore)
	if !ok || record.SessionID != first.SessionID {
		t.Fatalf("state records %+v, want %s", record, first.SessionID)
	}

	// A restart: a new manager over the same state reuses the session.
	again := New(manager.bridge, stateStore, manager.options)
	second, err := again.Ensure(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if second.SessionID != first.SessionID || len(fake.created) != 1 {
		t.Fatalf("second Ensure gave %s after %d creates, want %s reused", second.SessionID, len(fake.created), first.SessionID)
	}
}

func TestEnsureReplacesAHomeSessionTheBridgeNoLongerHasAndKeepsTheWeeksSpend(t *testing.T) {
	manager, fake, stateStore := newManager(t, 50)
	first, err := manager.Ensure(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	fake.sessions[first.SessionID].Spend = 12
	if _, err := manager.Ensure(context.Background()); err != nil {
		t.Fatal(err)
	}
	delete(fake.sessions, first.SessionID)

	second, err := manager.Ensure(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if second.SessionID == first.SessionID || len(fake.created) != 2 {
		t.Fatalf("after a 404 got %s with %d creates, want a new session", second.SessionID, len(fake.created))
	}
	record, _ := homeSessionOf(t, stateStore)
	if record.SessionID != second.SessionID || record.ReplacedSessionID != first.SessionID {
		t.Fatalf("state records %+v, want %s replacing %s", record, second.SessionID, first.SessionID)
	}
	week := weekOf(t, stateStore)
	if week.SpentUSD != 12 {
		t.Errorf("week spent = %v, want the 12 the gone session spent", week.SpentUSD)
	}
	if got := fake.sessions[second.SessionID].MaxBudget; got != 38 {
		t.Errorf("new session ceiling = %v, want the 38 left of the week", got)
	}
}

func TestEnsureReplacesAHomeSessionThatRunsInAnotherDirectory(t *testing.T) {
	manager, fake, stateStore := newManager(t, 50)
	first, err := manager.Ensure(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	fake.sessions[first.SessionID].Spend = 12
	if _, err := manager.Ensure(context.Background()); err != nil {
		t.Fatal(err)
	}
	// The state directory moved: the session the bridge still has runs where
	// the hook and the persona no longer are.
	moved := optionsOf(t, manager)
	moved.Persona.HomeSessionDirectory = filepath.Join(t.TempDir(), "moved-home-session")
	second, err := New(manager.bridge, stateStore, fixedOptions(moved)).Ensure(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if second.SessionID == first.SessionID || len(fake.created) != 2 {
		t.Fatalf("after a move got %s with %d creates, want a new session", second.SessionID, len(fake.created))
	}
	if got := fake.created[1]["working_dir"]; got != moved.Directory() {
		t.Errorf("new session working_dir = %v, want %s", got, moved.Directory())
	}
	if old, stillThere := fake.sessions[first.SessionID]; !stillThere {
		t.Errorf("the old session was removed from the bridge; it should stay as history")
	} else if old.Folder != "Archive" {
		t.Errorf("the old session is in folder %q, want Archive", old.Folder)
	}
	record, _ := homeSessionOf(t, stateStore)
	if record.SessionID != second.SessionID || record.ReplacedSessionID != first.SessionID {
		t.Fatalf("state records %+v, want %s replacing %s", record, second.SessionID, first.SessionID)
	}
	week := weekOf(t, stateStore)
	if week.SpentUSD != 12 {
		t.Errorf("week spent = %v, want the 12 the old session spent", week.SpentUSD)
	}
}

func TestSwitchToCodexKeepsHistoryAndLatestSpend(t *testing.T) {
	manager, fake, stateStore := newManager(t, 50)
	first, err := manager.Ensure(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	fake.sessions[first.SessionID].Spend = 12
	options := optionsOf(t, manager)
	options.InstanceID, options.Harness, options.Model = "codex-test", msg.HarnessCodex, "gpt-6.3-astra"
	manager.options = fixedOptions(options)
	second, err := manager.Ensure(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if first.SessionID == second.SessionID || second.InstanceID != options.InstanceID || second.Harness != string(msg.HarnessCodex) || second.HarnessConfig.Model != options.Model || second.HarnessConfig.Effort != "low" {
		t.Fatalf("wrong home after switching to Codex: %+v", second)
	}
	if old := fake.sessions[first.SessionID]; old == nil || old.Model != first.HarnessConfig.Model {
		t.Fatalf("lost or changed the previous chat: %+v", old)
	}
	// Any other route on the old chat, such as mark-done, which dismisses its
	// open signals, is a 418 from the fake and would have failed Ensure.
	if old, home := fake.sessions[first.SessionID].Folder, fake.sessions[second.SessionID].Folder; old != "Archive" || home != "" {
		t.Fatalf("the replaced chat is in folder %q and the new one in %q, want only the replaced one in Archive", old, home)
	}
	if weekOf(t, stateStore).SpentUSD != 12 || fake.sessions[second.SessionID].MaxBudget != 38 {
		t.Fatal("the new home did not inherit the remaining weekly budget")
	}
	content, err := os.ReadFile(filepath.Join(options.Directory(), "AGENTS.md"))
	if err != nil || !strings.Contains(string(content), "You are **Claxon**") {
		t.Fatalf("missing Codex persona: %v", err)
	}
	again, err := manager.Ensure(t.Context())
	if err != nil || again.SessionID != second.SessionID || len(fake.created) != 2 {
		t.Fatalf("expected to reuse the new home, got %s, %v", again.SessionID, err)
	}
}

func TestAFailedArchiveKeepsTheOldHomeSessionOnRecordUntilTheNextCall(t *testing.T) {
	manager, fake, stateStore := newManager(t, 50)
	first, err := manager.Ensure(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	options := optionsOf(t, manager)
	options.InstanceID, options.Harness = "codex-test", msg.HarnessCodex
	manager.options = fixedOptions(options)

	fake.failFolder = true
	if _, err := manager.Ensure(t.Context()); err == nil || !strings.Contains(err.Error(), first.SessionID) {
		t.Fatalf("Ensure with a failed archive gave %v, want an error naming %s", err, first.SessionID)
	}
	if record, _ := homeSessionOf(t, stateStore); record.SessionID != first.SessionID || len(fake.created) != 1 {
		t.Fatalf("after a failed archive the home is %s with %d creates, want %s kept", record.SessionID, len(fake.created), first.SessionID)
	}

	fake.failFolder = false
	second, err := manager.Ensure(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if second.SessionID == first.SessionID || fake.sessions[first.SessionID].Folder != "Archive" {
		t.Fatalf("the next call gave %s and left the old chat in %q, want a new chat and the old one in Archive", second.SessionID, fake.sessions[first.SessionID].Folder)
	}
}

func TestEnsureDoesNotCreateASecondSessionWhenTheBridgeCannotAnswer(t *testing.T) {
	manager, fake, _ := newManager(t, 50)
	if _, err := manager.Ensure(context.Background()); err != nil {
		t.Fatal(err)
	}
	fake.failReads = http.StatusBadGateway
	if _, err := manager.Ensure(context.Background()); err == nil || !strings.Contains(err.Error(), "502") {
		t.Fatalf("Ensure with the bridge answering 502 = %v, want that error", err)
	}
	if len(fake.created) != 1 {
		t.Fatalf("created %d sessions, want still 1", len(fake.created))
	}
}

func TestEnsureFollowsTheSpendIntoTheCeilingAndRepinsAMovedModelAndEffort(t *testing.T) {
	manager, fake, stateStore := newManager(t, 50)
	session, err := manager.Ensure(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	fake.sessions[session.SessionID].Spend = 7.5
	fake.sessions[session.SessionID].Model = "claude-older"
	fake.sessions[session.SessionID].Effort = "high"
	if _, err := manager.Ensure(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := fake.sessions[session.SessionID].Model; got != "claude-fable-5-1" {
		t.Errorf("model = %s, want re-pinned to claude-fable-5-1", got)
	}
	if got := fake.sessions[session.SessionID].Effort; got != "low" {
		t.Errorf("effort = %s, want re-pinned to low", got)
	}
	week := weekOf(t, stateStore)
	if week.SpentUSD != 7.5 {
		t.Errorf("week spent = %v, want 7.5 from the session's spend_usd", week.SpentUSD)
	}
	zero := 0.0
	if _, err := stateStore.UpdateSettings(context.Background(), nil, &zero); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Ensure(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := fake.sessions[session.SessionID].MaxBudget; got != 0 {
		t.Errorf("ceiling with no weekly limit = %v, want 0 (none)", got)
	}
}

func TestSendGoesToTheHomeSession(t *testing.T) {
	manager, fake, _ := newManager(t, 50)
	sessionID, messageID, err := manager.Send(context.Background(), "Autonomous sweep.")
	if err != nil {
		t.Fatal(err)
	}
	if messageID != "msg_1" || len(fake.sent) != 1 || fake.sent[0] != sessionID+": Autonomous sweep." {
		t.Fatalf("sent %v (message %s), want the sweep in %s", fake.sent, messageID, sessionID)
	}
}

func TestPrepareDirectoryWritesTheHookAndACopyOfThePersona(t *testing.T) {
	manager, _, _ := newManager(t, 50)
	if err := manager.PrepareDirectory(context.Background()); err != nil {
		t.Fatal(err)
	}
	directory := optionsOf(t, manager).Directory()
	rendered, err := os.ReadFile(filepath.Join(directory, "CLAUDE.md"))
	if err != nil || !strings.Contains(string(rendered), "You are **Claxon**") || !strings.Contains(string(rendered), "(`principal_000001`)") {
		t.Fatalf("CLAUDE.md = %q, %v", rendered, err)
	}
	if info, _ := os.Lstat(filepath.Join(directory, "CLAUDE.md")); info.Mode()&os.ModeSymlink != 0 {
		t.Fatal("CLAUDE.md is a link; a write through it would land elsewhere")
	}
	settings, err := os.ReadFile(filepath.Join(directory, ".claude", "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var parsed struct {
		Hooks map[string][]struct {
			Hooks []struct {
				Type    string `json:"type"`
				Command string `json:"command"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(settings, &parsed); err != nil {
		t.Fatal(err)
	}
	command := parsed.Hooks["UserPromptSubmit"][0].Hooks[0].Command
	if !strings.Contains(command, `-X POST -H "Authorization: Bearer $LLM_BRIDGE_PRINCIPAL_TOKEN" 'http://localhost:8160/orchestrator/home-session/changes?format=text'`) || !strings.Contains(command, "WARNING") {
		t.Fatalf("hook command = %s", command)
	}

	// A persona that cannot be rendered stops the copy.
	broken := optionsOf(t, manager)
	broken.Persona.ChangelogPath = ""
	if err := New(manager.bridge, nil, fixedOptions(broken)).CopyPersona(context.Background()); err == nil {
		t.Fatal("a persona that does not render was copied")
	}
}

// A 404 that is not the bridge's own "session not found" (Go's router text
// for a route the server does not have, so a wrong bridge URL or path) must
// fail Ensure, not replace the home session and lose its conversation.
func TestEnsureKeepsTheHomeSessionWhenA404IsNotTheBridgesOwnMiss(t *testing.T) {
	manager, fake, stateStore := newManager(t, 50)
	first, err := manager.Ensure(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	fake.failReads, fake.failReadsBody = http.StatusNotFound, "404 page not found"

	if _, err := manager.Ensure(context.Background()); err == nil {
		t.Fatal("Ensure succeeded on a 404 that is not the bridge's own miss")
	}
	if len(fake.created) != 1 {
		t.Fatalf("Ensure created %d sessions, want the first one kept", len(fake.created))
	}
	record, _ := homeSessionOf(t, stateStore)
	if record.SessionID != first.SessionID {
		t.Fatalf("state records %s, want %s kept", record.SessionID, first.SessionID)
	}
}

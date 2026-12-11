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
	next          int
}

type fakeSession struct {
	ID        string
	Spend     float64
	MaxBudget float64
	Model     string
	Effort    string
	Directory string
}

func (f *fakeBridge) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer principal-token" {
		http.Error(w, "no token", http.StatusUnauthorized)
		return
	}
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/self":
		w.Write([]byte(`{"principal_id":"principal_000155"}`))
	case r.Method == http.MethodGet && r.URL.Path == "/grants/principals/principal_000155/effective" &&
		r.URL.Query().Get("relation") == "can_start_sessions_as" && r.URL.Query().Get("resource_type") == "principal":
		w.Write([]byte(`[{"id":"grant_000020","resource_id":"principal_000001"}]`))
	case r.Method == http.MethodPost && r.URL.Path == "/sessions":
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		f.created = append(f.created, body)
		f.next++
		id := fmt.Sprintf("br_%d", f.next)
		model, _ := body["harness_config"].(map[string]any)["model"].(string)
		effort, _ := body["harness_config"].(map[string]any)["effort"].(string)
		directory, _ := body["working_dir"].(string)
		f.sessions[id] = &fakeSession{ID: id, Model: model, Effort: effort, Directory: directory}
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
	stateStore, err := orchestratorstore.Open(filepath.Join(t.TempDir(), "state.json"), limit)
	if err != nil {
		t.Fatal(err)
	}
	directory := filepath.Join(t.TempDir(), "home-session")
	persona := filepath.Join(t.TempDir(), "persona.md")
	if err := os.WriteFile(persona, []byte("You are Claxon.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	manager := New(bridgeclient.New(server.URL, "principal-token"), stateStore, Options{
		Directory: directory, PersonaPath: persona,
		Model: "claude-fable-5-1", Effort: "low", OrchestratorURL: "http://localhost:8310",
		PersonaName: "Claxon",
	})
	return manager, fake, stateStore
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
		"purpose": "chat", "origin": "orchestrator", "working_dir": manager.options.Directory,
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
	record, ok := stateStore.HomeSession()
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
	record, _ := stateStore.HomeSession()
	if record.SessionID != second.SessionID || record.ReplacedSessionID != first.SessionID {
		t.Fatalf("state records %+v, want %s replacing %s", record, second.SessionID, first.SessionID)
	}
	week, _ := stateStore.Week()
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
	moved := manager.options
	moved.Directory = filepath.Join(t.TempDir(), "moved-home-session")
	second, err := New(manager.bridge, stateStore, moved).Ensure(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if second.SessionID == first.SessionID || len(fake.created) != 2 {
		t.Fatalf("after a move got %s with %d creates, want a new session", second.SessionID, len(fake.created))
	}
	if got := fake.created[1]["working_dir"]; got != moved.Directory {
		t.Errorf("new session working_dir = %v, want %s", got, moved.Directory)
	}
	if _, stillThere := fake.sessions[first.SessionID]; !stillThere {
		t.Errorf("the old session was removed from the bridge; it should stay as history")
	}
	record, _ := stateStore.HomeSession()
	if record.SessionID != second.SessionID || record.ReplacedSessionID != first.SessionID {
		t.Fatalf("state records %+v, want %s replacing %s", record, second.SessionID, first.SessionID)
	}
	week, _ := stateStore.Week()
	if week.SpentUSD != 12 {
		t.Errorf("week spent = %v, want the 12 the old session spent", week.SpentUSD)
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
	week, _ := stateStore.Week()
	if week.SpentUSD != 7.5 {
		t.Errorf("week spent = %v, want 7.5 from the session's spend_usd", week.SpentUSD)
	}
	zero := 0.0
	stateStore.UpdateSettings(nil, &zero)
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
	if err := manager.PrepareDirectory(); err != nil {
		t.Fatal(err)
	}
	persona, err := os.ReadFile(filepath.Join(manager.options.Directory, "CLAUDE.md"))
	if err != nil || string(persona) != "You are Claxon.\n" {
		t.Fatalf("CLAUDE.md = %q, %v", persona, err)
	}
	if info, _ := os.Lstat(filepath.Join(manager.options.Directory, "CLAUDE.md")); info.Mode()&os.ModeSymlink != 0 {
		t.Fatal("CLAUDE.md is a link into the persona's repo; a write through it would dirty the repo")
	}
	settings, err := os.ReadFile(filepath.Join(manager.options.Directory, ".claude", "settings.json"))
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
	if !strings.Contains(command, "-X POST 'http://localhost:8310/home-session/changes?format=text'") || !strings.Contains(command, "WARNING") {
		t.Fatalf("hook command = %s", command)
	}

	// A persona edit reaches the copy; a persona that is gone is an error.
	os.WriteFile(manager.options.PersonaPath, []byte("You are Claxon, edited.\n"), 0o644)
	if err := manager.CopyPersona(); err != nil {
		t.Fatal(err)
	}
	if persona, _ := os.ReadFile(filepath.Join(manager.options.Directory, "CLAUDE.md")); string(persona) != "You are Claxon, edited.\n" {
		t.Fatalf("CLAUDE.md after the edit = %q", persona)
	}
	os.Remove(manager.options.PersonaPath)
	if err := manager.CopyPersona(); err == nil {
		t.Fatal("a missing persona was not an error")
	}
}

// Both personas are rendered with the store addresses in force, so the
// session reads the addresses orchestratord's settings name, not the
// template.
func TestThePersonasAreRenderedWithTheStoreAddresses(t *testing.T) {
	manager, _, _ := newManager(t, 50)
	manager.options.PersonaStores = persona.StoreAddresses{TodoItemsURL: "http://bridge.example/issues/items", StoreAuthorization: "-H token "}
	os.WriteFile(manager.options.PersonaPath, []byte("Todos: curl -s {{.StoreAuthorization}}{{.TodoItemsURL}}\n"), 0o644)
	if err := manager.PrepareDirectory(); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(manager.options.Directory, "CLAUDE.md")); string(got) != "Todos: curl -s -H token http://bridge.example/issues/items\n" {
		t.Errorf("home persona = %q", got)
	}
	// A persona naming an address there is no field for stops the copy.
	os.WriteFile(manager.options.PersonaPath, []byte("{{.NoSuchStoreURL}}"), 0o644)
	if err := manager.CopyPersona(); err == nil {
		t.Fatal("a persona that does not render was copied")
	}
}

func TestOrchestratorURLFromListen(t *testing.T) {
	for listen, want := range map[string]string{
		":8310": "http://localhost:8310", "0.0.0.0:8310": "http://localhost:8310", "127.0.0.1:9000": "http://127.0.0.1:9000",
	} {
		if got, err := OrchestratorURLFromListen(listen); err != nil || got != want {
			t.Errorf("OrchestratorURLFromListen(%q) = %q, %v, want %q", listen, got, err, want)
		}
	}
	if _, err := OrchestratorURLFromListen("8310"); err == nil {
		t.Error("a listen address with no port separator was accepted")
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
	record, _ := stateStore.HomeSession()
	if record.SessionID != first.SessionID {
		t.Fatalf("state records %s, want %s kept", record.SessionID, first.SessionID)
	}
}

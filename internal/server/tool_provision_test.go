package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"strings"
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/config"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

// fakeToolStore returns a server that always returns the given JSON body for
// POST /provision and 404 otherwise.
func fakeToolStore(t *testing.T, body string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /provision", func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		if _, ok := req["tools"]; !ok {
			http.Error(w, "missing tools", 400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func newServerWithToolStoreURL(url string) *Server {
	return &Server{cfg: &config.Config{ToolStoreURL: url}}
}

func TestInjectMCPConfigNoOpIfKeyAbsent(t *testing.T) {
	srv := fakeToolStore(t, emptyProvisionAnswer)
	s := newServerWithToolStoreURL(srv.URL)
	sess := &store.Session{
		Harness:       msg.HarnessClaudeCode,
		HarnessConfig: json.RawMessage(`{"settings":"{}"}`),
	}
	before := string(sess.HarnessConfig)
	if err := s.injectMCPConfig(sess); err != nil {
		t.Fatalf("err: %v", err)
	}
	if string(sess.HarnessConfig) != before {
		t.Fatalf("HarnessConfig was mutated: before=%s after=%s", before, sess.HarnessConfig)
	}
}

func TestInjectMCPConfigHappyPath(t *testing.T) {
	body := `{"mcpServers":{"brave-search":{"command":"npx","args":["-y","x"],"env":{"BRAVE_API_KEY":"k"}}}}`
	srv := fakeToolStore(t, body)
	s := newServerWithToolStoreURL(srv.URL)
	sess := &store.Session{
		Harness:       msg.HarnessClaudeCode,
		SessionID:     "test-bid",
		HarnessConfig: json.RawMessage(`{"tool_store_tools":["brave-search"]}`),
	}
	if err := s.injectMCPConfig(sess); err != nil {
		t.Fatalf("err: %v", err)
	}
	var cfg map[string]json.RawMessage
	if err := json.Unmarshal(sess.HarnessConfig, &cfg); err != nil {
		t.Fatalf("parse mutated config: %v", err)
	}
	if _, has := cfg["tool_store_tools"]; has {
		t.Fatal("tool_store_tools should be removed after provision")
	}
	pathJSON, has := cfg["mcp_config"]
	if !has {
		t.Fatal("mcp_config not set")
	}
	var path string
	if err := json.Unmarshal(pathJSON, &path); err != nil {
		t.Fatalf("mcp_config not a string: %v", err)
	}
	t.Cleanup(func() { os.Remove(path) })
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read tmpfile: %v", err)
	}
	if !strings.Contains(string(got), "brave-search") || !strings.Contains(string(got), "BRAVE_API_KEY") {
		t.Fatalf("tmpfile body unexpected: %s", got)
	}
}

func TestInjectMCPConfigEmptyToolListIsNoOp(t *testing.T) {
	srv := fakeToolStore(t, emptyProvisionAnswer)
	s := newServerWithToolStoreURL(srv.URL)
	sess := &store.Session{
		Harness:       msg.HarnessClaudeCode,
		HarnessConfig: json.RawMessage(`{"tool_store_tools":[],"x":"y"}`),
	}
	if err := s.injectMCPConfig(sess); err != nil {
		t.Fatalf("err: %v", err)
	}
	var cfg map[string]json.RawMessage
	_ = json.Unmarshal(sess.HarnessConfig, &cfg)
	if _, has := cfg["tool_store_tools"]; has {
		t.Fatal("empty list should be cleaned up")
	}
	if _, has := cfg["mcp_config"]; has {
		t.Fatal("no mcp_config should be set for empty tool list")
	}
}

func TestInjectMCPConfigConflictingMCPConfigErrors(t *testing.T) {
	srv := fakeToolStore(t, emptyProvisionAnswer)
	s := newServerWithToolStoreURL(srv.URL)
	sess := &store.Session{
		Harness:       msg.HarnessClaudeCode,
		HarnessConfig: json.RawMessage(`{"tool_store_tools":["x"],"mcp_config":"/some/path"}`),
	}
	err := s.injectMCPConfig(sess)
	if err == nil {
		t.Fatal("expected error when both fields present")
	}
}

func TestInjectMCPConfigSkipsAHarnessThatStartsNoMCPServers(t *testing.T) {
	srv := fakeToolStore(t, emptyProvisionAnswer)
	s := newServerWithToolStoreURL(srv.URL)
	sess := &store.Session{
		Harness:       msg.HarnessCodex,
		HarnessConfig: json.RawMessage(`{"tool_store_tools":["x"]}`),
	}
	before := string(sess.HarnessConfig)
	if err := s.injectMCPConfig(sess); err != nil {
		t.Fatalf("err: %v", err)
	}
	if string(sess.HarnessConfig) != before {
		t.Fatal("a harness that starts no MCP servers should be skipped")
	}
}

func TestInjectMCPConfigUpstreamErrorPropagates(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /provision", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":"tool not found"}`, 400)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	s := newServerWithToolStoreURL(srv.URL)
	sess := &store.Session{
		Harness:       msg.HarnessClaudeCode,
		HarnessConfig: json.RawMessage(`{"tool_store_tools":["nope"]}`),
	}
	err := s.injectMCPConfig(sess)
	if err == nil {
		t.Fatal("expected error from upstream 400")
	}
}

// --- instance opt-ins ----------------------------------------------------
//
// These pin the other half of the wire: what a tick on the Tools page does to
// a session spawned on that instance.

// emptyProvisionAnswer is what tool-store's POST /provision sends when it has no
// servers to hand back: ProvisionResponse's mcpServers is omitempty, so the
// body is `{}` (read from the live store on 2026-11-30), not
// `{"mcpServers":{}}`.
const emptyProvisionAnswer = `{}`

// fakeInstanceToolStore serves the two tool-store routes a session's instance
// opt-ins go through, recording the instance /provision was asked about:
//
//   - GET /instances/{id}/tools, which resolveToolOffer reads first. tool-store
//     answers every enabled tool the instance opted in to, and `[]` for an
//     instance with none. Here the rows are the servers in that instance's
//     provision answer, as kind "mcp". This route was missing until
//     2026-11-30, so every test below ran with the read failing (404) and
//     reached the note for a tool-store that cannot answer, not the one for
//     an instance with no opt-ins.
//   - POST /provision with instance_id.
func fakeInstanceToolStore(t *testing.T, byInstance map[string]string) (*httptest.Server, *[]string) {
	t.Helper()
	var asked []string
	answerFor := func(instanceID string) string {
		if body, ok := byInstance[instanceID]; ok {
			return body
		}
		return emptyProvisionAnswer
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /instances/{id}/tools", func(w http.ResponseWriter, r *http.Request) {
		var provisioned struct {
			MCPServers map[string]json.RawMessage `json:"mcpServers"`
		}
		if err := json.Unmarshal([]byte(answerFor(r.PathValue("id"))), &provisioned); err != nil {
			t.Errorf("fake provision answer for %s does not parse: %v", r.PathValue("id"), err)
		}
		names := make([]string, 0, len(provisioned.MCPServers))
		for name := range provisioned.MCPServers {
			names = append(names, name)
		}
		sort.Strings(names)
		rows := []map[string]any{}
		for i, name := range names {
			rows = append(rows, map[string]any{"id": i + 1, "name": name, "kind": "mcp", "enabled": true})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rows)
	})
	mux.HandleFunc("POST /provision", func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		id, _ := req["instance_id"].(string)
		if id == "" {
			http.Error(w, "missing instance_id", 400)
			return
		}
		asked = append(asked, id)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(answerFor(id)))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, &asked
}

func mcpConfigPath(t *testing.T, sess *store.Session) string {
	t.Helper()
	if len(sess.HarnessConfig) == 0 {
		return ""
	}
	var cfg map[string]json.RawMessage
	if err := json.Unmarshal(sess.HarnessConfig, &cfg); err != nil {
		t.Fatalf("parse config: %v", err)
	}
	raw, has := cfg["mcp_config"]
	if !has {
		return ""
	}
	var path string
	if err := json.Unmarshal(raw, &path); err != nil {
		t.Fatalf("mcp_config not a string: %v", err)
	}
	return path
}

func TestInjectMCPConfigProvisionsTheInstanceOptIns(t *testing.T) {
	body := `{"mcpServers":{"brave-search":{"command":"npx","args":["-y","x"]}}}`
	srv, asked := fakeInstanceToolStore(t, map[string]string{"inst-1": body})
	s := newServerWithToolStoreURL(srv.URL)
	sess := &store.Session{
		Harness:    msg.HarnessClaudeCode,
		SessionID:  "test-bid",
		InstanceID: "inst-1",
	}
	if err := s.injectMCPConfig(sess); err != nil {
		t.Fatalf("err: %v", err)
	}
	if len(*asked) != 1 || (*asked)[0] != "inst-1" {
		t.Fatalf("tool-store was asked about %v, want [inst-1]", *asked)
	}
	path := mcpConfigPath(t, sess)
	if path == "" {
		t.Fatal("instance opt-ins did not reach the session")
	}
	t.Cleanup(func() { os.Remove(path) })
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read tmpfile: %v", err)
	}
	if !strings.Contains(string(got), "brave-search") {
		t.Fatalf("tmpfile body unexpected: %s", got)
	}
}

// The state of every instance on this box today: no rows in instance_tools.
// Nothing must change about such a session, including its HarnessConfig.
func TestInjectMCPConfigInstanceWithNoOptInsChangesNothing(t *testing.T) {
	srv, _ := fakeInstanceToolStore(t, nil)
	s := newServerWithToolStoreURL(srv.URL)
	sess := &store.Session{
		Harness:       msg.HarnessClaudeCode,
		InstanceID:    "inst-untouched",
		HarnessConfig: json.RawMessage(`{"settings":"{}"}`),
	}
	before := string(sess.HarnessConfig)
	if err := s.injectMCPConfig(sess); err != nil {
		t.Fatalf("err: %v", err)
	}
	if string(sess.HarnessConfig) != before {
		t.Fatalf("HarnessConfig was mutated: before=%s after=%s", before, sess.HarnessConfig)
	}
}

// A registry outage must not stop the fleet from starting sessions. This is
// the assertion that matters most here: the opposite policy would take every
// spawn on this box down with tool-store.
func TestInjectMCPConfigStartsTheSessionWhenToolStoreIsDown(t *testing.T) {
	srv, _ := fakeInstanceToolStore(t, nil)
	url := srv.URL
	srv.Close()
	s := newServerWithToolStoreURL(url)
	sess := &store.Session{
		Harness:    msg.HarnessClaudeCode,
		InstanceID: "inst-1",
	}
	if err := s.injectMCPConfig(sess); err != nil {
		t.Fatalf("an unreachable tool-store must not abort the spawn, got: %v", err)
	}
	if p := mcpConfigPath(t, sess); p != "" {
		t.Fatalf("no config should have been written, got %q", p)
	}
}

// A stale opt-in row — a tool since deleted, or one whose credential no longer
// resolves — makes tool-store answer 4xx. Same reasoning: log it, start the
// session. A named request in the same state still aborts, which
// TestInjectMCPConfigUpstreamErrorPropagates pins.
func TestInjectMCPConfigStartsTheSessionWhenAnOptInIsStale(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /provision", func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"error":"tool \"gone\" not found"}`, 400)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	s := newServerWithToolStoreURL(srv.URL)
	sess := &store.Session{Harness: msg.HarnessClaudeCode, InstanceID: "inst-1"}
	if err := s.injectMCPConfig(sess); err != nil {
		t.Fatalf("a stale opt-in must not abort the spawn, got: %v", err)
	}
}

// An explicitly empty tool_store_tools is an opt-out, and it must win over the
// instance's standing preference — otherwise there is no way for a caller to
// ask for a session with no MCP servers on an instance that has opt-ins.
func TestInjectMCPConfigEmptyNamedListOptsOutOfInstanceDefaults(t *testing.T) {
	body := `{"mcpServers":{"brave-search":{"command":"npx"}}}`
	srv, asked := fakeInstanceToolStore(t, map[string]string{"inst-1": body})
	s := newServerWithToolStoreURL(srv.URL)
	sess := &store.Session{
		Harness:       msg.HarnessClaudeCode,
		InstanceID:    "inst-1",
		HarnessConfig: json.RawMessage(`{"tool_store_tools":[]}`),
	}
	if err := s.injectMCPConfig(sess); err != nil {
		t.Fatalf("err: %v", err)
	}
	if len(*asked) != 0 {
		t.Fatalf("tool-store should not have been called, was asked about %v", *asked)
	}
	if p := mcpConfigPath(t, sess); p != "" {
		t.Fatalf("no config should have been written, got %q", p)
	}
}

// A caller that named its own mcp_config already answered this question.
func TestInjectMCPConfigPresetPathWinsOverInstanceDefaults(t *testing.T) {
	body := `{"mcpServers":{"brave-search":{"command":"npx"}}}`
	srv, asked := fakeInstanceToolStore(t, map[string]string{"inst-1": body})
	s := newServerWithToolStoreURL(srv.URL)
	sess := &store.Session{
		Harness:       msg.HarnessClaudeCode,
		InstanceID:    "inst-1",
		HarnessConfig: json.RawMessage(`{"mcp_config":"/caller/own.json"}`),
	}
	if err := s.injectMCPConfig(sess); err != nil {
		t.Fatalf("err: %v", err)
	}
	if len(*asked) != 0 {
		t.Fatalf("tool-store should not have been called, was asked about %v", *asked)
	}
	if p := mcpConfigPath(t, sess); p != "/caller/own.json" {
		t.Fatalf("caller's own path was overwritten: %q", p)
	}
}

// Only harnesses that start the servers they are handed consume mcp_config, so
// no other harness should cost a round trip to tool-store.
func TestInjectMCPConfigDoesNotLookUpAHarnessThatStartsNoMCPServers(t *testing.T) {
	srv, asked := fakeInstanceToolStore(t, nil)
	s := newServerWithToolStoreURL(srv.URL)
	sess := &store.Session{Harness: msg.HarnessCodex, InstanceID: "inst-1"}
	if err := s.injectMCPConfig(sess); err != nil {
		t.Fatalf("err: %v", err)
	}
	if len(*asked) != 0 {
		t.Fatalf("tool-store should not have been called, was asked about %v", *asked)
	}
}

// inber starts the servers it is handed (llm-bridge-inber passes them to
// inber-server with the session's environment), so an inber session gets its
// instance's opt-ins as a Claude Code session does. It used to get nothing,
// whatever the opt-ins said.
func TestInjectMCPConfigProvisionsTheInstanceOptInsForInber(t *testing.T) {
	body := `{"mcpServers":{"bridge":{"command":"bridge-mcp"}}}`
	srv, asked := fakeInstanceToolStore(t, map[string]string{"inst-inber": body})
	s := newServerWithToolStoreURL(srv.URL)
	sess := &store.Session{
		Harness:    msg.HarnessInber,
		SessionID:  "test-inber",
		InstanceID: "inst-inber",
	}
	if err := s.injectMCPConfig(sess); err != nil {
		t.Fatalf("err: %v", err)
	}
	if len(*asked) != 1 || (*asked)[0] != "inst-inber" {
		t.Fatalf("tool-store was asked about %v, want [inst-inber]", *asked)
	}
	path := mcpConfigPath(t, sess)
	if path == "" {
		t.Fatal("the instance's opt-ins did not reach the inber session")
	}
	t.Cleanup(func() { os.Remove(path) })
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read tmpfile: %v", err)
	}
	if !strings.Contains(string(got), "bridge-mcp") {
		t.Fatalf("tmpfile body unexpected: %s", got)
	}
}

// The offer for an instance's opt-ins is read from tool-store's
// GET /instances/{id}/tools before anything is provisioned, and the effective
// config view shows that read. An instance with opt-ins is offered their ids;
// one with none says so, rather than saying tool-store could not answer.
func TestResolveToolOfferReadsTheInstanceOptInList(t *testing.T) {
	body := `{"mcpServers":{"brave-search":{"command":"npx"}}}`
	srv, _ := fakeInstanceToolStore(t, map[string]string{"inst-1": body})
	s := newServerWithToolStoreURL(srv.URL)

	offer, err := s.resolveToolOffer(context.Background(), &store.Session{Harness: msg.HarnessClaudeCode, InstanceID: "inst-1"}, map[string]json.RawMessage{})
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if offer.Source != toolOfferInstance || len(offer.IDs) != 1 || len(offer.Notes) != 0 {
		t.Fatalf("offer = %+v; want the instance's one opted-in tool and no notes", offer)
	}

	offer, err = s.resolveToolOffer(context.Background(), &store.Session{Harness: msg.HarnessClaudeCode, InstanceID: "inst-untouched"}, map[string]json.RawMessage{})
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	want := "instance inst-untouched has opted in to no MCP tools"
	if len(offer.IDs) != 0 || len(offer.Notes) != 1 || offer.Notes[0] != want {
		t.Fatalf("offer = %+v; want no ids and the note %q", offer, want)
	}
}

package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/agents/tools"
	"github.com/kayushkin/llm-bridge-server/internal/sessions"
	"github.com/kayushkin/llm-bridge-server/postgresstorage/postgrestest"
	"github.com/kayushkin/llm-bridge/msg"
)

func TestRestrictedDevinBundle(t *testing.T) {
	srv, store, instanceID := testServerWithInstance(t, msg.HarnessDevin)
	module, err := tools.Module()
	if err != nil {
		t.Fatal(err)
	}
	registry := tools.New(postgrestest.NewDatabase(t, module).Open(module))
	srv.toolRegistry = sessions.InProcessToolRegistry{Store: registry}
	bundle := bundleStoreDenying(t, nil, []string{"~/.config/**"})
	srv.bundleStore = bundle
	request := msg.CreateSessionRequest{InstanceID: instanceID, Harness: msg.HarnessDevin, BundleID: "6",
		Type: msg.SessionTypeAutonomous, Purpose: msg.PurposeChat, Origin: "test"}
	if body := createSessionExpectingRefusal(t, srv, request); !strings.Contains(body, "nonempty bundle") {
		t.Fatalf("empty bundle: %s", body)
	}
	reader := &tools.Tool{Name: "repos", Kind: tools.KindMCP, Enabled: true,
		MCP: &tools.MCPSpec{Transport: "stdio", Command: "repo-reader"}}
	if _, err := registry.UpsertTool(t.Context(), reader); err != nil {
		t.Fatal(err)
	}
	bundle.resolution.Tools = memberRefs("stale-label", reader.ID)
	if body := createSessionExpectingRefusal(t, srv, request); !strings.Contains(body, "needs read-only:") {
		t.Fatalf("unreviewed MCP server: %s", body)
	}
	reader.Tags = []string{"read-only:repo_file"}
	if _, err := registry.UpsertTool(t.Context(), reader); err != nil {
		t.Fatal(err)
	}
	preflight := doJSON(t, srv, http.MethodGet, "/effective-config?instance_id="+instanceID+"&bundle_id="+request.BundleID, nil)
	if preflight.StatusCode != http.StatusOK {
		t.Fatalf("preflight: %s", preflight.Status)
	}
	for _, warning := range decodeJSON[msg.EffectiveConfig](t, preflight).Warnings {
		if strings.Contains(warning, "POST /sessions would refuse") {
			t.Errorf("preflight rejected the reviewed bundle: %s", warning)
		}
	}
	for _, key := range []string{"devin_hooks", "mcp_config", "tool_store_tools"} {
		request.HarnessConfig = json.RawMessage(fmt.Sprintf(`{"%s":null}`, key))
		if body := createSessionExpectingRefusal(t, srv, request); !strings.Contains(body, "harness_config."+key) {
			t.Fatalf("override %s: %s", key, body)
		}
	}
	t.Setenv("TMPDIR", t.TempDir())
	var lastID string
	for _, mode := range []string{msg.PermissionModeRead, msg.PermissionModeBypass, msg.PermissionModeBlockAll} {
		request.HarnessConfig = json.RawMessage(fmt.Sprintf(`{"permission_mode":%q}`, mode))
		response := doJSON(t, srv, "POST", "/sessions", request)
		if response.StatusCode != http.StatusCreated {
			body, err := io.ReadAll(response.Body)
			if err != nil {
				t.Fatal(err)
			}
			t.Fatalf("create session: %s", body)
		}
		id := decodeJSON[msg.ManagedSession](t, response).SessionID
		lastID = id
		session, err := store.GetSession(id)
		if err != nil {
			t.Fatal(err)
		}
		if err := srv.sessions.InjectHookSettings(session); err != nil {
			t.Fatal(err)
		}
		if err := srv.sessions.InjectMCPConfig(session); err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(mcpConfigPath(t, session))
		if err != nil {
			t.Fatal(err)
		}
		var provisioned tools.ProvisionResponse
		if err := json.Unmarshal(raw, &provisioned); err != nil {
			t.Fatal(err)
		}
		if len(provisioned.MCPServers) != 1 {
			t.Fatalf("got %d servers", len(provisioned.MCPServers))
		}
		for name, server := range provisioned.MCPServers {
			if name == reader.Name || server.Command != reader.MCP.Command {
				t.Fatalf("expected a session-specific name for the reader, got %q: %v", name, server)
			}
			check := func(tool, want string) {
				t.Helper()
				body := fmt.Sprintf(`{"tool_name":%q,"tool_input":{"server_name":%q}}`, tool, name)
				got, reason := postPrehookToRoute(t, srv, "devin-prehook", id, body)
				if got != want {
					t.Errorf("%s %s: got %s (%s), want %s", mode, tool, got, reason, want)
				}
			}
			want := "allow"
			if mode == msg.PermissionModeBlockAll {
				want = "deny"
			}
			check("mcp_list_servers", want)
			check("mcp_list_tools", want)
			check("mcp__"+name+"__repo_file", want)
			for _, tool := range []string{"mcp__" + name + "__repo_file_write", "mcp__repos__repo_file", "mcp_call_tool", "read", "exec", "write", "apply_patch", "run_subagent", "unknown"} {
				check(tool, "deny")
			}
		}
	}
	reader.Tags = nil
	if _, err := registry.UpsertTool(t.Context(), reader); err != nil {
		t.Fatal(err)
	}
	resumed, err := store.GetSession(lastID)
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.sessions.InjectMCPConfig(resumed); err == nil || !strings.Contains(err.Error(), "no longer marks") {
		t.Fatalf("resume with withdrawn review: %v", err)
	}
}

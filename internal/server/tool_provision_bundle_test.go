package server

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/sessions"

	"github.com/kayushkin/llm-bridge-server/internal/agents/bundles"
	"github.com/kayushkin/llm-bridge-server/internal/config"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

// fakeBundleStore knows bundle 6 and resolves it, with base, to the given
// tools and skills, and answers any other id as bundle-store does a missing
// one: an error wrapping bundles.ErrSessionBundleNotFound, never a smaller bundle. It
// records each id it was asked to resolve.
func fakeBundleStore(t *testing.T, bundleID string, toolIDs []int64, skillIDs []int64) (*fakeBundleResolver, *[]string) {
	t.Helper()
	resolver := &fakeBundleResolver{bundleID: bundleID, resolution: &bundles.ResolveResponse{
		Bundles:         []bundles.BundleRef{{ID: 1, Name: "base"}, {ID: 6, Name: "docker"}},
		Skills:          memberRefs("skill", skillIDs...),
		Tools:           memberRefs("tool", toolIDs...),
		DeniedTools:     []bundles.MemberRef{},
		DeniedReadPaths: []string{},
	}}
	return resolver, &resolver.resolveCalls
}

func newServerWithBundles(tools sessions.ToolRegistry, bundles bundleResolver, grantStoreURL string) *Server {
	s := (&Server{cfg: &config.Config{}, toolRegistry: tools, bundleStore: bundles}).withServicesComposed()
	if grantStoreURL != "" {
		s.grantStore = testGrantReaderAt(grantStoreURL)
		s.principalLookupCache = principalLookupCacheAnswering(humanPrincipalForGrantTests)
	}
	return s
}

// A session started with a bundle is offered exactly the bundle's tools, by
// id, whatever the instance has opted in.
func TestInjectMCPConfigProvisionsTheBundlesTools(t *testing.T) {
	bundles, resolved := fakeBundleStore(t, "6", []int64{13, 14}, nil)
	tools, asked := fakeToolStoreWithOptIns(t, map[string][]map[string]any{"inst-1": {mcpTool12}})
	s := newServerWithBundles(tools, bundles, "")
	sess := &store.Session{Harness: msg.HarnessClaudeCode, SessionID: "br_test", InstanceID: "inst-1", BundleID: "6"}

	if err := s.sessions.InjectMCPConfig(sess); err != nil {
		t.Fatalf("err: %v", err)
	}
	if len(*resolved) != 1 {
		t.Fatalf("bundle-store /resolve was asked %d times, want 1", len(*resolved))
	}
	if len(*asked) != 1 {
		t.Fatalf("tool-store /provision was asked %d times, want 1: %v", len(*asked), *asked)
	}
	ids, _ := (*asked)[0]["tool_ids"].([]any)
	if _, byInstance := (*asked)[0]["instance_id"]; byInstance || len(ids) != 2 || ids[0] != float64(13) || ids[1] != float64(14) {
		t.Fatalf("provision body = %v, want tool_ids [13 14] only (the bundle's, not the instance's opt-in 12)", (*asked)[0])
	}
	path := mcpConfigPath(t, sess)
	if path == "" {
		t.Fatal("the bundle's tools did not reach the session")
	}
	t.Cleanup(func() { os.Remove(path) })
}

// A bundle names what the work needs; a grant says what the person may have.
// With both, only the bundle tools the grants name are offered.
func TestInjectMCPConfigBundleNarrowedByGrants(t *testing.T) {
	bundles, _ := fakeBundleStore(t, "6", []int64{13, 14}, nil)
	grants := fakeGrantStore(t, "principal_000001", []string{"14", "99"})
	tools, asked := fakeToolStoreWithOptIns(t, nil)
	s := newServerWithBundles(tools, bundles, grants.URL)
	sess := &store.Session{Harness: msg.HarnessClaudeCode, SessionID: "br_test", InstanceID: "inst-1", BundleID: "6", PrincipalID: "principal_000001"}

	if err := s.sessions.InjectMCPConfig(sess); err != nil {
		t.Fatalf("err: %v", err)
	}
	ids, _ := (*asked)[0]["tool_ids"].([]any)
	if len(ids) != 1 || ids[0] != float64(14) {
		t.Fatalf("provision body = %v, want tool_ids [14] (13 is in the bundle but not granted; 99 is granted but not in the bundle)", (*asked)[0])
	}
	path := mcpConfigPath(t, sess)
	t.Cleanup(func() { os.Remove(path) })
}

// Lenient, matching the grant path: a principal holding no can_use tool
// grant is offered the bundle unchanged.
func TestInjectMCPConfigBundleWithUngrantedPrincipalIsUnchanged(t *testing.T) {
	bundles, _ := fakeBundleStore(t, "6", []int64{13}, nil)
	grants := fakeGrantStore(t, "principal_000002", nil)
	tools, asked := fakeToolStoreWithOptIns(t, nil)
	s := newServerWithBundles(tools, bundles, grants.URL)
	sess := &store.Session{Harness: msg.HarnessClaudeCode, SessionID: "br_test", InstanceID: "inst-1", BundleID: "6", PrincipalID: "principal_000002"}

	if err := s.sessions.InjectMCPConfig(sess); err != nil {
		t.Fatalf("err: %v", err)
	}
	ids, _ := (*asked)[0]["tool_ids"].([]any)
	if len(ids) != 1 || ids[0] != float64(13) {
		t.Fatalf("provision body = %v, want the bundle's tool_ids [13]", (*asked)[0])
	}
	path := mcpConfigPath(t, sess)
	t.Cleanup(func() { os.Remove(path) })
}

// A bundle that names no MCP tools is an answer, not a gap: nothing is
// provisioned and the instance's opt-ins are NOT consulted.
func TestInjectMCPConfigEmptyBundleDoesNotFallThroughToTheInstance(t *testing.T) {
	bundles, _ := fakeBundleStore(t, "6", nil, []int64{487})
	tools, asked := fakeToolStoreWithOptIns(t, map[string][]map[string]any{"inst-1": {mcpTool12}})
	s := newServerWithBundles(tools, bundles, "")
	sess := &store.Session{Harness: msg.HarnessClaudeCode, SessionID: "br_test", InstanceID: "inst-1", BundleID: "6", HarnessConfig: json.RawMessage(`{"settings":"{}"}`)}

	if err := s.sessions.InjectMCPConfig(sess); err != nil {
		t.Fatalf("err: %v", err)
	}
	if len(*asked) != 0 {
		t.Fatalf("tool-store was asked %v; an empty bundle must not fall through to the instance opt-ins", *asked)
	}
	if mcpConfigPath(t, sess) != "" {
		t.Fatal("no mcp_config should be set for a bundle with no tools")
	}
}

// The caller asked for this bundle; a bundle-store that cannot answer, or a
// bundle gone since creation, stops the spawn rather than starting something
// other than what was asked for.
func TestInjectMCPConfigBundleUnresolvableAbortsTheSpawn(t *testing.T) {
	tools, asked := fakeToolStoreWithOptIns(t, map[string][]map[string]any{"inst-1": {mcpTool12}})
	down := &fakeBundleResolver{bundleID: "6", err: errors.New("bundle-store could not resolve bundle 6: connection refused")}
	for name, bundles := range map[string]bundleResolver{"down": down} {
		s := newServerWithBundles(tools, bundles, "")
		sess := &store.Session{Harness: msg.HarnessClaudeCode, SessionID: "br_test", InstanceID: "inst-1", BundleID: "6"}
		err := s.sessions.InjectMCPConfig(sess)
		if err == nil || !strings.Contains(err.Error(), "bundle 6") {
			t.Fatalf("%s: want an error naming bundle 6, got %v", name, err)
		}
	}
	bundles, _ := fakeBundleStore(t, "6", []int64{13}, nil)
	s := newServerWithBundles(tools, bundles, "")
	sess := &store.Session{Harness: msg.HarnessClaudeCode, SessionID: "br_test", InstanceID: "inst-1", BundleID: "7"}
	err := s.sessions.InjectMCPConfig(sess)
	if err == nil || !strings.Contains(err.Error(), "bundle 7") {
		t.Fatalf("missing: want an error naming bundle 7, got %v", err)
	}
	if len(*asked) != 0 {
		t.Fatalf("tool-store must not be asked when the bundle cannot be resolved: %v", *asked)
	}
}

// A hand-named tool list on HarnessConfig still wins over the bundle, as it
// wins over everything.
func TestInjectMCPConfigNamedToolsBeatTheBundle(t *testing.T) {
	bundles, resolved := fakeBundleStore(t, "6", []int64{13}, nil)
	srv := fakeToolStore(t, `{"mcpServers":{"x":{"command":"x"}}}`)
	s := newServerWithBundles(srv, bundles, "")
	sess := &store.Session{Harness: msg.HarnessClaudeCode, SessionID: "br_test", BundleID: "6", HarnessConfig: json.RawMessage(`{"tool_store_tools":["brave-search"]}`)}
	if err := s.sessions.InjectMCPConfig(sess); err != nil {
		t.Fatalf("err: %v", err)
	}
	if len(*resolved) != 0 {
		t.Fatal("bundle-store must not be consulted when the caller named tools by hand")
	}
	path := mcpConfigPath(t, sess)
	t.Cleanup(func() { os.Remove(path) })
}

// A disabled bundle is refused at create as switched off, not as unknown: a
// session created with it could never spawn.
func TestCreateRefusesADisabledBundleAsDisabled(t *testing.T) {
	resolver, _ := fakeBundleStore(t, "6", []int64{13}, nil)
	srv, _, instanceID := serverWithBundleAndToolStore(t, resolver)
	body := createSessionExpectingRefusal(t, srv, msg.CreateSessionRequest{InstanceID: instanceID, BundleID: disabledBundleIDInFake})
	if !strings.Contains(body, "bundle_disabled") {
		t.Fatalf("POST /sessions with a disabled bundle answered %s; want bundle_disabled", body)
	}
}

// A bundle switched off after its session was created stops the spawn.
func TestInjectMCPConfigBundleDisabledSinceCreateAbortsTheSpawn(t *testing.T) {
	tools, asked := fakeToolStoreWithOptIns(t, map[string][]map[string]any{"inst-1": {mcpTool12}})
	resolver, _ := fakeBundleStore(t, "6", []int64{13}, nil)
	s := newServerWithBundles(tools, resolver, "")
	sess := &store.Session{Harness: msg.HarnessClaudeCode, SessionID: "br_test", InstanceID: "inst-1", BundleID: disabledBundleIDInFake}
	err := s.sessions.InjectMCPConfig(sess)
	if err == nil || !strings.Contains(err.Error(), "is disabled") {
		t.Fatalf("want an error saying bundle 9 is disabled, got %v", err)
	}
	if len(*asked) != 0 {
		t.Fatalf("tool-store must not be asked for a disabled bundle: %v", *asked)
	}
}

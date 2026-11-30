package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/agents/bundles"
	"github.com/kayushkin/llm-bridge-server/internal/agents/tools"
)

// fakeToolRegistry stands in for the tool-store module in tests that pin how
// the server treats its answers and its failures. Rows are written as the JSON
// tool-store answers with, so a test reads as the store's own records.
type fakeToolRegistry struct {
	t *testing.T
	// harnessTools are the kind=harness rows ListTools answers, filtered by
	// harness; nil uses harnessToolRowsForTests.
	harnessTools []map[string]any
	// instanceTools are each instance's opt-ins. A missing instance has none.
	instanceTools map[string][]map[string]any
	// listInstanceToolsError, listToolsError, provisionError and
	// recordObservedError make that call fail, as an unreachable store did.
	listInstanceToolsError error
	listToolsError         error
	provisionError         error
	recordObservedError    error
	// provisionAnswer is the MCP config Provision answers a request with, as
	// JSON; nil answers one server per requested id and one for an instance.
	provisionAnswer func(request tools.ProvisionRequest) string
	// provisionBodies records each Provision request as the JSON body the
	// standalone store's POST /provision received, with only the fields set.
	provisionBodies []map[string]any
	// observed records each harness tool report; created is what it answers.
	observed []tools.ObservedHarnessToolsRequest
	created  []string
}

func newFakeToolRegistry(t *testing.T) *fakeToolRegistry {
	t.Helper()
	return &fakeToolRegistry{t: t}
}

// errFakeToolStoreDown is what every call of a registry made with
// unreachableToolRegistry answers.
var errFakeToolStoreDown = errors.New("fake tool-store: connection refused")

// unreachableToolRegistry fails every call, as a tool-store that is down did.
func unreachableToolRegistry(t *testing.T) *fakeToolRegistry {
	registry := newFakeToolRegistry(t)
	registry.listInstanceToolsError = errFakeToolStoreDown
	registry.listToolsError = errFakeToolStoreDown
	registry.provisionError = errFakeToolStoreDown
	registry.recordObservedError = errFakeToolStoreDown
	return registry
}

func (registry *fakeToolRegistry) toolsFromRows(rows []map[string]any) []tools.Tool {
	registry.t.Helper()
	encoded, err := json.Marshal(rows)
	if err != nil {
		registry.t.Fatalf("fake tool-store rows: %v", err)
	}
	tools := []tools.Tool{}
	if err := json.Unmarshal(encoded, &tools); err != nil {
		registry.t.Fatalf("fake tool-store rows are not tools: %v", err)
	}
	return tools
}

func (registry *fakeToolRegistry) ListTools(_ context.Context, filter tools.ListFilter) ([]tools.Tool, error) {
	if registry.listToolsError != nil {
		return nil, registry.listToolsError
	}
	if filter.Kind != tools.KindHarness {
		registry.t.Fatalf("the fake tool-store serves kind=harness only; asked for %+v", filter)
	}
	rows := registry.harnessTools
	if rows == nil {
		rows = harnessToolRowsForTests
	}
	matching := []map[string]any{}
	for _, row := range rows {
		if filter.Harness == "" || row["harness"] == filter.Harness {
			matching = append(matching, row)
		}
	}
	return registry.toolsFromRows(matching), nil
}

func (registry *fakeToolRegistry) ListInstanceTools(_ context.Context, instanceID string) ([]tools.Tool, error) {
	if registry.listInstanceToolsError != nil {
		return nil, registry.listInstanceToolsError
	}
	return registry.toolsFromRows(registry.instanceTools[instanceID]), nil
}

func (registry *fakeToolRegistry) Provision(_ context.Context, request tools.ProvisionRequest) (*tools.ProvisionResponse, error) {
	registry.t.Helper()
	body := map[string]any{}
	if len(request.Tools) > 0 {
		body["tools"] = request.Tools
	}
	if len(request.ToolIDs) > 0 {
		body["tool_ids"] = request.ToolIDs
	}
	if request.InstanceID != "" {
		body["instance_id"] = request.InstanceID
	}
	encoded, _ := json.Marshal(body)
	var asReceived map[string]any
	_ = json.Unmarshal(encoded, &asReceived)
	registry.provisionBodies = append(registry.provisionBodies, asReceived)
	if registry.provisionError != nil {
		return nil, registry.provisionError
	}
	answer := ""
	if registry.provisionAnswer != nil {
		answer = registry.provisionAnswer(request)
	} else {
		servers := map[string]any{}
		for _, id := range request.ToolIDs {
			servers["tool-"+jsonNumber(id)] = map[string]any{"command": "x"}
		}
		if request.InstanceID != "" {
			servers["instance-default"] = map[string]any{"command": "y"}
		}
		encodedServers, _ := json.Marshal(map[string]any{"mcpServers": servers})
		answer = string(encodedServers)
	}
	var response tools.ProvisionResponse
	if err := json.Unmarshal([]byte(answer), &response); err != nil {
		registry.t.Fatalf("fake tool-store provision answer %q: %v", answer, err)
	}
	return &response, nil
}

func (registry *fakeToolRegistry) RecordObservedHarnessTools(_ context.Context, request tools.ObservedHarnessToolsRequest) (tools.ObservedHarnessToolsResponse, error) {
	registry.observed = append(registry.observed, request)
	if registry.recordObservedError != nil {
		return tools.ObservedHarnessToolsResponse{}, registry.recordObservedError
	}
	return tools.ObservedHarnessToolsResponse{Created: registry.created, Seen: len(request.ToolNames)}, nil
}

func jsonNumber(number int64) string {
	encoded, _ := json.Marshal(number)
	return string(encoded)
}

// provisionAnswering is a provisionAnswer that answers every request with body.
func provisionAnswering(body string) func(tools.ProvisionRequest) string {
	return func(tools.ProvisionRequest) string { return body }
}

// disabledBundleIDInFake is the bundle every fakeBundleResolver holds
// switched off, answered as the bundle-store module answers one.
const disabledBundleIDInFake = "9"

// fakeBundleResolver stands in for the bundle-store module: it knows one
// bundle id and resolves it to resolution, holds disabledBundleIDInFake
// switched off, and answers any other id as bundle-store does a missing one.
// With err set every call fails, as a store that could not answer did.
type fakeBundleResolver struct {
	bundleID     string
	resolution   *bundles.ResolveResponse
	err          error
	resolveCalls []string
}

func (resolver *fakeBundleResolver) CheckSessionBundleExists(_ context.Context, bundleID string) error {
	if resolver.err != nil {
		return resolver.err
	}
	if _, err := bundles.ParseSessionBundleID(bundleID); err != nil {
		return fmt.Errorf("%w: %v", bundles.ErrSessionBundleNotFound, err)
	}
	if bundleID == disabledBundleIDInFake {
		return fmt.Errorf("%w: bundle %s is disabled, and a disabled bundle is never composed", bundles.ErrSessionBundleDisabled, bundleID)
	}
	if bundleID != resolver.bundleID {
		return fmt.Errorf("%w: bundle-store has no bundle %s", bundles.ErrSessionBundleNotFound, bundleID)
	}
	return nil
}

func (resolver *fakeBundleResolver) ResolveSessionBundle(_ context.Context, bundleID string) (*bundles.ResolveResponse, error) {
	resolver.resolveCalls = append(resolver.resolveCalls, bundleID)
	if resolver.err != nil {
		return nil, resolver.err
	}
	if _, err := bundles.ParseSessionBundleID(bundleID); err != nil {
		return nil, fmt.Errorf("%w: %v", bundles.ErrSessionBundleNotFound, err)
	}
	if bundleID == disabledBundleIDInFake {
		return nil, fmt.Errorf("%w: bundle not applicable: bundle id %s is disabled and cannot be applied to a session", bundles.ErrSessionBundleNotFound, bundleID)
	}
	if bundleID != resolver.bundleID {
		return nil, fmt.Errorf("%w: bundle not applicable: bundle id %s does not exist", bundles.ErrSessionBundleNotFound, bundleID)
	}
	return resolver.resolution, nil
}

// memberRefs names each id, for a fake resolution.
func memberRefs(name string, ids ...int64) []bundles.MemberRef {
	refs := []bundles.MemberRef{}
	for _, id := range ids {
		refs = append(refs, bundles.MemberRef{ID: id, Name: name})
	}
	return refs
}

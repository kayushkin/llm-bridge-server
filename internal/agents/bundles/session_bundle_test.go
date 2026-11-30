package bundles_test

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/agents/bundles"
	"github.com/kayushkin/llm-bridge-server/postgresstorage/postgrestest"
)

func newBundleStore(t *testing.T) *bundles.Store {
	t.Helper()
	module, err := bundles.Module()
	if err != nil {
		t.Fatal(err)
	}
	return bundles.New(postgrestest.NewDatabase(t, module).Open(module))
}

func upsert(t *testing.T, store *bundles.Store, bundle *bundles.Bundle) int64 {
	t.Helper()
	if _, err := store.UpsertBundle(context.Background(), bundle); err != nil {
		t.Fatalf("upsert %s: %v", bundle.Name, err)
	}
	stored, err := store.GetBundleByName(context.Background(), bundle.Name)
	if err != nil {
		t.Fatal(err)
	}
	return stored.ID
}

// A session's bundle id resolves with base, its tools, skills and denials; a
// disabled or missing one, or a name, is ErrSessionBundleNotFound; and a
// disabled bundle still exists.
func TestASessionBundleIsCheckedAndResolvedByID(t *testing.T) {
	store := newBundleStore(t)
	ctx := context.Background()
	upsert(t, store, &bundles.Bundle{Name: "base", Enabled: true, Members: []bundles.Member{{Kind: bundles.MemberSkill, ID: 40, Name: "a-skill"}}})
	docker := upsert(t, store, &bundles.Bundle{Name: "docker", Enabled: true, DeniedReadPaths: []string{"/proc/**"}, Model: "a-model",
		Members: []bundles.Member{{Kind: bundles.MemberTool, ID: 13, Name: "a-tool"}, {Kind: bundles.MemberTool, ID: 102, Name: "a-shell", Effect: bundles.MemberDeny}}})
	off := upsert(t, store, &bundles.Bundle{Name: "off", Enabled: false})

	resolution, err := store.ResolveSessionBundle(ctx, strconv.FormatInt(docker, 10))
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if ids := resolution.ToolIDs(); len(ids) != 1 || ids[0] != 13 {
		t.Errorf("tools = %v, want [13]", ids)
	}
	if ids := resolution.DeniedToolIDs(); len(ids) != 1 || ids[0] != 102 {
		t.Errorf("denied tools = %v, want [102]", ids)
	}
	if len(resolution.Skills) != 1 || resolution.Skills[0].ID != 40 || len(resolution.Bundles) != 2 {
		t.Errorf("skills %v and bundles %v, want base's skill 40 and two bundles", resolution.Skills, resolution.Bundles)
	}
	if len(resolution.DeniedReadPaths) != 1 || resolution.Model != "a-model" {
		t.Errorf("denied read paths %v, model %q", resolution.DeniedReadPaths, resolution.Model)
	}

	if err := store.CheckSessionBundleExists(ctx, strconv.FormatInt(off, 10)); !errors.Is(err, bundles.ErrSessionBundleDisabled) {
		t.Errorf("check a disabled bundle: err = %v, want ErrSessionBundleDisabled", err)
	}
	for _, id := range []string{strconv.FormatInt(off, 10), "999", "docker"} {
		if _, err := store.ResolveSessionBundle(ctx, id); !errors.Is(err, bundles.ErrSessionBundleNotFound) {
			t.Errorf("resolve %s: err = %v, want ErrSessionBundleNotFound", id, err)
		}
	}
	if err := store.CheckSessionBundleExists(ctx, "999"); !errors.Is(err, bundles.ErrSessionBundleNotFound) {
		t.Errorf("check 999: err = %v, want ErrSessionBundleNotFound", err)
	}
}

// A name is refused before the store is asked: the store keys by id.
func TestASessionBundleNameIsRefusedWithoutAsking(t *testing.T) {
	var store *bundles.Store
	if err := store.CheckSessionBundleExists(t.Context(), "docker"); err == nil || !strings.Contains(err.Error(), "renameable") {
		t.Fatalf("want a refusal naming the reason, got %v", err)
	}
}

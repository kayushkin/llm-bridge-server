package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/machines/runnerprotocol"
)

// aBinarySkillFile is not valid UTF-8, so a JSON string cannot carry it: a
// skill's scripts/*.tar.gz looks like this.
var aBinarySkillFile = []byte{0x1f, 0x8b, 0x08, 0x00, 0xff, 0xc3, 0x28, 0x00, 'o', 'k'}

const binaryInstallPath = ".claude/skills/binary-files/scripts/archive.tar.gz"

// fakeSkillStore speaks the skill-store seed routes as llm-bridge-server's
// proxy serves them, and records what the runner posts.
type fakeSkillStore struct {
	sendBase64 bool // false: a store built before content_base64

	mu      sync.Mutex
	drifts  []map[string]any
	observe []map[string]any
}

func (f *fakeSkillStore) handler(t *testing.T) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/skill-store/seed/manifest", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("machine_id") != "m1" {
			t.Errorf("manifest asked for machine_id %q", r.URL.Query().Get("machine_id"))
		}
		json.NewEncoder(w).Encode(map[string]any{
			"enabled": true,
			"entries": []map[string]any{{
				"skill_id":     15,
				"relpath":      "scripts/archive.tar.gz",
				"install_path": binaryInstallPath,
				"sha256":       sha256Hex(aBinarySkillFile),
				"size":         len(aBinarySkillFile),
				"version_id":   7,
			}},
		})
	})
	mux.HandleFunc("GET /api/skill-store/versions/7/content", func(w http.ResponseWriter, r *http.Request) {
		payload := map[string]any{"content": string(aBinarySkillFile)}
		if f.sendBase64 {
			payload["content_base64"] = base64.StdEncoding.EncodeToString(aBinarySkillFile)
		}
		json.NewEncoder(w).Encode(payload)
	})
	record := func(into *[]map[string]any) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("%s: %v", r.URL.Path, err)
			}
			f.mu.Lock()
			*into = append(*into, body)
			f.mu.Unlock()
			w.Write([]byte(`{"status":"ok"}`))
		}
	}
	mux.HandleFunc("POST /api/skill-store/seed/drift", record(&f.drifts))
	mux.HandleFunc("POST /api/skill-store/seed/observe", record(&f.observe))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("the runner called %s %s, which the seed proxy does not serve", r.Method, r.URL.Path)
		http.NotFound(w, r)
	})
	return mux
}

func newSkillReconcilerAgainst(t *testing.T, store *fakeSkillStore) (*SeedReconciler, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("LLMBRIDGE_RUNNER_CONFIG", filepath.Join(t.TempDir(), "config.json"))
	srv := httptest.NewServer(store.handler(t))
	t.Cleanup(srv.Close)
	r, err := NewSeedReconciler(runnerprotocol.SeedSourceSkillStore,
		&Config{ServerURL: srv.URL, RunnerToken: "runner-token", MachineName: "test"},
		func() string { return "m1" })
	if err != nil {
		t.Fatal(err)
	}
	return r, filepath.Join(home, binaryInstallPath)
}

func TestABinarySkillFileIsWrittenByteForByteAndIsNotDriftOnTheNextPass(t *testing.T) {
	store := &fakeSkillStore{sendBase64: true}
	r, abs := newSkillReconcilerAgainst(t, store)

	r.reconcile()
	got, err := os.ReadFile(abs)
	if err != nil {
		t.Fatalf("the file was not written: %v", err)
	}
	if !bytes.Equal(got, aBinarySkillFile) {
		t.Fatalf("wrote %x, want %x", got, aBinarySkillFile)
	}

	r.reconcile()
	if len(store.drifts) != 0 {
		t.Errorf("the runner uploaded %d drifts for a file it wrote itself; that is the loop that filled skill-store", len(store.drifts))
	}
	if len(store.observe) != 2 {
		t.Errorf("want one observe per pass, got %d", len(store.observe))
	}
}

// Against a store that sends only the lossy string, the runner must not write
// damaged bytes and then tell the store it holds the right ones.
func TestDamagedContentFromAStoreWithoutBase64IsNotWrittenOrReportedAsHeld(t *testing.T) {
	store := &fakeSkillStore{sendBase64: false}
	r, abs := newSkillReconcilerAgainst(t, store)

	r.reconcile()
	if _, err := os.Stat(abs); !os.IsNotExist(err) {
		got, _ := os.ReadFile(abs)
		t.Errorf("the runner wrote %x from content whose hash does not match the manifest", got)
	}
	if len(store.observe) != 0 {
		t.Errorf("the runner reported %v as held, but holds nothing", store.observe)
	}
}

func TestDriftOfABinaryFileIsSentAsBase64(t *testing.T) {
	store := &fakeSkillStore{sendBase64: true}
	r, abs := newSkillReconcilerAgainst(t, store)
	localEdit := []byte{0xfe, 0xff, 0x00, 'l', 'o', 'c', 'a', 'l'}
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(abs, localEdit, 0o644); err != nil {
		t.Fatal(err)
	}

	r.reconcile()
	if len(store.drifts) != 1 {
		t.Fatalf("want 1 drift upload, got %d", len(store.drifts))
	}
	d := store.drifts[0]
	encoded, _ := d["content_base64"].(string)
	decoded, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatalf("content_base64 %q: %v", encoded, err)
	}
	if !bytes.Equal(decoded, localEdit) {
		t.Errorf("drift content_base64 decodes to %x, want the local bytes %x", decoded, localEdit)
	}
	if _, ok := d["content"].(string); !ok {
		t.Errorf("drift has no \"content\" string, which a store built before content_base64 needs: %v", d)
	}
	if d["skill_id"] != float64(15) || d["relpath"] != "scripts/archive.tar.gz" || d["machine_id"] != "m1" {
		t.Errorf("drift names the wrong file: %v", d)
	}
	if note, _ := d["note"].(string); !strings.Contains(note, "before overwrite") {
		t.Errorf("drift note = %q", note)
	}
}

package bundleclient

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// bundleStoreAnswering stands in for bundle-store with the bodies it answers
// (read live from bundle-store on 2026-11-30 and from its server.go and
// resolve.go): bundle 6 is enabled, bundle 7 is disabled, bundle 8 extends a
// bundle that is missing, and any other id does not exist.
func bundleStoreAnswering(t *testing.T) string {
	t.Helper()
	mux := http.NewServeMux()
	writeJSON := func(w http.ResponseWriter, status int, body string) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body + "\n"))
	}
	mux.HandleFunc("GET /bundles/{id}", func(w http.ResponseWriter, r *http.Request) {
		switch r.PathValue("id") {
		case "6":
			writeJSON(w, 200, `{"id":6,"name":"docker","extends_id":1,"enabled":true,"created_at":1,"updated_at":1}`)
		case "7":
			// GetBundle does not filter on enabled: a disabled bundle is still answered.
			writeJSON(w, 200, `{"id":7,"name":"retired","extends_id":1,"enabled":false,"created_at":1,"updated_at":1}`)
		case "8":
			writeJSON(w, 200, `{"id":8,"name":"orphan","extends_id":99,"enabled":true,"created_at":1,"updated_at":1}`)
		default:
			writeJSON(w, 404, `{"error":"bundle not found"}`)
		}
	})
	mux.HandleFunc("POST /resolve", func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		request := string(raw)
		switch {
		case strings.Contains(request, `[6]`):
			writeJSON(w, 200, `{"bundles":[{"id":1,"name":"base"},{"id":6,"name":"docker"}],"skills":[],"tools":[{"id":13,"name":"docker"}],"denied_tools":[],"denied_read_paths":[]}`)
		case strings.Contains(request, `[7]`):
			writeJSON(w, 404, `{"error":"bundle not applicable: bundle id 7 is disabled and cannot be applied to a session"}`)
		case strings.Contains(request, `[8]`):
			// expandChain's fault, which the handler answers 400.
			writeJSON(w, 400, `{"error":"resolve: bundle \"orphan\" extends bundle id 99, which is missing: not found"}`)
		default:
			writeJSON(w, 404, `{"error":"bundle not applicable: bundle id 5 does not exist"}`)
		}
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server.URL
}

func TestCheckExistsAcceptsOnlyAnEnabledBundle(t *testing.T) {
	client := New(bundleStoreAnswering(t))
	if err := client.CheckExists(context.Background(), "6"); err != nil {
		t.Fatalf("enabled bundle 6: %v", err)
	}
	err := client.CheckExists(context.Background(), "7")
	if !errors.Is(err, ErrDisabled) || errors.Is(err, ErrNotFound) {
		t.Fatalf("disabled bundle 7: want ErrDisabled and not ErrNotFound, got %v", err)
	}
	err = client.CheckExists(context.Background(), "5")
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing bundle 5: want ErrNotFound, got %v", err)
	}
}

func TestCheckExistsRefusesAnAnswerWithNoEnabledField(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"id":6,"name":"docker"}`))
	}))
	t.Cleanup(server.Close)
	err := New(server.URL).CheckExists(context.Background(), "6")
	if err == nil || errors.Is(err, ErrNotFound) || errors.Is(err, ErrDisabled) || !strings.Contains(err.Error(), "enabled") {
		t.Fatalf("want a plain error naming the missing enabled field, got %v", err)
	}
}

func TestResolveCallsOnlyBundleStoresOwn404NotFound(t *testing.T) {
	client := New(bundleStoreAnswering(t))
	resolution, err := client.Resolve(context.Background(), "6")
	if err != nil || len(resolution.ToolIDs()) != 1 {
		t.Fatalf("bundle 6: %v %+v", err, resolution)
	}
	for _, id := range []string{"7", "5"} {
		if _, err := client.Resolve(context.Background(), id); !errors.Is(err, ErrNotFound) {
			t.Fatalf("bundle %s: want ErrNotFound, got %v", id, err)
		}
	}
}

// bundle-store answers 400 at /resolve for its own faults; the body this
// client sends is always well formed, so the id is not what is wrong.
func TestResolveDoesNotCallAResolverFaultNotFound(t *testing.T) {
	_, err := New(bundleStoreAnswering(t)).Resolve(context.Background(), "8")
	if err == nil || errors.Is(err, ErrNotFound) {
		t.Fatalf("want a plain error, not ErrNotFound, got %v", err)
	}
	if strings.Contains(err.Error(), "bundle not found") || !strings.Contains(err.Error(), "extends bundle id 99") {
		t.Fatalf("the error should carry bundle-store's reason and not say not found: %v", err)
	}
}

func TestGosOwn404IsAMisconfigurationNotAMissingBundle(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(server.Close)
	client := New(server.URL)
	if err := client.CheckExists(context.Background(), "6"); err == nil || errors.Is(err, ErrNotFound) {
		t.Fatalf("CheckExists: want a misconfiguration error, got %v", err)
	}
	if _, err := client.Resolve(context.Background(), "6"); err == nil || errors.Is(err, ErrNotFound) {
		t.Fatalf("Resolve: want a misconfiguration error, got %v", err)
	}
}

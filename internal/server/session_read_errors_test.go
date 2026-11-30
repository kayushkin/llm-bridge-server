package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A store that cannot be read must not answer the bridge's own miss: clients
// such as orchestrator read "404 session not found" as "this session does not
// exist" and replace it. Closing the store stands in for a locked or broken
// database.
func TestSessionRoutesAnswer500NotSessionNotFoundWhenTheStoreFails(t *testing.T) {
	routes := []string{
		"/sessions/%s",
		"/sessions/%s/brief",
		"/sessions/%s/signals",
		"/sessions/%s/files",
		"/sessions/%s/actions",
		"/sessions/%s/git/repos",
		"/sessions/%s/effective-config",
	}
	srv, st := testServer(t)
	handler := asInternalService(srv)

	for _, route := range routes {
		path := fmt.Sprintf(route, "br_missing")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != http.StatusNotFound {
			t.Fatalf("GET %s on a working store with no such session: status %d, want 404 (body %q)", path, w.Code, w.Body.String())
		}
	}

	if err := st.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}
	for _, route := range routes {
		path := fmt.Sprintf(route, "br_missing")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != http.StatusInternalServerError {
			t.Errorf("GET %s on a closed store: status %d, want 500 (body %q)", path, w.Code, w.Body.String())
		}
		if strings.Contains(w.Body.String(), "session not found") || strings.Contains(w.Body.String(), "session_not_found") {
			t.Errorf("GET %s on a closed store answered the miss: %q", path, w.Body.String())
		}
	}
}

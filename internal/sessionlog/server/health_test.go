package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestHealthAnswersOK checks GET /health says the process is serving.
func TestHealthAnswersOK(t *testing.T) {
	s := newTestStore(t)
	t.Cleanup(func() { s.Close() })
	srv := New(s)

	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /health = %d, want 200 (body %q)", rec.Code, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decoding /health: %v (body %q)", err, rec.Body.String())
	}
	if body["status"] != statusOK {
		t.Fatalf("/health status = %v, want %q (body %v)", body["status"], statusOK, body)
	}
	if len(body) != 1 {
		t.Fatalf("/health carries fields beyond status: %v", body)
	}
}

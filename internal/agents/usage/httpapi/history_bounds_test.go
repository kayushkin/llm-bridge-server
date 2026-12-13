package httpapi

import (
	"net/http"
	"strings"
	"testing"
)

// A history bound that does not read used to be dropped, so the query ran
// with no bound at all. It is refused instead.
func TestAHistoryBoundThatDoesNotReadIsRefused(t *testing.T) {
	srv, _ := newSpendServer(t)
	for _, test := range []struct{ query, want string }{
		{"since=yesterday", "since must be unix seconds"},
		{"until=1.5", "until must be unix seconds"},
		{"limit=ten", "limit must be a whole number"},
		{"limit=-1", "may not be negative"},
		{"since=-5", "may not be negative"},
	} {
		response := do(t, srv, "GET", "/api/usage/limits/anthropic/history?"+test.query, "")
		if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), test.want) {
			t.Errorf("%s: %d %s, want 400 containing %q", test.query, response.Code, response.Body.String(), test.want)
		}
	}
	if response := do(t, srv, "GET", "/api/usage/limits/anthropic/history?since=100&until=200&limit=5", ""); response.Code != http.StatusOK {
		t.Errorf("good bounds: %d %s", response.Code, response.Body.String())
	}
}

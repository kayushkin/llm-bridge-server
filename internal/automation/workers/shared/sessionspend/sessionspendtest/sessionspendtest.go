// Package sessionspendtest is a stand-in for the slice of llm-bridge-server
// that internal/sessionspend reads, for the tests of the programs that use it.
package sessionspendtest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// ServeSpend answers POST /sessions/summary as llm-bridge-server does: one row,
// with `spendUsd`, for each requested session in spendBySessionID, and nothing
// for the rest. Every other method and path is a 404, so a client with the
// route wrong fails instead of being agreed with.
func ServeSpend(t *testing.T, spendBySessionID map[string]float64) string {
	t.Helper()
	server := httptest.NewServer(SpendHandler(t, spendBySessionID))
	t.Cleanup(server.Close)
	return server.URL
}

// SpendHandler is ServeSpend's handler, for a stub that serves other routes
// beside it. It reads spendBySessionID on every request, so a test may fill the
// map after the server starts.
func SpendHandler(t *testing.T, spendBySessionID map[string]float64) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// The route is written out, not read from sessionspend: it is
		// llm-bridge-server's, and a stub that followed the client's constant
		// would agree with a client that had it wrong.
		if r.Method != http.MethodPost || r.URL.Path != "/sessions/summary" {
			http.NotFound(w, r)
			return
		}
		var request struct {
			SessionIDs *[]string `json:"session_ids"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.SessionIDs == nil || len(*request.SessionIDs) == 0 {
			http.Error(w, "session_ids must name at least one session", http.StatusBadRequest)
			return
		}
		sessions := []map[string]any{}
		for _, sessionID := range *request.SessionIDs {
			if spend, ok := spendBySessionID[sessionID]; ok {
				sessions = append(sessions, map[string]any{"sessionId": sessionID, "spendUsd": spend})
			}
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(map[string]any{"sessions": sessions, "next": nil}); err != nil {
			t.Errorf("encode stub session summary: %v", err)
		}
	}
}

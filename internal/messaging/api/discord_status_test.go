package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestDiscordStatusWithoutDiscordDBSaysSo(t *testing.T) {
	router := routerForTests(t) // no messaging.discord_bridge_database_path in its environment
	response := serve(router, http.MethodGet, "/discord/status", "")
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("GET /discord/status with messaging.discord_bridge_database_path unset = %d, want 503", response.Code)
	}
	var body struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil || !strings.Contains(body.Error, "messaging.discord_bridge_database_path") {
		t.Errorf("error = %q (%v), want it to name messaging.discord_bridge_database_path", body.Error, err)
	}
	if got := serve(router, http.MethodPost, "/discord/status", "").Code; got != http.StatusMethodNotAllowed {
		t.Errorf("POST /discord/status = %d, want 405", got)
	}
}

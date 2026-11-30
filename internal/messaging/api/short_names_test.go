package api

import (
	"strings"
	"testing"
)

func TestAssigningShortNamesSaysWhatSettingsItLacksAndRefusesABadDryRun(t *testing.T) {
	router := routerForTests(t)
	bearer := ""
	if got := serve(router, "GET", "/short-names/assign", bearer); got.Code != 405 {
		t.Errorf("GET: %d", got.Code)
	}
	if got := serve(router, "POST", "/short-names/assign?dry_run=yes", bearer); got.Code != 400 {
		t.Errorf("dry_run=yes: %d %s", got.Code, got.Body)
	}
	got := serve(router, "POST", "/short-names/assign?dry_run=true", bearer)
	if got.Code != 503 || !strings.Contains(got.Body.String(), "the short names module") || !strings.Contains(got.Body.String(), "messaging.discord_bridge_database_path") {
		t.Errorf("unconfigured: %d %s", got.Code, got.Body)
	}
}

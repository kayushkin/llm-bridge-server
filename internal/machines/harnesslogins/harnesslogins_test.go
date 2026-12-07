package harnesslogins

import (
	"strings"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/machines/runnerprotocol"
)

var checkedAt = time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)

func TestClaudeCodeLoginReadsWhatAuthStatusSays(t *testing.T) {
	cases := []struct {
		name   string
		ran    statusCommandOutput
		state  runnerprotocol.HarnessLoginState
		detail string
	}{
		{"signed in", statusCommandOutput{output: []byte(`{"loggedIn": true, "authMethod": "claude.ai", "loginExpiresAt": "2026-12-22T11:22:16.611Z"}`)},
			runnerprotocol.HarnessLoggedIn, "until 2026-12-22"},
		// What sscitadel answered on 2026-12-07, after its OAuth refresh failed.
		{"signed out", statusCommandOutput{output: []byte(`{"loggedIn": false, "authMethod": "none", "apiProvider": "firstParty"}`), exitStatus: 1},
			runnerprotocol.HarnessLoggedOut, "not signed in"},
		{"login past its expiry", statusCommandOutput{output: []byte(`{"loggedIn": true, "authMethod": "claude.ai", "loginExpiresAt": "2026-12-01T00:00:00Z"}`)},
			runnerprotocol.HarnessLoggedOut, "expired"},
		{"profile noise before the JSON", statusCommandOutput{output: []byte("Welcome to the shell\n{\"loggedIn\": true, \"authMethod\": \"claude.ai\"}")},
			runnerprotocol.HarnessLoggedIn, "signed in with claude.ai"},
		{"not installed", statusCommandOutput{output: []byte("bash: line 1: claude: command not found"), exitStatus: commandNotFound},
			runnerprotocol.HarnessLoggedOut, "no claude command"},
		{"no JSON at all", statusCommandOutput{output: []byte("Segmentation fault"), exitStatus: 139},
			runnerprotocol.HarnessLoginUnknown, "no JSON"},
	}
	for _, c := range cases {
		login := claudeCodeLogin(c.ran, checkedAt)
		if login.State != c.state || !strings.Contains(login.Detail, c.detail) {
			t.Errorf("%s: %s %q, want %s and a detail with %q", c.name, login.State, login.Detail, c.state, c.detail)
		}
	}
}

func TestCodexLoginReadsTheExitStatus(t *testing.T) {
	if login := codexLogin(statusCommandOutput{output: []byte("Logged in using ChatGPT\n")}, checkedAt); login.State != runnerprotocol.HarnessLoggedIn || login.Detail != "Logged in using ChatGPT" {
		t.Errorf("signed in: %+v", login)
	}
	if login := codexLogin(statusCommandOutput{output: []byte("Not logged in"), exitStatus: 1}, checkedAt); login.State != runnerprotocol.HarnessLoggedOut || !strings.Contains(login.Detail, "Not logged in") {
		t.Errorf("signed out: %+v", login)
	}
	if login := codexLogin(statusCommandOutput{exitStatus: commandNotFound}, checkedAt); login.State != runnerprotocol.HarnessLoggedOut || !strings.Contains(login.Detail, "no codex command") {
		t.Errorf("not installed: %+v", login)
	}
}

func TestCheckRunsBothStatusCommandsInALoginShell(t *testing.T) {
	logins := Check(t.Context())
	if len(logins) != 2 {
		t.Fatalf("%d logins, want claude_code and codex", len(logins))
	}
	for _, login := range logins {
		if login.State == "" || login.Detail == "" || login.CheckedAt.IsZero() {
			t.Errorf("an empty answer: %+v", login)
		}
	}
}

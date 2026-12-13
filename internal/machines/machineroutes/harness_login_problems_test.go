package machineroutes

import (
	"strings"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/machines/runnerprotocol"
	"github.com/kayushkin/llm-bridge/msg"
)

func TestAHarnessLoginIsAProblemWhenSignedOutOrEndingWithinThreeDays(t *testing.T) {
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	at := func(hours int) *time.Time { end := now.Add(time.Duration(hours) * time.Hour); return &end }
	cases := []struct {
		name  string
		login runnerprotocol.HarnessLogin
		want  string
	}{
		{"signed out", runnerprotocol.HarnessLogin{Harness: msg.HarnessClaudeCode, State: runnerprotocol.HarnessLoggedOut, Detail: "claude auth status says it is not signed in"},
			"claude_code is signed out (claude auth status says it is not signed in)"},
		{"ends in two days", runnerprotocol.HarnessLogin{Harness: msg.HarnessClaudeCode, State: runnerprotocol.HarnessLoggedIn, ExpiresAt: at(46)},
			"claude_code's login ends 2026-12-14 10:00 UTC, in 46h0m0s"},
		{"ends in ten days", runnerprotocol.HarnessLogin{Harness: msg.HarnessClaudeCode, State: runnerprotocol.HarnessLoggedIn, ExpiresAt: at(240)}, ""},
		{"names no end", runnerprotocol.HarnessLogin{Harness: msg.HarnessCodex, State: runnerprotocol.HarnessLoggedIn}, ""},
		{"could not be checked", runnerprotocol.HarnessLogin{Harness: msg.HarnessDevin, State: runnerprotocol.HarnessLoginUnknown}, ""},
	}
	for _, c := range cases {
		got := harnessLoginProblemOf(c.login, now)
		if (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

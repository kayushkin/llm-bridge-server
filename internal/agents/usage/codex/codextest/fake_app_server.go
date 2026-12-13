// Package codextest stands in for `codex app-server` in tests, so no test
// ever asks a real Codex account anything, least of all to use a reset
// credit.
package codextest

import (
	"os"
	"path/filepath"
	"testing"
)

// RecordedResetCredits is the rateLimitResetCredits part of a real
// `account/rateLimits/read` answer, measured 2026-12-13, with the credit's id
// made up.
const RecordedResetCredits = `{"availableCount":1,"credits":[{"id":"RateLimitResetCredit_made_up","resetType":"codexRateLimits","status":"available","grantedAt":1795672366,"expiresAt":1798264366,"title":"Full reset","description":"Thanks for using Codex! You've been granted one free rate limit reset."}]}`

// RecordedCreditID is the made-up id of RecordedResetCredits' one credit.
const RecordedCreditID = "RateLimitResetCredit_made_up"

// RateLimitsResult is a rate-limits answer with one weekly window and
// RecordedResetCredits.
const RateLimitsResult = `{"rateLimits":{"limitId":"codex","primary":{"usedPercent":51,"windowDurationMins":10080,"resetsAt":1797653014},"secondary":null,"planType":"prolite"},"rateLimitResetCredits":` + RecordedResetCredits + `}`

// FakeAppServer writes a stand-in for `codex app-server` and returns its
// path and the file it logs every line it is sent to. It answers initialize,
// the rate-limits read with rateLimitsResult (the result object), and a
// consume with consumeAnswer (what follows "id":2, in the response:
// `"result":{"outcome":"reset"}` or `"error":{…}`).
func FakeAppServer(t *testing.T, rateLimitsResult, consumeAnswer string) (command, logPath string) {
	t.Helper()
	directory := t.TempDir()
	logPath = filepath.Join(directory, "sent.log")
	command = filepath.Join(directory, "codex")
	// The answers sit in files, so no text in them meets the shell's quoting.
	answers := map[string]string{
		"initialize.json":  `{"id":1,"result":{}}`,
		"rate-limits.json": `{"id":2,"result":` + rateLimitsResult + `}`,
		"consume.json":     `{"id":2,` + consumeAnswer + `}`,
	}
	for name, answer := range answers {
		if err := os.WriteFile(filepath.Join(directory, name), []byte(answer+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	script := `#!/bin/sh
directory=$(dirname "$0")
while IFS= read -r line; do
  printf '%s\n' "$line" >> "$directory/sent.log"
  case "$line" in
    *'"method":"initialize"'*) cat "$directory/initialize.json" ;;
    *'"method":"account/rateLimits/read"'*) cat "$directory/rate-limits.json" ;;
    *'"method":"account/rateLimitResetCredit/consume"'*) cat "$directory/consume.json" ;;
  esac
done
`
	if err := os.WriteFile(command, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return command, logPath
}

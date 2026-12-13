package codex

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/agents/usage/codex/codextest"
)

const recordedResetCredits = codextest.RecordedResetCredits

func decodeSummary(t *testing.T, text string) resetCreditsSummary {
	t.Helper()
	var summary resetCreditsSummary
	if err := json.Unmarshal([]byte(text), &summary); err != nil {
		t.Fatalf("decode %s: %v", text, err)
	}
	return summary
}

func TestNormalizeResetCreditsKeepsEveryFieldCodexSent(t *testing.T) {
	out, err := normalizeResetCredits(decodeSummary(t, recordedResetCredits))
	if err != nil {
		t.Fatalf("normalize: %v", err)
	}
	if out.AvailableCount != 1 || len(out.Credits) != 1 {
		t.Fatalf("out = %+v", out)
	}
	credit := out.Credits[0]
	if credit.ID != "RateLimitResetCredit_made_up" || credit.ResetType != "codexRateLimits" || credit.Status != "available" ||
		credit.GrantedAt != 1795672366 || credit.ExpiresAt == nil || *credit.ExpiresAt != 1798264366 ||
		credit.Title != "Full reset" || !strings.HasPrefix(credit.Description, "Thanks for using Codex!") {
		t.Errorf("credit = %+v", credit)
	}
}

// Codex says credits null when it sent only the count, and [] when it looked
// and found none; the two must stay apart.
func TestNormalizeResetCreditsTellsACountAloneFromAnEmptyList(t *testing.T) {
	countAlone, err := normalizeResetCredits(decodeSummary(t, `{"availableCount":2,"credits":null}`))
	if err != nil || countAlone.AvailableCount != 2 || countAlone.Credits != nil {
		t.Errorf("credits null: out = %+v, err = %v; want the count and no list", countAlone, err)
	}
	none, err := normalizeResetCredits(decodeSummary(t, `{"availableCount":0,"credits":[]}`))
	if err != nil || none.Credits == nil || len(none.Credits) != 0 {
		t.Errorf("credits []: out = %+v, err = %v; want an empty list", none, err)
	}
}

func TestNormalizeResetCreditsKeepsAMissingExpiryAndTitleEmpty(t *testing.T) {
	out, err := normalizeResetCredits(decodeSummary(t,
		`{"availableCount":1,"credits":[{"id":"c","resetType":"codexRateLimits","status":"available","grantedAt":5,"expiresAt":null,"title":null,"description":null}]}`))
	if err != nil {
		t.Fatalf("normalize: %v", err)
	}
	if credit := out.Credits[0]; credit.ExpiresAt != nil || credit.Title != "" || credit.Description != "" {
		t.Errorf("credit = %+v, want no expiry, title or description", credit)
	}
}

func TestNormalizeResetCreditsRefusesAShapeItCannotRead(t *testing.T) {
	for name, text := range map[string]string{
		"no count":      `{"credits":[]}`,
		"no id":         `{"availableCount":1,"credits":[{"resetType":"codexRateLimits","status":"available","grantedAt":5}]}`,
		"no reset type": `{"availableCount":1,"credits":[{"id":"c","status":"available","grantedAt":5}]}`,
		"no status":     `{"availableCount":1,"credits":[{"id":"c","resetType":"codexRateLimits","grantedAt":5}]}`,
		"no grant time": `{"availableCount":1,"credits":[{"id":"c","resetType":"codexRateLimits","status":"available"}]}`,
	} {
		if out, err := normalizeResetCredits(decodeSummary(t, text)); err == nil {
			t.Errorf("%s: out = %+v, want an error naming the missing field", name, out)
		}
	}
}

func TestExchangeSendsTheRequestsParams(t *testing.T) {
	var sent bytes.Buffer
	output := `{"id":1,"result":{}}
{"id":2,"result":{"outcome":"reset"}}
`
	params := json.RawMessage(`{"creditId":"c","idempotencyKey":"k"}`)
	raw, err := exchange(&sent, strings.NewReader(output), methodUseResetCredit, params)
	if err != nil {
		t.Fatalf("exchange: %v", err)
	}
	if !strings.Contains(sent.String(), `"method":"account/rateLimitResetCredit/consume","params":{"creditId":"c","idempotencyKey":"k"}`) {
		t.Errorf("sent:\n%s", sent.String())
	}
	if string(raw) != `{"outcome":"reset"}` {
		t.Errorf("raw = %s", raw)
	}
}

var fakeAppServer = codextest.FakeAppServer

const fakeRateLimitsResult = codextest.RateLimitsResult

func TestClientReadsTheResetCreditsBesideTheWindows(t *testing.T) {
	command, _ := fakeAppServer(t, fakeRateLimitsResult, `"result":{"outcome":"reset"}`)
	client, err := New(command, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	limits, _, err := client.Read(context.Background())
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if w := limits.Windows[WindowWeekly]; w == nil || w.UsedPercent != 51 {
		t.Errorf("weekly = %+v", w)
	}
	if limits.ResetCredits == nil || limits.ResetCredits.AvailableCount != 1 || len(limits.ResetCredits.Credits) != 1 {
		t.Fatalf("reset credits = %+v", limits.ResetCredits)
	}
}

func TestClientReadsNoResetCreditsWhenCodexSendsNone(t *testing.T) {
	command, _ := fakeAppServer(t, `{"rateLimits":{"limitId":"codex","primary":{"usedPercent":1,"windowDurationMins":10080}}}`, `"result":{}`)
	client, err := New(command, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	limits, _, err := client.Read(context.Background())
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if limits.ResetCredits != nil {
		t.Errorf("reset credits = %+v, want none", limits.ResetCredits)
	}
}

func TestClientUsesAResetCreditWithTheIdempotencyKeyItWasGiven(t *testing.T) {
	command, logPath := fakeAppServer(t, fakeRateLimitsResult, `"result":{"outcome":"nothingToReset"}`)
	client, err := New(command, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	outcome, err := client.UseResetCredit(context.Background(), "RateLimitResetCredit_made_up", "key-1")
	if err != nil {
		t.Fatalf("UseResetCredit: %v", err)
	}
	if outcome != "nothingToReset" {
		t.Errorf("outcome = %q, want Codex's own word", outcome)
	}
	sent, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(sent), `"params":{"creditId":"RateLimitResetCredit_made_up","idempotencyKey":"key-1"}`) {
		t.Errorf("sent:\n%s", sent)
	}
}

func TestClientSurfacesCodexRefusingAUse(t *testing.T) {
	command, _ := fakeAppServer(t, fakeRateLimitsResult, `"error":{"code":-32600,"message":"not logged in"}`)
	client, err := New(command, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.UseResetCredit(context.Background(), "c", "k"); err == nil || !strings.Contains(err.Error(), "not logged in") {
		t.Fatalf("err = %v, want Codex's error", err)
	}
}

func TestClientRefusesAnAnswerWithNoOutcome(t *testing.T) {
	command, _ := fakeAppServer(t, fakeRateLimitsResult, `"result":{}`)
	client, err := New(command, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if outcome, err := client.UseResetCredit(context.Background(), "c", "k"); err == nil {
		t.Fatalf("outcome = %q, want an error for an answer with no outcome", outcome)
	}
}

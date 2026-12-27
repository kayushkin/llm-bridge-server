package usagerefusals

import (
	"testing"

	"github.com/kayushkin/llm-bridge/msg"
)

func TestInErrorReadsWhatEachHarnessReports(t *testing.T) {
	for name, test := range map[string]struct {
		event     msg.Event
		limitType string
		refused   bool
	}{
		"codex names the kind in the nested error": {
			event:   msg.Event{Type: msg.EventError, Harness: msg.HarnessCodex, Error: &msg.ErrorEvent{Code: "SERVER_ERROR"}, Raw: []byte(`{"error":{"codexErrorInfo":"usageLimitExceeded"}}`)},
			refused: true,
		},
		"codex says it in words": {
			event:   msg.Event{Type: msg.EventError, Harness: msg.HarnessCodex, Error: &msg.ErrorEvent{Code: "TURN_FAILED", Message: "You've hit your usage limit. Try again at 5 PM."}},
			refused: true,
		},
		"codex kind that is an object": {
			event: msg.Event{Type: msg.EventError, Harness: msg.HarnessCodex, Error: &msg.ErrorEvent{Code: "SERVER_ERROR"}, Raw: []byte(`{"error":{"codexErrorInfo":{"httpConnectionFailed":{"httpStatusCode":502}},"message":"stream closed"}}`)},
		},
		"claude code wants credits": {
			event:     msg.Event{Type: msg.EventError, Harness: msg.HarnessClaudeCode, Error: &msg.ErrorEvent{Code: "EXECUTION_ERROR"}, Raw: []byte(`{"api_error_code":"credits_required"}`)},
			limitType: msg.RateLimitTypeCreditsRequired, refused: true,
		},
		"a bare 429 may be tried again": {
			event: msg.Event{Type: msg.EventError, Harness: msg.HarnessClaudeCode, Error: &msg.ErrorEvent{Code: "api_error", Message: "This request would exceed your account's rate limit.", StatusCode: 429, Retryable: true}},
		},
		"a person writing the words": {
			event: msg.Event{Type: msg.EventUserMessage, Harness: msg.HarnessCodex, Result: &msg.ResultEvent{Text: "You've hit your usage limit"}},
		},
		"another harness's code for credits": {
			event: msg.Event{Type: msg.EventError, Harness: msg.HarnessCodex, Error: &msg.ErrorEvent{Code: "credits_required"}},
		},
	} {
		limit, refused := InError(&test.event)
		if refused != test.refused || limit.LimitType != test.limitType || refused && limit.Status != msg.RateLimitRejected {
			t.Errorf("%s: %+v refused=%v", name, limit, refused)
		}
	}
}

func TestHoldsOneModelOnly(t *testing.T) {
	for limitType, want := range map[string]bool{
		"five_hour": false, "seven_day": false, "": false, "overage": false, "seven_day_overage_included": false, "never_seen": false,
		"seven_day_opus": true, "seven_day_sonnet": true, msg.RateLimitTypeCreditsRequired: true,
	} {
		if got := HoldsOneModelOnly(msg.StatusRateLimit{Status: msg.RateLimitRejected, LimitType: limitType}); got != want {
			t.Errorf("%q: %v, want %v", limitType, got, want)
		}
	}
}

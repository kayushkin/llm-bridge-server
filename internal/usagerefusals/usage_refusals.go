// Package usagerefusals reads from a harness's events that the model provider
// refused a turn because a usage limit was reached or the account has no
// credits, and says how much of the subscription such a limit holds.
//
// Claude Code reports a used-up window in a rate_limit event before the turn's
// error, with the window's name and when it resets. Codex reports only the
// error, and names no window. Both report want of credits only in an error.
package usagerefusals

import (
	"encoding/json"
	"strings"

	"github.com/kayushkin/llm-bridge/msg"
)

// ForCredits says whether Claude Code reports that the provider wants usage
// credits before it answers. A 429 alone can mean a short rate limit, so a
// status code never counts.
func ForCredits(event *msg.Event) bool {
	if event == nil || event.Harness != msg.HarnessClaudeCode || !isFailure(event) {
		return false
	}
	if event.Error != nil {
		if event.Error.Code == msg.RateLimitTypeCreditsRequired || event.Error.Message == "Usage credits are required for this model." ||
			strings.HasPrefix(event.Error.Message, "Your credit balance is too low to access the Anthropic API") {
			return true
		}
	}
	var refusal struct {
		Code string `json:"api_error_code"`
	}
	return json.Unmarshal(event.Raw, &refusal) == nil && refusal.Code == msg.RateLimitTypeCreditsRequired
}

// InError reads a refusal out of an error or a failed result, for a harness
// that sends no rate_limit event with it, and answers false when the event is
// no such refusal. A bare 429 is not one: the harness may be about to try
// again.
func InError(event *msg.Event) (msg.StatusRateLimit, bool) {
	if ForCredits(event) {
		return msg.StatusRateLimit{Status: msg.RateLimitRejected, LimitType: msg.RateLimitTypeCreditsRequired}, true
	}
	if event == nil || !isFailure(event) {
		return msg.StatusRateLimit{}, false
	}
	kind, words := codexErrorKind(event), ErrorWords(event)
	if kind == "usageLimitExceeded" || strings.Contains(words, "hit your usage limit") || strings.Contains(words, "usage limit exceeded") {
		return msg.StatusRateLimit{Status: msg.RateLimitRejected}, true
	}
	return msg.StatusRateLimit{}, false
}

// ErrorWords is what an error says, in lower case: its message, and the one
// nested in the harness's own error, which Codex fills when the outer one is
// empty.
func ErrorWords(event *msg.Event) string {
	var words []string
	if event.Error != nil {
		words = append(words, event.Error.Message)
	}
	return strings.ToLower(strings.Join(append(words, nestedErrorOf(event).Message), " "))
}

type nestedError struct {
	Info    json.RawMessage `json:"codexErrorInfo"`
	Message string          `json:"message"`
}

// nestedErrorOf is the error inside the harness's own report, empty when the
// report has none.
func nestedErrorOf(event *msg.Event) nestedError {
	var report struct {
		Error nestedError `json:"error"`
	}
	if len(event.Raw) == 0 || json.Unmarshal(event.Raw, &report) != nil {
		return nestedError{}
	}
	return report.Error
}

// codexErrorKind is the kind Codex gives an error, empty for the few it
// reports as an object.
func codexErrorKind(event *msg.Event) string {
	var kind string
	if json.Unmarshal(nestedErrorOf(event).Info, &kind) != nil {
		return ""
	}
	return kind
}

func isFailure(event *msg.Event) bool {
	return event.Type == msg.EventError || event.Type == msg.EventResult && event.Result != nil && event.Result.IsError
}

// HoldsOneModelOnly says whether a limit holds the session's model and leaves
// the harness's other models usable. Anthropic's windows for one model are
// seven_day_ and the model's name, and credits are asked for model by model.
// Every other window, an overage limit, a window with no name and one this
// server has never seen hold the whole subscription, so nobody is sent to
// another model that would refuse too.
func HoldsOneModelOnly(limit msg.StatusRateLimit) bool {
	switch {
	case limit.LimitType == msg.RateLimitTypeCreditsRequired:
		return true
	case strings.Contains(limit.LimitType, "overage"):
		return false
	}
	return strings.HasPrefix(limit.LimitType, "seven_day_") || strings.Contains(limit.LimitType, "scoped")
}

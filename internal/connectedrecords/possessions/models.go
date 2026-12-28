package possessions

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge/msg"
)

// ModelAnswer is what one reader said, with what it cost.
type ModelAnswer struct {
	Model        string
	Parsed       json.RawMessage
	InputTokens  int // input, cache read and cache write together
	OutputTokens int
	CostUSD      float64
}

// ModelCaller asks a model-store role one question about one picture.
type ModelCaller interface {
	Ask(ctx context.Context, role, systemPrompt, prompt string, schema json.RawMessage, images []msg.OneShotImage, maxTokens int) (ModelAnswer, error)
}

// OneShotModelCaller asks through the bridge's one-shot router, in this
// process, which picks the role's model and instance and falls back down the
// role's list, and prices the answer at model-store's list price for the model
// that answered.
type OneShotModelCaller struct {
	// RunRole is the router's call for a request naming a model role.
	RunRole func(ctx context.Context, request msg.OneShotRequest) (msg.OneShotResponse, error)
	// ListPrice answers a model's list price, dollars per million input and
	// output tokens; a model model-store does not know is an error, since a
	// reading with a made-up cost would read as measured.
	ListPrice func(modelID string) (ModelPrice, error)
	// RateLimitWaits are the waits before each further try of a call refused
	// for a short rate limit (HTTP 429). A pass puts one question to two
	// readers and needs both answers, so one refusal would otherwise throw
	// away the other's paid answer and the group it was about. Empty tries
	// once.
	RateLimitWaits []time.Duration
}

// RateLimitWaits are the waits the server gives OneShotModelCaller: the
// limits they outlast count calls by the minute.
var RateLimitWaits = []time.Duration{20 * time.Second, time.Minute, 2 * time.Minute}

// ModelPrice is a model's list price, dollars per million tokens.
type ModelPrice struct {
	InputCost  float64
	OutputCost float64
}

// Ask makes one call.
func (caller OneShotModelCaller) Ask(ctx context.Context, role, systemPrompt, prompt string, schema json.RawMessage, images []msg.OneShotImage, maxTokens int) (ModelAnswer, error) {
	reply, err := caller.runOutlastingRateLimits(ctx, msg.OneShotRequest{Prompt: prompt, SystemPrompt: systemPrompt, ModelRole: role, Caller: OneShotCallerName,
		Schema: schema, MaxTokens: maxTokens, Images: images})
	if err != nil {
		return ModelAnswer{}, fmt.Errorf("one-shot call (role %s): %w", role, err)
	}
	if len(reply.Parsed) == 0 {
		return ModelAnswer{}, fmt.Errorf("%s (role %s) answered without the structured output: %q", reply.Model, role, reply.Text)
	}
	price, err := caller.ListPrice(reply.Model)
	if err != nil {
		return ModelAnswer{}, err
	}
	inputTokens := reply.Usage.InputTokens + reply.Usage.CacheReadTokens + reply.Usage.CacheWriteTokens
	return ModelAnswer{
		Model:        reply.Model,
		Parsed:       reply.Parsed,
		InputTokens:  inputTokens,
		OutputTokens: reply.Usage.OutputTokens,
		CostUSD:      (float64(inputTokens)*price.InputCost + float64(reply.Usage.OutputTokens)*price.OutputCost) / 1e6,
	}, nil
}

// runOutlastingRateLimits runs the request, and again after each of
// RateLimitWaits while the answer is a short rate limit. Any other failure is
// returned at once.
func (caller OneShotModelCaller) runOutlastingRateLimits(ctx context.Context, request msg.OneShotRequest) (msg.OneShotResponse, error) {
	for _, wait := range caller.RateLimitWaits {
		reply, err := caller.RunRole(ctx, request)
		if err == nil || !refusedForRateLimit(err) {
			return reply, err
		}
		select {
		case <-ctx.Done():
			return reply, err
		case <-time.After(wait):
		}
	}
	return caller.RunRole(ctx, request)
}

// refusedForRateLimit reads a harness's words, since the router passes on what
// the harness's own command printed. A used-up plan says so in other words,
// and no wait here would outlast it.
func refusedForRateLimit(err error) bool {
	return strings.Contains(err.Error(), "429 Too Many Requests")
}

// OneShotCallerName is the Caller on every model call the store makes, which
// the router's logs name.
const OneShotCallerName = "possession-store"

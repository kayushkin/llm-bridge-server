package shortnamer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/kayushkin/llm-bridge/msg"
)

// Model answers one schema-forced prompt and decodes the reply into out. It
// says which model answered, for the run's report.
type Model interface {
	Propose(ctx context.Context, systemPrompt, prompt string, schema map[string]any, out any) (answeredBy string, err error)
}

// ErrTruncated is a reply cut off at MaxTokens. Its missing names would read
// as names the model declined to give, so the run stops instead.
var ErrTruncated = errors.New("the model's reply hit max_tokens")

// OneShotCall is one stateless model call for a model-store role: this
// server's one-shot router, called in Go.
type OneShotCall func(ctx context.Context, request msg.OneShotRequest) (msg.OneShotResponse, error)

// RoutedModel asks this server's one-shot router with a model-store role, so
// which model a role means is changed in model-store and never here.
type RoutedModel struct {
	Call      OneShotCall
	ModelRole string
	MaxTokens int
}

func (m RoutedModel) Propose(ctx context.Context, systemPrompt, prompt string, schema map[string]any, out any) (string, error) {
	if m.ModelRole == "" {
		return "", errors.New("the short namer's model role (messaging.short_namer_model_role) is empty")
	}
	encodedSchema, err := json.Marshal(schema)
	if err != nil {
		return "", fmt.Errorf("encode schema: %w", err)
	}
	answer, err := m.Call(ctx, msg.OneShotRequest{
		Prompt:       prompt,
		SystemPrompt: systemPrompt,
		ModelRole:    m.ModelRole,
		Caller:       CreatedBy,
		Schema:       encodedSchema,
		MaxTokens:    m.MaxTokens,
	})
	if err != nil {
		// The router names every model it tried and why each failed.
		return "", fmt.Errorf("one-shot call (role %s): %w", m.ModelRole, err)
	}
	if answer.StopReason == "max_tokens" {
		return answer.Model, fmt.Errorf("%w (model %s, max_tokens %d)", ErrTruncated, answer.Model, m.MaxTokens)
	}
	if len(answer.Parsed) == 0 {
		return answer.Model, fmt.Errorf("model %s returned no JSON (stop_reason %q)", answer.Model, answer.StopReason)
	}
	if err := json.Unmarshal(answer.Parsed, out); err != nil {
		return answer.Model, fmt.Errorf("decode the reply of model %s: %w", answer.Model, err)
	}
	return answer.Model, nil
}

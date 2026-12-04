// Package suggestiongeneration is llm-bridge-server's operations as the
// issues module calls them to have a model write a suggestion. The model run
// is the operation's: its model, cost, trace and budget are kept there, and
// issues keeps only the operation's id.
package suggestiongeneration

import (
	"context"

	"github.com/kayushkin/llm-bridge/msg"
)

// Operations submits and reads the operations that write suggestions.
type Operations interface {
	// ModelRole is the model-store role suggestions are written with, read at
	// the time of each request. Empty means generation is switched off.
	ModelRole() string
	// Submit submits intent as principalID, held to that principal's
	// organization membership, grants and budget; an empty principalID is the
	// internal service. A refused intent is a *Refusal.
	Submit(ctx context.Context, principalID string, intent msg.OperationIntent) (msg.OperationReceipt, error)
	// Read answers an operation's receipt as it is now.
	Read(ctx context.Context, operationID string) (msg.OperationReceipt, error)
}

// Refusal is the operations service refusing an intent: its status, code and
// message, to be answered to the caller unchanged.
type Refusal struct {
	Status  int
	Code    string
	Message string
}

func (refusal *Refusal) Error() string { return refusal.Code + ": " + refusal.Message }

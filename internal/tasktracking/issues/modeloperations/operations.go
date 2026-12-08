// Package modeloperations is llm-bridge-server's operations as the issues
// module calls them to write a suggestion, and as the support learning store
// (internal/tasktracking/supportlearning) calls them to evaluate a
// classification candidate against reviewed labels and to replay a board's
// classification. The model run is the operation's: its model, cost, trace
// and budget are kept there, and the caller keeps only the operation's id.
package modeloperations

import (
	"context"

	"github.com/kayushkin/llm-bridge/msg"
)

// Operations submits and reads the operations that run a model for issues.
type Operations interface {
	// SuggestionModelRole is the model-store role suggestions are written
	// with, read at the time of each request. Empty means suggestions are
	// switched off.
	SuggestionModelRole() string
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

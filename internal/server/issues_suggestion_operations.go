package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/kayushkin/llm-bridge-server/internal/access/requestcaller"
	"github.com/kayushkin/llm-bridge-server/internal/automation/operations/operationroutes"
	"github.com/kayushkin/llm-bridge-server/internal/config"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/suggestiongeneration"
	"github.com/kayushkin/llm-bridge/msg"
)

// issuesSuggestionOperations is this server's operations as the issues module
// calls them to have a model write a suggestion. The coordinator is built
// after issues is enabled, so it is looked up at each call.
type issuesSuggestionOperations struct {
	server *Server
}

var _ suggestiongeneration.Operations = issuesSuggestionOperations{}

// ModelRole is issues.suggestions.model_role as it is stored now.
func (operations issuesSuggestionOperations) ModelRole() string {
	return operations.server.settings.ModelRole(config.SettingIssuesSuggestionsModelRole)
}

// Submit submits intent as principalID, read from principal-store as a
// request's caller is, so the organization, grant and budget checks are that
// principal's; an empty principalID is the internal service. It holds the
// intent to the size POST /operations takes.
func (operations issuesSuggestionOperations) Submit(ctx context.Context, principalID string, intent msg.OperationIntent) (msg.OperationReceipt, error) {
	encoded, err := json.Marshal(intent)
	if err != nil {
		return msg.OperationReceipt{}, err
	}
	if len(encoded) > operationroutes.MaximumOperationIntentBytes {
		return msg.OperationReceipt{}, &suggestiongeneration.Refusal{Status: http.StatusRequestEntityTooLarge, Code: "card_too_large",
			Message: fmt.Sprintf("the card and its notes make an operation intent of %d bytes; an intent is at most %d", len(encoded), operationroutes.MaximumOperationIntentBytes)}
	}
	caller := requestcaller.Caller{}
	if principalID != "" {
		verified, credentialError := operations.server.CallerForPrincipalID(ctx, principalID, "the suggestion was asked for by")
		if credentialError != nil {
			return msg.OperationReceipt{}, &suggestiongeneration.Refusal{Status: credentialError.Status, Code: credentialError.Code, Message: credentialError.Message}
		}
		caller = verified
	}
	receipt, _, refusal := operations.server.operationRoutes.SubmitOperation(ctx, caller, intent)
	if refusal != nil {
		return msg.OperationReceipt{}, &suggestiongeneration.Refusal{Status: refusal.Status, Code: refusal.Code, Message: refusal.Message}
	}
	return receipt, nil
}

// Read answers an operation's receipt from the coordinator's store.
func (operations issuesSuggestionOperations) Read(_ context.Context, operationID string) (msg.OperationReceipt, error) {
	coordinator := operations.server.operations
	if coordinator == nil {
		return msg.OperationReceipt{}, errOperationsOff
	}
	operation, err := coordinator.Store().Get(operationID)
	if err != nil {
		return msg.OperationReceipt{}, err
	}
	return operation.Receipt, nil
}

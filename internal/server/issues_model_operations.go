package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/kayushkin/llm-bridge-server/internal/access/requestcaller"
	"github.com/kayushkin/llm-bridge-server/internal/automation/operations/operationroutes"
	"github.com/kayushkin/llm-bridge-server/internal/config"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/modeloperations"
	"github.com/kayushkin/llm-bridge/msg"
)

// issuesModelOperations is this server's operations as the issues module
// calls them to write a suggestion, and as the support learning store calls
// them to run a classification evaluation or replay. The coordinator is
// built after both are enabled, so it is looked up at each call.
type issuesModelOperations struct {
	server *Server
}

var _ modeloperations.Operations = issuesModelOperations{}

// SuggestionModelRole is issues.suggestions.model_role as it is stored now.
func (operations issuesModelOperations) SuggestionModelRole() string {
	return operations.server.settings.ModelRole(config.SettingIssuesSuggestionsModelRole)
}

// Submit submits intent as principalID, read from principal-store as a
// request's caller is, so the organization, grant and budget checks are that
// principal's; an empty principalID is the internal service. It holds the
// intent to the size POST /operations takes.
func (operations issuesModelOperations) Submit(ctx context.Context, principalID string, intent msg.OperationIntent) (msg.OperationReceipt, error) {
	encoded, err := json.Marshal(intent)
	if err != nil {
		return msg.OperationReceipt{}, err
	}
	if len(encoded) > operationroutes.MaximumOperationIntentBytes {
		return msg.OperationReceipt{}, &modeloperations.Refusal{Status: http.StatusRequestEntityTooLarge, Code: "operation_intent_too_large",
			Message: fmt.Sprintf("the operation intent is %d bytes; an intent is at most %d", len(encoded), operationroutes.MaximumOperationIntentBytes)}
	}
	caller := requestcaller.Caller{}
	if principalID != "" {
		verified, credentialError := operations.server.CallerForPrincipalID(ctx, principalID, "the operation was asked for by")
		if credentialError != nil {
			return msg.OperationReceipt{}, &modeloperations.Refusal{Status: credentialError.Status, Code: credentialError.Code, Message: credentialError.Message}
		}
		caller = verified
	}
	receipt, _, refusal := operations.server.operationRoutes.SubmitOperation(ctx, caller, intent)
	if refusal != nil {
		return msg.OperationReceipt{}, &modeloperations.Refusal{Status: refusal.Status, Code: refusal.Code, Message: refusal.Message}
	}
	return receipt, nil
}

// Read answers an operation's receipt from the coordinator's store.
func (operations issuesModelOperations) Read(_ context.Context, operationID string) (msg.OperationReceipt, error) {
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

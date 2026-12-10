package workerprograms

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"

	"github.com/kayushkin/llm-bridge-server/internal/access/requestcaller"
	"github.com/kayushkin/llm-bridge-server/internal/httpjson"
	"github.com/kayushkin/llm-bridge-server/internal/httproutes"
	"github.com/kayushkin/llm-bridge-server/internal/store"
)

// Mount registers the route that names a task's principal.
func (programs *Programs) Mount(mux httproutes.Mux) {
	mux.HandleFunc("PUT /background-work/tasks/{key}/principal", programs.HandleSetTaskPrincipal)
}

// taskPrincipalRequest is the body of PUT /background-work/tasks/{key}/principal.
type taskPrincipalRequest struct {
	PrincipalID string `json:"principal_id"`
}

// HandleSetTaskPrincipal: PUT /background-work/tasks/{key}/principal
// {"principal_id"} records the principal the task acts as from its next run,
// in place of the one it has, and records the administrator who said so. The
// principal must be one principal-store says holds service principal tokens
// (a service) and not disabled. The token the task held for its former
// principal is revoked.
func (programs *Programs) HandleSetTaskPrincipal(w http.ResponseWriter, r *http.Request) {
	administratorID, identified := requestcaller.PrincipalIdentityOfRequest(r)
	if !identified {
		httpjson.WriteJSONError(w, http.StatusForbidden, "background_work_change_requires_a_principal", fmt.Sprintf(
			"a change to the principal a background work task acts as records which administrator made it; send %s with the service token", requestcaller.PrincipalIdentityHeader))
		return
	}
	taskKey := r.PathValue("key")
	if _, known := workerProgramOfTask(taskKey); !known {
		httpjson.WriteJSONError(w, http.StatusNotFound, "unknown_task", fmt.Sprintf(
			"%q is no background work task that acts as a principal; only the tasks that run a worker program do", taskKey))
		return
	}
	var request taskPrincipalRequest
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		httpjson.WriteJSONError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if request.PrincipalID == "" {
		httpjson.WriteJSONError(w, http.StatusBadRequest, "invalid_request", "principal_id is required")
		return
	}
	principal, refusal := programs.dependencies.ServicePrincipalTokens.PrincipalThatHoldsServicePrincipalTokens(r.Context(), request.PrincipalID)
	if refusal != nil {
		httpjson.WriteJSONError(w, refusal.Status, refusal.Code, refusal.Message)
		return
	}
	if principal.DisabledAt != 0 {
		httpjson.WriteJSONError(w, http.StatusBadRequest, "principal_disabled", fmt.Sprintf("principal %s is disabled, so no token can be issued for it", principal.ID))
		return
	}
	recorded, err := programs.recordTaskPrincipal(taskKey, principal.ID, administratorID)
	if err != nil {
		httpjson.WriteJSONError(w, http.StatusInternalServerError, "task_principal_not_recorded", err.Error())
		return
	}
	httpjson.WriteJSON(w, recorded)
}

// recordTaskPrincipal records the task's principal and revokes the token
// held for a former one, so no run carries it again.
func (programs *Programs) recordTaskPrincipal(taskKey, principalID, administratorID string) (store.BackgroundWorkPrincipal, error) {
	if programs.dependencies.Store == nil {
		return store.BackgroundWorkPrincipal{}, errNoStore
	}
	programs.credentialsMutex.Lock()
	defer programs.credentialsMutex.Unlock()
	former, hadOne, err := programs.dependencies.Store.BackgroundWorkPrincipalOf(taskKey)
	if err != nil {
		return store.BackgroundWorkPrincipal{}, fmt.Errorf("read the principal of background work task %s: %w", taskKey, err)
	}
	recorded, err := programs.dependencies.Store.RecordBackgroundWorkPrincipal(taskKey, principalID, administratorID)
	if err != nil {
		return store.BackgroundWorkPrincipal{}, fmt.Errorf("record %s as the principal of background work task %s: %w", principalID, taskKey, err)
	}
	formerPrincipal := "none"
	if hadOne {
		formerPrincipal = former.PrincipalID
	}
	log.Printf("[background-work] administrator %s set task %s to act as %s (it acted as %s)", administratorID, taskKey, principalID, formerPrincipal)
	if held, found := programs.heldTokens[taskKey]; found && held.principalID != principalID {
		delete(programs.heldTokens, taskKey)
		if err := programs.revokeHeldToken(held, fmt.Sprintf("background work task %s acts as %s now, as administrator %s recorded", taskKey, principalID, administratorID)); err != nil {
			return recorded, fmt.Errorf("task %s acts as %s from its next run, but its former token is still live: %w", taskKey, principalID, err)
		}
	}
	return recorded, nil
}

func (programs *Programs) revokeHeldToken(held heldToken, reason string) error {
	_, err := programs.dependencies.Store.RevokeServicePrincipalToken(held.recordID, store.BackgroundWorkTokenIssuer, reason)
	if err != nil && !errors.Is(err, store.ErrServicePrincipalTokenAlreadyRevoked) {
		return fmt.Errorf("revoke token %s, held for %s: %w", held.recordID, held.principalID, err)
	}
	return nil
}

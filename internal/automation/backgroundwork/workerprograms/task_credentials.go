package workerprograms

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/access/principals"
	"github.com/kayushkin/llm-bridge-server/internal/store"
)

// errNoStore is every call that needs the bridge core store on a server
// built without one.
var errNoStore = errors.New("background work: this server has no bridge core store, which keeps each task's principal and tokens")

// tokenForRun answers the token a run of the task carries, making the
// task's principal first when it has none. A task holds one token per
// process, issued at its first run; a token an administrator revoked since
// is replaced by a new one.
func (programs *Programs) tokenForRun(ctx context.Context, taskKey string) (heldToken, error) {
	if programs.dependencies.Store == nil {
		return heldToken{}, errNoStore
	}
	programs.credentialsMutex.Lock()
	defer programs.credentialsMutex.Unlock()
	principalID, err := programs.principalOfTask(ctx, taskKey)
	if err != nil {
		return heldToken{}, err
	}
	if held, found := programs.heldTokens[taskKey]; found && held.principalID == principalID {
		record, err := programs.dependencies.Store.GetServicePrincipalToken(held.recordID)
		if err != nil {
			return heldToken{}, fmt.Errorf("read the token of background work task %s: %w", taskKey, err)
		}
		if record.RevokedAt == nil {
			return held, nil
		}
		log.Printf("[background-work] task %s: its token %s was revoked by %s (%s); issuing another", taskKey, record.ID, record.RevokedBy, record.RevokeReason)
	}
	return programs.issueToken(ctx, taskKey, principalID)
}

// issueToken mints a token for the task's principal through the shared
// minting code and holds it in memory.
func (programs *Programs) issueToken(ctx context.Context, taskKey, principalID string) (heldToken, error) {
	issued, refusal := programs.dependencies.ServicePrincipalTokens.IssueServicePrincipalToken(ctx, store.ServicePrincipalToken{
		PrincipalID: principalID,
		Description: fmt.Sprintf("background work task %s, held in memory by the server process %d started %s; revoked when the server starts again",
			taskKey, os.Getpid(), programs.dependencies.ProcessStartedAt.UTC().Format(time.RFC3339)),
		CreatedBy:          store.BackgroundWorkTokenIssuer,
		BackgroundWorkTask: taskKey,
	})
	if refusal != nil {
		return heldToken{}, fmt.Errorf("issue a token for background work task %s as %s: %s (%s)", taskKey, principalID, refusal.Message, refusal.Code)
	}
	held := heldToken{principalID: principalID, recordID: issued.Record.ID, token: issued.Token}
	programs.heldTokens[taskKey] = held
	return held, nil
}

// principalOfTask answers the principal the task acts as, making one in
// principal-store the first time the task runs with none: a service holding
// tokens, named after the task, made an administrator. The caller holds
// credentialsMutex.
func (programs *Programs) principalOfTask(ctx context.Context, taskKey string) (string, error) {
	recorded, found, err := programs.dependencies.Store.BackgroundWorkPrincipalOf(taskKey)
	if err != nil {
		return "", fmt.Errorf("read the principal of background work task %s: %w", taskKey, err)
	}
	if found {
		return recorded.PrincipalID, nil
	}
	made, err := programs.makeTaskPrincipal(ctx, taskKey)
	if err != nil {
		return "", err
	}
	recorded, err = programs.dependencies.Store.RecordBackgroundWorkPrincipalIfNone(taskKey, made.ID, store.BackgroundWorkTokenIssuer)
	if err != nil {
		return "", fmt.Errorf("record %s as the principal of background work task %s: %w", made.ID, taskKey, err)
	}
	if recorded.PrincipalID != made.ID {
		log.Printf("[background-work] ERROR task %s: made principal %s, but %s was recorded for it first and stands; %s acts for nothing",
			taskKey, made.ID, recorded.PrincipalID, made.ID)
		return recorded.PrincipalID, nil
	}
	log.Printf("[background-work] task %s had no principal: made %s (%q), a service holding tokens and an administrator, and recorded it. PUT /background-work/tasks/%s/principal names another",
		taskKey, made.ID, made.DisplayName, taskKey)
	return made.ID, nil
}

// makeTaskPrincipal creates the task's service principal and makes it an
// administrator.
func (programs *Programs) makeTaskPrincipal(ctx context.Context, taskKey string) (*principals.Principal, error) {
	principalStore := programs.dependencies.PrincipalStore()
	if principalStore == nil {
		return nil, errors.New("background work task " + taskKey + " has no principal, and this server has no principal-store to make one in")
	}
	program, _ := workerProgramOfTask(taskKey)
	made, err := principalStore.Create(ctx, &principals.Principal{Kind: principals.KindService, DisplayName: "Background work: " + program.title})
	if err != nil {
		return nil, fmt.Errorf("make a service principal for background work task %s: %w", taskKey, err)
	}
	administrator := true
	if _, err := principalStore.Patch(ctx, made.ID, principals.Patch{IsAdministrator: &administrator}); err != nil {
		return nil, fmt.Errorf("make %s, the service principal just made for background work task %s, an administrator: %w; it is recorded for no task, and the next run makes another",
			made.ID, taskKey, err)
	}
	return made, nil
}

// RevokeTokensIssuedBeforeThisStart revokes every live token an earlier
// process of this server issued for a task, and logs each one. The server
// calls it at start; a token only ever lived in that process's memory, so
// none of them can be used by anything now.
func (programs *Programs) RevokeTokensIssuedBeforeThisStart() error {
	if programs.dependencies.Store == nil {
		return errNoStore
	}
	revoked, err := programs.dependencies.Store.RevokeBackgroundWorkTokensIssuedBefore(programs.dependencies.ProcessStartedAt,
		"the server process that held it in memory has ended")
	if err != nil {
		return err
	}
	for _, token := range revoked {
		log.Printf("[background-work] revoked token %s of task %s (principal %s), issued %s by an earlier process",
			token.ID, token.BackgroundWorkTask, token.PrincipalID, token.CreatedAt.Format(time.RFC3339))
	}
	return nil
}

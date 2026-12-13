package harness

import (
	"context"
	"fmt"

	"github.com/kayushkin/llm-bridge-server/internal/authstoreclient"
)

// resolveAuthCredential looks up a bound credential by its auth-store id and
// resolves the live secret value. An id auth-store cannot resolve is an error
// naming it: the spawn must fail rather than run on whatever credential a
// fallback picks.
func resolveAuthCredential(client *authstoreclient.Client, credentialID, reason string) (*authstoreclient.Resolved, error) {
	if credentialID == "" {
		return nil, fmt.Errorf("no credential id to resolve")
	}
	if client == nil {
		return nil, fmt.Errorf("credential %s is bound, but this server has no auth-store client to resolve it", credentialID)
	}
	if reason == "" {
		reason = "harness:resolve"
	}
	resolved, err := client.Resolve(context.Background(), credentialID, reason)
	if err != nil {
		return nil, fmt.Errorf("resolve bound credential %s in auth-store: %w", credentialID, err)
	}
	return resolved, nil
}

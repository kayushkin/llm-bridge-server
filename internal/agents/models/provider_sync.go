package models

import (
	"fmt"
	"slices"
)

// SyncableProviders are the providers whose live model list SyncProvider
// reads, and what `ms sync` and POST /api/sync sync when told none.
var SyncableProviders = []string{"anthropic", "openai", "google"}

// ProviderSync is what syncing one provider did, as POST /api/sync answers it
// and `ms sync` prints it.
type ProviderSync struct {
	Provider string `json:"provider"`
	// AddedModelIDs are the models the store did not have, added at priority
	// 100 with estimated costs. A sync that failed part way names those it
	// added before it failed.
	AddedModelIDs []string `json:"added_model_ids"`
	UpdatedCount  int      `json:"updated_count"`
	// SkippedBecause says why the provider was not asked: it has no sync, or
	// no key was found for it. Empty when it was asked.
	SkippedBecause string `json:"skipped_because,omitempty"`
	// Error is why the sync failed, or empty.
	Error string `json:"error,omitempty"`
}

// SyncProviders reads each provider's live model list with the key keys
// resolves for it and upserts it, keeping the fields a person set (SyncProvider
// says which). One result per provider, in order. A provider that is skipped
// or fails does not stop the rest, as `ms sync` never did; the result says
// what happened to each.
func (s *Store) SyncProviders(providers []string, keys *AuthProfileStore) []ProviderSync {
	results := make([]ProviderSync, 0, len(providers))
	for _, provider := range providers {
		results = append(results, s.syncOneProvider(provider, keys))
	}
	return results
}

func (s *Store) syncOneProvider(provider string, keys *AuthProfileStore) ProviderSync {
	outcome := ProviderSync{Provider: provider, AddedModelIDs: []string{}}
	if !slices.Contains(SyncableProviders, provider) {
		outcome.SkippedBecause = "no sync support"
		return outcome
	}
	key, err := keys.ResolveKey(provider)
	if err != nil || key == "" {
		outcome.SkippedBecause = fmt.Sprintf("no credentials: set %s or add an aiauth profile", providerEnvVars[provider])
		if err != nil {
			outcome.SkippedBecause += " (" + err.Error() + ")"
		}
		return outcome
	}
	result, err := s.SyncProvider(provider, key)
	if result != nil {
		outcome.AddedModelIDs = append(outcome.AddedModelIDs, result.AddedModelIDs...)
		outcome.UpdatedCount = result.Updated
	}
	if err != nil {
		outcome.Error = err.Error()
	}
	return outcome
}

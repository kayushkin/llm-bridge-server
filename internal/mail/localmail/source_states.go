package localmail

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// ============================ what a source may check ============================
//
// A source that pushes or polls mail keeps its own list of what it holds. To
// find what was lost on the way, or what it should send again, it asks by the
// exact ids it gave: the provider's message id and its own revision marker.
// Nothing here is matched on a subject, an address or a date.

// Source states.
const (
	// SourceCurrent: this revision is the one stored now.
	SourceCurrent = "current"
	// SourceReplaced: this revision was stored and a later one replaced it.
	SourceReplaced = "replaced"
	// SourceRevisionUnknown: the message is stored, and this revision of it
	// never arrived.
	SourceRevisionUnknown = "revision_unknown"
	// SourceMissing: no message with this provider id is stored.
	SourceMissing = "missing"
	// SourcePurged: the message was purged here and is refused from now on.
	SourcePurged = "purged"
)

// SourceStates is the whole vocabulary.
var SourceStates = []string{SourceCurrent, SourceReplaced, SourceRevisionUnknown, SourceMissing, SourcePurged}

// MaxSourceStateBatch bounds one check.
const MaxSourceStateBatch = 1000

// SourceRef names one revision of one message as its source knows it.
type SourceRef struct {
	ProviderMessageID string `json:"provider_message_id"`
	// SourceRevision is the source's own revision marker; empty asks only
	// whether the message is stored at all.
	SourceRevision string `json:"source_revision"`
}

// SourceState is what the mailbox holds for one SourceRef.
type SourceState struct {
	ProviderMessageID string `json:"provider_message_id"`
	SourceRevision    string `json:"source_revision"`
	State             string `json:"state"`
	// ID and Locator name the stored message, when there is one.
	ID      string `json:"id,omitempty"`
	Locator string `json:"locator,omitempty"`
	// StoredSourceRevision and StoredRevision are the revision stored now.
	StoredSourceRevision string `json:"stored_source_revision,omitempty"`
	StoredRevision       int64  `json:"stored_revision,omitempty"`
	// PurgedAt is when a purged message was purged.
	PurgedAt *time.Time `json:"purged_at,omitempty"`
}

// StatesOfSourceRefs answers, for each ref in order, what the account's
// mailbox holds. It reads and changes nothing.
func (s *Store) StatesOfSourceRefs(ctx context.Context, accountID string, refs []SourceRef) ([]SourceState, error) {
	if len(refs) > MaxSourceStateBatch {
		return nil, fmt.Errorf("localmail: check at most %d messages at once, not %d", MaxSourceStateBatch, len(refs))
	}
	states := make([]SourceState, len(refs))
	for index, ref := range refs {
		state := SourceState{ProviderMessageID: ref.ProviderMessageID, SourceRevision: ref.SourceRevision}
		if ref.ProviderMessageID == "" {
			return nil, fmt.Errorf("localmail: messages[%d].provider_message_id is required", index)
		}
		var purgedAt int64
		err := s.db.QueryRowContext(ctx, `SELECT purged_at FROM message_purges WHERE account_id = ? AND provider_message_id = ?`,
			accountID, ref.ProviderMessageID).Scan(&purgedAt)
		switch {
		case err == nil:
			at := time.UnixMilli(purgedAt).UTC()
			state.State, state.PurgedAt = SourcePurged, &at
			states[index] = state
			continue
		case err != sql.ErrNoRows:
			return nil, fmt.Errorf("localmail: check the purge of %s: %w", ref.ProviderMessageID, err)
		}
		err = s.db.QueryRowContext(ctx, `SELECT id, source_revision, revision FROM local_messages
			WHERE account_id = ? AND provider_message_id = ?`, accountID, ref.ProviderMessageID).
			Scan(&state.ID, &state.StoredSourceRevision, &state.StoredRevision)
		switch {
		case err == sql.ErrNoRows:
			state.State = SourceMissing
			states[index] = state
			continue
		case err != nil:
			return nil, fmt.Errorf("localmail: look up %s: %w", ref.ProviderMessageID, err)
		}
		state.Locator = accountID + ":" + state.ID
		switch {
		case ref.SourceRevision == "" || ref.SourceRevision == state.StoredSourceRevision:
			state.State = SourceCurrent
		default:
			var replaced int64
			err := s.db.QueryRowContext(ctx, `SELECT revision FROM local_message_revisions
				WHERE account_id = ? AND id = ? AND metadata_json::jsonb ->> 'source_revision' = ?
				ORDER BY revision DESC LIMIT 1`, accountID, state.ID, ref.SourceRevision).Scan(&replaced)
			switch {
			case err == sql.ErrNoRows:
				state.State = SourceRevisionUnknown
			case err != nil:
				return nil, fmt.Errorf("localmail: look up revision %s of %s: %w", ref.SourceRevision, ref.ProviderMessageID, err)
			default:
				state.State = SourceReplaced
			}
		}
		states[index] = state
	}
	return states, nil
}

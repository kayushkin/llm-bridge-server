package api

import (
	"errors"
	"fmt"
	"net/http"
)

// ErrPrincipalRefused is a principal whose board access cannot be read
// because principal-store or grant-store refuses it: unknown, disabled, or
// not a principal id at all.
var ErrPrincipalRefused = errors.New("kanban-store: the principal is refused")

// MessagesVisibleThroughTickets reports whether each message is linked to
// at least one ticket the principal can view.
//
// A principal principal-store does not know or has disabled wraps
// ErrPrincipalRefused; a store that could not answer is any other error, so a
// failure is never read as "sees nothing".
func (a *API) MessagesVisibleThroughTickets(principalID string, refs []string) ([]bool, error) {
	if a.principalEnforcement == nil {
		return nil, errors.New("kanban-store has no grant-store configured, so no principal's access can be read")
	}
	access, administrator, refusal := a.boardAccessOfPrincipal(principalID)
	if refusal != nil {
		if refusal.Status == http.StatusUnauthorized {
			return nil, fmt.Errorf("%w: %s", ErrPrincipalRefused, refusal.Message)
		}
		return nil, errors.New(refusal.Message)
	}
	visible := make([]bool, len(refs))
	for index, ref := range refs {
		linked, err := a.TicketsLinkingMessage(ref)
		if err != nil {
			return nil, fmt.Errorf("tickets linking message %s: %w", ref, err)
		}
		for _, cardID := range linked {
			if administrator {
				visible[index] = true
				break
			}
			seen, err := a.cardVisibleTo(access, cardID)
			if err != nil {
				return nil, fmt.Errorf("whether %s may view ticket %s: %w", principalID, cardID, err)
			}
			if seen {
				visible[index] = true
				break
			}
		}
	}
	return visible, nil
}

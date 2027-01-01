// Package messagesender says who wrote a user message.
//
// Every user_message this server records carries the sender's principal id
// and their name at that moment (msg.Event.SenderPrincipalID and
// SenderDisplayName), so the chat can say who spoke in a session several
// people write in. A message a session's agent wrote carries that session too
// (SenderSessionID): the principal is then the one the session acts as, and
// the words are nobody's own. The sender is the request's caller; a message
// held over a restart is sent later without a request, so the hold keeps the
// sender's ids and the replay passes them to sendMessageToSession.
package messagesender

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"

	"github.com/kayushkin/llm-bridge-server/internal/access/requestcaller"

	"github.com/kayushkin/llm-bridge/msg"
)

// SenderIDs names who wrote a message. The zero value is this server itself.
type SenderIDs struct {
	// PrincipalID is the principal the message was sent as; "" when the
	// caller acts as no principal (the internal service, a harness).
	PrincipalID string
	// SessionID is the session whose agent wrote it; "" when none did.
	SessionID string
}

// WrittenBySession is the sender of a message a session's agent wrote and
// this server sends for it: a button it offered.
func WrittenBySession(sessionID string) SenderIDs { return SenderIDs{SessionID: sessionID} }

// SenderIDsOfRequest is who wrote the request's message: the caller, and the
// session whose token it presented.
func SenderIDsOfRequest(r *http.Request) SenderIDs {
	caller, ok := requestcaller.FromRequest(r)
	if !ok {
		return SenderIDs{}
	}
	return SenderIDs{PrincipalID: caller.PrincipalID,
		SessionID: cmp.Or(caller.SessionAgentTokenOfSessionID, caller.DelegatingAgentOfSessionID, caller.PostingAgentOfSessionID)}
}

// Sender is who wrote something put into a session, as an event carries it.
// The zero value is this server itself.
type Sender struct {
	ids                SenderIDs
	displayName        string
	sessionDisplayName string
}

// OfRequest is the request's sender, with the names its principal and its
// session have now.
func (s *Senders) OfRequest(r *http.Request) (Sender, error) {
	return s.Of(r.Context(), SenderIDsOfRequest(r))
}

// Of is the sender the ids name, with the principal's current name from
// principal-store and the session's from its row. A session that is gone
// leaves its name empty.
func (s *Senders) Of(ctx context.Context, ids SenderIDs) (Sender, error) {
	sender := Sender{ids: ids}
	if ids.SessionID != "" {
		name, err := s.SessionDisplayName(ids.SessionID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return Sender{}, fmt.Errorf("read the name of the sending session %s: %w", ids.SessionID, err)
		}
		sender.sessionDisplayName = name
	}
	if ids.PrincipalID == "" {
		return sender, nil
	}
	if s.PrincipalLookupCache() == nil {
		return Sender{}, fmt.Errorf("the sender %s is named from principal-store, and this server has no principal lookup", ids.PrincipalID)
	}
	principal, err := s.PrincipalLookupCache().LookUp(ctx, ids.PrincipalID)
	if err != nil {
		return Sender{}, fmt.Errorf("read the sender %s from principal-store: %w", ids.PrincipalID, err)
	}
	sender.displayName = principal.DisplayName
	return sender, nil
}

// Stamp writes the sender onto an event.
func (sender Sender) Stamp(event *msg.Event) {
	event.SenderPrincipalID = sender.ids.PrincipalID
	event.SenderDisplayName = sender.displayName
	event.SenderSessionID = sender.ids.SessionID
	event.SenderSessionDisplayName = sender.sessionDisplayName
}

// Stamp sets an event's sender from the request.
func (s *Senders) Stamp(r *http.Request, event *msg.Event) error {
	sender, err := s.OfRequest(r)
	if err != nil {
		return err
	}
	sender.Stamp(event)
	return nil
}

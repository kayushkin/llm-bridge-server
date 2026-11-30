package inbound

import (
	"database/sql"
	"errors"
	"log"

	"github.com/kayushkin/llm-bridge-server/internal/incomingmessages"
	"github.com/kayushkin/llm-bridge-server/internal/messaging/db"
)

// AutoReactorReaderName is the auto-reactor's name as a reader of the
// messages people send, so it sees every message whoever else reads them.
const AutoReactorReaderName = "multichat-auto-reactor"

// ReactionSender posts a reaction as our Matrix account. *matrix.Client is one.
type ReactionSender interface {
	SendReaction(roomID, targetEventID, key string) (string, error)
}

// AutoReactor applies the auto_reactions table to the messages people send:
// for each one, it reacts with every enabled rule's emoji for that sender in
// that room. The sync worker logs the reaction when it comes back from
// Synapse, as it does any of ours.
type AutoReactor struct {
	Database *sql.DB
	Matrix   ReactionSender
}

// React adds every matching rule's reaction to one message sent after the
// rule was made. A reaction the
// homeserver refuses is kept on its rule and does not stop the others.
func (a *AutoReactor) React(inbound incomingmessages.ChatMessageReceived) error {
	// A message to one of our bot accounts came from the platform, not
	// through Matrix: there is no room to react in as our account, and the
	// rules name Matrix senders and rooms.
	if inbound.ReceivingAccountID != "" {
		return nil
	}
	rules, err := db.EnabledAutoReactionsFor(a.Database, inbound.SenderUserID, inbound.RoomID)
	if err != nil {
		return err
	}
	for _, rule := range rules {
		// A rule reacts only to what was sent after it was made: a new rule
		// must not reach back into weeks of someone's messages, whatever
		// position its reader starts from.
		if inbound.Timestamp.Unix() < rule.CreatedAt {
			continue
		}
		if err := db.ClaimAutoReaction(a.Database, rule.ID, inbound.EventID); errors.Is(err, db.ErrAlreadyReacted) {
			continue
		} else if err != nil {
			return err
		}
		reactionEventID, reactionErr := a.Matrix.SendReaction(inbound.RoomID, inbound.EventID, rule.ReactionKey)
		if reactionErr != nil {
			log.Printf("auto-reactor: rule %d %s on %s in %s: %v", rule.ID, rule.ReactionKey, inbound.EventID, inbound.RoomID, reactionErr)
		} else {
			log.Printf("auto-reactor: rule %d reacted %s to %s from %s in %s", rule.ID, rule.ReactionKey, inbound.EventID, inbound.SenderUserID, inbound.RoomID)
			// Matrix took it; the bridge may still fail to deliver it, and
			// says so with a message send status that names this event.
			if err := db.RecordAutoReactionSent(a.Database, rule.ID, inbound.EventID, reactionEventID); err != nil {
				return err
			}
		}
		if err := db.RecordAutoReactionOutcome(a.Database, rule.ID, reactionErr); err != nil {
			return err
		}
	}
	return nil
}

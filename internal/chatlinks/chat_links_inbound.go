package chatlinks

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/incomingmessages"
	"github.com/kayushkin/llm-bridge-server/internal/store"
)

// IncomingMessagesReaderName is the chat links' reader of the
// incoming_messages module, the key its position is saved under.
const IncomingMessagesReaderName = "chat-links"

// How the chat links read incoming messages.
const (
	incomingMessagesBatchSize     = 100
	incomingMessagesSweepInterval = 30 * time.Second
	incomingMessagesRetryDelay    = 30 * time.Second
)

// IncomingMessagesFeed is the part of the incoming_messages module the chat
// links read.
type IncomingMessagesFeed interface {
	LastPosition(ctx context.Context, kind string) (int64, error)
	Follow(ctx context.Context, follower incomingmessages.Follower, position int64)
}

// FollowIncomingMessages reads every chat_message_received message after the
// chat links' saved position until ctx ends, and keeps each one an active link
// holds. The first time, with no saved position, it starts after the newest
// message, so turning chat links on does not replay what came before. It does
// nothing when chat links are off, and an error is a position that could not
// be read or saved.
func (s *Service) FollowIncomingMessages(ctx context.Context, feed IncomingMessagesFeed, woken func(time.Time, []incomingmessages.Message)) error {
	if s.ChatLinks == nil {
		return nil
	}
	position, saved, err := s.Store.IncomingMessageReaderPosition(IncomingMessagesReaderName)
	if err != nil {
		return fmt.Errorf("chat links: %w", err)
	}
	if !saved {
		if position, err = feed.LastPosition(ctx, incomingmessages.ChatMessageReceivedKind); err != nil {
			return fmt.Errorf("chat links: %w", err)
		}
		if err := s.Store.SetIncomingMessageReaderPosition(IncomingMessagesReaderName, position); err != nil {
			return fmt.Errorf("chat links: %w", err)
		}
	}
	log.Printf("[chat-links] reading %s messages after position %d", incomingmessages.ChatMessageReceivedKind, position)
	feed.Follow(ctx, incomingmessages.Follower{
		Name:          IncomingMessagesReaderName,
		Kind:          incomingmessages.ChatMessageReceivedKind,
		BatchSize:     incomingMessagesBatchSize,
		SweepInterval: incomingMessagesSweepInterval,
		RetryDelay:    incomingMessagesRetryDelay,
		Handle:        s.KeepIncomingMessages,
		Woken:         woken,
	}, position)
	return nil
}

// KeepIncomingMessages keeps, pending, each message an active link holds, and
// saves the chat links' position at the last one, in one transaction. A
// message that does not decode is logged and passed over: no later read would
// decode it either.
func (s *Service) KeepIncomingMessages(ctx context.Context, messages []incomingmessages.Message) error {
	var held []store.InboundChatLinkMessage
	for _, message := range messages {
		var inbound incomingmessages.ChatMessageReceived
		if err := json.Unmarshal(message.Body, &inbound); err != nil {
			log.Printf("[chat-links] ERROR: incoming message %d is not a %s, passed over: %v", message.Position, message.Kind, err)
			continue
		}
		kept, isHeld, err := s.inboundChatLinkMessageOf(inbound)
		if err != nil {
			return fmt.Errorf("incoming message %d (%s): %w", message.Position, inbound.EventID, err)
		}
		if isHeld {
			held = append(held, kept)
		}
	}
	kept, err := s.Store.KeepInboundChatLinkMessagesAndAdvance(held, IncomingMessagesReaderName, messages[len(messages)-1].Position)
	if err != nil {
		return err
	}
	for _, message := range kept {
		log.Printf("[chat-links] %s: kept %s", message.LinkID, message.MultichatEventID)
	}
	if len(kept) > 0 {
		s.ChatLinks.wake()
	}
	return nil
}

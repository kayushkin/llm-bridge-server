// Package inbound hands this server the messages people send us on bridged
// platforms, and reacts to some of them.
//
// Two loops run in the server process:
//
//   - SyncWorker long-polls Synapse /sync, accepts every room invite a bridge
//     sends (invites.go), invites a bridge's bot into any room it is missing
//     from (bridgebots.go), writes every bridged message and
//     reaction and every redaction to the message log (message_log.go), and
//     delivers every message (never a reaction) a person sent as an
//     incomingmessages.ChatMessageReceived. Our own sends and our own
//     platform puppets are dropped here, so no reader ever sees itself.
//   - AutoReactor reads those messages and applies the auto_reactions table
//     (auto_reactor.go).
package inbound

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/incomingmessages"
	"github.com/kayushkin/llm-bridge-server/internal/messaging/db"
	"github.com/kayushkin/llm-bridge-server/internal/messaging/matrix"
)

// syncTimeout is how long Synapse holds each /sync open. Long enough that an
// idle homeserver costs one request every half minute, short enough that a
// stuck connection is noticed.
const syncTimeout = 30 * time.Second

// Deliverer keeps one message a person sent, for this server's readers.
type Deliverer interface {
	Deliver(ctx context.Context, message incomingmessages.ChatMessageReceived) error
}

// SyncWorker delivers inbound messages from Synapse.
type SyncWorker struct {
	// Context ends the worker between two syncs; nil runs it for good.
	Context   context.Context
	Matrix    *matrix.Client
	Database  *sql.DB
	Deliverer Deliverer

	// rooms caches what does not change between messages: the room's name,
	// platform and whether it is a direct message.
	rooms map[string]roomFacts
	// bridges caches each room's m.bridge state for the message log.
	bridges map[string]matrix.BridgeInfo
	// messageLogStartedAt bounds how far back a gap is filled.
	messageLogStartedAt time.Time
	// joinedAt records when this process accepted each room's invite
	// (invites.go), so the history a new room arrives with is not published.
	joinedAt map[string]time.Time
	// bridgeBotChecks queues rooms for the bridge bot checker (bridgebots.go).
	bridgeBotChecks chan string
	// displayNames remembers each sender's display name for
	// displayNameLifetime (display_names.go).
	displayNames map[string]rememberedDisplayName
}

type roomFacts struct {
	Name            string
	IsDirectMessage bool
}

// Run blocks until Context ends, and answers nil then. A failed sync is
// logged and retried after a pause; a failed delivery stops the token from
// advancing so the batch is re-read. What it cannot go on from (a failed
// start, or a token it could not save) is the error, and the caller runs it
// again: it starts from the token it saved last, so nothing is lost.
func (w *SyncWorker) Run() error {
	w.rooms = map[string]roomFacts{}
	w.bridges = map[string]matrix.BridgeInfo{}
	w.joinedAt = map[string]time.Time{}
	w.bridgeBotChecks = make(chan string, bridgeBotQueueSize)
	go w.checkBridgeBots()
	startedAt, err := db.MessageLogStartedAt(w.Database)
	if err != nil {
		return fmt.Errorf("inbound sync: %w", err)
	}
	w.messageLogStartedAt = startedAt
	since, err := db.SyncNextBatch(w.Database)
	if err != nil {
		return fmt.Errorf("inbound sync: %w", err)
	}
	if since == "" {
		// First run ever: take the token and drop the history it comes with.
		// Everything before this moment was already read in the UI; replaying
		// it as "new" would hand every consumer old messages.
		initial, err := w.Matrix.Sync("", 0)
		if err != nil {
			return fmt.Errorf("inbound sync: initial sync: %w", err)
		}
		if err := db.SaveSyncNextBatch(w.Database, initial.NextBatch); err != nil {
			return fmt.Errorf("inbound sync: %w", err)
		}
		since = initial.NextBatch
		log.Printf("inbound sync: initial sync done, %d rooms with history skipped", len(initial.Rooms))
	}
	if err := w.acceptPendingInvites(); err != nil {
		return fmt.Errorf("inbound sync: pending invites: %w", err)
	}
	joinedRoomIDs, err := w.Matrix.JoinedRoomIDs()
	if err != nil {
		return fmt.Errorf("inbound sync: joined rooms: %w", err)
	}
	for _, roomID := range joinedRoomIDs {
		w.queueBridgeBotCheck(roomID)
	}
	log.Printf("inbound sync: running")
	for {
		if w.Context != nil && w.Context.Err() != nil {
			log.Printf("inbound sync: stopped")
			return nil
		}
		resp, err := w.Matrix.Sync(since, int(syncTimeout/time.Millisecond))
		var gap *matrix.TimelineGapError
		if errors.As(err, &gap) {
			log.Printf("inbound sync: WARNING %v — those messages were not delivered", err)
			err = nil
		}
		if err != nil {
			log.Printf("inbound sync: %v (retrying in 5s)", err)
			time.Sleep(5 * time.Second)
			continue
		}
		if err := w.logBatch(resp); err != nil {
			log.Printf("message log: %v (not advancing past %s)", err, since)
			time.Sleep(5 * time.Second)
			continue
		}
		if err := w.deliverBatch(resp); err != nil {
			// Do not advance: the next sync re-reads from the same token and
			// the consumer's event_id dedupe absorbs the repeat.
			log.Printf("inbound sync: %v (not advancing past %s)", err, since)
			time.Sleep(5 * time.Second)
			continue
		}
		if err := db.SaveSyncNextBatch(w.Database, resp.NextBatch); err != nil {
			return fmt.Errorf("inbound sync: %w", err)
		}
		since = resp.NextBatch
		w.acceptInvites(resp.Invites)
	}
}

func (w *SyncWorker) deliverBatch(resp *matrix.SyncResponse) error {
	self, err := w.Matrix.WhoAmI()
	if err != nil {
		return err
	}
	for roomID, events := range resp.Rooms {
		for _, event := range events {
			// Only messages go on the bus. Reactions and stickers are logged
			// but not published: neither carries text a consumer could match
			// (a sticker's body is only its name), and a sticker must not
			// start a session the way a written message can.
			if event.Type != "m.room.message" {
				continue
			}
			if event.Sender == self || matrix.SelfUserIDs[event.Sender] || matrix.IsBridgeBot(event.Sender) {
				continue
			}
			if w.sentBeforeWeJoined(roomID, event) {
				continue
			}
			inbound, err := w.envelope(roomID, event)
			if err != nil {
				return fmt.Errorf("event %s in %s: %w", event.EventID, roomID, err)
			}
			if err := w.Deliverer.Deliver(context.Background(), inbound); err != nil {
				return fmt.Errorf("deliver %s: %w", event.EventID, err)
			}
			log.Printf("inbound sync: delivered %s from %s (%s) in %s", event.EventID, inbound.SenderUserID, inbound.Platform, roomID)
		}
	}
	return nil
}

func (w *SyncWorker) envelope(roomID string, event matrix.TimelineEvent) (incomingmessages.ChatMessageReceived, error) {
	var content matrix.MessageContent
	if err := json.Unmarshal(event.Content, &content); err != nil {
		return incomingmessages.ChatMessageReceived{}, fmt.Errorf("content: %w", err)
	}
	facts, err := w.factsOf(roomID)
	if err != nil {
		return incomingmessages.ChatMessageReceived{}, err
	}
	displayName, err := w.displayNameOf(event.Sender)
	if err != nil {
		return incomingmessages.ChatMessageReceived{}, err
	}
	return incomingmessages.ChatMessageReceived{
		EventID:           event.EventID,
		RoomID:            roomID,
		RoomName:          facts.Name,
		Platform:          matrix.PlatformOfUserID(event.Sender),
		SenderUserID:      event.Sender,
		SenderDisplayName: displayName,
		MessageType:       content.MsgType,
		Body:              content.Body,
		IsDirectMessage:   facts.IsDirectMessage,
		Timestamp:         time.UnixMilli(event.OriginServerTS).UTC(),
	}, nil
}

func (w *SyncWorker) factsOf(roomID string) (roomFacts, error) {
	if facts, ok := w.rooms[roomID]; ok {
		return facts, nil
	}
	name, err := w.Matrix.RoomName(roomID)
	if err != nil {
		return roomFacts{}, err
	}
	members, err := w.Matrix.JoinedMemberIDs(roomID)
	if err != nil {
		return roomFacts{}, err
	}
	people, err := w.Matrix.OtherPeopleInRoom(members)
	if err != nil {
		return roomFacts{}, err
	}
	facts := roomFacts{Name: name, IsDirectMessage: len(people) == 1}
	w.rooms[roomID] = facts
	return facts, nil
}

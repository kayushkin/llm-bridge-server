package incomingmessages

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"time"
)

// Kind is one kind of message another service hands this server, with the Go
// type its body decodes into.
type Kind struct {
	Name        string
	Description string
	// MessageType is the type the body decodes into. A body with a field the
	// type does not have is refused, so a sender that grows a field is told at
	// once rather than having it dropped.
	MessageType reflect.Type
	// SourceMessageIDField is the JSON name of the body's field that the
	// sender sets to its own id for the message. A second delivery with the
	// same id is a repeat, and is not kept again.
	SourceMessageIDField string
}

// ChatMessageReceivedKind is a message a person sent on a chat platform,
// handed over by multichat.
const ChatMessageReceivedKind = "chat_message_received"

// Kinds lists every kind this server takes.
var Kinds = []Kind{
	{
		Name:                 ChatMessageReceivedKind,
		Description:          "A message a person sent on a bridged chat platform (WhatsApp, Telegram, Signal, Messenger, Discord, Slack, Google Messages), or to one of our bot accounts, handed over by multichat.",
		MessageType:          reflect.TypeOf(ChatMessageReceived{}),
		SourceMessageIDField: "event_id",
	},
}

// FindKind returns the kind with this name.
func FindKind(name string) (Kind, bool) {
	for _, kind := range Kinds {
		if kind.Name == name {
			return kind, true
		}
	}
	return Kind{}, false
}

// KindNames lists the kinds' names, sorted.
func KindNames() []string {
	names := make([]string, 0, len(Kinds))
	for _, kind := range Kinds {
		names = append(names, kind.Name)
	}
	sort.Strings(names)
	return names
}

// DecodeBody decodes a body of this kind into a new value of its type, and
// answers that value and the sender's id for the message. An unknown field,
// a body that is not one JSON object, and an empty id are errors.
func (kind Kind) DecodeBody(body []byte) (any, string, error) {
	target := reflect.New(kind.MessageType)
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target.Interface()); err != nil {
		return nil, "", fmt.Errorf("a %s body: %w", kind.Name, err)
	}
	if decoder.More() {
		return nil, "", fmt.Errorf("a %s body holds more than one JSON value", kind.Name)
	}
	value := target.Elem()
	sourceID := ""
	for index := 0; index < kind.MessageType.NumField(); index++ {
		field := kind.MessageType.Field(index)
		if strings.Split(field.Tag.Get("json"), ",")[0] == kind.SourceMessageIDField {
			sourceID = value.Field(index).String()
		}
	}
	if strings.TrimSpace(sourceID) == "" {
		return nil, "", fmt.Errorf("a %s body has no %s, the sender's id for the message", kind.Name, kind.SourceMessageIDField)
	}
	return value.Interface(), sourceID, nil
}

// ChatMessageReceived is one message a person sent us: on a bridged platform,
// to the operator's own account, or to one of our bot accounts. multichat
// sends it with exactly these JSON names.
//
// A message to the operator's own account comes through Matrix: RoomID is
// set, and SenderUserID is the Matrix id of the bridge puppet that represents
// the sender (for example @whatsapp_15551234567:chat.example.com); it is the id
// multichat's contact and send routes join on, so a reader can reply by handing
// it straight back to multichat's POST /api/messages/send.
//
// A message to one of our bot accounts comes from the platform itself, with no
// Matrix room: ReceivingAccountID names the bot, RoomID and SenderUserID are
// empty, and the Platform* and SenderPlatformUserID fields carry the
// platform's own ids. A reader replies by POST /api/messages/send with
// account_id set to ReceivingAccountID and channel_id to PlatformChannelID.
type ChatMessageReceived struct {
	// EventID is multichat's id for the message. For a message through Matrix
	// it is the Matrix event id, unique across the homeserver; for a message
	// to a bot account it is "<platform>:<PlatformMessageID>".
	EventID string `json:"event_id"`
	RoomID  string `json:"room_id"`
	// RoomName is the Matrix room name, empty for a direct message.
	RoomName string `json:"room_name,omitempty"`
	// Platform is the bridge the sender came in through: whatsapp, telegram,
	// signal, meta, discord, slack or gmessages.
	Platform          string `json:"platform"`
	SenderUserID      string `json:"sender_user_id"`
	SenderDisplayName string `json:"sender_display_name,omitempty"`
	// MessageType is the Matrix msgtype: m.text, m.image, m.file, …
	MessageType string `json:"message_type"`
	// Body is the plain-text body. For media it is the filename or caption
	// the bridge put there.
	Body string `json:"body"`
	// IsDirectMessage is true when the room holds exactly one other person
	// besides us and the bridge bots.
	IsDirectMessage bool `json:"is_direct_message"`
	// Timestamp is the message's origin_server_ts, or the platform's own
	// time for a message to a bot account.
	Timestamp time.Time `json:"timestamp"`

	// ReceivingAccountID is message-store's id (message_account_000001) of
	// the bot account of ours the message was sent to. Empty for a message to
	// the operator's own account, which comes through Matrix.
	ReceivingAccountID string `json:"receiving_account_id,omitempty"`
	// ReceivingAccountName is that bot's display name, for display only.
	ReceivingAccountName string `json:"receiving_account_name,omitempty"`
	// PlatformChannelID is the platform's id of the channel the message was
	// sent in (a Discord DM channel id); set for a message to a bot account.
	PlatformChannelID string `json:"platform_channel_id,omitempty"`
	// PlatformMessageID is the platform's id of the message (a Discord
	// message snowflake); set for a message to a bot account.
	PlatformMessageID string `json:"platform_message_id,omitempty"`
	// SenderPlatformUserID is the sender's id on the platform (a Discord user
	// id); set for a message to a bot account.
	SenderPlatformUserID string `json:"sender_platform_user_id,omitempty"`
	// Attachments are the files sent with the message, for a message to a
	// bot account. A message through Matrix carries its file as MessageType
	// and Body instead.
	Attachments []ChatMessageAttachment `json:"attachments,omitempty"`
}

// ChatMessageAttachment is one file sent with a message.
type ChatMessageAttachment struct {
	URL         string `json:"url"`
	Filename    string `json:"filename"`
	ContentType string `json:"content_type,omitempty"`
	SizeBytes   int    `json:"size_bytes"`
}

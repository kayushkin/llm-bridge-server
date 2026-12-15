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

// Kind is one kind of message a service hands the feed, with the Go type its
// body decodes into.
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

// SessionStoppedWorkingKind is a session that stopped working: its turn
// ended, it asks a person something or for permission, or it ended. The
// session core hands one over each time a session's state changes to one of
// those.
const SessionStoppedWorkingKind = "session_stopped_working"

// SchedulerRunFinishedKind is a scheduler job's run that finished, however it
// ended, handed over by the scheduler.
const SchedulerRunFinishedKind = "scheduler_run_finished"

// Kinds lists every kind this server takes.
var Kinds = []Kind{
	{
		Name:                 ChatMessageReceivedKind,
		Description:          "A message a person sent on a bridged chat platform (WhatsApp, Telegram, Signal, Messenger, Discord, Slack, Google Messages), or to one of our bot accounts, handed over by multichat.",
		MessageType:          reflect.TypeOf(ChatMessageReceived{}),
		SourceMessageIDField: "event_id",
	},
	{
		Name:                 SessionStoppedWorkingKind,
		Description:          "A session stopped working: its turn ended (idle), it asks a person something (awaiting_user) or for permission (awaiting_permission), it was paused, or it ended (completed, error, aborted, disconnected). One message each time its state changes to one of those; a turn that ends with background tasks still running sends none until they finish, and one-shot model calls send none.",
		MessageType:          reflect.TypeOf(SessionStoppedWorking{}),
		SourceMessageIDField: "status_id",
	},
	{
		Name:                 SchedulerRunFinishedKind,
		Description:          "A scheduler job's run finished, however it ended. Its output stays in the scheduler, at GET /scheduler/api/jobs/{job_id}/runs.",
		MessageType:          reflect.TypeOf(SchedulerRunFinished{}),
		SourceMessageIDField: "run_id",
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
		// A number is an id too (a scheduler run's); zero is none.
		if strings.Split(field.Tag.Get("json"), ",")[0] == kind.SourceMessageIDField && !value.Field(index).IsZero() {
			sourceID = fmt.Sprint(value.Field(index).Interface())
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
// it straight back to multichat's POST /messages/send.
//
// A message to one of our bot accounts comes from the platform itself, with no
// Matrix room: ReceivingAccountID names the bot, RoomID and SenderUserID are
// empty, and the Platform* and SenderPlatformUserID fields carry the
// platform's own ids. A reader replies by POST /messages/send with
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
	// RepliesToPlatformMessageID is the platform's id of the message this one
	// was sent as a reply to (Discord's reply, not a forward); set only for a
	// message to a bot account that is such a reply.
	RepliesToPlatformMessageID string `json:"replies_to_platform_message_id,omitempty"`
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

// SessionStoppedWorking is one change of a session's state to a state it
// does not leave by itself: it waits on a person, sits between turns, or has
// ended. The session core sends exactly these JSON names.
type SessionStoppedWorking struct {
	// StatusID is the session's id, the state and when it changed,
	// "br_1:idle:2026-12-07T08:00:00.123Z": one change of state, kept once
	// however often it is handed over.
	StatusID  string `json:"status_id"`
	SessionID string `json:"session_id"`
	// State is the state the session changed to: any state in which no work
	// is in flight (msg.SessionState.IsActive is false): idle,
	// awaiting_user, awaiting_permission, waiting_on_approval, paused,
	// completed, error, aborted or disconnected. A turn that ends with
	// background tasks still running is still working, and sends nothing
	// until they finish.
	State string `json:"state"`
	// Reason is why, from the session core's one list (GET
	// /session-taxonomy): turn_complete, turn_complete_signal_question,
	// mark_done_user, … The idle reaper ending a quiet session reads
	// completed or aborted with idle_reaped, after the turn's own stop.
	Reason       string `json:"reason"`
	ReasonDetail string `json:"reason_detail,omitempty"`
	// ChangedAt is when the session took on the state.
	ChangedAt time.Time `json:"changed_at"`
	// PrincipalID is the principal the session runs as, empty for none.
	PrincipalID string `json:"principal_id,omitempty"`
	// ManagerSessionID is the session that started this one under itself,
	// empty for a session nobody manages.
	ManagerSessionID string `json:"manager_session_id,omitempty"`
	// Purpose and Origin say what the session is for and what started it:
	// chat and frontend-dash, scheduled-task and scheduler, …
	Purpose string `json:"purpose"`
	Origin  string `json:"origin"`
	// RootSessionID and RootOrigin name the session at the top of this one's
	// tree and what started it; for a session nobody manages, the session
	// itself and its own origin.
	RootSessionID string `json:"root_session_id"`
	RootOrigin    string `json:"root_origin"`
	Harness       string `json:"harness"`
	// Title is the session's title, for display only.
	Title string `json:"title,omitempty"`
}

// SchedulerRunFinished is one run of a scheduler job that finished. The
// scheduler sends exactly these JSON names, and keeps the run's output.
type SchedulerRunFinished struct {
	RunID int64 `json:"run_id"`
	JobID int64 `json:"job_id"`
	// JobName is the job's name, for display only.
	JobName string `json:"job_name"`
	// Status is how the run ended: success, error, timeout, interrupted (the
	// server stopped while it ran) or panic.
	Status     string    `json:"status"`
	StartedAt  time.Time `json:"started_at"`
	FinishedAt time.Time `json:"finished_at"`
}

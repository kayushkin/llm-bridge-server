package googlemessagesweb

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"
)

// MatrixAPI is what the bridge needs from Synapse; MatrixClient implements it.
type MatrixAPI interface {
	UserID(localpart string) string
	RegisterPuppet(ctx context.Context, localpart string) error
	SetDisplayName(ctx context.Context, userID, displayName string) error
	CreatePortalRoom(ctx context.Context, name, operatorUserID, conversationID string) (string, error)
	SetRoomName(ctx context.Context, roomID, name string) error
	SetBridgeState(ctx context.Context, roomID, conversationID, name string) error
	InviteAndJoin(ctx context.Context, roomID, userID string) error
	SendMessage(ctx context.Context, roomID, userID string, timestampMilliseconds int64, content MessageContent) (string, error)
	SendNotice(ctx context.Context, roomID, text string) error
	UploadMedia(ctx context.Context, userID, filename, mimeType string, data []byte) (string, error)
}

// Message part kinds the extension sends.
const (
	PartKindText  = "text"
	PartKindImage = "image"
	// PartKindWithheldImage is an image the extension left on the page, since
	// the conversation's images are not saved without the operator's approval.
	PartKindWithheldImage = "withheld-image"
	PartKindUnsupported   = "unsupported"
)

// PagePart is one part of a message as the page shows it.
type PagePart struct {
	Kind string `json:"kind"`
	// Text is the text of a text part.
	Text string `json:"text,omitempty"`
	// MimeType and DataBase64 carry an image part's bytes.
	MimeType   string `json:"mime_type,omitempty"`
	DataBase64 string `json:"data_base64,omitempty"`
	// Description says what an unsupported part was, from the page's own label.
	Description string `json:"description,omitempty"`
}

// PageMessage is one message the extension read from a conversation.
type PageMessage struct {
	MessageID string `json:"message_id"`
	Outgoing  bool   `json:"outgoing"`
	// SenderLabel is the name the page gives the sender ("Kat"); empty when outgoing.
	SenderLabel           string     `json:"sender_label"`
	TimestampMilliseconds int64      `json:"timestamp_ms"`
	Parts                 []PagePart `json:"parts"`
	// PageLabel is the first part's aria-label as the page wrote it, kept for
	// the log when the bridge could not read a sender from it.
	PageLabel string `json:"page_label,omitempty"`
}

// Bridge moves messages between the Messages for web page and Matrix.
type Bridge struct {
	store          *Store
	matrix         MatrixAPI
	operatorUserID string
	// One conversation is handled at a time, so two batches cannot both make
	// its room.
	mutex sync.Mutex
}

// NewBridge makes a bridge.
func NewBridge(store *Store, matrix MatrixAPI, operatorUserID string) *Bridge {
	return &Bridge{store: store, matrix: matrix, operatorUserID: operatorUserID}
}

// PuppetLocalpart derives the localpart for a sender in a conversation. It is
// a hash because Matrix localparts allow only lower-case letters, digits and a
// few marks, and the page's ids and names carry capitals and spaces.
func PuppetLocalpart(conversationID, senderLabel string) string {
	sum := sha256.Sum256([]byte(conversationID + "\x00" + senderLabel))
	return PuppetLocalpartPrefix + hex.EncodeToString(sum[:10])
}

// RenameConversation records a conversation's name from the list and renames
// its room when the name changed.
func (b *Bridge) RenameConversation(ctx context.Context, conversationID, name string) error {
	b.mutex.Lock()
	defer b.mutex.Unlock()
	conversation, changed, err := b.store.UpsertConversation(conversationID, name)
	if err != nil {
		return err
	}
	if changed && conversation.RoomID != "" {
		return b.matrix.SetRoomName(ctx, conversation.RoomID, name)
	}
	return nil
}

// WriteBridgeStates writes every portal room's m.bridge state again, so a
// room made before its content gained a field carries it too. It answers how
// many rooms it wrote.
func (b *Bridge) WriteBridgeStates(ctx context.Context) (int, error) {
	b.mutex.Lock()
	defer b.mutex.Unlock()
	conversations, err := b.store.ListConversations()
	if err != nil {
		return 0, err
	}
	written := 0
	for _, conversation := range conversations {
		if conversation.RoomID == "" {
			continue
		}
		if err := b.matrix.SetBridgeState(ctx, conversation.RoomID, conversation.ConversationID, conversation.Name); err != nil {
			return written, fmt.Errorf("m.bridge of room %s: %w", conversation.RoomID, err)
		}
		written++
	}
	return written, nil
}

// UnknownMessageIDs returns the ids among messageIDs that are not yet in Matrix,
// in the order given.
func (b *Bridge) UnknownMessageIDs(messageIDs []string) ([]string, error) {
	known, err := b.store.KnownMessageIDs(messageIDs)
	if err != nil {
		return nil, err
	}
	unknown := []string{}
	for _, id := range messageIDs {
		if !known[id] {
			unknown = append(unknown, id)
		}
	}
	return unknown, nil
}

// IngestResult says what happened to each message in a batch.
type IngestResult struct {
	Posted       []string `json:"posted"`
	AlreadyKnown []string `json:"already_known"`
}

// IngestMessages posts every message not yet in Matrix to the conversation's
// room, in the order given, making the room and puppets as needed. It stops
// at the first failure and returns it, so the extension sends the rest again.
func (b *Bridge) IngestMessages(ctx context.Context, conversationID, conversationName string, messages []PageMessage) (IngestResult, error) {
	b.mutex.Lock()
	defer b.mutex.Unlock()
	result := IngestResult{Posted: []string{}, AlreadyKnown: []string{}}
	if conversationID == "" {
		return result, fmt.Errorf("conversation_id is required")
	}
	conversation, _, err := b.store.UpsertConversation(conversationID, conversationName)
	if err != nil {
		return result, err
	}
	for _, message := range messages {
		if message.MessageID == "" {
			return result, fmt.Errorf("a message has no message_id")
		}
		known, err := b.store.KnownMessageIDs([]string{message.MessageID})
		if err != nil {
			return result, err
		}
		if known[message.MessageID] {
			result.AlreadyKnown = append(result.AlreadyKnown, message.MessageID)
			continue
		}
		matched, err := b.matchLateSend(ctx, conversation, message)
		if err != nil {
			return result, err
		}
		if matched {
			result.AlreadyKnown = append(result.AlreadyKnown, message.MessageID)
			continue
		}
		if conversation.RoomID == "" {
			roomID, err := b.matrix.CreatePortalRoom(ctx, conversation.Name, b.operatorUserID, conversationID)
			if err != nil {
				return result, fmt.Errorf("create room for conversation %s: %w", conversationID, err)
			}
			if err := b.store.SetConversationRoom(conversationID, roomID); err != nil {
				return result, err
			}
			conversation.RoomID = roomID
			log.Printf("made room %s for conversation %s", roomID, conversationID)
		}
		senderUserID, err := b.senderInRoom(ctx, conversation, message)
		if err != nil {
			return result, err
		}
		eventIDs, withheld, err := b.postParts(ctx, conversation, senderUserID, message)
		if err != nil {
			return result, fmt.Errorf("post message %s: %w", message.MessageID, err)
		}
		if err := b.store.RecordMessage(message.MessageID, conversationID, strings.Join(eventIDs, ","), message.Outgoing, senderUserID, message.TimestampMilliseconds, withheld...); err != nil {
			return result, err
		}
		result.Posted = append(result.Posted, message.MessageID)
	}
	return result, nil
}

// matchLateSend recognizes an outgoing page message as an operator reply the
// extension typed but could not confirm in time. It is the operator's own
// Matrix event already, so it is recorded against that event, not posted
// again, and the room is told it did go out.
func (b *Bridge) matchLateSend(ctx context.Context, conversation Conversation, message PageMessage) (bool, error) {
	if !message.Outgoing || len(message.Parts) != 1 || message.Parts[0].Kind != PartKindText {
		return false, nil
	}
	item, found, err := b.store.UnmatchedOutboxItemWithBody(conversation.ConversationID, message.Parts[0].Text)
	if err != nil || !found {
		return false, err
	}
	if err := b.store.MatchOutboxToPageMessage(item.OutboxID, message.MessageID); err != nil {
		return false, err
	}
	if err := b.store.RecordMessage(message.MessageID, conversation.ConversationID, item.MatrixEventID, true, b.operatorUserID, message.TimestampMilliseconds); err != nil {
		return false, err
	}
	log.Printf("outbox %d: matched late to page message %s", item.OutboxID, message.MessageID)
	if item.State == OutboxStateUnconfirmed {
		return true, b.matrix.SendNotice(ctx, conversation.RoomID, "Update: that message did go out after all.")
	}
	return true, nil
}

// UnknownSenderLabel stands in for a sender the page did not name.
const UnknownSenderLabel = "Unknown sender (the page named no one)"

// unnamedSenderLabel is the sender label for an incoming message whose page
// label names no one ("Received on October 24, 2026 at 9:07 PM."). In a
// one-to-one conversation only the other person can have sent it, and the page
// names that person by the conversation's name: on 2026-11-01, in all 42
// one-to-one conversations where the page did name a sender, the label equalled
// the conversation's name. So the message joins that person's puppet. In a
// group, or when the id is not a token this bridge can read, nobody can tell,
// and the message posts as UnknownSenderLabel.
func unnamedSenderLabel(conversation Conversation, message PageMessage) string {
	token, err := ParseConversationToken(conversation.ConversationID)
	if err != nil {
		log.Printf("message %s in %s: the page named no sender (label %q), and the conversation id cannot say whether it is one-to-one: %v", message.MessageID, conversation.ConversationID, message.PageLabel, err)
		return UnknownSenderLabel
	}
	if token.OneToOne && conversation.Name != "" {
		log.Printf("message %s in %s: the page named no sender (label %q); posting it as the one other person, %q", message.MessageID, conversation.ConversationID, message.PageLabel, conversation.Name)
		return conversation.Name
	}
	log.Printf("message %s in %s: the page named no sender; its label was %q", message.MessageID, conversation.ConversationID, message.PageLabel)
	return UnknownSenderLabel
}

// senderInRoom returns the puppet that speaks for a message, registered, named
// and in the room.
func (b *Bridge) senderInRoom(ctx context.Context, conversation Conversation, message PageMessage) (string, error) {
	var localpart, displayName, senderLabel string
	if message.Outgoing {
		localpart, displayName, senderLabel = SelfPuppetLocalpart, "Me (Google Messages)", ""
	} else {
		senderLabel = message.SenderLabel
		if senderLabel == "" {
			senderLabel = unnamedSenderLabel(conversation, message)
		}
		localpart, displayName = PuppetLocalpart(conversation.ConversationID, senderLabel), senderLabel
	}
	userID := b.matrix.UserID(localpart)
	puppet := Puppet{UserID: userID, ConversationID: conversation.ConversationID, SenderLabel: senderLabel}
	if !message.Outgoing {
		stored, found, err := b.store.PuppetFor(conversation.ConversationID, senderLabel)
		if err != nil {
			return "", err
		}
		if found {
			puppet = stored
		}
	}
	if !puppet.Registered {
		if err := b.matrix.RegisterPuppet(ctx, localpart); err != nil {
			return "", fmt.Errorf("register %s: %w", userID, err)
		}
		puppet.Registered = true
	}
	if puppet.DisplayName != displayName {
		if err := b.matrix.SetDisplayName(ctx, userID, displayName); err != nil {
			return "", fmt.Errorf("name %s: %w", userID, err)
		}
		puppet.DisplayName = displayName
	}
	if !message.Outgoing {
		if err := b.store.SavePuppet(puppet); err != nil {
			return "", err
		}
	}
	member, err := b.store.IsRoomMember(conversation.RoomID, userID)
	if err != nil {
		return "", err
	}
	if !member {
		if err := b.matrix.InviteAndJoin(ctx, conversation.RoomID, userID); err != nil {
			return "", fmt.Errorf("join %s to %s: %w", userID, conversation.RoomID, err)
		}
		if err := b.store.AddRoomMember(conversation.RoomID, userID); err != nil {
			return "", err
		}
	}
	return userID, nil
}

// postParts sends each part of a message as its own event. It returns their
// ids, and the images it withheld: when the conversation's images are not
// saved, an image part becomes a notice, whether or not the extension sent its
// bytes, so an extension that has not heard of the choice saves nothing either.
func (b *Bridge) postParts(ctx context.Context, conversation Conversation, senderUserID string, message PageMessage) ([]string, []WithheldImage, error) {
	if len(message.Parts) == 0 {
		return nil, nil, fmt.Errorf("message has no parts")
	}
	savesImages, err := b.savesImages(conversation)
	if err != nil {
		return nil, nil, err
	}
	var eventIDs []string
	var withheld []WithheldImage
	for index, part := range message.Parts {
		withhold := part.Kind == PartKindWithheldImage || part.Kind == PartKindImage && !savesImages
		var content MessageContent
		if withhold {
			content = noticeContent(WithheldImageNotice)
		} else if content, err = b.partContent(ctx, senderUserID, message, index, part); err != nil {
			return nil, nil, err
		}
		eventID, err := b.matrix.SendMessage(ctx, conversation.RoomID, senderUserID, message.TimestampMilliseconds, content)
		if err != nil {
			return nil, nil, err
		}
		eventIDs = append(eventIDs, eventID)
		if withhold {
			withheld = append(withheld, WithheldImage{PartIndex: index, RoomID: conversation.RoomID, PlaceholderEventID: eventID})
		}
	}
	return eventIDs, withheld, nil
}

// partContent is the Matrix content of one part. An image is uploaded to the
// media store to make it.
func (b *Bridge) partContent(ctx context.Context, senderUserID string, message PageMessage, index int, part PagePart) (MessageContent, error) {
	switch part.Kind {
	case PartKindText:
		return textContent(part.Text), nil
	case PartKindImage:
		data, err := base64.StdEncoding.DecodeString(part.DataBase64)
		if err != nil {
			return MessageContent{}, fmt.Errorf("part %d: image is not base64: %w", index, err)
		}
		if part.MimeType == "" {
			return MessageContent{}, fmt.Errorf("part %d: image has no mime_type", index)
		}
		if !strings.HasPrefix(part.MimeType, "image/") {
			// The page's image address answered with something else, such as
			// an HTML sign-in page (three such parts on 2026-10-22). Uploading
			// it would post an image nobody can see; say what came instead.
			log.Printf("message %s part %d: the image fetch returned %s (%d bytes), not an image", message.MessageID, index, part.MimeType, len(data))
			return noticeContent(fmt.Sprintf("An image was here, but the bridge got %s instead of the picture.", part.MimeType)), nil
		}
		return b.uploadImage(ctx, senderUserID, message.MessageID, index, part.MimeType, data)
	case PartKindUnsupported:
		return noticeContent("This bridge cannot carry this part of the message yet: " + part.Description), nil
	}
	return MessageContent{}, fmt.Errorf("part %d: unknown kind %q", index, part.Kind)
}

// uploadImage saves an image to the media store and returns the content of
// the message that shows it.
func (b *Bridge) uploadImage(ctx context.Context, senderUserID, messageID string, partIndex int, mimeType string, data []byte) (MessageContent, error) {
	filename := messageID + "-" + fmt.Sprint(partIndex) + extensionForMimeType(mimeType)
	uri, err := b.matrix.UploadMedia(ctx, senderUserID, filename, mimeType, data)
	if err != nil {
		return MessageContent{}, fmt.Errorf("part %d: upload image: %w", partIndex, err)
	}
	return MessageContent{MessageType: "m.image", Body: filename, URL: uri, Info: &MediaInfo{MimeType: mimeType, Size: len(data)}}, nil
}

func extensionForMimeType(mimeType string) string {
	switch mimeType {
	case "image/jpeg":
		return ".jpg"
	case "image/png":
		return ".png"
	case "image/gif":
		return ".gif"
	case "image/webp":
		return ".webp"
	case "image/heic":
		return ".heic"
	}
	return ""
}

// QueueOperatorMessage takes a message the operator sent in a portal room and
// queues it for the extension. A room that is not a portal, or a message that
// is not text, gets a notice saying why nothing was sent.
func (b *Bridge) QueueOperatorMessage(ctx context.Context, roomID, eventID, msgtype, body string) error {
	conversation, found, err := b.store.ConversationByRoom(roomID)
	if err != nil {
		return err
	}
	if !found {
		return nil
	}
	if msgtype != "m.text" {
		return b.matrix.SendNotice(ctx, roomID, fmt.Sprintf("Not sent: this bridge can only send text so far, and this message was %s.", msgtype))
	}
	return b.store.EnqueueOutbox(roomID, conversation.ConversationID, eventID, body)
}

// Extension outcomes for an outbox item.
const (
	SendOutcomeSent        = "sent"
	SendOutcomeFailed      = "failed"
	SendOutcomeUnconfirmed = "unconfirmed"
)

// FinishSend records how the extension's attempt to send an item ended. A sent
// item's page message is recorded as the operator's own Matrix event, so the
// extension's next read of the conversation does not post it a second time. A
// failed or unconfirmed one gets a notice in the room.
func (b *Bridge) FinishSend(ctx context.Context, outboxID int64, outcome, messageID, errorText string) error {
	b.mutex.Lock()
	defer b.mutex.Unlock()
	item, found, err := b.store.OutboxItemByID(outboxID)
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("no outbox item %d", outboxID)
	}
	switch outcome {
	case SendOutcomeSent:
		if messageID == "" {
			return fmt.Errorf("a sent item needs the page's message_id")
		}
		if err := b.store.FinishOutbox(outboxID, OutboxStateSent, "", messageID); err != nil {
			return err
		}
		known, err := b.store.KnownMessageIDs([]string{messageID})
		if err != nil {
			return err
		}
		if known[messageID] {
			return nil
		}
		return b.store.RecordMessage(messageID, item.ConversationID, item.MatrixEventID, true, b.operatorUserID, time.Now().UnixMilli())
	case SendOutcomeFailed:
		if err := b.store.FinishOutbox(outboxID, OutboxStateFailed, errorText, ""); err != nil {
			return err
		}
		return b.matrix.SendNotice(ctx, item.RoomID, "Not sent: "+errorText)
	case SendOutcomeUnconfirmed:
		if err := b.store.FinishOutbox(outboxID, OutboxStateUnconfirmed, errorText, ""); err != nil {
			return err
		}
		return b.matrix.SendNotice(ctx, item.RoomID, "Maybe not sent: the bridge pressed Send but did not see the message appear ("+errorText+"). Check the phone before sending it again.")
	}
	return fmt.Errorf("unknown outcome %q", outcome)
}

// StaleClaimAge is how long a claimed item may wait for the extension's answer.
const StaleClaimAge = 10 * time.Minute

// ReportStaleClaims marks claimed items the extension never answered as
// unconfirmed and says so in their rooms. They are never handed out again:
// the text may have gone out, and sending it twice is worse than once.
func (b *Bridge) ReportStaleClaims(ctx context.Context) error {
	items, err := b.store.ClaimedOutboxOlderThan(time.Now().Add(-StaleClaimAge).UnixMilli())
	if err != nil {
		return err
	}
	for _, item := range items {
		if err := b.FinishSend(ctx, item.OutboxID, SendOutcomeUnconfirmed, "", "the extension took it and never answered"); err != nil {
			return err
		}
	}
	return nil
}

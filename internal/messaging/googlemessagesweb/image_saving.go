package googlemessagesweb

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
)

// WithheldImageNotice stands in the room for an image that was not saved.
const WithheldImageNotice = "An image was sent here. It is not saved."

// Refusals of the image-saving calls, which the routes answer as 404 and 409.
var (
	ErrNotAGoogleMessagesRoom = errors.New("not a Google Messages room")
	ErrNoSuchWithheldImage    = errors.New("no such withheld image")
	ErrImageNotApproved       = errors.New("the image is not approved for saving")
)

// savesImages says whether a conversation's images are saved as they arrive.
func (b *Bridge) savesImages(conversation Conversation) (bool, error) {
	switch conversation.ImageSaving {
	case ImageSavingSave:
		return true, nil
	case ImageSavingAsk:
		return false, nil
	case ImageSavingDefault:
		return b.store.SaveImagesByDefault()
	}
	return false, fmt.Errorf("conversation %s: unknown image saving choice %q", conversation.ConversationID, conversation.ImageSaving)
}

func (b *Bridge) conversationOfRoom(roomID string) (Conversation, error) {
	conversation, found, err := b.store.ConversationByRoom(roomID)
	if err == nil && !found {
		err = fmt.Errorf("%s: %w", roomID, ErrNotAGoogleMessagesRoom)
	}
	return conversation, err
}

// ImageSavingOfRoom reads a room's choice and its withheld images.
func (b *Bridge) ImageSavingOfRoom(roomID string) (RoomImageSaving, error) {
	conversation, err := b.conversationOfRoom(roomID)
	if err != nil {
		return RoomImageSaving{}, err
	}
	saving := RoomImageSaving{RoomID: roomID, Choice: conversation.ImageSaving}
	if saving.SaveImagesByDefault, err = b.store.SaveImagesByDefault(); err != nil {
		return RoomImageSaving{}, err
	}
	if saving.SavesImages, err = b.savesImages(conversation); err != nil {
		return RoomImageSaving{}, err
	}
	saving.WithheldImages, err = b.store.WithheldImagesInRoom(roomID)
	return saving, err
}

// ChooseImageSaving records the operator's choice for a room. It holds for
// images that arrive from now on: one already withheld still waits for its own
// approval.
func (b *Bridge) ChooseImageSaving(roomID string, choice ImageSavingChoice) error {
	b.mutex.Lock()
	defer b.mutex.Unlock()
	conversation, err := b.conversationOfRoom(roomID)
	if err != nil {
		return err
	}
	return b.store.SetConversationImageSaving(conversation.ConversationID, choice)
}

// ChooseSaveImagesByDefault records what the rooms left on the default do.
func (b *Bridge) ChooseSaveImagesByDefault(save bool) error {
	b.mutex.Lock()
	defer b.mutex.Unlock()
	return b.store.SetSaveImagesByDefault(save)
}

// ApproveWithheldImage lets the extension read one withheld image from the
// page, to be saved. Approving one already approved or saved changes nothing.
func (b *Bridge) ApproveWithheldImage(withheldImageID int64) (WithheldImage, error) {
	b.mutex.Lock()
	defer b.mutex.Unlock()
	image, err := b.withheldImage(withheldImageID)
	if err != nil || image.State == WithheldImageStateApproved || image.State == WithheldImageStateSaved {
		return image, err
	}
	if err := b.store.MoveWithheldImage(withheldImageID, image.State, WithheldImageStateApproved, ""); err != nil {
		return image, err
	}
	return b.withheldImage(withheldImageID)
}

func (b *Bridge) withheldImage(withheldImageID int64) (WithheldImage, error) {
	image, found, err := b.store.WithheldImageByID(withheldImageID)
	if err == nil && !found {
		err = fmt.Errorf("%d: %w", withheldImageID, ErrNoSuchWithheldImage)
	}
	return image, err
}

// SaveApprovedImage saves an approved image the extension read from the page,
// and puts it in the room in place of its notice, by an edit. An image nobody
// approved is refused before its bytes go anywhere.
func (b *Bridge) SaveApprovedImage(ctx context.Context, withheldImageID int64, mimeType string, data []byte) error {
	b.mutex.Lock()
	defer b.mutex.Unlock()
	image, err := b.approvedImage(withheldImageID)
	if err != nil {
		return err
	}
	if !strings.HasPrefix(mimeType, "image/") {
		return b.store.MoveWithheldImage(withheldImageID, WithheldImageStateApproved, WithheldImageStateFailed, fmt.Sprintf("the page answered %q, not an image", mimeType))
	}
	// A failure from here on is not tried again by itself, since each try
	// could leave another copy in the media store.
	if err := b.replacePlaceholder(ctx, image, mimeType, data); err != nil {
		return errors.Join(err, b.store.MoveWithheldImage(withheldImageID, WithheldImageStateApproved, WithheldImageStateFailed, err.Error()))
	}
	log.Printf("withheld image %d: saved, as the operator approved", withheldImageID)
	return b.store.MoveWithheldImage(withheldImageID, WithheldImageStateApproved, WithheldImageStateSaved, "")
}

func (b *Bridge) approvedImage(withheldImageID int64) (WithheldImage, error) {
	image, err := b.withheldImage(withheldImageID)
	if err == nil && image.State != WithheldImageStateApproved {
		err = fmt.Errorf("%d is %s: %w", withheldImageID, image.State, ErrImageNotApproved)
	}
	return image, err
}

func (b *Bridge) replacePlaceholder(ctx context.Context, image WithheldImage, mimeType string, data []byte) error {
	content, err := b.uploadImage(ctx, image.SenderUserID, image.MessageID, image.PartIndex, mimeType, data)
	if err != nil {
		return err
	}
	// Dated now, as an edit is: the notice keeps the message's own time.
	_, err = b.matrix.SendMessage(ctx, image.RoomID, image.SenderUserID, 0, editOf(image.PlaceholderEventID, content))
	return err
}

// FailApprovedImage records that the extension could not read an approved
// image, and why. The operator may approve it again.
func (b *Bridge) FailApprovedImage(withheldImageID int64, reason string) error {
	b.mutex.Lock()
	defer b.mutex.Unlock()
	if _, err := b.approvedImage(withheldImageID); err != nil {
		return err
	}
	log.Printf("withheld image %d: could not be read: %s", withheldImageID, reason)
	return b.store.MoveWithheldImage(withheldImageID, WithheldImageStateApproved, WithheldImageStateFailed, reason)
}

// WhatIsUnknown answers the extension about the messages a conversation shows.
type WhatIsUnknown struct {
	Unknown []string `json:"unknown"`
	// ConversationHasMessages is true when some message of the conversation is
	// in Matrix. With every shown message unknown, that means messages between
	// were missed, and the extension loads older ones until it meets one.
	ConversationHasMessages bool `json:"conversation_has_messages"`
	// SaveImages is false when an image must stay on the page.
	SaveImages bool `json:"save_images"`
}

// WhatIsUnknownIn says which of messageIDs are not in Matrix yet, and what to
// do with the conversation's images.
func (b *Bridge) WhatIsUnknownIn(conversationID string, messageIDs []string) (WhatIsUnknown, error) {
	unknown, err := b.UnknownMessageIDs(messageIDs)
	if err != nil {
		return WhatIsUnknown{}, err
	}
	answer := WhatIsUnknown{Unknown: unknown}
	conversation, found, err := b.store.Conversation(conversationID)
	if err != nil {
		return WhatIsUnknown{}, err
	}
	if !found {
		conversation = Conversation{ConversationID: conversationID, ImageSaving: ImageSavingDefault}
	}
	if answer.SaveImages, err = b.savesImages(conversation); err != nil {
		return WhatIsUnknown{}, err
	}
	answer.ConversationHasMessages, err = b.store.ConversationHasMessages(conversationID)
	return answer, err
}

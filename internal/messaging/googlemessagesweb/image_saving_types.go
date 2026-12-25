package googlemessagesweb

// ImageSavingChoice is what the operator chose for one conversation's images.
type ImageSavingChoice string

// The choices. A conversation nobody chose for is on ImageSavingDefault.
const (
	ImageSavingDefault ImageSavingChoice = "default"
	ImageSavingSave    ImageSavingChoice = "save"
	ImageSavingAsk     ImageSavingChoice = "ask"
)

// ImageSavingChoices is every choice.
var ImageSavingChoices = []ImageSavingChoice{ImageSavingDefault, ImageSavingSave, ImageSavingAsk}

// States of a withheld image.
const (
	WithheldImageStateWithheld = "withheld"
	WithheldImageStateApproved = "approved"
	WithheldImageStateSaved    = "saved"
	WithheldImageStateFailed   = "failed"
)

// WithheldImage is one image that was not saved when its message was posted.
// The room holds a notice in its place, PlaceholderEventID.
type WithheldImage struct {
	WithheldImageID       int64  `json:"withheld_image_id"`
	ConversationID        string `json:"conversation_id"`
	MessageID             string `json:"message_id"`
	PartIndex             int    `json:"part_index"`
	RoomID                string `json:"room_id"`
	PlaceholderEventID    string `json:"placeholder_event_id"`
	SenderUserID          string `json:"sender_user_id"`
	TimestampMilliseconds int64  `json:"timestamp_ms"`
	State                 string `json:"state"`
	// Error says why the last approved read failed; empty otherwise.
	Error string `json:"error"`
}

// RoomImageSaving is what happens to the images of one room, and the ones
// withheld from it.
type RoomImageSaving struct {
	RoomID string `json:"room_id"`
	// Choice is what the operator chose for this room; SavesImages is what
	// that comes to with the default as it stands.
	Choice              ImageSavingChoice `json:"choice"`
	SavesImages         bool              `json:"saves_images"`
	SaveImagesByDefault bool              `json:"save_images_by_default"`
	// WithheldImages are the ones not saved yet, oldest first.
	WithheldImages []WithheldImage `json:"withheld_images"`
}

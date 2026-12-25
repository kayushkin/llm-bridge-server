package googlemessagesweb

import (
	"database/sql"
	"errors"
	"fmt"
)

// SaveImagesByDefault reads what a conversation on ImageSavingDefault does.
func (s *Store) SaveImagesByDefault() (bool, error) {
	var save bool
	err := s.database.QueryRow(`SELECT save_images_by_default FROM image_saving_settings WHERE id = 1`).Scan(&save)
	return save, err
}

// SetSaveImagesByDefault records what a conversation on ImageSavingDefault does.
func (s *Store) SetSaveImagesByDefault(save bool) error {
	return changeOneRow(s.database.Exec(`UPDATE image_saving_settings SET save_images_by_default = $1, updated_at = $2 WHERE id = 1`, save, now()))
}

// SetConversationImageSaving records the operator's choice for a conversation.
func (s *Store) SetConversationImageSaving(conversationID string, choice ImageSavingChoice) error {
	return changeOneRow(s.database.Exec(`UPDATE conversations SET image_saving = $1, updated_at = $2 WHERE conversation_id = $3`, string(choice), now(), conversationID))
}

func changeOneRow(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if changed != 1 {
		return fmt.Errorf("changed %d rows, not one", changed)
	}
	return nil
}

// ConversationHasMessages says whether any message of a conversation is in
// Matrix.
func (s *Store) ConversationHasMessages(conversationID string) (bool, error) {
	var has bool
	err := s.database.QueryRow(`SELECT EXISTS (SELECT 1 FROM messages WHERE conversation_id = $1)`, conversationID).Scan(&has)
	return has, err
}

const withheldImageColumns = `withheld_image_id, conversation_id, message_id, part_index, room_id, placeholder_event_id, sender_user_id, timestamp_ms, state, error`

func scanWithheldImage(row interface{ Scan(...any) error }) (WithheldImage, error) {
	var image WithheldImage
	err := row.Scan(&image.WithheldImageID, &image.ConversationID, &image.MessageID, &image.PartIndex, &image.RoomID,
		&image.PlaceholderEventID, &image.SenderUserID, &image.TimestampMilliseconds, &image.State, &image.Error)
	return image, err
}

func (s *Store) withheldImages(where string, arguments ...any) ([]WithheldImage, error) {
	rows, err := s.database.Query(`SELECT `+withheldImageColumns+` FROM withheld_images WHERE `+where, arguments...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	images := []WithheldImage{}
	for rows.Next() {
		image, err := scanWithheldImage(rows)
		if err != nil {
			return nil, err
		}
		images = append(images, image)
	}
	return images, rows.Err()
}

// WithheldImagesInRoom lists a room's withheld images that are not saved yet,
// oldest first.
func (s *Store) WithheldImagesInRoom(roomID string) ([]WithheldImage, error) {
	return s.withheldImages(`room_id = $1 AND state != $2 ORDER BY timestamp_ms, withheld_image_id`, roomID, WithheldImageStateSaved)
}

// ApprovedImages lists the images the extension is to read from the page,
// oldest approval first.
func (s *Store) ApprovedImages() ([]WithheldImage, error) {
	return s.withheldImages(`state = $1 ORDER BY withheld_image_id`, WithheldImageStateApproved)
}

// WithheldImageByID reads one withheld image.
func (s *Store) WithheldImageByID(withheldImageID int64) (WithheldImage, bool, error) {
	image, err := scanWithheldImage(s.database.QueryRow(`SELECT `+withheldImageColumns+` FROM withheld_images WHERE withheld_image_id = $1`, withheldImageID))
	if errors.Is(err, sql.ErrNoRows) {
		return WithheldImage{}, false, nil
	}
	return image, err == nil, err
}

// MoveWithheldImage changes an image's state, if it is still in the state from.
func (s *Store) MoveWithheldImage(withheldImageID int64, from, to, errorText string) error {
	if err := changeOneRow(s.database.Exec(`UPDATE withheld_images SET state = $1, error = $2, updated_at = $3 WHERE withheld_image_id = $4 AND state = $5`,
		to, errorText, now(), withheldImageID, from)); err != nil {
		return fmt.Errorf("withheld image %d from %s to %s: %w", withheldImageID, from, to, err)
	}
	return nil
}

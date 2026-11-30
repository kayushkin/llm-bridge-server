package db

import (
	"database/sql"
	"errors"
	"fmt"
)

// Tags are multichat's own labels. contact_tags puts one on a person's
// identity; conversation_tags puts one on a Matrix room. Deleting a tag
// clears both in one transaction (DeleteTagAndAssignments).

// Tag is one row of tags.
type Tag struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Color string `json:"color"`
}

var (
	ErrUnknownTag    = errors.New("no tag has that id")
	ErrInvalidRoomID = errors.New("room_id must be a Matrix room id (\"!…:server\", or \"!…\" from room version 12 on)")
)

// AssignConversationTag puts a tag on a room. Assigning it twice is not an
// error. A tag id that does not exist is ErrUnknownTag.
func AssignConversationTag(database *sql.DB, roomID string, tagID int64) error {
	if !IsMatrixRoomID(roomID) {
		return ErrInvalidRoomID
	}
	var exists int
	if err := database.QueryRow(`SELECT COUNT(*) FROM tags WHERE id = $1`, tagID).Scan(&exists); err != nil {
		return err
	}
	if exists == 0 {
		return fmt.Errorf("%w: %d", ErrUnknownTag, tagID)
	}
	_, err := database.Exec(`INSERT INTO conversation_tags (room_id, tag_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`, roomID, tagID)
	return err
}

// RemoveConversationTag takes a tag off a room. Removing one the room does not
// have is not an error.
func RemoveConversationTag(database *sql.DB, roomID string, tagID int64) error {
	_, err := database.Exec(`DELETE FROM conversation_tags WHERE room_id = $1 AND tag_id = $2`, roomID, tagID)
	return err
}

// ConversationTagMap returns every room's tags, keyed by room id, each list
// sorted by name. A room with no tags is absent.
func ConversationTagMap(database *sql.DB) (map[string][]Tag, error) {
	rows, err := database.Query(`SELECT ct.room_id, t.id, t.name, t.color FROM conversation_tags ct JOIN tags t ON ct.tag_id = t.id ORDER BY ct.room_id, t.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := map[string][]Tag{}
	for rows.Next() {
		var roomID string
		var tag Tag
		if err := rows.Scan(&roomID, &tag.ID, &tag.Name, &tag.Color); err != nil {
			return nil, err
		}
		result[roomID] = append(result[roomID], tag)
	}
	return result, rows.Err()
}

// DeleteTagAndAssignments deletes a tag and takes it off every contact and
// every room, in one transaction.
func DeleteTagAndAssignments(database *sql.DB, tagID int64) error {
	transaction, err := database.Begin()
	if err != nil {
		return err
	}
	defer transaction.Rollback()
	for _, statement := range []string{
		`DELETE FROM contact_tags WHERE tag_id = $1`,
		`DELETE FROM conversation_tags WHERE tag_id = $1`,
		`DELETE FROM tags WHERE id = $1`,
	} {
		if _, err := transaction.Exec(statement, tagID); err != nil {
			return err
		}
	}
	return transaction.Commit()
}

// ErrTagExists is a tag name already taken.
var ErrTagExists = errors.New("a tag with this name already exists")

// CreateTag makes a tag and answers its id.
func CreateTag(database *sql.DB, name, color string) (int64, error) {
	var id int64
	err := database.QueryRow(`INSERT INTO tags (name, color) VALUES ($1, $2) RETURNING id`, name, color).Scan(&id)
	if isUniqueViolation(err) {
		return 0, ErrTagExists
	}
	if err != nil {
		return 0, fmt.Errorf("create tag %q: %w", name, err)
	}
	return id, nil
}

package db

import (
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Auto-reactions: our own account reacts with an emoji to every message one
// person sends, in one room or in every room we share with them. The reaction
// goes out as our Matrix account, which the bridge relays as the operator's
// own account on the platform. internal/inbound/auto_reactor.go applies them.

// AutoReaction is one rule. SenderDisplayName and RoomName are for display
// only: the API fills them from Matrix when it answers, and they are never
// stored or matched on. Times are Unix seconds; 0 means never.
type AutoReaction struct {
	ID                int64  `json:"id"`
	SenderUserID      string `json:"sender_user_id"`
	SenderDisplayName string `json:"sender_display_name"`
	RoomID            string `json:"room_id"`
	RoomName          string `json:"room_name"`
	ReactionKey       string `json:"reaction_key"`
	Enabled           bool   `json:"enabled"`
	ReactionCount     int64  `json:"reaction_count"`
	LastReactedAt     int64  `json:"last_reacted_at"`
	LastError         string `json:"last_error"`
	LastErrorAt       int64  `json:"last_error_at"`
	CreatedAt         int64  `json:"created_at"`
	UpdatedAt         int64  `json:"updated_at"`
}

// AutoReactionChange is a PATCH: a nil field is left alone.
type AutoReactionChange struct {
	ReactionKey *string `json:"reaction_key"`
	Enabled     *bool   `json:"enabled"`
}

// ErrAutoReactionExists is a second rule for the same person, room and emoji.
var ErrAutoReactionExists = errors.New("that person already gets that reaction in that room")

const autoReactionColumns = `id, sender_user_id, room_id, reaction_key, enabled, reaction_count, last_reacted_at, last_error, last_error_at, created_at, updated_at`

func scanAutoReaction(row interface{ Scan(...any) error }) (AutoReaction, error) {
	var a AutoReaction
	err := row.Scan(&a.ID, &a.SenderUserID, &a.RoomID, &a.ReactionKey, &a.Enabled, &a.ReactionCount,
		&a.LastReactedAt, &a.LastError, &a.LastErrorAt, &a.CreatedAt, &a.UpdatedAt)
	return a, err
}

func queryAutoReactions(database *sql.DB, where string, args ...any) ([]AutoReaction, error) {
	rows, err := database.Query(`SELECT `+autoReactionColumns+` FROM auto_reactions `+where+` ORDER BY id`, args...)
	if err != nil {
		return nil, fmt.Errorf("list auto-reactions: %w", err)
	}
	defer rows.Close()
	out := []AutoReaction{}
	for rows.Next() {
		a, err := scanAutoReaction(rows)
		if err != nil {
			return nil, fmt.Errorf("scan auto-reaction: %w", err)
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// ListAutoReactions lists every rule, on or off.
func ListAutoReactions(database *sql.DB) ([]AutoReaction, error) {
	return queryAutoReactions(database, "")
}

// EnabledAutoReactionsFor lists the rules that fire on a message from this
// sender in this room: the room's own rules and the every-room ones.
func EnabledAutoReactionsFor(database *sql.DB, senderUserID, roomID string) ([]AutoReaction, error) {
	return queryAutoReactions(database, `WHERE enabled AND sender_user_id = $1 AND (room_id = '' OR room_id = $2)`, senderUserID, roomID)
}

func GetAutoReaction(database *sql.DB, id int64) (AutoReaction, error) {
	a, err := scanAutoReaction(database.QueryRow(`SELECT `+autoReactionColumns+` FROM auto_reactions WHERE id = $1`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return a, ErrNotFound
	}
	if err != nil {
		return a, fmt.Errorf("read auto-reaction %d: %w", id, err)
	}
	return a, nil
}

func CreateAutoReaction(database *sql.DB, senderUserID, roomID, reactionKey string, enabled bool) (AutoReaction, error) {
	at := time.Now().Unix()
	var id int64
	err := database.QueryRow(`INSERT INTO auto_reactions (sender_user_id, room_id, reaction_key, enabled, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6) RETURNING id`, senderUserID, roomID, reactionKey, enabled, at, at).Scan(&id)
	if err != nil {
		if isUniqueViolation(err) {
			return AutoReaction{}, ErrAutoReactionExists
		}
		return AutoReaction{}, fmt.Errorf("create auto-reaction: %w", err)
	}
	return GetAutoReaction(database, id)
}

// UpdateAutoReaction applies a change. A new emoji clears the last error,
// which belonged to the old one.
func UpdateAutoReaction(database *sql.DB, id int64, change AutoReactionChange) (AutoReaction, error) {
	current, err := GetAutoReaction(database, id)
	if err != nil {
		return current, err
	}
	next := current
	if change.ReactionKey != nil && *change.ReactionKey != current.ReactionKey {
		next.ReactionKey, next.LastError, next.LastErrorAt = *change.ReactionKey, "", 0
	}
	if change.Enabled != nil {
		next.Enabled = *change.Enabled
	}
	_, err = database.Exec(`UPDATE auto_reactions SET reaction_key = $1, enabled = $2, last_error = $3, last_error_at = $4, updated_at = $5 WHERE id = $6`,
		next.ReactionKey, next.Enabled, next.LastError, next.LastErrorAt, time.Now().Unix(), id)
	if err != nil {
		if isUniqueViolation(err) {
			return current, ErrAutoReactionExists
		}
		return current, fmt.Errorf("update auto-reaction %d: %w", id, err)
	}
	return GetAutoReaction(database, id)
}

func DeleteAutoReaction(database *sql.DB, id int64) error {
	if _, err := database.Exec(`DELETE FROM auto_reaction_claims WHERE rule_id = $1`, id); err != nil {
		return fmt.Errorf("delete auto-reaction %d claims: %w", id, err)
	}
	result, err := database.Exec(`DELETE FROM auto_reactions WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("delete auto-reaction %d: %w", id, err)
	}
	if n, _ := result.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ErrAlreadyReacted is a redelivered message this rule already acted on.
var ErrAlreadyReacted = errors.New("rule already reacted to this message")

// ClaimAutoReaction records that a rule is about to react to a message, so a
// redelivery of the same message does not react twice.
func ClaimAutoReaction(database *sql.DB, ruleID int64, eventID string) error {
	result, err := database.Exec(`INSERT INTO auto_reaction_claims (rule_id, event_id, claimed_at) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`,
		ruleID, eventID, time.Now().Unix())
	if err != nil {
		return fmt.Errorf("claim auto-reaction %d on %s: %w", ruleID, eventID, err)
	}
	if n, _ := result.RowsAffected(); n == 0 {
		return ErrAlreadyReacted
	}
	return nil
}

// RecordAutoReactionOutcome counts a reaction made, or keeps the error that
// stopped it, so the page can say whether a rule works.
func RecordAutoReactionOutcome(database *sql.DB, id int64, reactionErr error) error {
	var err error
	if reactionErr == nil {
		_, err = database.Exec(`UPDATE auto_reactions SET reaction_count = reaction_count + 1, last_reacted_at = $1 WHERE id = $2`, time.Now().Unix(), id)
	} else {
		_, err = database.Exec(`UPDATE auto_reactions SET last_error = $1, last_error_at = $2 WHERE id = $3`, reactionErr.Error(), time.Now().Unix(), id)
	}
	if err != nil {
		return fmt.Errorf("record the outcome of auto-reaction %d: %w", id, err)
	}
	return nil
}

// RecordAutoReactionSent keeps the reaction event a claim sent, so a later
// failure report from the bridge can be traced back to its rule.
func RecordAutoReactionSent(database *sql.DB, ruleID int64, eventID, reactionEventID string) error {
	if _, err := database.Exec(`UPDATE auto_reaction_claims SET reaction_event_id = $1 WHERE rule_id = $2 AND event_id = $3`,
		reactionEventID, ruleID, eventID); err != nil {
		return fmt.Errorf("record the reaction auto-reaction %d sent to %s: %w", ruleID, eventID, err)
	}
	return nil
}

// RecordAutoReactionPlatformFailure takes a bridge's report that a reaction
// never reached the platform. When an auto-reaction sent it, the rule's count
// gives back the reaction it counted when Matrix took it, and the refusal
// becomes its last error. It reports whether the reaction was an
// auto-reaction's; a second report about the same reaction changes nothing.
func RecordAutoReactionPlatformFailure(database *sql.DB, reactionEventID, refusal string) (bool, error) {
	if reactionEventID == "" {
		return false, nil
	}
	var ruleID int64
	var platformError string
	err := database.QueryRow(`SELECT rule_id, platform_error FROM auto_reaction_claims WHERE reaction_event_id = $1`, reactionEventID).Scan(&ruleID, &platformError)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("find the auto-reaction that sent %s: %w", reactionEventID, err)
	}
	if platformError != "" {
		return true, nil
	}
	tx, err := database.Begin()
	if err != nil {
		return false, fmt.Errorf("record the refusal of %s: %w", reactionEventID, err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE auto_reaction_claims SET platform_error = $1 WHERE reaction_event_id = $2`, refusal, reactionEventID); err != nil {
		return false, fmt.Errorf("record the refusal of %s: %w", reactionEventID, err)
	}
	if _, err := tx.Exec(`UPDATE auto_reactions SET reaction_count = GREATEST(reaction_count - 1, 0), last_error = $1, last_error_at = $2 WHERE id = $3`,
		refusal, time.Now().Unix(), ruleID); err != nil {
		return false, fmt.Errorf("record the refusal of %s on auto-reaction %d: %w", reactionEventID, ruleID, err)
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("record the refusal of %s: %w", reactionEventID, err)
	}
	return true, nil
}

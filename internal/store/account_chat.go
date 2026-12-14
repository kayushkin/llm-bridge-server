package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

const AccountChatPurpose = "account-chat"

// AccountChatProfile applies to all chats of one principal. Only an
// administrator can write it. No permission comes from the prompt text.
type AccountChatProfile struct {
	Instructions       string             `json:"instructions"`
	Role               string             `json:"role"`
	Effort             string             `json:"effort"`
	OperatorSessionID  string             `json:"operator_session_id"`
	OperatorLinkID     string             `json:"operator_link_id"`
	WeeklyPercent      float64            `json:"weekly_percent"`
	ReplyPercent       float64            `json:"reply_percent"`
	WeeklyListPriceUSD map[string]float64 `json:"weekly_list_price_usd"`
}

func (s *Store) SetAccountChatProfile(id string, profile AccountChatProfile) error {
	data, err := json.Marshal(profile)
	if err != nil {
		return err
	}
	_, err = s.db.Exec("INSERT INTO account_chat_profiles(principal_id,profile) VALUES ($1,$2) ON CONFLICT(principal_id) DO UPDATE SET profile=excluded.profile", id, string(data))
	return err
}

func (s *Store) AccountChatProfile(id string) (AccountChatProfile, bool, error) {
	var profile AccountChatProfile
	var data []byte
	err := s.db.QueryRow("SELECT profile FROM account_chat_profiles WHERE principal_id=$1", id).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return profile, false, nil
	}
	if err != nil {
		return profile, false, err
	}
	if err = json.Unmarshal(data, &profile); err != nil {
		return profile, false, err
	}
	return profile, true, nil
}

const accountChatWeek = `SELECT COALESCE(SUM(percent),0) FROM account_chat_usage WHERE principal_id=$1 AND started_at>now()-interval '168 hours'`

func (s *Store) AccountChatWeek(id string) (float64, error) {
	var used float64
	err := s.db.QueryRow(accountChatWeek, id).Scan(&used)
	return used, err
}

var ErrChatLimit = errors.New("account chat usage limit")

// Reserve before dispatch. A crash or a call that returns no usage leaves
// the reservation charged. A fallback belongs to the same reply.
func (s *Store) ReserveAccountChat(id, delivery, model string, percent float64) (int64, error) {
	if percent <= 0 {
		return 0, fmt.Errorf("invalid reservation %g", percent)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var weekly, reply, used, turn float64
	err = tx.QueryRow(`SELECT (profile->>'weekly_percent')::float8,(profile->>'reply_percent')::float8 FROM account_chat_profiles WHERE principal_id=$1 FOR UPDATE`, id).Scan(&weekly, &reply)
	if err != nil {
		return 0, err
	}
	if err = tx.QueryRow(accountChatWeek, id).Scan(&used); err != nil {
		return 0, err
	}
	if err = tx.QueryRow(accountChatWeek+" AND delivery_id=$2", id, delivery).Scan(&turn); err != nil {
		return 0, err
	}
	if used+percent > weekly || turn+percent > reply {
		return 0, ErrChatLimit
	}
	var key int64
	if err = tx.QueryRow("INSERT INTO account_chat_usage(principal_id,delivery_id,model_id,percent) VALUES ($1,$2,$3,$4) RETURNING id", id, delivery, model, percent).Scan(&key); err != nil {
		return 0, err
	}
	return key, tx.Commit()
}
func (s *Store) SettleAccountChat(key int64, percent float64) error {
	if percent <= 0 {
		return fmt.Errorf("missing model usage")
	}
	var reserved bool
	err := s.db.QueryRow(`UPDATE account_chat_usage SET percent=$1, settled=true WHERE id=$2 AND NOT settled RETURNING settled`, percent, key).Scan(&reserved)
	return err
}

// LatestChatSenderID reads just the sender for operator DM verification.
func (s *Store) LatestChatSenderID(linkID string) (string, error) {
	row, ok := rowIDWithPrefix(linkID, chatLinkIDPrefix)
	if !ok {
		return "", ErrChatLinkNotFound
	}
	var sender string
	err := s.db.QueryRow("SELECT sender_platform_user_id FROM chat_link_messages WHERE link_id=$1 AND direction='inbound' ORDER BY id DESC LIMIT 1", row).Scan(&sender)
	return sender, err
}

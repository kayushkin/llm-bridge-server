package service

import (
	"fmt"
	"strings"

	"github.com/kayushkin/llm-bridge-server/internal/messaging/bridgedatabases"
	"github.com/kayushkin/llm-bridge-server/internal/messaging/config"
)

// GoogleMessagesWebSelfPuppetLocalpart is the one puppet gmessages-web-bridge
// sends the operator's own texts as, the ones sent from the phone
// (googlemessagesweb.SelfPuppetLocalpart).
const GoogleMessagesWebSelfPuppetLocalpart = "gmessagesweb_self"

// ownPuppetUserIDs reads our own puppet on each bridge, from the bridges'
// SQLite files, so the sync worker never hands our own messages to a reader
// and a DM names the other person as its partner. A bridge whose file is
// not set is skipped; one whose file is set and cannot be read is the error.
func ownPuppetUserIDs(loaded config.Config, serverName string) (map[string]bool, error) {
	accounts := map[string]bool{}
	add := func(localpart string) { accounts[fmt.Sprintf("@%s:%s", localpart, serverName)] = true }
	// Telegram: the bridge does not record which puppet is us, so the id is a setting.
	if loaded.TelegramSelfUserID != "" {
		add("telegram_" + loaded.TelegramSelfUserID)
	}
	// WhatsApp names people by phone number or by LID, us included; the
	// bridge's whatsmeow device row holds ours as
	// "<number>:<device>@s.whatsapp.net" and "<lid>:<device>@lid".
	if err := readEach(loaded.WhatsAppBridgeDatabasePath, "messaging.whatsapp_bridge_database_path", "own WhatsApp ids",
		`SELECT jid, COALESCE(lid, '') FROM whatsmeow_device`, func(values []string) {
			phoneNumber, _, _ := strings.Cut(strings.TrimSuffix(values[0], "@s.whatsapp.net"), ":")
			add("whatsapp_" + phoneNumber)
			if values[1] != "" {
				lid, _, _ := strings.Cut(strings.TrimSuffix(values[1], "@lid"), ":")
				add("whatsapp_lid-" + lid)
			}
		}); err != nil {
		return nil, err
	}
	// Signal names us by our account uuid, and older puppets by phone number.
	if err := readEach(loaded.SignalBridgeDatabasePath, "messaging.signal_bridge_database_path", "own Signal ids",
		`SELECT id, COALESCE(remote_name, '') FROM user_login`, func(values []string) {
			add("signal_" + values[0])
			if values[1] != "" {
				add("signal_" + strings.TrimPrefix(values[1], "+"))
			}
		}); err != nil {
		return nil, err
	}
	// Meta: the login ids.
	if err := readEach(loaded.MetaBridgeDatabasePath, "messaging.meta_bridge_database_path", "own Meta ids",
		`SELECT id FROM user_login`, func(values []string) { add("meta_" + values[0]) }); err != nil {
		return nil, err
	}
	// Discord: our own Discord user id.
	if err := readEach(loaded.DiscordBridgeDatabasePath, "messaging.discord_bridge_database_path", "own Discord ids",
		`SELECT dcid FROM "user" WHERE dcid IS NOT NULL AND dcid != ''`, func(values []string) { add("discord_" + values[0]) }); err != nil {
		return nil, err
	}
	// Google Messages names each phone-side participant
	// "<id_prefix>.<participant id>", and a login's metadata lists which
	// participant ids are us.
	if err := readEach(loaded.GoogleMessagesBridgeDatabasePath, "messaging.google_messages_bridge_database_path", "own Google Messages participant ids",
		`SELECT json_extract(user_login.metadata, '$.id_prefix') || '.' || self_participant.value
			FROM user_login, json_each(json_extract(user_login.metadata, '$.self_participant_ids')) AS self_participant`,
		func(values []string) { add("gmessages_" + values[0]) }); err != nil {
		return nil, err
	}
	add(GoogleMessagesWebSelfPuppetLocalpart)
	return accounts, nil
}

// readEach runs query on the bridge file at path, when path is set, and
// hands each row's text columns to each.
func readEach(path, setting, what, query string, each func(values []string)) error {
	if path == "" {
		return nil
	}
	database, err := bridgedatabases.OpenReadOnly(path)
	if err != nil {
		return fmt.Errorf("%s (%s): %w", setting, path, err)
	}
	defer database.Close()
	rows, err := database.Query(query)
	if err != nil {
		return fmt.Errorf("read %s from %s (%s): %w", what, setting, path, err)
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return err
	}
	for rows.Next() {
		values := make([]string, len(columns))
		targets := make([]any, len(columns))
		for index := range values {
			targets[index] = &values[index]
		}
		if err := rows.Scan(targets...); err != nil {
			return fmt.Errorf("read %s from %s (%s): %w", what, setting, path, err)
		}
		each(values)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read %s from %s (%s): %w", what, setting, path, err)
	}
	return nil
}

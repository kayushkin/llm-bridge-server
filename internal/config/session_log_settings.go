package config

import (
	"github.com/kayushkin/llm-bridge/msg"
	"github.com/kayushkin/llm-bridge/servicesettings"
)

// Keys of the settings of the session_log module: log-store.
const (
	SettingSessionLogAsynchronousCommit     = "session_log.asynchronous_commit"
	SettingSessionLogStoredFilesPassEnabled = "session_log.stored_files_pass.enabled"
)

// sessionLogSettingDefinitions declares the settings above.
func sessionLogSettingDefinitions() []servicesettings.Definition {
	return []servicesettings.Definition{
		{Key: SettingSessionLogAsynchronousCommit, EnvironmentVariable: "LLMBRIDGE_SESSION_LOG_ASYNCHRONOUS_COMMIT", Kind: msg.ServiceSettingKindBehavior, ValueType: msg.ServiceSettingValueTypeBoolean, Default: "false",
			Description: "Whether the session log's writes return before Postgres has them on disk (synchronous_commit off on its writer pool). On, a write waits only for Postgres to take the commit, and Postgres writes it to disk within three times wal_writer_delay (600 ms by default): a crash of this server loses nothing, but a crash of Postgres or of the machine loses that last stretch of events, which the stream may already have sent. Off, each write waits for the disk. Read at start only."},
		{Key: SettingSessionLogStoredFilesPassEnabled, EnvironmentVariable: "LLMBRIDGE_SESSION_LOG_STORED_FILES_PASS_ENABLED", Kind: msg.ServiceSettingKindBehavior, ValueType: msg.ServiceSettingValueTypeBoolean, Default: "true", Editable: true,
			Description: "Whether the server takes the images and PDFs out of session events stored with them inside, and keeps each once as a file. New events are stored that way whatever this says. The pass starts with the server, reads at most 10 MB a second and ends when it has read every event; off, it waits where it is."},
	}
}

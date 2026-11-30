package config

import (
	"github.com/kayushkin/llm-bridge/msg"
	"github.com/kayushkin/llm-bridge/servicesettings"
)

// Keys of kanban-store's settings in this server. Its other owners are this
// server's own multichat (messaging.*) and the file-store and
// reference-store modules in this process. Each is read once, at start.
const (
	SettingIssuesMessageTriggersEnabled = "issues.message_triggers.enabled"
)

// kanbanStoreSettingDefinitions declares the settings above.
func kanbanStoreSettingDefinitions() []servicesettings.Definition {
	return []servicesettings.Definition{
		{Key: SettingIssuesMessageTriggersEnabled, EnvironmentVariable: "LLMBRIDGE_ISSUES_MESSAGE_TRIGGERS_ENABLED", Kind: msg.ServiceSettingKindBehavior, ValueType: msg.ServiceSettingValueTypeBoolean, Default: "false",
			Description: "Whether kanban-store's message triggers send through multichat, which runs in this server. Off, a matching trigger still renders and its delivery is recorded not_configured, as the standalone store ran on this host. On with multichat off (messaging.synapse_url empty) refuses to start. Read at start."},
	}
}

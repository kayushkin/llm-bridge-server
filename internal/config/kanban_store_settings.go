package config

import (
	"github.com/kayushkin/llm-bridge/msg"
	"github.com/kayushkin/llm-bridge/servicesettings"
)

// Keys of kanban-store's settings in this server. Its other owners are this
// server's own multichat (messaging.*) and the file-store and
// reference-store modules in this process. The message triggers' is read
// once, at start; the suggestions' and support routing's are stored and read
// at each request.
const (
	SettingIssuesMessageTriggersEnabled = "issues.message_triggers.enabled"
	SettingIssuesSuggestionsModelRole   = "issues.suggestions.model_role"
	SettingIssuesSupportRoutingEnabled  = "issues.support_routing.enabled"
)

// kanbanStoreSettingDefinitions declares the settings above.
func kanbanStoreSettingDefinitions() []servicesettings.Definition {
	return []servicesettings.Definition{
		{Key: SettingIssuesMessageTriggersEnabled, EnvironmentVariable: "LLMBRIDGE_ISSUES_MESSAGE_TRIGGERS_ENABLED", Kind: msg.ServiceSettingKindBehavior, ValueType: msg.ServiceSettingValueTypeBoolean, Default: "false",
			Description: "Whether kanban-store's message triggers send through multichat, which runs in this server. Off, a matching trigger still renders and its delivery is recorded not_configured, as the standalone store ran on this host. On with multichat off (messaging.synapse_url empty) refuses to start. Read at start."},
		{Key: SettingIssuesSuggestionsModelRole, EnvironmentVariable: "LLMBRIDGE_ISSUES_SUGGESTIONS_MODEL_ROLE", Kind: msg.ServiceSettingKindBehavior, ValueType: msg.ServiceSettingValueTypeModelRole, Editable: true,
			Description: "The model-store role that writes a card's suggestions (POST /issues/cards/{id}/suggestions): a summary, a checklist, a reply draft, or labels through the board's classifier. Each is an operation charged to the board's organization, and nothing it writes changes a card until a person accepts it. Empty, the default, switches suggestions off: asking for one answers 503 suggestion_generation_off, while reading and deciding the ones that exist still works."},
		{Key: SettingIssuesSupportRoutingEnabled, EnvironmentVariable: "LLMBRIDGE_ISSUES_SUPPORT_ROUTING_ENABLED", Kind: msg.ServiceSettingKindBehavior, ValueType: msg.ServiceSettingValueTypeBoolean, Editable: true, Default: "false",
			Description: "Whether boards may use support duty and staged routing (/issues/boards/{id}/duty, /issues/boards/{id}/routing). Off, the default, those routes answer 503 support_routing_off and a card arriving on any board gets the tag rule, assignment pool or default it always did. On, a board still routes nothing until an administrator of it activates a revision of its routing policy, and nobody is on duty until they claim it."},
	}
}

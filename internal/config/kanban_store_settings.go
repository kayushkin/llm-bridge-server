package config

import (
	"github.com/kayushkin/llm-bridge/msg"
	"github.com/kayushkin/llm-bridge/servicesettings"
)

// Keys of kanban-store's settings in this server. Its other owners are this
// server's own multichat (messaging.*) and the file-store and
// reference-store modules in this process. The message triggers' is read
// once, at start; the suggestions', support routing's, SLA's, classification learning's and
// support intelligence's are stored
// and read at each request.
const (
	SettingIssuesMessageTriggersEnabled = "issues.message_triggers.enabled"
	SettingIssuesSuggestionsModelRole   = "issues.suggestions.model_role"
	SettingIssuesSupportRoutingEnabled  = "issues.support_routing.enabled"
	SettingIssuesSLAEnabled             = "issues.sla.enabled"
	// Classification learning: evaluation datasets drawn from people's
	// reviews, classifier candidates, their evaluations and the reports.
	SettingIssuesClassificationLearningEnabled = "issues.classification_learning.enabled"
	// Promoting an evaluated candidate to classify a board, and replaying a
	// board's classification with it.
	SettingIssuesClassificationPromotionEnabled = "issues.classification_learning.promotion_enabled"
	// Advisory support intelligence: incident candidates and next work.
	SettingIssuesSupportIntelligenceEnabled = "issues.support_intelligence.enabled"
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
		{Key: SettingIssuesSLAEnabled, EnvironmentVariable: "LLMBRIDGE_ISSUES_SLA_ENABLED", Kind: msg.ServiceSettingKindBehavior, ValueType: msg.ServiceSettingValueTypeBoolean, Editable: true, Default: "false",
			Description: "Whether boards may use contractual SLA (/issues/boards/{id}/sla, /issues/cards/{id}/sla, /issues/sla-exports/{id}): a published policy of working calendar and targets per priority, and how each ticket stands against it. Off, the default, those routes answer 503 sla_off, except the read of a board's policy, which says it is off. On, a board still promises nothing until an administrator of it publishes a revision of its policy, and only tickets opened after that are governed. SLA is computed at each read and writes nothing to a card, so turning this on or off changes no ticket."},
		{Key: SettingIssuesClassificationLearningEnabled, EnvironmentVariable: "LLMBRIDGE_ISSUES_CLASSIFICATION_LEARNING_ENABLED", Kind: msg.ServiceSettingKindBehavior, ValueType: msg.ServiceSettingValueTypeBoolean, Editable: true, Default: "false",
			Description: "Whether boards may use classification learning (/issues/boards/{id}/classification/datasets, /candidates, /evaluations and /reports): evaluation datasets drawn only from people's reviews, classifier candidates, evaluations of a candidate against a dataset, and disagreement and drift reports. Off, the default, those routes answer 503 classification_learning_off. On, nothing runs by itself: an evaluation is an operation a person who administers the board asks for, charged to the board's organization, and it writes no decision, label or card."},
		{Key: SettingIssuesClassificationPromotionEnabled, EnvironmentVariable: "LLMBRIDGE_ISSUES_CLASSIFICATION_PROMOTION_ENABLED", Kind: msg.ServiceSettingKindBehavior, ValueType: msg.ServiceSettingValueTypeBoolean, Editable: true, Default: "false",
			Description: "Whether a person who administers a board may promote an evaluated classifier candidate for it and replay the board's classification with the promoted candidate (/issues/boards/{id}/classification/promotions and /replays). Off, the default, those routes answer 503 classification_promotion_off. A replay publishes new decisions for people to review and never changes a card's labels; nothing replays on a timer. Needs issues.classification_learning.enabled as well."},
		{Key: SettingIssuesSupportIntelligenceEnabled, EnvironmentVariable: "LLMBRIDGE_ISSUES_SUPPORT_INTELLIGENCE_ENABLED", Kind: msg.ServiceSettingKindBehavior, ValueType: msg.ServiceSettingValueTypeBoolean, Editable: true, Default: "false",
			Description: "Whether boards answer advisory support intelligence (/issues/boards/{id}/intelligence): groups of tickets that may be one incident, and the next work a person might take, each with its evidence, and people's feedback on them. Off, the default, those routes answer 503 support_intelligence_off. On, it is advice only: nothing is assigned, moved or declared, and only feedback is written."},
	}
}

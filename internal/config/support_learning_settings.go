package config

import (
	"github.com/kayushkin/llm-bridge/msg"
	"github.com/kayushkin/llm-bridge/servicesettings"
)

// Keys of the support learning store's settings
// (internal/tasktracking/supportlearning). All three are stored and read at
// each request. Until 2026-12-07 they were issues.classification_learning.enabled,
// issues.classification_learning.promotion_enabled and
// issues.support_intelligence.enabled, and RenamedStoredSettingKeys moves a
// value stored under an old key.
const (
	// Classification learning: evaluation datasets drawn from people's
	// reviews, classifier candidates, their evaluations and the reports.
	SettingSupportLearningClassificationEnabled = "support_learning.classification.enabled"
	// Promoting an evaluated candidate to classify a board, and replaying a
	// board's classification with it.
	SettingSupportLearningClassificationPromotionEnabled = "support_learning.classification_promotion.enabled"
	// Advisory support intelligence: incident candidates and next work.
	SettingSupportLearningIntelligenceEnabled = "support_learning.intelligence.enabled"
)

// supportLearningSettingDefinitions declares the settings above.
func supportLearningSettingDefinitions() []servicesettings.Definition {
	return []servicesettings.Definition{
		{Key: SettingSupportLearningClassificationEnabled, EnvironmentVariable: "LLMBRIDGE_SUPPORT_LEARNING_CLASSIFICATION_ENABLED", Kind: msg.ServiceSettingKindBehavior, ValueType: msg.ServiceSettingValueTypeBoolean, Editable: true, Default: "false",
			Description: "Whether boards may use classification learning (/support-learning/boards/{id}/classification/datasets, /candidates, /evaluations, /stale-cards and /reports): evaluation datasets drawn only from people's reviews, classifier candidates, evaluations of a candidate against a dataset, and disagreement and drift reports. Off, the default, those routes answer 503 classification_learning_off. On, nothing runs by itself: an evaluation is an operation a person who administers the board asks for, charged to the board's organization, and it writes no decision, label or card."},
		{Key: SettingSupportLearningClassificationPromotionEnabled, EnvironmentVariable: "LLMBRIDGE_SUPPORT_LEARNING_CLASSIFICATION_PROMOTION_ENABLED", Kind: msg.ServiceSettingKindBehavior, ValueType: msg.ServiceSettingValueTypeBoolean, Editable: true, Default: "false",
			Description: "Whether a person who administers a board may promote an evaluated classifier candidate for it and replay the board's classification with the promoted candidate (/support-learning/boards/{id}/classification/promotion/promote, /promotion/withdraw and /replays). Off, the default, those routes answer 503 classification_promotion_off. A replay publishes new decisions for people to review and never changes a card's labels; nothing replays on a timer. Needs support_learning.classification.enabled as well."},
		{Key: SettingSupportLearningIntelligenceEnabled, EnvironmentVariable: "LLMBRIDGE_SUPPORT_LEARNING_INTELLIGENCE_ENABLED", Kind: msg.ServiceSettingKindBehavior, ValueType: msg.ServiceSettingValueTypeBoolean, Editable: true, Default: "false",
			Description: "Whether boards answer advisory support intelligence (/support-learning/boards/{id}/intelligence): groups of tickets that may be one incident, and the next work a person might take, each with its evidence, and people's feedback on them. Off, the default, those routes answer 503 support_intelligence_off. On, it is advice only: nothing is assigned, moved or declared, and only feedback is written."},
	}
}

package config

import (
	"github.com/kayushkin/llm-bridge/msg"
	"github.com/kayushkin/llm-bridge/servicesettings"
)

// Keys of the session review's settings (internal/sessions/sessionreview).
// All four are stored and read at each use, and the review calls no model
// until the turn role and the organization are both set. The time profiler
// calls no model and has a switch of its own.
const (
	SettingSessionReviewTurnModelRole       = "session_review.turn_model_role"
	SettingSessionReviewProposalModelRole   = "session_review.proposal_model_role"
	SettingSessionReviewOrganizationID      = "session_review.organization_id"
	SettingSessionReviewTimeProfilesEnabled = "session_review.time_profiles.enabled"
)

// sessionReviewSettingDefinitions declares the settings above.
func sessionReviewSettingDefinitions() []servicesettings.Definition {
	return []servicesettings.Definition{
		{Key: SettingSessionReviewTurnModelRole, EnvironmentVariable: "LLMBRIDGE_SESSION_REVIEW_TURN_MODEL_ROLE", Kind: msg.ServiceSettingKindBehavior, ValueType: msg.ServiceSettingValueTypeModelRole, Editable: true,
			Description: "The model-store role that reviews a chat's finished turn: when the turn began with the person answering the reply before it, or the brief pass recorded problems the assistant dropped, one llm.completion operation (correlation id session-review-turn:<review id>) judges each piece of evidence against the failure kinds on GET /session-review/vocabulary. Empty, the default, switches turn reviews off; the review runs and proposals already recorded still read and decide. Needs session_review.organization_id too."},
		{Key: SettingSessionReviewProposalModelRole, EnvironmentVariable: "LLMBRIDGE_SESSION_REVIEW_PROPOSAL_MODEL_ROLE", Kind: msg.ServiceSettingKindBehavior, ValueType: msg.ServiceSettingValueTypeModelRole, Editable: true,
			Description: "The model-store role that drafts a change proposal for a failure kind a review run found in enough chats (POST /session-review/runs). A draft only proposes: a person accepts or dismisses it, and nothing the review writes changes a prompt, a skill or code. Empty, the default, makes a run group its findings and draft nothing for them. A proposal for a slow command needs no role: an agent investigates it and files its draft. Needs session_review.organization_id too."},
		{Key: SettingSessionReviewOrganizationID, EnvironmentVariable: "LLMBRIDGE_SESSION_REVIEW_ORGANIZATION_ID", Kind: msg.ServiceSettingKindBehavior, ValueType: msg.ServiceSettingValueTypeString, Editable: true,
			Description: "The principal-store group (principal_…) the session review's operations are charged to and budgeted under. Empty, the default, keeps the review from calling any model, whatever the two roles say."},
		{Key: SettingSessionReviewTimeProfilesEnabled, EnvironmentVariable: "LLMBRIDGE_SESSION_REVIEW_TIME_PROFILES_ENABLED", Kind: msg.ServiceSettingKindBehavior, ValueType: msg.ServiceSettingValueTypeBoolean, Default: "true", Editable: true,
			Description: "Whether the session review profiles where each session's time went: once a minute it reads the events of every session that changed and has been quiet five minutes (one that keeps working, at most hourly), times each tool call from its events alone, never its output, and keeps the steps, states and silences that GET /session-review/time adds up and a review run groups into wasted time. It calls no model. Off, nothing is profiled and the profiles already kept still read."},
	}
}

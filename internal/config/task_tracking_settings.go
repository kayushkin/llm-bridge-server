package config

import (
	"github.com/kayushkin/llm-bridge/msg"
	"github.com/kayushkin/llm-bridge/servicesettings"
)

// Keys of the settings of the task_tracking modules this server runs beside
// prediction-store: noteboard needs none of its own, and project-store's are
// these. The session filer's switch is stored and read before each pass, and
// so is every setting of a person's responses, their project context and the
// first-message filer but the recorder's interval; the rest are read once, at
// start.
const (
	SettingProjectsSuggestionModelRole                        = "projects.suggestion_model_role"
	SettingProjectsSessionFilerEnabled                        = "projects.session_filer.enabled"
	SettingProjectsSessionFilerInterval                       = "projects.session_filer.interval"
	SettingProjectsSessionFilerModelRole                      = "projects.session_filer.model_role"
	SettingProjectsSessionFilerUnsureBelowConfidence          = "projects.session_filer.unsure_below_confidence"
	SettingProjectsSessionFilerQuietBeforeFilingWithoutABrief = "projects.session_filer.quiet_before_filing_without_a_brief"
	SettingProjectsSessionFilerWindow                         = "projects.session_filer.window"
	SettingProjectsSessionFilerSessionsPerPass                = "projects.session_filer.sessions_per_pass"
	SettingProjectsRollupRefreshInterval                      = "projects.rollup_refresh_interval"
	SettingProjectsPersonResponsesEnabled                     = "projects.person_responses.enabled"
	SettingProjectsPersonResponsesInterval                    = "projects.person_responses.interval"
	SettingProjectsPersonResponsesSummaryModelRole            = "projects.person_responses.summary_model_role"
	SettingProjectsPersonResponsesOwnerOfUnownedHistory       = "projects.person_responses.owner_of_unowned_history"
	SettingProjectsContextEnabled                             = "projects.context.enabled"
	SettingProjectsContextMaximumCharacters                   = "projects.context.maximum_characters"
	SettingProjectsFirstMessageFilerModelRole                 = "projects.first_message_filer.model_role"
	SettingProjectsSessionTeamsPassesEnabled                  = "projects.session_teams.passes_enabled"
	SettingProjectsSessionTeamsInterval                       = "projects.session_teams.interval"
	SettingProjectsSessionTeamsModelRole                      = "projects.session_teams.model_role"
	SettingProjectsSessionTeamsLinkFromConfidence             = "projects.session_teams.link_from_confidence"
)

// taskTrackingSettingDefinitions declares the settings above.
func taskTrackingSettingDefinitions() []servicesettings.Definition {
	const (
		wiring   = msg.ServiceSettingKindWiring
		behavior = msg.ServiceSettingKindBehavior
		text     = msg.ServiceSettingValueTypeString
		role     = msg.ServiceSettingValueTypeModelRole
	)
	return []servicesettings.Definition{
		{Key: SettingProjectsSuggestionModelRole, EnvironmentVariable: "LLMBRIDGE_PROJECTS_SUGGESTION_MODEL_ROLE", Kind: behavior, ValueType: text, Default: "balanced",
			Description: "The model-store role this server's one-shot router asks for a project's suggested next steps (POST /projects/projects/{id}/suggestions). Empty refuses suggestions. Read at start."},
		{Key: SettingProjectsSessionFilerEnabled, EnvironmentVariable: "LLMBRIDGE_PROJECTS_SESSION_FILER_ENABLED", Kind: behavior, ValueType: msg.ServiceSettingValueTypeBoolean, Editable: true, Default: "true",
			Description: "Run project-store's session filer: a filing pass every projects.session_filer.interval, each filing chats under projects as POST /projects/session-filings/run does. Off, no pass runs on its own and that route still runs one. Read each time the work would run, so a change applies at once."},
		{Key: SettingProjectsSessionFilerInterval, EnvironmentVariable: "LLMBRIDGE_PROJECTS_SESSION_FILER_INTERVAL", Kind: behavior, ValueType: msg.ServiceSettingValueTypeDuration, Default: "5m",
			Description: "How long the session filer waits between passes when projects.session_filer.enabled is on, counted from the end of the last one. Read at start."},
		{Key: SettingProjectsSessionFilerModelRole, EnvironmentVariable: "LLMBRIDGE_PROJECTS_SESSION_FILER_MODEL_ROLE", Kind: behavior, ValueType: text, Default: "balanced",
			Description: "The model-store role this server's one-shot router asks which project a chat session belongs to. Empty refuses every filing pass. Read at start."},
		{Key: SettingProjectsSessionFilerUnsureBelowConfidence, EnvironmentVariable: "LLMBRIDGE_PROJECTS_SESSION_FILER_UNSURE_BELOW_CONFIDENCE", Kind: behavior, ValueType: msg.ServiceSettingValueTypeDecimal, Default: "0.7",
			Description: "The odds, above 0 and at most 1, under which the session filer marks a filing unsure. The chat is filed under the best guess either way; an unsure one asks a person to confirm or move it, and neither gives nor receives project context until then. Read at start."},
		{Key: SettingProjectsSessionFilerQuietBeforeFilingWithoutABrief, EnvironmentVariable: "LLMBRIDGE_PROJECTS_SESSION_FILER_QUIET_BEFORE_FILING_WITHOUT_A_BRIEF", Kind: behavior, ValueType: msg.ServiceSettingValueTypeDuration, Default: "1h",
			Description: "How long a chat with no brief must have been unchanged before the session filer judges it without one, from what the person wrote. A chat gets its brief when its first turn ends. Read at start."},
		{Key: SettingProjectsSessionFilerWindow, EnvironmentVariable: "LLMBRIDGE_PROJECTS_SESSION_FILER_WINDOW", Kind: behavior, ValueType: msg.ServiceSettingValueTypeDuration, Default: "48h",
			Description: "How far back a filing pass looks for changed chats when its caller names no window. It must be longer than the longest time the passes may stop, or chats changed in the gap are never judged. Read at start."},
		{Key: SettingProjectsSessionFilerSessionsPerPass, EnvironmentVariable: "LLMBRIDGE_PROJECTS_SESSION_FILER_SESSIONS_PER_PASS", Kind: behavior, ValueType: msg.ServiceSettingValueTypeInteger, Default: "20",
			Description: "The most sessions one filing pass judges, each with one model call, when its caller names no limit. Read at start."},
		{Key: SettingProjectsRollupRefreshInterval, EnvironmentVariable: "LLMBRIDGE_PROJECTS_ROLLUP_REFRESH_INTERVAL", Kind: behavior, ValueType: msg.ServiceSettingValueTypeDuration, Default: "5m",
			Description: "How often project-store works out every live project's rollup again, so GET /projects/rollups answers from memory; the first refresh runs at start. 0 refreshes only when GET /projects/rollups?fresh=true asks, or when nothing has been worked out yet. Read at start."},
		{Key: SettingProjectsPersonResponsesEnabled, EnvironmentVariable: "LLMBRIDGE_PROJECTS_PERSON_RESPONSES_ENABLED", Kind: behavior, ValueType: msg.ServiceSettingValueTypeBoolean, Editable: true, Default: "false",
			Description: "Record a person's responses: every projects.person_responses.interval, read the session log on from where the last pass stopped, keep each message a person wrote in a chat of their own, and summarize the reply each answered, as POST /projects/person-responses/run does. Off by default, because the first passes read the whole history: set projects.person_responses.owner_of_unowned_history first when chats ran as no principal. Off, no pass runs on its own, and the next pass reads what was missed. Read each time the work would run."},
		{Key: SettingProjectsPersonResponsesInterval, EnvironmentVariable: "LLMBRIDGE_PROJECTS_PERSON_RESPONSES_INTERVAL", Kind: behavior, ValueType: msg.ServiceSettingValueTypeDuration, Default: "1m",
			Description: "How long the recorder of a person's responses waits between passes, counted from the end of the last one. Read at start."},
		{Key: SettingProjectsPersonResponsesSummaryModelRole, EnvironmentVariable: "LLMBRIDGE_PROJECTS_PERSON_RESPONSES_SUMMARY_MODEL_ROLE", Kind: behavior, ValueType: role, Editable: true, Default: "efficient",
			Description: "The model-store role this server's one-shot router asks to summarize the assistant replies a person's responses answered. A reply of at most 600 characters is kept whole without a call. Empty leaves the longer ones waiting. Read before each pass."},
		{Key: SettingProjectsPersonResponsesOwnerOfUnownedHistory, EnvironmentVariable: "LLMBRIDGE_PROJECTS_PERSON_RESPONSES_OWNER_OF_UNOWNED_HISTORY", Kind: behavior, ValueType: text, Editable: true,
			Description: "The active human taken to have written a person's messages in a chat that runs as no principal, as chats did before sessions carried one. Empty leaves those messages out. A change applies to messages read after it; to read the history again under it, POST /projects/person-responses/run {\"read_again_from_event_id\":0}. Read before each pass."},
		{Key: SettingProjectsContextEnabled, EnvironmentVariable: "LLMBRIDGE_PROJECTS_CONTEXT_ENABLED", Kind: behavior, ValueType: msg.ServiceSettingValueTypeBoolean, Editable: true, Default: "true",
			Description: "Give each chat its project context at every start of its harness: what the person it runs as wrote in the other chats of each project it is filed under, with a summary of each reply they answered. Off, no chat is given it. Read at each start."},
		{Key: SettingProjectsContextMaximumCharacters, EnvironmentVariable: "LLMBRIDGE_PROJECTS_CONTEXT_MAXIMUM_CHARACTERS", Kind: behavior, ValueType: msg.ServiceSettingValueTypeInteger, Editable: true, Default: "120000",
			Description: "The most characters of project context one chat is given, about a third as many tokens; the oldest messages are left out first, and the context says how many. Read at each start."},
		{Key: SettingProjectsFirstMessageFilerModelRole, EnvironmentVariable: "LLMBRIDGE_PROJECTS_FIRST_MESSAGE_FILER_MODEL_ROLE", Kind: behavior, ValueType: role, Editable: true, Default: "efficient",
			Description: "The model-store role this server's one-shot router asks which project a chat belongs to from its first message, before its harness first starts, so its project context reaches the first reply. The call waits at most 12 seconds. Empty files no chat that way, and the session filer files it once its brief is written. Read at each first message."},
		{Key: SettingProjectsSessionTeamsPassesEnabled, EnvironmentVariable: "LLMBRIDGE_PROJECTS_SESSION_TEAMS_PASSES_ENABLED", Kind: behavior, ValueType: msg.ServiceSettingValueTypeBoolean, Editable: true, Default: "true",
			Description: "Have a model look at the whole list of open chats when it has changed, as POST /projects/session-teams/run does, for what each does, whether its work is done, and which chat it works for where no record says. Off, teams are still drawn from the records alone. Read before each pass."},
		{Key: SettingProjectsSessionTeamsInterval, EnvironmentVariable: "LLMBRIDGE_PROJECTS_SESSION_TEAMS_INTERVAL", Kind: behavior, ValueType: msg.ServiceSettingValueTypeDuration, Editable: true, Default: "15m",
			Description: "The least time between two looks at the open chats. A list that has not changed is not read again however long it has been. Read before each pass."},
		{Key: SettingProjectsSessionTeamsModelRole, EnvironmentVariable: "LLMBRIDGE_PROJECTS_SESSION_TEAMS_MODEL_ROLE", Kind: behavior, ValueType: role, Editable: true, Default: "balanced",
			Description: "The model-store role this server's one-shot router asks about the open chats, one call a look. Empty takes no look. Read before each pass."},
		{Key: SettingProjectsSessionTeamsLinkFromConfidence, EnvironmentVariable: "LLMBRIDGE_PROJECTS_SESSION_TEAMS_LINK_FROM_CONFIDENCE", Kind: behavior, ValueType: msg.ServiceSettingValueTypeDecimal, Editable: true, Default: "0.9",
			Description: "The odds from which the model's guess at the chat another works for puts it there. From 0.5 up to these odds the guess is a question on the chat's row. Read each time teams are worked out."},
	}
}

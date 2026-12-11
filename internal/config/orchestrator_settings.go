package config

import (
	"strconv"

	"github.com/kayushkin/llm-bridge-server/internal/productiondefaults"
	"github.com/kayushkin/llm-bridge/msg"
	"github.com/kayushkin/llm-bridge/servicesettings"
)

// Keys of the orchestrator's settings (internal/orchestrator). The behavior
// settings are stored and read at each use; the two paths are fixed at start.
const (
	SettingOrchestratorEnabled                = "orchestrator.enabled"
	SettingOrchestratorHomeSessionPrincipalID = "orchestrator.home_session_principal_id"
	SettingOrchestratorPersonaName            = "orchestrator.persona_name"
	SettingOrchestratorHomeSessionModelRole   = "orchestrator.home_session_model_role"
	SettingOrchestratorHomeSessionEffort      = "orchestrator.home_session_effort"
	SettingOrchestratorHomeSessionInlineBytes = "orchestrator.home_session_inline_bytes"
	SettingOrchestratorInputStaleAfter        = "orchestrator.input_stale_after"
	SettingOrchestratorHomeSessionDirectory   = "orchestrator.home_session_directory"
	SettingOrchestratorChangelogPath          = "orchestrator.changelog_path"
)

// DefaultOrchestratorHomeSessionInlineBytes is the most bytes of changes a
// home session turn gets. Claude Code saves a hook output of 10,000
// characters or more to a file and shows a 2 KB preview, so more than about
// 9 KB loses the text instead of showing more.
const DefaultOrchestratorHomeSessionInlineBytes = 9000

// orchestratorSettingDefinitions declares the settings above.
func orchestratorSettingDefinitions() []servicesettings.Definition {
	return []servicesettings.Definition{
		{Key: SettingOrchestratorEnabled, EnvironmentVariable: "LLMBRIDGE_ORCHESTRATOR_ENABLED", Kind: msg.ServiceSettingKindBehavior, ValueType: msg.ServiceSettingValueTypeBoolean, Default: "false", Editable: true,
			Description: "Runs the orchestrator: the routes under /orchestrator/ answer, its sweep reads what finished chats left in git, it keeps its home session, and an approved request or patch from a connected server is handed to it to place. Off, the default, those routes answer 503 orchestrator_off, a run of the orchestrator_sweep job sweeps nothing and says so, and an administrator places such a request on an instance. Turn it on only once orchestrator.home_session_principal_id is set and, on a server that ran the standalone orchestratord, once its state directory is imported (llm-bridge-server import-orchestrator)."},
		{Key: SettingOrchestratorHomeSessionPrincipalID, EnvironmentVariable: "LLMBRIDGE_ORCHESTRATOR_HOME_SESSION_PRINCIPAL_ID", Kind: msg.ServiceSettingKindBehavior, ValueType: msg.ServiceSettingValueTypeString, Editable: true,
			Description: "The principal (principal_…) the orchestrator's home session runs as, and whose grants it holds. It must be an administrator: the persona and the hook call the /orchestrator/ routes, which are operator routes, with the session's own token. Read when a home session is created; the live one keeps the principal it was made with. Empty, the default, leaves the orchestrator unable to make a home session."},
		{Key: SettingOrchestratorPersonaName, EnvironmentVariable: "LLMBRIDGE_ORCHESTRATOR_PERSONA_NAME", Kind: msg.ServiceSettingKindBehavior, ValueType: msg.ServiceSettingValueTypeString, Default: "Claxon 🦀", Editable: true,
			Description: "The name the home session goes by in the chat. Read when a home session is created; it does not rename the live one."},
		{Key: SettingOrchestratorHomeSessionModelRole, EnvironmentVariable: "LLMBRIDGE_ORCHESTRATOR_HOME_SESSION_MODEL_ROLE", Kind: msg.ServiceSettingKindBehavior, ValueType: msg.ServiceSettingValueTypeModelRole, Default: "best", Editable: true,
			Description: "The model-store role whose first model the home session runs on. Each time the orchestrator reads the session it re-pins the session to that model if it moved."},
		{Key: SettingOrchestratorHomeSessionEffort, EnvironmentVariable: "LLMBRIDGE_ORCHESTRATOR_HOME_SESSION_EFFORT", Kind: msg.ServiceSettingKindBehavior, ValueType: msg.ServiceSettingValueTypeString, Default: "low", Editable: true,
			Description: "The reasoning effort of the home session (Claude Code's --effort: low, medium, high, xhigh, max). The orchestrator re-pins the session to it whenever it differs. Higher effort thinks longer before every answer, which is most of what a turn waits on."},
		{Key: SettingOrchestratorHomeSessionInlineBytes, EnvironmentVariable: "LLMBRIDGE_ORCHESTRATOR_HOME_SESSION_INLINE_BYTES", Kind: msg.ServiceSettingKindBehavior, ValueType: msg.ServiceSettingValueTypeInteger, Default: strconv.Itoa(DefaultOrchestratorHomeSessionInlineBytes), Editable: true,
			Description: "The most bytes of changes the hook puts in a home session turn. Each context part is held to a share of it, and anything past it is cut with a line naming the call that lists the rest, so a turn is never pointed at a file. Claude Code saves a hook output of 10,000 characters or more to a file and shows a 2 KB preview, so raising this past about 9 KB loses the text instead of showing more."},
		{Key: SettingOrchestratorInputStaleAfter, EnvironmentVariable: "LLMBRIDGE_ORCHESTRATOR_INPUT_STALE_AFTER", Kind: msg.ServiceSettingKindBehavior, ValueType: msg.ServiceSettingValueTypeDuration, Default: "5h", Editable: true,
			Description: "How long an input may go unread before GET /orchestrator/input-health calls it stale and answers 503. The orchestrator_sweep task runs every two hours and each sweep reads every input, so the default lets one sweep go missing: a sweep that stops altogether is caught within this time."},
		{Key: SettingOrchestratorHomeSessionDirectory, EnvironmentVariable: "LLMBRIDGE_ORCHESTRATOR_HOME_SESSION_DIRECTORY", Kind: msg.ServiceSettingKindPath, ValueType: msg.ServiceSettingValueTypeString, Default: productiondefaults.OrchestratorHomeSessionDirectory(),
			Description: "The home session's working directory, outside every repo, where the orchestrator writes the persona as CLAUDE.md and the hook in .claude/settings.json. The server cannot move a session, so a home session found running elsewhere is replaced by a new one here and kept as history."},
		{Key: SettingOrchestratorChangelogPath, EnvironmentVariable: "LLMBRIDGE_ORCHESTRATOR_CHANGELOG_PATH", Kind: msg.ServiceSettingKindPath, ValueType: msg.ServiceSettingValueTypeString, Default: productiondefaults.OrchestratorChangelogPath(),
			Description: "The file the persona tells the home session to keep its changelog in: dispatches, completions and decisions, dated, so a new home session has continuity."},
	}
}

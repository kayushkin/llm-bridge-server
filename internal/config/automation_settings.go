package config

import (
	"github.com/kayushkin/llm-bridge/msg"
	"github.com/kayushkin/llm-bridge/servicesettings"
)

// Keys of the scheduler's and rule-store's settings in this server. Both keep
// their records in their modules of database.postgres_url and are served
// under /scheduler/ and /rules/ whatever these say; the two switches say only
// whether this process acts on them, and are stored and read each time the
// work would run. The rest are read once, at start.
const (
	SettingSchedulerRunsEnabled = "scheduler.runs.enabled"
	SettingSchedulerNotesURL    = "scheduler.notes_url"
	// SettingSchedulerAgentJobPrincipalID is the principal every session an
	// agent job starts runs as.
	SettingSchedulerAgentJobPrincipalID = "scheduler.agent_job_principal_id"
	SettingRulesReactorEnabled          = "rules.reactor.enabled"
	SettingRulesSweepInterval           = "rules.sweep_interval"
)

// automationSettingDefinitions declares the settings above.
func automationSettingDefinitions() []servicesettings.Definition {
	return []servicesettings.Definition{
		{Key: SettingSchedulerRunsEnabled, EnvironmentVariable: "LLMBRIDGE_SCHEDULER_RUNS_ENABLED", Kind: msg.ServiceSettingKindBehavior, ValueType: msg.ServiceSettingValueTypeBoolean, Editable: true, Default: "true",
			Description: "Whether this server runs scheduler jobs: a cron tick, run now and an event trigger each check it as they fire. Off, the jobs, holds, runs and stored model roles are still read and written at /scheduler/, no job runs, run now answers 503, and an incoming message that would trigger a job is passed over, not kept for later. Read each time the work would run, so a change applies at once."},
		{Key: SettingSchedulerNotesURL, EnvironmentVariable: "LLMBRIDGE_SCHEDULER_NOTES_URL", Kind: msg.ServiceSettingKindWiring, ValueType: msg.ServiceSettingValueTypeString,
			Description: "The address of notes written into an agent job's prompt, for its agent to read and rewrite the job's workspace at <address>/items/<id>. Empty, the default, is this server's own /notes at listen_address (http://localhost:8160/notes for :8160), so it changes only when an agent reaches this server at another address. It was scheduler.noteboard_url until 2026-11-27, when workspaces stayed in notes and noteboard's todos became issues."},
		{Key: SettingSchedulerAgentJobPrincipalID, EnvironmentVariable: "LLMBRIDGE_SCHEDULER_AGENT_JOB_PRINCIPAL_ID", Kind: msg.ServiceSettingKindBehavior, ValueType: msg.ServiceSettingValueTypeString,
			Description: "The principal (a principal-store id, such as principal_000001) every session an agent job starts runs as, so its agent gets LLM_BRIDGE_PRINCIPAL_TOKEN and LLM_BRIDGE_GATEWAY_URL and reaches what that principal may: the job's workspace in notes and the issues its prompt calls are operator routes, so this is an administrator, normally the operator. The session is created and checked as POST /sessions creates one naming that principal, and its grants decide where it may run. Empty starts sessions as no principal, whose agents hold no token: a job with a workspace then fails its run, naming this setting. Read at start."},
		{Key: SettingRulesReactorEnabled, EnvironmentVariable: "LLMBRIDGE_RULES_REACTOR_ENABLED", Kind: msg.ServiceSettingKindBehavior, ValueType: msg.ServiceSettingValueTypeBoolean, Editable: true, Default: "true",
			Description: "Whether rule-store's reactor decides: it follows this server's sessions, checks every active rule against each change and on the sweep, records each decision and, for a live rule, makes its calls. Off, rules, revisions, activations and runs are still read and written at /rules/, nothing is decided and activate's background check is skipped; changes that arrive while it is off are not decided later. Read each time the work would run, so a change applies at once."},
		{Key: SettingRulesSweepInterval, EnvironmentVariable: "LLMBRIDGE_RULES_SWEEP_INTERVAL", Kind: msg.ServiceSettingKindBehavior, ValueType: msg.ServiceSettingValueTypeDuration, Default: "1m",
			Description: "How often the reactor checks every active rule with a time condition against every session rule-store holds. Read at start."},
	}
}

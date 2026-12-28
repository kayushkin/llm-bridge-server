package config

import (
	"github.com/kayushkin/llm-bridge/msg"
	"github.com/kayushkin/llm-bridge/servicesettings"
)

// The model-store roles the scheduler's own sessions run on are behavior
// settings of the service. It stores them in its database
// (AttachStoredValues), serves them at GET /settings and takes a new value at
// PUT /settings/{key}; ask reads its herald role from there when it starts
// (workers/shared/storedmodelroles). That record is the only source: nothing
// reads a role from its environment or a flag.
//
// The roles of the worker programs the background work tasks run lived here
// until 2026-12-11. They are llm-bridge-server's own settings now
// (workermodelroles names them), and the server's start moves each row it
// finds here under the old key (config.BackgroundWorkModelRolesMovedFromScheduler).
//
// The environment variable of each is read once, to seed the record on the
// first start after the setting exists; after that it is ignored and GET
// /settings says so.

// Keys of the stored model-role settings, as GET /settings names them.
const (
	SettingAgentJobModelRole = "agent_job_model_role"
	SettingHeraldModelRole   = "herald_model_role"
	SettingModelStoreURL     = "model_store_url"
)

// DefaultModelStoreURL is where model-store answers with MODEL_STORE_URL unset.
const DefaultModelStoreURL = "http://localhost:8155"

// The roles the record is seeded with on first start. Neither session named
// a model before it named a role, and both ran on the bridge's per-harness
// default: claude-opus-5-5 on claude_code on 2026-09-30, the first model of
// default.
const (
	DefaultAgentJobModelRole = string(msg.ModelRoleDefault)
	DefaultHeraldModelRole   = string(msg.ModelRoleDefault)
)

// ModelRoleSettingKeys lists every stored model-role setting, for the
// validator that checks a new value with model-store.
var ModelRoleSettingKeys = []string{SettingAgentJobModelRole, SettingHeraldModelRole}

// sessionModelRoleDefinition declares the role a session this repo starts runs
// on. A session is not a one-shot call: llm-bridge-server pins it to the first
// model of the role that its harness can run and never tries another. With no
// harness named it chooses one whose subscription is not used up.
func sessionModelRoleDefinition(key, variable, defaultRole, description string) servicesettings.Definition {
	return servicesettings.Definition{Key: key, EnvironmentVariable: variable, Kind: msg.ServiceSettingKindBehavior, ValueType: msg.ServiceSettingValueTypeModelRole,
		Default: defaultRole, Required: true, Editable: true,
		Description: description + " A model-store role (best, default, balanced, efficient): the session runs on the first of the role's models that its harness can run and stays on it, and is not started when there is none. With no harness named, the first model whose subscription is not used up decides it. Read when each session is started, so a change applies to the next one."}
}

func modelRoleDefinitions() []servicesettings.Definition {
	return []servicesettings.Definition{
		sessionModelRoleDefinition(SettingAgentJobModelRole, "SCHEDULER_AGENT_JOB_MODEL_ROLE", DefaultAgentJobModelRole,
			"The role an agent-type job starts its session on when the job names no model_role of its own."),
		sessionModelRoleDefinition(SettingHeraldModelRole, "SCHEDULER_HERALD_MODEL_ROLE", DefaultHeraldModelRole,
			"The role ask starts a herald-… session on, to relay an alert or question to the user."),
		{Key: SettingModelStoreURL, EnvironmentVariable: "MODEL_STORE_URL", Kind: msg.ServiceSettingKindWiring, ValueType: msg.ServiceSettingValueTypeString, Default: DefaultModelStoreURL,
			Description: "Where model-store answers. A new model role is checked against its GET /api/roles before it is stored, and an agent job's session role against GET /api/roles/{role} before the session starts; while it is down no role can be changed and no agent job starts."},
	}
}

// StoredSettingDefinitions are the settings the scheduler keeps in its own
// records: every model role, editable at PUT /settings/{key}. Where the
// scheduler runs inside llm-bridge-server these are the whole of what its
// GET /settings answers; its addresses and switches are the server's own
// settings there.
func StoredSettingDefinitions() []servicesettings.Definition {
	var stored []servicesettings.Definition
	for _, definition := range modelRoleDefinitions() {
		if definition.Editable {
			stored = append(stored, definition)
		}
	}
	return stored
}

// NewStoredSettingsRegistry describes StoredSettingDefinitions. It reads no
// environment: a role takes its default until a stored value replaces it, so
// the process environment of the server that hosts the scheduler seeds
// nothing.
func NewStoredSettingsRegistry() (*servicesettings.Registry, error) {
	return servicesettings.New(ServiceName, nil, StoredSettingDefinitions(), servicesettings.MapEnvironment(nil))
}

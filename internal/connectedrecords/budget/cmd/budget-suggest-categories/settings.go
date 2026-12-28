package main

import (
	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/recordsaccess"
	"github.com/kayushkin/llm-bridge/msg"
	"github.com/kayushkin/llm-bridge/servicesettings"
)

const commandName = "budget-suggest-categories"

// ownedPrefix is this command's own. A set variable carrying it that the
// definitions below do not name stops the run.
const ownedPrefix = "BUDGET_SUGGEST_"

// budget-store and the operations both answer inside llm-bridge-server,
// reached through recordsaccess's three settings: LLM_BRIDGE_URL,
// LLM_BRIDGE_SERVICE_PRINCIPAL_TOKEN (the operations run as that service
// principal) and LLM_BRIDGE_RECORDS_OWNER_PRINCIPAL_ID (whose books).
const (
	settingOrganizationID  = "organization_id"
	settingModelRole       = "model_role"
	settingSecondModelRole = "second_model_role"
)

func settingDefinitions() []servicesettings.Definition {
	return append(recordsaccess.SettingDefinitions(), []servicesettings.Definition{
		{Key: settingOrganizationID, EnvironmentVariable: "BUDGET_SUGGEST_ORGANIZATION_ID", Kind: msg.ServiceSettingKindWiring, ValueType: msg.ServiceSettingValueTypeString, Required: true,
			Description: "The principal-store group the model calls are made for; its budget and grants apply."},
		{Key: settingModelRole, EnvironmentVariable: "BUDGET_SUGGEST_MODEL_ROLE", Kind: msg.ServiceSettingKindBehavior, ValueType: msg.ServiceSettingValueTypeString, Default: "transaction-categorizer",
			Description: "The model-store role that categorizes. The receipt records which model answered."},
		{Key: settingSecondModelRole, EnvironmentVariable: "BUDGET_SUGGEST_SECOND_MODEL_ROLE", Kind: msg.ServiceSettingKindBehavior, ValueType: msg.ServiceSettingValueTypeString, Default: "transaction-second-categorizer",
			Description: "The model-store role -recheck asks beside the first, on its own; it should hold another maker's model."},
	}...)
}

func newSettingsRegistry(environment servicesettings.Environment) (*servicesettings.Registry, error) {
	return servicesettings.New(commandName, []string{ownedPrefix}, settingDefinitions(), environment)
}

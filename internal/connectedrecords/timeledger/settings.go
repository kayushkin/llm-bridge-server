package timeledger

import (
	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/recordsaccess"
	"github.com/kayushkin/llm-bridge/servicesettings"
)

// The store has no settings of its own: it runs inside llm-bridge-server,
// whose settings say where its Postgres is. What is declared here is the
// commands'. Every one reaches the time ledger, and every other store it
// reads in the bridge (calendar, locations, photos, messages, budget, online
// activity, and model-store's prices), under llm-bridge-server's address with
// an administrator's bridge credential and the owner whose ledger it works
// on: recordsaccess's three settings, LLM_BRIDGE_URL,
// LLM_BRIDGE_SERVICE_PRINCIPAL_TOKEN and LLM_BRIDGE_RECORDS_OWNER_PRINCIPAL_ID.
// time-ledger-review asks its model through the bridge's POST /oneshot with
// the same credential. discord-signup-store and event-store do not run in the
// bridge, and a command takes their addresses as flags.

// ReviewName is time-ledger-review's name in its settings and its model
// calls.
const ReviewName = "time-ledger-review"

// CommandSettingDefinitions declares every environment variable a command
// reads.
func CommandSettingDefinitions() []servicesettings.Definition {
	return recordsaccess.SettingDefinitions()
}

// NewCommandSettingsRegistry reads command's settings. It owns no prefix:
// LLM_BRIDGE_ is read by every program that calls the bridge.
func NewCommandSettingsRegistry(command string, environment servicesettings.Environment) (*servicesettings.Registry, error) {
	return servicesettings.New(command, nil, CommandSettingDefinitions(), environment)
}

// OpenCommandAccess reads command's settings from the process environment
// and opens recordsaccess with them, so every call to the bridge from then on
// carries the credential and the owner.
func OpenCommandAccess(command string) (recordsaccess.Access, error) {
	settings, err := NewCommandSettingsRegistry(command, servicesettings.ProcessEnvironment())
	if err != nil {
		return recordsaccess.Access{}, err
	}
	return recordsaccess.Open(settings)
}

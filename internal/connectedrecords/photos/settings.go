package photos

import (
	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/recordsaccess"
	"github.com/kayushkin/llm-bridge/servicesettings"
)

// photo-store runs inside llm-bridge-server, whose settings are its own, and
// listens on nothing of its own. What is declared here is the settings of the
// HTTP client commands (photo-import, photo-import-messages,
// photo-import-facebook, photo-describe, photo-match-people, photo-group-faces,
// photo-guess-face-groups). Every one reaches photo-store, and every other
// store it reads (journal, messages, people, model-store and multichat),
// under llm-bridge-server's address, with an administrator's bridge
// credential and the owner whose photos it works on: recordsaccess's three
// settings, LLM_BRIDGE_URL, LLM_BRIDGE_SERVICE_PRINCIPAL_TOKEN and
// LLM_BRIDGE_RECORDS_OWNER_PRINCIPAL_ID. The model calls go to the same
// bridge with the same credential.

// CommandSettingDefinitions declares every environment variable a command
// reads.
func CommandSettingDefinitions() []servicesettings.Definition {
	return recordsaccess.SettingDefinitions()
}

// NewCommandSettingsRegistry reads command's settings. It owns no prefix: the
// variables it reads are every bridge client's.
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

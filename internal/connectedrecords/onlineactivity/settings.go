package onlineactivity

import (
	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/recordsaccess"
	"github.com/kayushkin/llm-bridge/servicesettings"
)

// The store runs inside llm-bridge-server and reads no settings of its own:
// its records are in the server's Postgres (database.postgres_url) and its
// attachment bytes in the server's file-store. What is left here are the
// settings of activity-import-google, which posts to the store over HTTP at
// the bridge's /online-activity address, with an administrator's bridge
// credential and the owner whose activity it imports: recordsaccess's three
// settings, LLM_BRIDGE_URL, LLM_BRIDGE_SERVICE_PRINCIPAL_TOKEN and
// LLM_BRIDGE_RECORDS_OWNER_PRINCIPAL_ID.

// ImportGoogleSettingDefinitions declares every environment variable
// activity-import-google reads.
func ImportGoogleSettingDefinitions() []servicesettings.Definition {
	return recordsaccess.SettingDefinitions()
}

// NewImportGoogleSettingsRegistry reads activity-import-google's settings. It
// owns no prefix.
func NewImportGoogleSettingsRegistry(environment servicesettings.Environment) (*servicesettings.Registry, error) {
	return servicesettings.New("activity-import-google", nil, ImportGoogleSettingDefinitions(), environment)
}

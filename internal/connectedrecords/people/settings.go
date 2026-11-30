package people

import (
	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/recordsaccess"
	"github.com/kayushkin/llm-bridge/servicesettings"
)

// people-store runs inside llm-bridge-server, whose settings it shares, so it
// declares none of its own. What is declared here is the settings of its two
// importers, which are HTTP clients of its routes and run on their own. Both
// reach people-store (and multichat) under llm-bridge-server's address, with
// an administrator's bridge credential and the owner whose address book they
// fill: recordsaccess's three settings, LLM_BRIDGE_URL,
// LLM_BRIDGE_SERVICE_PRINCIPAL_TOKEN and LLM_BRIDGE_RECORDS_OWNER_PRINCIPAL_ID.

// The multichat importer, cmd/people-import-multichat, runs from a shell or a
// scheduler job whose environment carries many other services' variables, so
// its registry owns no prefix.

// ImporterName is the importer's name in its settings errors.
const ImporterName = "people-import-multichat"

// ImporterSettingDefinitions declares every environment variable the importer
// reads.
func ImporterSettingDefinitions() []servicesettings.Definition {
	return recordsaccess.SettingDefinitions()
}

// NewImporterSettingsRegistry reads the importer's settings from environment.
func NewImporterSettingsRegistry(environment servicesettings.Environment) (*servicesettings.Registry, error) {
	return servicesettings.New(ImporterName, nil, ImporterSettingDefinitions(), environment)
}

// The Google Contacts importer, cmd/people-import-contacts, reads vCard files
// named on its command line and writes only to people-store. Like the
// multichat importer it owns no prefix.

// ContactsImporterName is the Google Contacts importer's name in its settings
// errors.
const ContactsImporterName = "people-import-contacts"

// ContactsImporterSettingDefinitions declares every environment variable the
// Google Contacts importer reads.
func ContactsImporterSettingDefinitions() []servicesettings.Definition {
	return recordsaccess.SettingDefinitions()
}

// NewContactsImporterSettingsRegistry reads the Google Contacts importer's
// settings from environment.
func NewContactsImporterSettingsRegistry(environment servicesettings.Environment) (*servicesettings.Registry, error) {
	return servicesettings.New(ContactsImporterName, nil, ContactsImporterSettingDefinitions(), environment)
}

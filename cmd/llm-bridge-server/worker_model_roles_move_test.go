package main

import (
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/config"
	"github.com/kayushkin/llm-bridge/servicesettings"
)

type mapStoredSettings map[string]string

func (values mapStoredSettings) Load() (map[string]string, error) { return values, nil }
func (values mapStoredSettings) Save(key, value string) error {
	values[key] = value
	return nil
}
func (values mapStoredSettings) Delete(key string) error {
	delete(values, key)
	return nil
}

// A worker program's role the scheduler stored moves to the server's own
// setting and leaves the scheduler, once; a key the scheduler never stored
// keeps the server's default, and the scheduler's own roles stay.
func TestTheSchedulersWorkerModelRolesMoveToTheServerOnce(t *testing.T) {
	settings, err := config.NewSettingsRegistry(servicesettings.MapEnvironment(nil))
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.AttachStoredValues(mapStoredSettings{}, nil); err != nil {
		t.Fatal(err)
	}
	scheduler := mapStoredSettings{"kanban_scoper_model_role": "best", "herald_model_role": "efficient"}
	if err := moveWorkerModelRolesToServerSettings(scheduler, settings); err != nil {
		t.Fatal(err)
	}
	if got := settings.ModelRole(config.SettingBackgroundWorkKanbanScoperModelRole); got != "best" {
		t.Errorf("the scoper's role is %q, want the one the scheduler held", got)
	}
	if got := settings.ModelRole(config.SettingBackgroundWorkEmailClassifierMergeModelRole); got != "balanced" {
		t.Errorf("a role the scheduler never stored is %q, want its default", got)
	}
	if _, kept := scheduler["kanban_scoper_model_role"]; kept {
		t.Error("the scheduler still holds the moved role")
	}
	if scheduler["herald_model_role"] != "efficient" {
		t.Error("the scheduler's own role moved")
	}
	if err := settings.Set(config.SettingBackgroundWorkKanbanScoperModelRole, "default"); err != nil {
		t.Fatal(err)
	}
	if err := moveWorkerModelRolesToServerSettings(scheduler, settings); err != nil {
		t.Fatal(err)
	}
	if got := settings.ModelRole(config.SettingBackgroundWorkKanbanScoperModelRole); got != "default" {
		t.Errorf("a second start moved the role again: %q", got)
	}
}

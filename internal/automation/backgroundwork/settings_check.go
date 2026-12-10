package backgroundwork

import (
	"errors"
	"fmt"
	"slices"

	"github.com/kayushkin/llm-bridge/msg"
	"github.com/kayushkin/llm-bridge/servicesettings"
)

// CheckSettings refuses a registry whose tasks name a setting definitions does
// not declare, or switch on a setting of the wrong type: a row would show a
// setting the server has never heard of, and a switch the page could not
// draw. A task switched by a setting names that setting among its
// SettingKeys too, so its row shows it.
func (registry *Registry) CheckSettings(definitions []servicesettings.Definition) error {
	declared := make(map[string]servicesettings.Definition, len(definitions))
	for _, definition := range definitions {
		declared[definition.Key] = definition
	}
	var problems []error
	for _, task := range registry.tasks {
		for _, key := range task.SettingKeys {
			if _, found := declared[key]; !found {
				problems = append(problems, fmt.Errorf("task %q reads setting %q, which this server does not declare", task.Key, key))
			}
		}
		if task.EnabledSettingKey == "" {
			continue
		}
		definition, found := declared[task.EnabledSettingKey]
		if !found {
			problems = append(problems, fmt.Errorf("task %q is switched by setting %q, which this server does not declare", task.Key, task.EnabledSettingKey))
			continue
		}
		if !slices.Contains(task.SettingKeys, task.EnabledSettingKey) {
			problems = append(problems, fmt.Errorf("task %q is switched by setting %q but does not list it among its settings", task.Key, task.EnabledSettingKey))
		}
		wantType := map[SwitchedBy]msg.ServiceSettingValueType{
			SwitchedBySetting:   msg.ServiceSettingValueTypeBoolean,
			SwitchedByModelRole: msg.ServiceSettingValueTypeModelRole,
		}[task.SwitchedBy]
		if definition.ValueType != wantType {
			problems = append(problems, fmt.Errorf("task %q is switched by %s %q, which is a %s setting, not %s",
				task.Key, task.SwitchedBy, task.EnabledSettingKey, definition.ValueType, wantType))
		}
	}
	if len(problems) > 0 {
		return fmt.Errorf("background work: %w", errors.Join(problems...))
	}
	return nil
}

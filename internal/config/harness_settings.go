package config

import (
	"strings"

	"github.com/kayushkin/llm-bridge/msg"
	"github.com/kayushkin/llm-bridge/servicesettings"
)

// DefaultSessionHarness applies when the creator has not chosen a harness or instance.
const DefaultSessionHarness = msg.HarnessCodex

// HarnessesWithSessionFileSwitches are the harnesses whose session files the
// server reads on its own: the harnesses whose wrapper reports changed
// sessions (harnesscatalog's report_changed_sessions capability). Each has a
// stored switch, SettingExternalActivityEnabled. The capability list is the
// one that decides which harnesses the watcher asks; this list exists because
// every stored setting is declared here, and harnesscatalog imports this
// package. harnesstasks' tests hold the two lists equal, and the background
// work registry refuses to start on a harness whose switch is not declared.
var HarnessesWithSessionFileSwitches = []msg.Harness{msg.HarnessClaudeCode, msg.HarnessCodex, msg.HarnessDevin}

// SettingExternalActivityEnabled is the key of the stored switch that lets
// the server read a harness's session files on its own: the external
// activity watcher's passes, the discovery they drive and startup discovery,
// and for Codex the history sync of a discovered session.
func SettingExternalActivityEnabled(harness msg.Harness) string {
	return "external_activity." + string(harness) + ".enabled"
}

// harnessSettingDefinitions declares the switch of each harness in
// HarnessesWithSessionFileSwitches.
func harnessSettingDefinitions() []servicesettings.Definition {
	definitions := make([]servicesettings.Definition, 0, len(HarnessesWithSessionFileSwitches))
	for _, harness := range HarnessesWithSessionFileSwitches {
		name := "harness " + string(harness)
		definitions = append(definitions, servicesettings.Definition{
			Key:                 SettingExternalActivityEnabled(harness),
			EnvironmentVariable: "LLMBRIDGE_EXTERNAL_ACTIVITY_" + strings.ToUpper(string(harness)) + "_ENABLED",
			Kind:                msg.ServiceSettingKindBehavior,
			ValueType:           msg.ServiceSettingValueTypeBoolean,
			Editable:            true,
			Default:             "true",
			Description: "Whether the server reads the session files of " + name + " on its own: each pass of the external activity watcher asks its wrapper which sessions changed " +
				"and brings those run outside the bridge into the session list, and startup discovery records them. " +
				"Off, a session of " + name + " run in a terminal does not reach the session list" + codexHistorySyncNote(harness) +
				". Read at each pass, so a change applies at the next one; turned back on, the next pass asks for every change since the last pass that read " + name + ".",
		})
	}
	return definitions
}

// codexHistorySyncNote is what the switch also stops for Codex: the history
// sync of a discovered session when it is read or watched.
func codexHistorySyncNote(harness msg.Harness) string {
	if harness != msg.HarnessCodex {
		return ""
	}
	return ", and a discovered Codex session shows the history the bridge already holds, since its rollout file is not read again when the session is opened or watched"
}

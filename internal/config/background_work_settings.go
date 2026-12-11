package config

import (
	"github.com/kayushkin/llm-bridge-server/internal/productiondefaults"
	"github.com/kayushkin/llm-bridge/msg"
	"github.com/kayushkin/llm-bridge/servicesettings"
)

// SettingBackgroundWorkProgramsDirectory is the folder the background work
// tasks that run an installed program (internal/automation/backgroundwork/
// workerprograms) find their program in.
const SettingBackgroundWorkProgramsDirectory = "background_work.programs_directory"

// backgroundWorkSettingDefinitions declares the settings above, and the
// arguments of the tasks that run a program (background_work_program_settings.go).
func backgroundWorkSettingDefinitions() []servicesettings.Definition {
	return append([]servicesettings.Definition{
		{Key: SettingBackgroundWorkProgramsDirectory, EnvironmentVariable: "LLMBRIDGE_BACKGROUND_WORK_PROGRAMS_DIRECTORY", Kind: msg.ServiceSettingKindPath, ValueType: msg.ServiceSettingValueTypeString, Default: productiondefaults.JobProgramsDirectory(),
			Description: "The folder deploy.sh installs the job programs and scripts into (scripts/job-programs.txt and scripts/job-scripts.txt), built from the same commit as this server. Every background work task that runs a program — the reminder coordinator, the spend-ceiling guard, the overdue predictions sweep, model-poll, the harness tool review and the program tasks — runs it from here, and the reminder coordinator's nudges run ask from here. Read at start."},
	}, backgroundWorkProgramSettingDefinitions()...)
}

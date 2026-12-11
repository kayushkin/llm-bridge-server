package workerprograms

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/executor"
	"github.com/kayushkin/llm-bridge-server/internal/config"
)

// The variables a run sets in the program's environment, beside the server's
// own environment without its secrets.
const (
	bridgeURLVariable                   = "LLM_BRIDGE_URL"
	bridgeServicePrincipalTokenVariable = "LLM_BRIDGE_SERVICE_PRINCIPAL_TOKEN"
	startSessionsAsPrincipalIDVariable  = "LLM_BRIDGE_START_SESSIONS_AS_PRINCIPAL_ID"
	askProgramVariable                  = "ASK_BIN"
	askProgramFileName                  = "ask"
)

// run runs the task's program once, as the task's principal. The output is
// what the program wrote to stdout and stderr together; a program that
// exits non-zero, or is killed when ctx ends, is an error whose text is that
// output followed by why.
func (programs *Programs) run(ctx context.Context, program workerProgram) (string, error) {
	programsDirectory := programs.dependencies.ProgramsDirectory()
	path := filepath.Join(programsDirectory, program.fileName)
	if err := checkProgramIsInstalled(programsDirectory, program.fileName); err != nil {
		return "", err
	}
	startSessionsAs := ""
	if program.startsSessions {
		startSessionsAs = programs.dependencies.StartSessionsAsPrincipalID()
		if startSessionsAs == "" {
			return "", fmt.Errorf("%s starts sessions through ask, and %s is not set: name the principal they run as (normally the operator)",
				program.fileName, config.SettingSchedulerAgentJobPrincipalID)
		}
	}
	held, err := programs.tokenForRun(ctx, program.taskKey)
	if err != nil {
		return "", err
	}
	environment := programs.environmentAdditions(program, programsDirectory, held.token, startSessionsAs)
	output, err := executor.RunProgramInItsOwnProcessGroup(ctx, path, nil, environment)
	if err != nil {
		if output != "" && output[len(output)-1] != '\n' {
			output += "\n"
		}
		return "", fmt.Errorf("%s%s: %w", output, program.fileName, err)
	}
	return output, nil
}

// environmentAdditions are the NAME=value pairs a run of the program sets:
// this server's address and the task's token, the principal its sessions run
// as when it starts any, and the ask beside it when it runs ask.
func (programs *Programs) environmentAdditions(program workerProgram, programsDirectory, token, startSessionsAs string) []string {
	environment := []string{
		bridgeURLVariable + "=" + programs.dependencies.ServerURL(),
		bridgeServicePrincipalTokenVariable + "=" + token,
	}
	if program.startsSessions {
		environment = append(environment, startSessionsAsPrincipalIDVariable+"="+startSessionsAs)
	}
	if program.usesAsk {
		environment = append(environment, askProgramVariable+"="+filepath.Join(programsDirectory, askProgramFileName))
	}
	return environment
}

// checkProgramIsInstalled refuses a run whose program is not an executable
// file in an absolute folder, naming the folder and the setting, before any
// token is issued for it.
func checkProgramIsInstalled(programsDirectory, fileName string) error {
	if !filepath.IsAbs(programsDirectory) {
		return fmt.Errorf("%s is %q, not an absolute path, so %s cannot be found", config.SettingBackgroundWorkProgramsDirectory, programsDirectory, fileName)
	}
	path := filepath.Join(programsDirectory, fileName)
	information, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%s is not installed: %s holds no %s. deploy.sh installs it there; %s names another folder",
			fileName, programsDirectory, fileName, config.SettingBackgroundWorkProgramsDirectory)
	}
	if err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	if information.IsDir() || information.Mode().Perm()&0o111 == 0 {
		return fmt.Errorf("%s is not an executable file", path)
	}
	return nil
}

// Problem says why the task's next run would fail before its program starts,
// or "" when nothing stops it: the program is not installed, or it starts
// sessions and nothing names the principal they run as. It is the task's
// row problem on the Background work page.
func (programs *Programs) Problem(taskKey string) string {
	if task, isProgramTask := programTaskOfKey(taskKey); isProgramTask {
		return strings.Join(programs.programTaskProblems(task), "; ")
	}
	program, known := workerProgramOfTask(taskKey)
	if !known {
		return fmt.Sprintf("%q is no worker program's task", taskKey)
	}
	if err := checkProgramIsInstalled(programs.dependencies.ProgramsDirectory(), program.fileName); err != nil {
		return err.Error()
	}
	if program.startsSessions && programs.dependencies.StartSessionsAsPrincipalID() == "" {
		return fmt.Sprintf("%s starts sessions through ask, and %s is not set", program.fileName, config.SettingSchedulerAgentJobPrincipalID)
	}
	return ""
}

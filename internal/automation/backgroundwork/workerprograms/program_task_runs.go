package workerprograms

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/executor"
	"github.com/kayushkin/llm-bridge-server/internal/childprocessenv"
	"github.com/kayushkin/llm-bridge-server/internal/config"
)

// The variables a program task's run sets beside the ones every worker
// program gets.
const (
	recordsOwnerPrincipalIDVariable = "LLM_BRIDGE_RECORDS_OWNER_PRINCIPAL_ID"
	authStoreURLVariable            = "AUTH_STORE_URL"
	authStoreTokenVariable          = "AUTH_STORE_TOKEN"
)

// programInvocation is one start of one program.
type programInvocation struct {
	path        string
	arguments   []string
	environment []string
	// label names the program and its arguments in the run's output.
	label string
}

// runProgramTask runs the task's steps in order, as the task's principal.
// A step that runs once per item runs every item and then fails if any did;
// any other failure ends the run there. When the run starts more than one
// program, each one's output follows a line naming it.
func (programs *Programs) runProgramTask(ctx context.Context, task programTask) (string, error) {
	if problems := programs.programTaskProblems(task); len(problems) > 0 {
		return "", errors.New(strings.Join(problems, "; "))
	}
	held, err := programs.tokenForRun(ctx, task.taskKey)
	if err != nil {
		return "", err
	}
	values := programs.settingValues()
	taskEnvironment := programs.programTaskEnvironment(task, held.token, values)
	var dashToken string
	if task.readsDashToken() {
		if dashToken, err = programs.dependencies.DashToken(ctx); err != nil {
			return "", fmt.Errorf("read dash's token from its running unit: %w", err)
		}
	}
	var stepsInvocations [][]programInvocation
	total := 0
	for _, step := range task.steps {
		invocations, err := programs.stepInvocations(step, values, taskEnvironment, dashToken)
		if err != nil {
			return "", err
		}
		stepsInvocations = append(stepsInvocations, invocations)
		total += len(invocations)
	}
	var output strings.Builder
	for _, invocations := range stepsInvocations {
		var failures []string
		for _, invocation := range invocations {
			if total > 1 {
				fmt.Fprintf(&output, "== %s ==\n", invocation.label)
			}
			text, err := executor.RunProgramInItsOwnProcessGroup(ctx, invocation.path, invocation.arguments, invocation.environment)
			output.WriteString(text)
			if text != "" && !strings.HasSuffix(text, "\n") {
				output.WriteString("\n")
			}
			if err != nil {
				failures = append(failures, fmt.Sprintf("%s: %v", invocation.label, err))
			}
		}
		if len(failures) > 0 {
			return "", fmt.Errorf("%s%s", output.String(), strings.Join(failures, "; "))
		}
	}
	return output.String(), nil
}

func (task programTask) readsDashToken() bool {
	for _, step := range task.steps {
		for _, argument := range step.arguments {
			if _, reads := argument.(dashTokenVariable); reads {
				return true
			}
		}
	}
	return false
}

// programTaskEnvironment is what every program of the task gets: this
// server's address and the task's token, and what the task's programs need
// beside them.
func (programs *Programs) programTaskEnvironment(task programTask, token string, values map[string]string) []string {
	environment := []string{
		bridgeURLVariable + "=" + programs.dependencies.ServerURL(),
		bridgeServicePrincipalTokenVariable + "=" + token,
	}
	if task.startsSessions {
		environment = append(environment, startSessionsAsPrincipalIDVariable+"="+programs.dependencies.StartSessionsAsPrincipalID())
	}
	if task.actsForRecordsOwner {
		environment = append(environment, recordsOwnerPrincipalIDVariable+"="+values[config.SettingBackgroundWorkRecordsOwnerPrincipalID])
	}
	if task.readsAuthStore {
		environment = append(environment,
			authStoreURLVariable+"="+programs.dependencies.Settings.String(config.SettingAuthStoreURL),
			authStoreTokenVariable+"="+programs.dependencies.Settings.String(config.SettingAuthStoreToken))
	}
	if task.programsDirectoryOnPath {
		environment = append(environment, "PATH="+programs.dependencies.ProgramsDirectory()+string(os.PathListSeparator)+searchPathEveryProgramGets())
	}
	return environment
}

// searchPathEveryProgramGets is the PATH a program would get without the
// task's own: the one in the environment every child of this server starts
// from. The last entry wins, as it does when the program starts.
func searchPathEveryProgramGets() string {
	searchPath := ""
	for _, entry := range childprocessenv.EnvironmentWithoutServerSecrets() {
		if value, isSearchPath := strings.CutPrefix(entry, "PATH="); isSearchPath {
			searchPath = value
		}
	}
	return searchPath
}

// stepInvocations answers the starts one step makes: one, or one per item
// of its list setting.
func (programs *Programs) stepInvocations(step programStep, values map[string]string, taskEnvironment []string, dashToken string) ([]programInvocation, error) {
	environment := append([]string(nil), taskEnvironment...)
	var arguments []string
	var perItem *perItemSettingFlag
	for _, argument := range step.arguments {
		switch argument := argument.(type) {
		case fixedFlag:
			arguments = append(arguments, argument.flag)
		case settingFlag:
			if value := values[argument.settingKey]; value != "" {
				arguments = append(arguments, argument.flag, value)
			}
		case listSettingFlag:
			for _, item := range splitSettingList(values[argument.settingKey]) {
				arguments = append(arguments, argument.flag, item)
			}
		case perItemSettingFlag:
			perItem = &argument
		case dateSettingFlag:
			if value := values[argument.settingKey]; value != "" {
				day, err := dayOfDateSetting(value, programs.now())
				if err != nil {
					return nil, fmt.Errorf("%s: %w", argument.settingKey, err)
				}
				arguments = append(arguments, argument.flag, day)
			}
		case serverSettingFlag:
			arguments = append(arguments, argument.flag, values[argument.settingKey])
		case serverAddressFlag:
			arguments = append(arguments, argument.flag, programs.dependencies.ServerURL()+argument.path)
		case positionalSetting:
			if value := values[argument.settingKey]; value != "" {
				arguments = append(arguments, value)
			}
		case seededVariable:
			if value := values[argument.settingKey]; value != "" {
				environment = append(environment, argument.name+"="+value)
			}
		case serverSettingVariable:
			environment = append(environment, argument.name+"="+values[argument.settingKey])
		case serverAddressVariable:
			environment = append(environment, argument.name+"="+programs.dependencies.ServerURL()+argument.path)
		case dashTokenVariable:
			environment = append(environment, dashTokenVariableName+"="+dashToken)
		}
	}
	programsDirectory := programs.dependencies.ProgramsDirectory()
	invocationOf := func(itemArguments []string) programInvocation {
		ownArguments := append(append([]string(nil), itemArguments...), arguments...)
		label := strings.TrimSpace(step.fileName + " " + strings.Join(ownArguments, " "))
		path := filepath.Join(programsDirectory, step.fileName)
		allArguments := ownArguments
		if step.interpreterSettingKey != "" {
			allArguments = append(append(append([]string(nil), step.interpreterFlags...), path), ownArguments...)
			path = values[step.interpreterSettingKey]
		}
		if step.niceness > 0 {
			allArguments = append([]string{"-n", strconv.Itoa(step.niceness), path}, allArguments...)
			path = "nice"
		}
		return programInvocation{path: path, arguments: allArguments, environment: environment, label: label}
	}
	if perItem == nil {
		return []programInvocation{invocationOf(nil)}, nil
	}
	var invocations []programInvocation
	for _, item := range splitSettingList(values[perItem.settingKey]) {
		invocations = append(invocations, invocationOf([]string{perItem.flag, item}))
	}
	return invocations, nil
}

func splitSettingList(text string) []string {
	var items []string
	for _, item := range strings.Split(text, ",") {
		if item = strings.TrimSpace(item); item != "" {
			items = append(items, item)
		}
	}
	return items
}

var dateOffsetPattern = regexp.MustCompile(`^([+-]\d+) (day|days|week|weeks|month|months|year|years)$`)

// dayOfDateSetting answers the day a date setting names on the day of now:
// the date itself, or now moved by its offset, in the server's time zone.
func dayOfDateSetting(value string, now time.Time) (string, error) {
	if literalDatePattern.MatchString(value) {
		if _, err := time.Parse(time.DateOnly, value); err != nil {
			return "", fmt.Errorf("%q is not a date: %w", value, err)
		}
		return value, nil
	}
	match := dateOffsetPattern.FindStringSubmatch(value)
	if match == nil {
		return "", fmt.Errorf("%q is neither a date such as 2006-01-02 nor an offset such as -60 days", value)
	}
	count, err := strconv.Atoi(match[1])
	if err != nil {
		return "", fmt.Errorf("%q: %w", value, err)
	}
	switch strings.TrimSuffix(match[2], "s") {
	case "day":
		now = now.AddDate(0, 0, count)
	case "week":
		now = now.AddDate(0, 0, 7*count)
	case "month":
		now = now.AddDate(0, count, 0)
	case "year":
		now = now.AddDate(count, 0, 0)
	}
	return now.Format(time.DateOnly), nil
}

func (programs *Programs) now() time.Time {
	if programs.dependencies.Now != nil {
		return programs.dependencies.Now()
	}
	return time.Now()
}

// programTaskProblems says what stops the task's next run before any program
// starts: a program or interpreter that is not installed, a setting it
// cannot do without that is empty, or arguments the server could not keep
// when it took the task's shell jobs over.
func (programs *Programs) programTaskProblems(task programTask) []string {
	var problems []string
	if refusal := programs.seedRefusal(task.taskKey); refusal != "" {
		problems = append(problems, "The server could not keep the arguments of the shell jobs this task replaces, so it did not take them over: "+refusal)
	}
	if programs.dependencies.Settings == nil {
		return append(problems, "this server has no settings registry, which holds the task's arguments")
	}
	values := programs.settingValues()
	programsDirectory := programs.dependencies.ProgramsDirectory()
	empty := func(key, why string) {
		if values[key] == "" {
			problems = append(problems, fmt.Sprintf("%s is empty: %s", key, why))
		}
	}
	for _, step := range task.steps {
		problems = append(problems, programs.stepProblems(step, values, programsDirectory)...)
	}
	if task.startsSessions && programs.dependencies.StartSessionsAsPrincipalID() == "" {
		problems = append(problems, fmt.Sprintf("its programs start sessions, and %s is not set", config.SettingSchedulerAgentJobPrincipalID))
	}
	if task.actsForRecordsOwner {
		empty(config.SettingBackgroundWorkRecordsOwnerPrincipalID, "it names whose records the programs work on")
	}
	if task.readsAuthStore {
		if programs.dependencies.Settings.String(config.SettingAuthStoreURL) == "" || programs.dependencies.Settings.String(config.SettingAuthStoreToken) == "" {
			problems = append(problems, fmt.Sprintf("its program reads a credential from auth-store, and %s or %s is not set", config.SettingAuthStoreURL, config.SettingAuthStoreToken))
		}
	}
	return problems
}

// stepProblems says what stops one step: its program or interpreter not
// installed, or a setting it cannot do without.
func (programs *Programs) stepProblems(step programStep, values map[string]string, programsDirectory string) []string {
	var problems []string
	if step.interpreterSettingKey != "" {
		if err := checkScriptIsInstalled(programsDirectory, step.fileName); err != nil {
			problems = append(problems, err.Error())
		}
		if interpreter := values[step.interpreterSettingKey]; interpreter == "" {
			problems = append(problems, fmt.Sprintf("%s is empty: it names the interpreter that runs %s", step.interpreterSettingKey, step.fileName))
		} else if err := checkExecutableFile(interpreter); err != nil {
			problems = append(problems, fmt.Sprintf("%s: %v", step.interpreterSettingKey, err))
		}
	} else if err := checkProgramIsInstalled(programsDirectory, step.fileName); err != nil {
		problems = append(problems, err.Error())
	}
	for _, argument := range step.arguments {
		if problem := programs.argumentProblem(step, argument, values); problem != "" {
			problems = append(problems, problem)
		}
	}
	return problems
}

// argumentProblem says what is wrong with the setting one argument reads,
// or nothing.
func (programs *Programs) argumentProblem(step programStep, argument stepArgument, values map[string]string) string {
	emptyBecause := func(key, why string) string {
		if values[key] == "" {
			return fmt.Sprintf("%s is empty: %s", key, why)
		}
		return ""
	}
	switch argument := argument.(type) {
	case settingFlag:
		if argument.required {
			return emptyBecause(argument.settingKey, step.fileName+" needs "+argument.flag)
		}
	case perItemSettingFlag:
		return emptyBecause(argument.settingKey, step.fileName+" runs once for each item, and there are none")
	case positionalSetting:
		if argument.required {
			return emptyBecause(argument.settingKey, step.fileName+" needs it")
		}
	case seededVariable:
		if argument.required {
			return emptyBecause(argument.settingKey, step.fileName+" needs "+argument.name)
		}
	case serverSettingFlag:
		return emptyBecause(argument.settingKey, step.fileName+" needs "+argument.flag)
	case serverSettingVariable:
		return emptyBecause(argument.settingKey, step.fileName+" needs "+argument.name)
	case dateSettingFlag:
		if value := values[argument.settingKey]; value != "" {
			if _, err := dayOfDateSetting(value, programs.now()); err != nil {
				return fmt.Sprintf("%s: %v", argument.settingKey, err)
			}
		}
	case fixedFlag, listSettingFlag, serverAddressFlag, serverAddressVariable, dashTokenVariable:
		// Nothing a person sets can stop these: an empty list passes no
		// flag, and the server supplies the rest itself.
	}
	return ""
}

// checkScriptIsInstalled refuses a run whose script is not a file in the
// programs directory. An interpreter runs it, so it need not be executable.
func checkScriptIsInstalled(programsDirectory, fileName string) error {
	if !filepath.IsAbs(programsDirectory) {
		return fmt.Errorf("%s is %q, not an absolute path, so %s cannot be found", config.SettingBackgroundWorkProgramsDirectory, programsDirectory, fileName)
	}
	information, err := os.Stat(filepath.Join(programsDirectory, fileName))
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%s is not installed: %s holds no %s. deploy.sh installs it there", fileName, programsDirectory, fileName)
	}
	if err != nil {
		return err
	}
	if !information.Mode().IsRegular() {
		return fmt.Errorf("%s is not a file", filepath.Join(programsDirectory, fileName))
	}
	return nil
}

// checkExecutableFile refuses a path that is not an executable file.
func checkExecutableFile(path string) error {
	if !filepath.IsAbs(path) {
		resolved, err := exec.LookPath(path)
		if err != nil {
			return fmt.Errorf("%q is not an absolute path, and no program of that name is on PATH", path)
		}
		path = resolved
	}
	information, err := os.Stat(path)
	if err != nil {
		return err
	}
	if information.IsDir() || information.Mode().Perm()&0o111 == 0 {
		return fmt.Errorf("%s is not an executable file", path)
	}
	return nil
}

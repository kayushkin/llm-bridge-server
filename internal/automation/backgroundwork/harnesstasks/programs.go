package harnesstasks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/executor"
	"github.com/kayushkin/llm-bridge-server/internal/harnesscatalog"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

// commandLineProgram is the program a harness's wrapper runs, and how its
// updater learns of and installs the newest release. A program left behind
// matters: an old Claude Code or Codex shows a blocking update screen when it
// starts in a terminal, and a keystroke sent into that screen answers it (on
// 2026-10-20 a live test's typing ran Codex's own self-update that way).
type commandLineProgram interface {
	// command is the program's name on a login shell's PATH; "<command>
	// --version" names the version installed.
	command() string
	// description is the updater task's description.
	description(label string) string
	// newestVersion asks where the program is published for its newest
	// release.
	newestVersion(ctx context.Context, dependencies Dependencies) (string, error)
	// installScript is the fixed script that installs release newest, which
	// has already matched versionPattern.
	installScript(newest string) string
}

// commandLinePrograms is the program of each harness an updater keeps. A
// harness listed here gets a section in the Harnesses group even when its
// wrapper reports no changed sessions.
var commandLinePrograms = map[msg.Harness]commandLineProgram{
	msg.HarnessClaudeCode: npmPackageProgram{commandName: "claude", packageName: "@anthropic-ai/claude-code"},
	msg.HarnessCodex:      npmPackageProgram{commandName: "codex", packageName: "@openai/codex"},
	msg.HarnessDevin: selfUpdatingProgram{
		commandName:         "devin",
		releaseManifestURL:  "https://static.devin.ai/cli/current/manifest.json",
		updateArgumentsText: "update --process-model in-process",
	},
}

// versionPattern is a release number as npm and a program's --version print
// it: dotted numbers, then an optional pre-release or build suffix.
var versionPattern = regexp.MustCompile(`\d+(?:\.\d+)+(?:[-+][0-9A-Za-z.-]+)?`)

// releaseVersion answers text when the whole of it is one release number.
func releaseVersion(source, text string) (string, error) {
	version := strings.TrimSpace(text)
	if match := versionPattern.FindString(version); match == "" || match != version {
		return "", fmt.Errorf("%s answered %q, which is not a release number", source, text)
	}
	return version, nil
}

// npmPackageProgram is a program npm installs globally.
type npmPackageProgram struct {
	commandName string
	packageName string
}

func (program npmPackageProgram) command() string { return program.commandName }

func (program npmPackageProgram) description(label string) string {
	return fmt.Sprintf("Asks npm for the newest release of %s and, when the %s installed here is older, installs that release with npm install -g in a login shell, "+
		"so that new %s sessions start on it. A run fails unless %s --version names the newest release afterwards. "+
		"The page shows the version installed and the newest release the last run saw.",
		program.packageName, program.commandName, label, program.commandName)
}

func (program npmPackageProgram) newestVersion(ctx context.Context, dependencies Dependencies) (string, error) {
	output, err := dependencies.Shell.Run(ctx, "npm view '"+program.packageName+"' version")
	if err != nil {
		return "", fmt.Errorf("npm view %s version: %w: %s", program.packageName, err, strings.TrimSpace(output))
	}
	return releaseVersion("npm view "+program.packageName+" version", output)
}

func (program npmPackageProgram) installScript(newest string) string {
	// mise serves Node's global programs through shims, which it makes again
	// only when told to.
	return "npm install -g '" + program.packageName + "@" + newest + "' && if command -v mise >/dev/null; then mise reshim; fi"
}

// selfUpdatingProgram is a program that installs its own newest release and
// names it in a JSON manifest with a "version" field.
type selfUpdatingProgram struct {
	commandName         string
	releaseManifestURL  string
	updateArgumentsText string
}

func (program selfUpdatingProgram) command() string { return program.commandName }

func (program selfUpdatingProgram) description(label string) string {
	return fmt.Sprintf("Reads the newest release of %s from %s and, when the %s installed here is older, runs %s %s in a login shell, "+
		"so that new %s sessions start on it. A run fails unless %s --version names the newest release afterwards. "+
		"The page shows the version installed and the newest release the last run saw.",
		program.commandName, program.releaseManifestURL, program.commandName, program.commandName, program.updateArgumentsText, label, program.commandName)
}

func (program selfUpdatingProgram) newestVersion(ctx context.Context, dependencies Dependencies) (string, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, program.releaseManifestURL, nil)
	if err != nil {
		return "", err
	}
	response, err := dependencies.HTTPClient.Do(request)
	if err != nil {
		return "", fmt.Errorf("reading %s: %w", program.releaseManifestURL, err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return "", fmt.Errorf("reading %s: %w", program.releaseManifestURL, err)
	}
	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%s answered %s: %s", program.releaseManifestURL, response.Status, strings.TrimSpace(string(body)))
	}
	var manifest struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(body, &manifest); err != nil {
		return "", fmt.Errorf("%s is not a release manifest: %w", program.releaseManifestURL, err)
	}
	return releaseVersion(program.releaseManifestURL, manifest.Version)
}

func (program selfUpdatingProgram) installScript(string) string {
	return program.commandName + " " + program.updateArgumentsText
}

// Shell runs a fixed script and answers what the script wrote, standard
// output and standard error together.
type Shell interface {
	Run(ctx context.Context, script string) (string, error)
}

// loginShell runs a script with bash -l, without the server's secrets, in a
// process group of its own that is killed when ctx ends. The programs live
// where the user's profile puts them (Node's under mise), which the server's
// own PATH does not name; a login shell reads that profile, as the toolchain
// report does.
type loginShell struct{}

// outputStartsAfter is printed before the script runs, so that whatever the
// profile prints is not read as the script's output.
const outputStartsAfter = "--- llm-bridge-server: output of the script starts here ---"

func (loginShell) Run(ctx context.Context, script string) (string, error) {
	output, err := executor.RunProgramInItsOwnProcessGroup(ctx, "bash", []string{"-l", "-c", "printf '%s\\n' '" + outputStartsAfter + "'\n" + script}, nil)
	_, scriptOutput, found := strings.Cut(output, outputStartsAfter+"\n")
	if !found {
		if err == nil {
			err = errors.New("the login shell ended before it ran the script")
		}
		return output, err
	}
	if err != nil && ctx.Err() != nil {
		err = fmt.Errorf("%w (%w)", err, ctx.Err())
	}
	return scriptOutput, err
}

// installedVersion answers the version "<command> --version" names.
func installedVersion(ctx context.Context, shell Shell, command string) (string, error) {
	output, err := shell.Run(ctx, command+" --version")
	if err != nil {
		return "", fmt.Errorf("%s --version: %w: %s", command, err, strings.TrimSpace(output))
	}
	version := versionPattern.FindString(output)
	if version == "" {
		return "", fmt.Errorf("%s --version answered %q, which names no release", command, strings.TrimSpace(output))
	}
	return version, nil
}

// update brings a harness's program to its newest release and records what
// it saw. It is the updater task's run.
func (harnesses *Harnesses) update(ctx context.Context, h msg.Harness, program commandLineProgram) (string, error) {
	shell := harnesses.dependencies.Shell
	var output strings.Builder
	before, beforeErr := installedVersion(ctx, shell, program.command())
	if beforeErr != nil {
		fmt.Fprintf(&output, "Before the update: %v\n", beforeErr)
	}
	newest, err := program.newestVersion(ctx, harnesses.dependencies)
	if err != nil {
		return output.String(), err
	}
	if beforeErr == nil && before == newest {
		fmt.Fprintf(&output, "%s %s is the newest release.\n", program.command(), before)
	} else {
		script := program.installScript(newest)
		fmt.Fprintf(&output, "$ %s\n", script)
		installOutput, installErr := shell.Run(ctx, script)
		output.WriteString(installOutput)
		if installErr != nil {
			fmt.Fprintf(&output, "The install failed: %v\n", installErr)
		}
	}

	after, afterErr := installedVersion(ctx, shell, program.command())
	read := installedVersionRead{version: after, readAt: harnesses.dependencies.Now()}
	if afterErr != nil {
		read.err = afterErr.Error()
	}
	harnesses.installedMutex.Lock()
	harnesses.installed[h] = read
	harnesses.installedMutex.Unlock()
	if err := harnesses.dependencies.Store.RecordHarnessProgramVersions(store.HarnessProgramVersions{
		Harness: string(h), InstalledVersion: after, NewestVersion: newest, CheckedAt: read.readAt,
	}); err != nil {
		return output.String(), fmt.Errorf("recording what the update saw: %w", err)
	}
	if afterErr != nil {
		return output.String(), afterErr
	}
	fmt.Fprintf(&output, "%s: %s -> %s (newest %s)\n", program.command(), shownVersion(before), after, newest)
	// The program says what it offers from its own release on, so a new one is
	// asked at once. The task that reads the list on its own schedule is the
	// one that fails when it cannot be read.
	if slices.Contains(harnesscatalog.HarnessesWithCapability(harnesscatalog.CapabilityListModels), h) {
		listed, listErr := harnesses.refreshModelList(ctx, h)
		output.WriteString(listed)
		if listErr != nil {
			fmt.Fprintf(&output, "Reading its models: %v\n", listErr)
		}
	}
	if after != newest {
		return output.String(), fmt.Errorf("%s is %s after the update, not the newest release %s", program.command(), after, newest)
	}
	return output.String(), nil
}

// shownVersion is a version for the run's output.
func shownVersion(version string) string {
	if version == "" {
		return "not read"
	}
	return version
}

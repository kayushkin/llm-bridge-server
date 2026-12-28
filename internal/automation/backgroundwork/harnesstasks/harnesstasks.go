// Package harnesstasks is the background work of the Harnesses group: above
// the harnesses, the watcher that reads the session files of runs made
// outside the bridge; and for each harness, the switch that lets that watcher
// read the harness's files, an updater that keeps the harness's command-line
// program at its newest release, and a reader of the models and efforts that
// program offers (model_lists.go). Which harnesses get a section is
// read from harnesscatalog's capabilities and this package's table of
// programs, never listed. The contract is "Harnesses" in ../README.md.
package harnesstasks

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/automation/backgroundwork"
	"github.com/kayushkin/llm-bridge-server/internal/config"
	"github.com/kayushkin/llm-bridge-server/internal/harness"
	"github.com/kayushkin/llm-bridge-server/internal/harnesscatalog"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
	"github.com/kayushkin/llm-bridge/servicesettings"
)

// VersionRecords keeps what each updater run saw (*store.Store).
type VersionRecords interface {
	RecordHarnessProgramVersions(versions store.HarnessProgramVersions) error
	HarnessProgramVersionsByHarness() (map[string]store.HarnessProgramVersions, error)
}

// Dependencies is what the tasks read from the server that composes them.
type Dependencies struct {
	// Store keeps what each updater run saw.
	Store VersionRecords
	// Settings is the server's settings registry, read at the time of use.
	Settings *servicesettings.Registry
	// HTTPClient fetches a release manifest. Nil is a client that gives up
	// after manifestTimeout.
	HTTPClient *http.Client
	// Now is the clock; nil is time.Now.
	Now func() time.Time
	// WrapperInstalled says whether the harness's wrapper is installed here.
	// Nil is harness.Available.
	WrapperInstalled func(msg.Harness) bool
	// Shell runs a fixed script in a login shell. Nil runs bash -l.
	Shell Shell
	// ModelLists keeps what each harness's program offers.
	ModelLists ModelListRecords
	// RegisteredModelIDs is every model id in the model registry.
	RegisteredModelIDs func() (map[string]bool, error)
	// ReadModelList asks a harness for its models. Nil runs its wrapper with
	// -models.
	ReadModelList func(ctx context.Context, h msg.Harness) (msg.HarnessModelList, error)
}

// manifestTimeout bounds one read of a release manifest.
const manifestTimeout = 30 * time.Second

// updaterTimeout bounds one updater run, as it bounded the script the
// updaters replace.
const updaterTimeout = 10 * time.Minute

// installedVersionKeptFor is how long the version a program reported is
// shown before it is read again.
const installedVersionKeptFor = time.Minute

// installedVersionReadTimeout bounds one read of a program's version for the
// page.
const installedVersionReadTimeout = 15 * time.Second

// Harnesses holds the tasks and the installed version each program last
// reported.
type Harnesses struct {
	dependencies   Dependencies
	installedMutex sync.Mutex
	installed      map[msg.Harness]installedVersionRead
}

// installedVersionRead is one read of a program's version.
type installedVersionRead struct {
	version string
	err     string
	readAt  time.Time
}

// New checks the dependencies and answers the tasks' holder.
func New(dependencies Dependencies) (*Harnesses, error) {
	switch {
	case dependencies.Store == nil:
		return nil, errors.New("harnesstasks: nothing records what the updaters saw")
	case dependencies.Settings == nil:
		return nil, errors.New("harnesstasks: no settings registry")
	case dependencies.ModelLists == nil:
		return nil, errors.New("harnesstasks: nothing keeps the harnesses' model lists")
	case dependencies.RegisteredModelIDs == nil:
		return nil, errors.New("harnesstasks: no model registry to check the harnesses' models against")
	}
	if dependencies.HTTPClient == nil {
		dependencies.HTTPClient = &http.Client{Timeout: manifestTimeout}
	}
	if dependencies.Now == nil {
		dependencies.Now = time.Now
	}
	if dependencies.WrapperInstalled == nil {
		dependencies.WrapperInstalled = func(h msg.Harness) bool {
			_, installed := harness.Available(h)
			return installed
		}
	}
	if dependencies.Shell == nil {
		dependencies.Shell = loginShell{}
	}
	if dependencies.ReadModelList == nil {
		dependencies.ReadModelList = askWrapperForModels
	}
	return &Harnesses{dependencies: dependencies, installed: map[msg.Harness]installedVersionRead{}}, nil
}

// HarnessesWithSections answers the harnesses the group has a section for,
// in msg.AllHarnesses order: every harness whose wrapper reports changed
// sessions, whose program an updater keeps, or that lists its models.
func HarnessesWithSections() []msg.Harness {
	reportsChanges := harnesscatalog.HarnessesWithCapability(harnesscatalog.CapabilityReportChangedSessions)
	listsModels := harnesscatalog.HarnessesWithCapability(harnesscatalog.CapabilityListModels)
	var sections []msg.Harness
	for _, h := range msg.AllHarnesses {
		_, updated := commandLinePrograms[h]
		if updated || slices.Contains(reportsChanges, h) || slices.Contains(listsModels, h) {
			sections = append(sections, h)
		}
	}
	return sections
}

// label is the harness catalog's name for a harness, or its id when the
// catalog has none.
func label(h msg.Harness) string {
	if meta, found := harnesscatalog.HarnessMetadata[h]; found && meta.Label != "" {
		return meta.Label
	}
	return string(h)
}

// UpdaterTaskKey and SessionFileSyncTaskKey are the task keys of a harness's
// two tasks.
func UpdaterTaskKey(h msg.Harness) string         { return "harness_update_" + string(h) }
func SessionFileSyncTaskKey(h msg.Harness) string { return "harness_log_sync_" + string(h) }

// WatcherTaskKey is the key of the watcher above the harnesses. It kept the
// key it had in the Sessions group.
const WatcherTaskKey = "external_session_watcher"

// formerUpdaterKeys are keys an updater had before. Until 2026-12-11 one task,
// harness_cli_update, updated Claude Code and Codex together; its job, with
// its schedule, switch and runs, is Claude Code's updater now.
var formerUpdaterKeys = map[msg.Harness][]string{
	msg.HarnessClaudeCode: {"harness_cli_update"},
}

// firstUpdaterMinute and updaterMinutesApart stagger the updaters' default
// schedules, a few minutes apart from 04:15, so two never install at once.
const (
	firstUpdaterMinute  = 15
	updaterMinutesApart = 5
)

// Tasks answers the group's tasks in page order: the watcher, then each
// harness's switch, updater and model-list reader.
func (harnesses *Harnesses) Tasks() []backgroundwork.Task {
	settings := harnesses.dependencies.Settings
	tasks := []backgroundwork.Task{{
		Key:   WatcherTaskKey,
		Title: "Watch for sessions run outside the bridge",
		Description: "Every external_activity.poll_interval, asks the wrapper of each harness below whose session files it may read which of them changed on disk, " +
			"and brings those conversations and their new turns into the session list, owned by discovery.principal_id. " +
			"A poll interval of 0s pauses it, and such sessions are then found only at start.",
		Group:       backgroundwork.GroupHarnesses,
		Kind:        backgroundwork.KindContinuous,
		SwitchedBy:  backgroundwork.SwitchedByNothing,
		SettingKeys: []string{config.SettingExternalActivityPollInterval, config.SettingDiscoveryPrincipalID},
		Problem: func() string {
			if interval := settings.Duration(config.SettingExternalActivityPollInterval); interval <= 0 {
				return fmt.Sprintf("%s is %s, so the watcher is paused.", config.SettingExternalActivityPollInterval, interval)
			}
			return ""
		},
	}}
	reportsChanges := harnesscatalog.HarnessesWithCapability(harnesscatalog.CapabilityReportChangedSessions)
	listsModels := harnesscatalog.HarnessesWithCapability(harnesscatalog.CapabilityListModels)
	updaters, modelLists := 0, 0
	for _, h := range HarnessesWithSections() {
		if slices.Contains(reportsChanges, h) {
			tasks = append(tasks, harnesses.sessionFileSyncTask(h))
		}
		if program, found := commandLinePrograms[h]; found {
			tasks = append(tasks, harnesses.updaterTask(h, program, updaters))
			updaters++
		}
		if slices.Contains(listsModels, h) {
			tasks = append(tasks, harnesses.modelListTask(h, modelLists))
			modelLists++
		}
	}
	return tasks
}

// sessionFileSyncTask is the switch that lets the watcher read a harness's
// session files.
func (harnesses *Harnesses) sessionFileSyncTask(h msg.Harness) backgroundwork.Task {
	name := label(h)
	key := config.SettingExternalActivityEnabled(h)
	description := fmt.Sprintf("Lets the watcher read %s's session files: a %s session run in a terminal, and each new turn of one, reaches the session list, and startup discovery records them. "+
		"Off, the server reads none of %s's session files on its own.", name, name, name)
	if h == msg.HarnessCodex {
		description += " A discovered Codex session then shows the history already brought in, since its rollout file is not read again when the session is opened."
	}
	return backgroundwork.Task{
		Key:               SessionFileSyncTaskKey(h),
		Title:             fmt.Sprintf("Sync %s sessions run outside the bridge", name),
		Description:       description,
		Group:             backgroundwork.GroupHarnesses,
		Harness:           h,
		Kind:              backgroundwork.KindContinuous,
		SwitchedBy:        backgroundwork.SwitchedBySetting,
		EnabledSettingKey: key,
		SettingKeys:       []string{key},
		Problem: func() string {
			if !harnesses.dependencies.WrapperInstalled(h) {
				return fmt.Sprintf("%s is not installed here, so the watcher skips %s.", msg.HarnessBinaryName(h), name)
			}
			return ""
		},
	}
}

// updaterTask is the scheduled task that keeps a harness's program at its
// newest release. index staggers its default schedule.
func (harnesses *Harnesses) updaterTask(h msg.Harness, program commandLineProgram, index int) backgroundwork.Task {
	return backgroundwork.Task{
		Key:             UpdaterTaskKey(h),
		Title:           "Update " + label(h),
		Description:     program.description(label(h)),
		Group:           backgroundwork.GroupHarnesses,
		Harness:         h,
		Kind:            backgroundwork.KindScheduled,
		DefaultSchedule: fmt.Sprintf("%d 4 * * *", firstUpdaterMinute+updaterMinutesApart*index),
		// A server whose wrapper for the harness is not installed runs no
		// session of it, so its updater starts switched off there.
		DefaultEnabled: harnesses.dependencies.WrapperInstalled(h),
		DefaultTimeout: updaterTimeout,
		// No shell job ever ran one harness's update alone; the script that
		// updated two at once is retired, and its built-in job is renamed by
		// FormerKeys instead.
		RecognizesCommand: func(string) bool { return false },
		FormerKeys:        formerUpdaterKeys[h],
		Run: func(ctx context.Context) (string, error) {
			return harnesses.update(ctx, h, program)
		},
	}
}

// DescribeHarnesses answers the head of each harness's section: its catalog
// name, the version its program reports now (read at most
// installedVersionKeptFor ago) and the newest release its updater last saw.
// Only a failed read of the recorded versions is an error; a program whose
// version cannot be read says why in its view.
func (harnesses *Harnesses) DescribeHarnesses(ctx context.Context, harnessesToDescribe []msg.Harness) ([]backgroundwork.HarnessView, error) {
	recorded, err := harnesses.dependencies.Store.HarnessProgramVersionsByHarness()
	if err != nil {
		return nil, err
	}
	installed := harnesses.installedVersions(ctx, harnessesToDescribe)
	views := make([]backgroundwork.HarnessView, 0, len(harnessesToDescribe))
	for _, h := range harnessesToDescribe {
		meta := harnesscatalog.HarnessMetadata[h]
		view := backgroundwork.HarnessView{Harness: h, Label: label(h), Emoji: meta.Emoji, Tint: meta.Tint}
		if program, found := commandLinePrograms[h]; found {
			view.Program = program.command()
			read := installed[h]
			view.InstalledVersion, view.InstalledVersionError = read.version, read.err
			readAt := read.readAt
			view.InstalledVersionReadAt = &readAt
		}
		if versions, found := recorded[string(h)]; found {
			checkedAt := versions.CheckedAt
			view.NewestVersion, view.NewestVersionCheckedAt = versions.NewestVersion, &checkedAt
		}
		views = append(views, view)
	}
	return views, nil
}

// installedVersions answers each harness's program version, reading again,
// all at once, those read longer than installedVersionKeptFor ago.
func (harnesses *Harnesses) installedVersions(ctx context.Context, harnessesToRead []msg.Harness) map[msg.Harness]installedVersionRead {
	now := harnesses.dependencies.Now()
	harnesses.installedMutex.Lock()
	answer := map[msg.Harness]installedVersionRead{}
	var stale []msg.Harness
	for _, h := range harnessesToRead {
		if _, found := commandLinePrograms[h]; !found {
			continue
		}
		if read, found := harnesses.installed[h]; found && now.Sub(read.readAt) < installedVersionKeptFor {
			answer[h] = read
			continue
		}
		stale = append(stale, h)
	}
	harnesses.installedMutex.Unlock()

	readContext, cancel := context.WithTimeout(ctx, installedVersionReadTimeout)
	defer cancel()
	var waiting sync.WaitGroup
	var answerMutex sync.Mutex
	for _, h := range stale {
		waiting.Go(func() {
			read := harnesses.readInstalledVersion(readContext, h)
			answerMutex.Lock()
			answer[h] = read
			answerMutex.Unlock()
		})
	}
	waiting.Wait()
	return answer
}

// readInstalledVersion reads a program's version now and keeps it.
func (harnesses *Harnesses) readInstalledVersion(ctx context.Context, h msg.Harness) installedVersionRead {
	version, err := installedVersion(ctx, harnesses.dependencies.Shell, commandLinePrograms[h].command())
	read := installedVersionRead{version: version, readAt: harnesses.dependencies.Now()}
	if err != nil {
		read.err = err.Error()
	}
	harnesses.installedMutex.Lock()
	harnesses.installed[h] = read
	harnesses.installedMutex.Unlock()
	return read
}

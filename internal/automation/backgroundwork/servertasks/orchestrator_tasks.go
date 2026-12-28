package servertasks

import (
	"context"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/automation/backgroundwork"
	"github.com/kayushkin/llm-bridge-server/internal/config"
)

// The orchestrator's background work (internal/orchestrator): its sweep and
// its machine watch, built-in jobs, and the orchestrator itself, which runs
// while its switch is on.

// orchestratorSweepTimeout bounds one sweep: it reads each finished chat's
// git moves, about a third of a second a session (measured 2026-10-20), and
// sends at most one message.
const orchestratorSweepTimeout = 10 * time.Minute

// orchestratorMachineWatchTimeout bounds one look at the machines, which reads
// this server's own records and sends at most one message.
const orchestratorMachineWatchTimeout = 2 * time.Minute

func orchestratorTasks(dependencies Dependencies) []backgroundwork.Task {
	settings := dependencies.Settings
	orchestratorOff := func() string {
		if !settings.Boolean(config.SettingOrchestratorEnabled) {
			return config.SettingOrchestratorEnabled + " is off, so a run does nothing."
		}
		return ""
	}
	return []backgroundwork.Task{
		{
			Key:   "orchestrator_sweep",
			Title: "Sweep for unlanded work",
			Description: "Works out in code what each chat that finished since the last sweep left unlanded in git, keeps one leftover per problem until a later sweep finds it gone, " +
				"and sends the orchestrator's home session one message about new leftovers while autonomous mode is on; switched off, leftovers are found only when a person runs a sweep.",
			Group:             backgroundwork.GroupProjectsAndWork,
			Kind:              backgroundwork.KindScheduled,
			DefaultSchedule:   "0 */2 * * *",
			DefaultEnabled:    true,
			DefaultTimeout:    orchestratorSweepTimeout,
			RecognizesCommand: commandContains("orchestrator-tick", "/orchestrator/sweeps"),
			Run: func(ctx context.Context) (string, error) {
				if problem := orchestratorOff(); problem != "" {
					return problem + "\n", nil
				}
				answer, err := postToThisServer(ctx, dependencies, "/orchestrator/sweeps", nil)
				return strings.TrimSpace(answer) + "\n", err
			},
			SettingKeys: []string{config.SettingOrchestratorEnabled},
			Problem:     orchestratorOff,
		},
		{
			Key:   "orchestrator_machine_watch",
			Title: "Watch for machines the sessions keep busy",
			Description: "Reads how loaded each machine is and which sessions load it, and, once per busy spell while autonomous mode is on, asks the orchestrator's home session whether one should move " +
				"when a machine's sessions are a fair share of its load and another machine is not busy; switched off, a running session moves only when a person hands it off.",
			Group:             backgroundwork.GroupProjectsAndWork,
			Kind:              backgroundwork.KindScheduled,
			DefaultSchedule:   "*/5 * * * *",
			DefaultEnabled:    true,
			DefaultTimeout:    orchestratorMachineWatchTimeout,
			RecognizesCommand: commandContains("/orchestrator/machine-watch"),
			Run: func(ctx context.Context) (string, error) {
				if problem := orchestratorOff(); problem != "" {
					return problem + "\n", nil
				}
				answer, err := postToThisServer(ctx, dependencies, "/orchestrator/machine-watch", nil)
				return strings.TrimSpace(answer) + "\n", err
			},
			SettingKeys: []string{config.SettingOrchestratorEnabled},
			Problem:     orchestratorOff,
		},
		{
			Key:   "orchestrator",
			Title: "Orchestrate from the home session",
			Description: "Keeps the orchestrator's home session, a chat that hears at the start of each turn what changed in the sessions, todos, leftovers and machines, " +
				"and hands it approved requests and patches from connected servers to place; switched off, /orchestrator/ answers 503 and a request or patch is approved onto an instance a person names.",
			Group:             backgroundwork.GroupProjectsAndWork,
			Kind:              backgroundwork.KindContinuous,
			SwitchedBy:        backgroundwork.SwitchedBySetting,
			EnabledSettingKey: config.SettingOrchestratorEnabled,
			SettingKeys: []string{config.SettingOrchestratorEnabled, config.SettingOrchestratorHomeSessionPrincipalID, config.SettingOrchestratorHomeSessionModelRole,
				config.SettingOrchestratorHomeSessionEffort, config.SettingOrchestratorPersonaName, config.SettingOrchestratorHomeSessionInlineBytes,
				config.SettingOrchestratorInputStaleAfter, config.SettingOrchestratorHomeSessionDirectory, config.SettingOrchestratorChangelogPath, config.SettingOneShotInstanceByProvider},
			Problem: func() string {
				if settings.Boolean(config.SettingOrchestratorEnabled) && strings.TrimSpace(settings.String(config.SettingOrchestratorHomeSessionPrincipalID)) == "" {
					return config.SettingOrchestratorHomeSessionPrincipalID + " is empty, so the orchestrator cannot make its home session: name an administrator."
				}
				return ""
			},
		},
	}
}

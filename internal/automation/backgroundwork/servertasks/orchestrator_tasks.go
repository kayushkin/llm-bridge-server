package servertasks

import (
	"context"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/automation/backgroundwork"
	"github.com/kayushkin/llm-bridge-server/internal/config"
)

// The orchestrator's background work (internal/orchestrator): its sweep, a
// built-in job, and the orchestrator itself, which runs while its switch is
// on.

// orchestratorSweepTimeout bounds one sweep: it reads each finished chat's
// git moves, about a third of a second a session (measured 2026-10-20), and
// sends at most one message.
const orchestratorSweepTimeout = 10 * time.Minute

func orchestratorTasks(dependencies Dependencies) []backgroundwork.Task {
	settings := dependencies.Settings
	orchestratorOff := func() string {
		if !settings.Boolean(config.SettingOrchestratorEnabled) {
			return config.SettingOrchestratorEnabled + " is off, so a run sweeps nothing."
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
			Key:   "orchestrator",
			Title: "Orchestrate from the home session",
			Description: "Keeps the orchestrator's home session, a chat that hears at the start of each turn what changed in the sessions, todos and leftovers, " +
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

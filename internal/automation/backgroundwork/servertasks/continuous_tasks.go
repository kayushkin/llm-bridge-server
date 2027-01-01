package servertasks

import (
	"fmt"
	"strings"

	"github.com/kayushkin/llm-bridge-server/internal/automation/backgroundwork"
	"github.com/kayushkin/llm-bridge-server/internal/config"
)

// The passes that run inside the server: loops, and passes at a turn's end
// or a session's start. Each description is one sentence: what the pass
// changes, and what switching it off stops.

func continuousTasks(dependencies Dependencies) []backgroundwork.Task {
	settings := dependencies.Settings
	problemWhenEmpty := func(key, problem string) func() string {
		return func() string {
			if settings.String(key) == "" {
				return problem
			}
			return ""
		}
	}
	return []backgroundwork.Task{
		{
			Key:   "session_renamer",
			Title: "Title sessions",
			Description: "At a turn's end, gives a session whose name nobody chose a sidebar title from its recent turns, after its first turn and then every few turns, " +
				"in one model call; switched off, such sessions keep the title they started with.",
			Group:             backgroundwork.GroupSessions,
			Kind:              backgroundwork.KindContinuous,
			SwitchedBy:        backgroundwork.SwitchedByModelRole,
			EnabledSettingKey: config.SettingSessionRenamerModelRole,
			SettingKeys:       []string{config.SettingSessionRenamerModelRole, config.SettingOneShotInstanceByProvider},
		},
		{
			Key:   "turn_end_classifier",
			Title: "Classify turn ends and keep chat briefs",
			Description: "At each settled turn's end, one model call reads the end of the reply and raises a signal when it asks the person something or needs them, " +
				"and a second keeps the chat's brief (its goal, current step and loose ends); switched off, neither signals nor briefs are written.",
			Group:             backgroundwork.GroupSessions,
			Kind:              backgroundwork.KindContinuous,
			SwitchedBy:        backgroundwork.SwitchedByModelRole,
			EnabledSettingKey: config.SettingSignalClassifierModelRole,
			SettingKeys: []string{config.SettingSignalClassifierModelRole, config.SettingSignalClassifierTimeout, config.SettingSignalClassifierMaximumCharacters,
				config.SettingSignalClassifierOptOutHarnesses, config.SettingOneShotInstanceByProvider},
		},
		{
			Key:   "question_triage",
			Title: "Triage workers' questions",
			Description: "When an unattended worker asks a question, one model call decides whether it is a sign-off to answer on the spot or needs the person on its card or the customer, " +
				"and drafts the customer's reply; switched off, every question reaches its card untriaged.",
			Group:             backgroundwork.GroupSessions,
			Kind:              backgroundwork.KindContinuous,
			SwitchedBy:        backgroundwork.SwitchedByModelRole,
			EnabledSettingKey: config.SettingQuestionTriageModelRole,
			SettingKeys:       []string{config.SettingQuestionTriageModelRole, config.SettingSignalClassifierTimeout, config.SettingOneShotInstanceByProvider},
		},
		{
			Key:   "first_message_placement",
			Title: "Place sessions by their first message",
			Description: "Before a session created to be placed by its first message first starts, one model call reads the message and says what it needs and which repository it touches, " +
				"and the server moves it to the machine that fits; switched off, such sessions stay where they were created.",
			Group:             backgroundwork.GroupSessions,
			Kind:              backgroundwork.KindContinuous,
			SwitchedBy:        backgroundwork.SwitchedByModelRole,
			EnabledSettingKey: config.SettingPlacementFirstMessageModelRole,
			SettingKeys:       []string{config.SettingPlacementFirstMessageModelRole, config.SettingOneShotInstanceByProvider},
		},
		{
			Key:   "command_reviewer",
			Title: "Review command buttons",
			Description: "When an agent offers a button that runs a shell command, one model call reviews the command and its verdict shows on the button, and a rejected command cannot be run; " +
				"switched off, every such offer is refused, since an unreviewed command is never offered.",
			Group:             backgroundwork.GroupSessions,
			Kind:              backgroundwork.KindContinuous,
			SwitchedBy:        backgroundwork.SwitchedByModelRole,
			EnabledSettingKey: config.SettingSessionActionsReviewModelRole,
			SettingKeys:       []string{config.SettingSessionActionsReviewModelRole, config.SettingOneShotInstanceByProvider},
		},
		{
			Key:   "goal_checker",
			Title: "Check goal runs",
			Description: "At each turn's end of a goal run, one model call reads the agent's report and says whether the objective is done, whether work remains and whether the agent needs the person, " +
				"which decides whether the run goes on; switched off, no goal run can start and an active one stops as blocked at its next turn's end.",
			Group:             backgroundwork.GroupSessions,
			Kind:              backgroundwork.KindContinuous,
			SwitchedBy:        backgroundwork.SwitchedByModelRole,
			EnabledSettingKey: config.SettingGoalRunCheckerModelRole,
			SettingKeys:       []string{config.SettingGoalRunCheckerModelRole, config.SettingOneShotInstanceByProvider},
		},
		{
			Key:   "session_review_turn_judge",
			Title: "Judge finished chat turns",
			Description: "After a chat's turn settles, when the person's next message answered the reply or the brief recorded a dropped problem, one operation judges that evidence against the failure kinds " +
				"the session review counts; switched off, the review has nothing to count.",
			Group:             backgroundwork.GroupSessions,
			Kind:              backgroundwork.KindContinuous,
			SwitchedBy:        backgroundwork.SwitchedByModelRole,
			EnabledSettingKey: config.SettingSessionReviewTurnModelRole,
			SettingKeys:       []string{config.SettingSessionReviewTurnModelRole, config.SettingSessionReviewOrganizationID, config.SettingOneShotInstanceByProvider},
			Problem: func() string {
				if settings.ModelRole(config.SettingSessionReviewTurnModelRole) != "" && settings.String(config.SettingSessionReviewOrganizationID) == "" {
					return config.SettingSessionReviewOrganizationID + " is empty, so no turn is judged whatever the role says."
				}
				return ""
			},
		},
		{
			Key:   "session_review_time_profiles",
			Title: "Profile where sessions' time went",
			Description: "Once a minute, reads the events of each session that changed and has been quiet five minutes, and times its states, tool calls and silences from those events alone, never their output, " +
				"for GET /session-review/time to add up and a review run to group into wasted time; it calls no model. Switched off, nothing new is profiled and the profiles already kept still read.",
			Group:             backgroundwork.GroupSessions,
			Kind:              backgroundwork.KindContinuous,
			SwitchedBy:        backgroundwork.SwitchedBySetting,
			EnabledSettingKey: config.SettingSessionReviewTimeProfilesEnabled,
			SettingKeys:       []string{config.SettingSessionReviewTimeProfilesEnabled},
		},
		{
			Key:   "idle_reaper",
			Title: "Stop idle harness processes",
			Description: "Stops the harness process of a session that has sent no event for session.idle_timeout (session.pty_idle_timeout in terminal mode) and that its harness does not report busy, " +
				"freeing its memory; the next message starts it again, and a timeout of 0s turns this off.",
			Group:       backgroundwork.GroupSessions,
			Kind:        backgroundwork.KindContinuous,
			SwitchedBy:  backgroundwork.SwitchedByNothing,
			SettingKeys: []string{config.SettingSessionIdleTimeout, config.SettingSessionPTYIdleTimeout},
		},
		{
			Key:   "session_log_stored_files",
			Title: "Take images out of old session events",
			Description: "From the server's start, reads the session events stored with an image or PDF inside them and keeps each such file once, in file-store, at 10 MB a second at most until it has read them all; " +
				"switched off, those events keep their files inside them, up to three times each. New events are stored without them either way.",
			Group:             backgroundwork.GroupUpkeep,
			Kind:              backgroundwork.KindContinuous,
			SwitchedBy:        backgroundwork.SwitchedBySetting,
			EnabledSettingKey: config.SettingSessionLogStoredFilesPassEnabled,
			SettingKeys:       []string{config.SettingSessionLogStoredFilesPassEnabled},
		},
		{
			Key:   "keep_awake",
			Title: "Keep this machine awake",
			Description: "Holds a sleep block while any session here is working, and for keep_awake.grace_minutes after, " +
				"so the machine does not sleep mid-turn; it cannot wake a sleeping machine or override a closed lid.",
			Group:             backgroundwork.GroupSessions,
			Kind:              backgroundwork.KindContinuous,
			SwitchedBy:        backgroundwork.SwitchedBySetting,
			EnabledSettingKey: config.SettingKeepAwakeEnabled,
			SettingKeys:       []string{config.SettingKeepAwakeEnabled, config.SettingKeepAwakeGraceMinutes},
		},
		{
			Key:   "usage_limits_refresh",
			Title: "Read subscription limits",
			Description: "Reads each subscription's limits (Anthropic, and Codex and Devin when set up) into usage-store, more often while the usage page is open, " +
				"which the one-shot router reads to skip a subscription at its limit; switched off, the limits go stale.",
			Group:             backgroundwork.GroupModels,
			Kind:              backgroundwork.KindContinuous,
			SwitchedBy:        backgroundwork.SwitchedBySetting,
			EnabledSettingKey: config.SettingUsageLimitsRefreshEnabled,
			SettingKeys: []string{config.SettingUsageLimitsRefreshEnabled, config.SettingUsageLimitsRefreshIdleInterval, config.SettingUsageLimitsRefreshWatchedInterval,
				config.SettingUsageCodexCommand, config.SettingUsageDevinStatusDirectory},
		},
		{
			Key:   "usage_spend_refresh",
			Title: "Read API key spend",
			Description: "Every usage.spend_refresh.interval, reads what each Anthropic API key cost into usage-store, with the admin key found in auth-store at start; " +
				"switched off, the spend figures go stale.",
			Group:             backgroundwork.GroupModels,
			Kind:              backgroundwork.KindContinuous,
			SwitchedBy:        backgroundwork.SwitchedBySetting,
			EnabledSettingKey: config.SettingUsageSpendRefreshEnabled,
			SettingKeys:       []string{config.SettingUsageSpendRefreshEnabled, config.SettingUsageSpendRefreshInterval},
			Problem: func() string {
				if dependencies.SpendRefreshProblem == "" {
					return ""
				}
				return "Reads nothing, whatever the switch says: " + dependencies.SpendRefreshProblem + "."
			},
		},
		{
			Key:   "evaluation_runs",
			Title: "Carry out evaluation runs",
			Description: "Carries out the eval-store runs a person starts or resumes, making their candidates' and judges' model calls as operations here; " +
				"switched off, starting or resuming a run is refused and every other eval-store route still answers.",
			Group:             backgroundwork.GroupModels,
			Kind:              backgroundwork.KindContinuous,
			SwitchedBy:        backgroundwork.SwitchedBySetting,
			EnabledSettingKey: config.SettingEvaluationsRunsEnabled,
			SettingKeys:       []string{config.SettingEvaluationsRunsEnabled, config.SettingEvaluationsOrganizationID, config.SettingEvaluationsDefaultConcurrency, config.SettingOneShotInstanceByProvider},
		},
		{
			Key:   "prompt_drift_tagger",
			Title: "Tag sections added in prompt files",
			Description: "When a prompt-file edit adds sections, one model call proposes their tags, which the added sections need before they apply; " +
				"switched off, such edits are still found and held, untagged.",
			Group:             backgroundwork.GroupUpkeep,
			Kind:              backgroundwork.KindContinuous,
			SwitchedBy:        backgroundwork.SwitchedByModelRole,
			EnabledSettingKey: config.SettingPromptDriftTaggerModelRole,
			SettingKeys:       []string{config.SettingPromptDriftTaggerModelRole, config.SettingOneShotInstanceByProvider},
		},
		{
			Key:   "session_filer",
			Title: "File chats under projects",
			Description: "Every projects.session_filer.interval, one model call per chat that changed files it under the project it belongs to, marked unsure when the odds are low, and records what kind of chat it is; " +
				"switched off, chats stay unfiled until a pass runs.",
			Group:             backgroundwork.GroupProjectsAndWork,
			Kind:              backgroundwork.KindContinuous,
			SwitchedBy:        backgroundwork.SwitchedBySetting,
			EnabledSettingKey: config.SettingProjectsSessionFilerEnabled,
			SettingKeys: []string{config.SettingProjectsSessionFilerEnabled, config.SettingProjectsSessionFilerInterval, config.SettingProjectsSessionFilerModelRole,
				config.SettingProjectsSessionFilerUnsureBelowConfidence, config.SettingOneShotInstanceByProvider},
			Problem: problemWhenEmpty(config.SettingProjectsSessionFilerModelRole,
				config.SettingProjectsSessionFilerModelRole+" is empty, so a pass has no model to judge with."),
		},
		{
			Key:   "session_teams",
			Title: "Look at the open chats",
			Description: "When the open chats have changed, at most once every projects.session_teams.interval, one model call reads the whole list and says what each chat does, whether its work is done, and which chat it works for where no record says; " +
				"switched off, teams are drawn from the records alone and no chat counts as finished until it is put away.",
			Group:             backgroundwork.GroupProjectsAndWork,
			Kind:              backgroundwork.KindContinuous,
			SwitchedBy:        backgroundwork.SwitchedBySetting,
			EnabledSettingKey: config.SettingProjectsSessionTeamsPassesEnabled,
			SettingKeys: []string{config.SettingProjectsSessionTeamsPassesEnabled, config.SettingProjectsSessionTeamsInterval, config.SettingProjectsSessionTeamsModelRole,
				config.SettingProjectsSessionTeamsLinkFromConfidence, config.SettingOneShotInstanceByProvider},
			Problem: func() string {
				if settings.ModelRole(config.SettingProjectsSessionTeamsModelRole) == "" {
					return config.SettingProjectsSessionTeamsModelRole + " is empty, so no model looks at the open chats."
				}
				return ""
			},
		},
		{
			Key:   "person_responses",
			Title: "Record what people say in their chats",
			Description: "Every projects.person_responses.interval, reads the session log on from where the last pass stopped, keeps each message a person wrote in a chat of their own, " +
				"and has a model summarize each long reply such a message answered, so each chat's project context can carry them; " +
				"chat search looks through these messages, and an earlier chat that one names becomes a chat this one continues; " +
				"switched off, nothing is read, and the next pass reads what was missed.",
			Group:             backgroundwork.GroupProjectsAndWork,
			Kind:              backgroundwork.KindContinuous,
			SwitchedBy:        backgroundwork.SwitchedBySetting,
			EnabledSettingKey: config.SettingProjectsPersonResponsesEnabled,
			SettingKeys: []string{config.SettingProjectsPersonResponsesEnabled, config.SettingProjectsPersonResponsesInterval,
				config.SettingProjectsPersonResponsesSummaryModelRole, config.SettingProjectsPersonResponsesOwnerOfUnownedHistory,
				config.SettingProjectsContextEnabled, config.SettingProjectsContextMaximumCharacters, config.SettingOneShotInstanceByProvider},
			Problem: func() string {
				if settings.ModelRole(config.SettingProjectsPersonResponsesSummaryModelRole) == "" {
					return config.SettingProjectsPersonResponsesSummaryModelRole + " is empty, so every reply over 600 characters waits for its summary."
				}
				return ""
			},
		},
		{
			Key:   "first_message_filer",
			Title: "File a chat from its first message",
			Description: "When a chat's first message arrives, one model call files it under its project before its harness starts, so its first reply has the project's context; " +
				"switched off, a chat is filed only once its brief is written, and has the context from its next start.",
			Group:             backgroundwork.GroupProjectsAndWork,
			Kind:              backgroundwork.KindContinuous,
			SwitchedBy:        backgroundwork.SwitchedByModelRole,
			EnabledSettingKey: config.SettingProjectsFirstMessageFilerModelRole,
			SettingKeys:       []string{config.SettingProjectsFirstMessageFilerModelRole, config.SettingProjectsSessionFilerUnsureBelowConfidence, config.SettingOneShotInstanceByProvider},
		},
		{
			Key:   "rules_reactor",
			Title: "Decide rules",
			Description: "Checks every active rule against each change to a session and on every rules.sweep_interval, records each decision, and makes a live rule's calls; " +
				"switched off, nothing is decided, and changes made while it was off are not decided later.",
			Group:             backgroundwork.GroupProjectsAndWork,
			Kind:              backgroundwork.KindContinuous,
			SwitchedBy:        backgroundwork.SwitchedBySetting,
			EnabledSettingKey: config.SettingRulesReactorEnabled,
			SettingKeys:       []string{config.SettingRulesReactorEnabled, config.SettingRulesSweepInterval},
		},
		{
			Key:   "git_activity_ingest",
			Title: "Record git activity",
			Description: "Every two seconds, moves the ref updates the git hook wrote to its spool into git activity, which records which session moved which branch; " +
				"switched off, the spool grows and nothing is lost.",
			Group:             backgroundwork.GroupProjectsAndWork,
			Kind:              backgroundwork.KindContinuous,
			SwitchedBy:        backgroundwork.SwitchedBySetting,
			EnabledSettingKey: config.SettingGitActivityIngestEnabled,
			SettingKeys:       []string{config.SettingGitActivityIngestEnabled, config.SettingGitActivitySpoolPath},
		},
		{
			Key:   "messaging_background_work",
			Title: "Follow chat accounts",
			Description: "Runs multichat's sync worker, which logs every message and keeps each one a person sends for the chat links and event triggers, with the auto-reactor, " +
				"the bot accounts' Discord connections and the linking passes; switched off, the routes still answer and nothing writes to Matrix or connects to Discord.",
			Group:             backgroundwork.GroupRecords,
			Kind:              backgroundwork.KindContinuous,
			SwitchedBy:        backgroundwork.SwitchedBySetting,
			EnabledSettingKey: config.SettingMessagingBackgroundWorkEnabled,
			AppliesAtRestart:  true,
			SettingKeys:       []string{config.SettingMessagingBackgroundWorkEnabled, config.SettingMessagingSynapseURL, config.SettingMessagingSendingEnabled},
			Problem: func() string {
				if !settings.Boolean(config.SettingMessagingBackgroundWorkEnabled) {
					return ""
				}
				if settings.String(config.SettingMessagingSynapseURL) == "" {
					return config.SettingMessagingSynapseURL + " is empty, so multichat is off here and this switch does nothing."
				}
				return ""
			},
		},
		budgetPassTask(dependencies, "budget_bank_sync", "Sync bank accounts",
			"Each round, syncs every linked bank through Plaid into the owners' books, pairs transfers and applies payee rules.",
			config.SettingBudgetBankSyncEnabled, []string{config.SettingBudgetPlaidEnvironment}, func() []string {
				if settings.String(config.SettingBudgetPlaidEnvironment) == "" {
					return []string{config.SettingBudgetPlaidEnvironment + " is empty, so Plaid is off"}
				}
				return nil
			}),
		budgetPassTask(dependencies, "budget_recurring_bill_detection", "Find recurring bills",
			"Each round, finds recurring bills in the owners' books, each new one only a suggestion the owner confirms.",
			config.SettingBudgetRecurringBillDetectionEnabled, nil, nil),
		budgetPassTask(dependencies, "budget_interest_matching", "Match interests",
			"Each round, runs every interest's rules again over new transactions in the owners' books.",
			config.SettingBudgetInterestMatchingEnabled, nil, nil),
		budgetPassTask(dependencies, "budget_trip_matching", "Match spending to trips",
			"Each round, reads each owner's journeys and suggests the spending dated during each, every link a suggestion the owner confirms or removes.",
			config.SettingBudgetTripMatchingEnabled, []string{config.SettingBudgetTripMatchingHomeMarkers, config.SettingBudgetTripMatchingTimeZone}, func() []string {
				var missing []string
				if len(settings.StringList(config.SettingBudgetTripMatchingHomeMarkers)) == 0 {
					missing = append(missing, config.SettingBudgetTripMatchingHomeMarkers+" names no marker")
				}
				if settings.String(config.SettingBudgetTripMatchingTimeZone) == "" {
					missing = append(missing, config.SettingBudgetTripMatchingTimeZone+" is empty")
				}
				return missing
			}),
	}
}

// budgetPassTask is one of budget-store's four passes, which run in rounds
// every budget.passes.interval for the owners budget.passes.owner_principal_ids
// names, each in that owner's books only. missing, when set, names what the
// pass's own settings lack.
func budgetPassTask(dependencies Dependencies, key, title, sentence, switchKey string, ownSettingKeys []string, missing func() []string) backgroundwork.Task {
	settings := dependencies.Settings
	settingKeys := append([]string{switchKey, config.SettingBudgetPassesOwnerPrincipalIDs, config.SettingBudgetPassesInterval}, ownSettingKeys...)
	return backgroundwork.Task{
		Key:   key,
		Title: title,
		Description: strings.TrimSuffix(sentence, ".") + ", for the owners budget.passes.owner_principal_ids names, every budget.passes.interval; " +
			"switched off, the books change only when an owner changes them.",
		Group:             backgroundwork.GroupRecords,
		Kind:              backgroundwork.KindContinuous,
		SwitchedBy:        backgroundwork.SwitchedBySetting,
		EnabledSettingKey: switchKey,
		AppliesAtRestart:  true,
		SettingKeys:       settingKeys,
		Problem: func() string {
			if !settings.Boolean(switchKey) {
				return ""
			}
			var problems []string
			if len(settings.StringList(config.SettingBudgetPassesOwnerPrincipalIDs)) == 0 {
				problems = append(problems, config.SettingBudgetPassesOwnerPrincipalIDs+" names no owner, so the pass runs for nobody")
			}
			if missing != nil {
				problems = append(problems, missing()...)
			}
			if len(problems) == 0 {
				return ""
			}
			return fmt.Sprintf("%s.", strings.Join(problems, "; "))
		},
	}
}

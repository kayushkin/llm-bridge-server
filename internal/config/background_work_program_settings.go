package config

import (
	"strings"

	"github.com/kayushkin/llm-bridge-server/internal/automation/workers/shared/workermodelroles"

	"github.com/kayushkin/llm-bridge/msg"
	"github.com/kayushkin/llm-bridge/servicesettings"
)

// The stored settings of the background work tasks that run a worker program
// with arguments (internal/automation/backgroundwork/workerprograms). Each
// holds what an older shell job passed its program: the server seeds it once,
// when it takes that job over, and a person changes it on the settings page
// after that. Every one is read at each run.
const (
	// Shared by the tasks that work on the operator's own records.
	SettingBackgroundWorkRecordsOwnerPrincipalID   = "background_work.records_owner.principal_id"
	SettingBackgroundWorkRecordsOwnerPersonID      = "background_work.records_owner.person_id"
	SettingBackgroundWorkRecordsOwnerDiscordUserID = "background_work.records_owner.discord_user_id"
	SettingBackgroundWorkRecordsOwnerCalendarID    = "background_work.records_owner.calendar_id"
	SettingBackgroundWorkRecordsOwnerTimeZone      = "background_work.records_owner.time_zone"
	SettingBackgroundWorkDashURL                   = "background_work.dash_url"

	SettingBackgroundWorkKanbanCuratorBoardIDs     = "background_work.kanban_curator.board_ids"
	SettingBackgroundWorkKanbanScoperBoardID       = "background_work.kanban_scoper.board_id"
	SettingBackgroundWorkKanbanDispatcherBoardID   = "background_work.kanban_dispatcher.board_id"
	SettingBackgroundWorkEmailClassifierBoardID    = "background_work.email_classifier.board_id"
	SettingBackgroundWorkDemoRepository            = "background_work.demo_work_loop.repository"
	SettingBackgroundWorkDemoEmailBoardID          = "background_work.demo_work_loop.email_board_id"
	SettingBackgroundWorkDemoWorkBoardID           = "background_work.demo_work_loop.work_board_id"
	SettingBackgroundWorkDemoMailsPerRun           = "background_work.demo_work_loop.mails_per_run"
	SettingBackgroundWorkDemoClassifyMaximum       = "background_work.demo_work_loop.classify_maximum"
	SettingBackgroundWorkDemoWorkerMaximum         = "background_work.demo_work_loop.worker_maximum"
	SettingBackgroundWorkContactReviewAgentJobID   = "background_work.contact_review_trigger.agent_job_id"
	SettingBackgroundWorkMatrixComposeDirectory    = "background_work.matrix_stack_update.compose_directory"
	SettingBackgroundWorkMatrixBackupDirectory     = "background_work.matrix_stack_update.backup_directory"
	SettingBackgroundWorkPhotoFacesPython          = "background_work.photo_faces.python_interpreter"
	SettingBackgroundWorkPhotoFacesThreads         = "background_work.photo_faces.threads"
	SettingBackgroundWorkPhotoFacesModelChecks     = "background_work.photo_faces.model_check_limit"
	SettingBackgroundWorkPhotoFacesGuessLimit      = "background_work.photo_faces.guess_limit"
	SettingBackgroundWorkPhotoFacesDescribeLimit   = "background_work.photo_faces.describe_limit"
	SettingBackgroundWorkMultichatImportWindow     = "background_work.multichat_message_import.window"
	SettingBackgroundWorkMultichatImportServers    = "background_work.multichat_message_import.discord_server_ids"
	SettingBackgroundWorkMultichatImportRooms      = "background_work.multichat_message_import.room_ids"
	SettingBackgroundWorkDiscordBotAccounts        = "background_work.discord_bot_messages.credential_accounts"
	SettingBackgroundWorkDiscordTimelineHomeserver = "background_work.journal_discord_timeline.matrix_homeserver"
	SettingBackgroundWorkDiscordTimelineGuilds     = "background_work.journal_discord_timeline.guild_timelines"
	SettingBackgroundWorkCalendarTimelineEntryID   = "background_work.journal_calendar_timeline.timeline_entry_id"
	SettingBackgroundWorkLocationMatchFrom         = "background_work.location_calendar_match.from"
	SettingBackgroundWorkLocationMatchTo           = "background_work.location_calendar_match.to"
	SettingBackgroundWorkPhonePointsDays           = "background_work.location_phone_points.days"
	SettingBackgroundWorkGoogleSyncFrom            = "background_work.calendar_google_sync.from"
	SettingBackgroundWorkGoogleSyncTo              = "background_work.calendar_google_sync.to"
	SettingBackgroundWorkTimeLedgerReviewMaximum   = "background_work.time_ledger_review.maximum_entries"
	SettingBackgroundWorkTimeLedgerReviewRole      = "background_work.time_ledger_review.model_role"
)

// auth-store's address and the token this server holds for it, which the
// Discord bot imports read their bot tokens with.
const (
	SettingAuthStoreURL   = "auth_store.url"
	SettingAuthStoreToken = "auth_store.token"
)

// The model roles the worker programs of the background work tasks read from
// this server's settings (GET /settings) each time they start. The scheduler
// kept them until 2026-12-11, under the keys
// BackgroundWorkModelRolesMovedFromScheduler names; the scheduler's start
// moves each stored value here once.
const (
	SettingBackgroundWorkAutoworkerAnthropicModelRole  = workermodelroles.AutoworkerAnthropic
	SettingBackgroundWorkAutoworkerCodexModelRole      = workermodelroles.AutoworkerCodex
	SettingBackgroundWorkKanbanClassifierModelRole     = workermodelroles.KanbanClassifier
	SettingBackgroundWorkKanbanScoperModelRole         = workermodelroles.KanbanScoper
	SettingBackgroundWorkKanbanDispatcherModelRole     = workermodelroles.KanbanDispatcher
	SettingBackgroundWorkEmailClassifierModelRole      = workermodelroles.EmailClassifier
	SettingBackgroundWorkEmailClassifierMergeModelRole = workermodelroles.EmailClassifierMerge
	SettingBackgroundWorkDemoMailGeneratorModelRole    = workermodelroles.DemoMailGenerator
	SettingBackgroundWorkDemoWorkerModelRole           = workermodelroles.DemoWorker
)

// BackgroundWorkModelRolesMovedFromScheduler names, for each model role
// above, the key the scheduler stored it under.
var BackgroundWorkModelRolesMovedFromScheduler = map[string]string{
	SettingBackgroundWorkAutoworkerAnthropicModelRole:  "autoworker_anthropic_model_role",
	SettingBackgroundWorkAutoworkerCodexModelRole:      "autoworker_codex_model_role",
	SettingBackgroundWorkKanbanClassifierModelRole:     "kanban_classifier_model_role",
	SettingBackgroundWorkKanbanScoperModelRole:         "kanban_scoper_model_role",
	SettingBackgroundWorkKanbanDispatcherModelRole:     "kanban_dispatcher_model_role",
	SettingBackgroundWorkEmailClassifierModelRole:      "email_classifier_model_role",
	SettingBackgroundWorkEmailClassifierMergeModelRole: "email_classifier_merge_model_role",
	SettingBackgroundWorkDemoMailGeneratorModelRole:    "demo_mail_generator_model_role",
	SettingBackgroundWorkDemoWorkerModelRole:           "demo_worker_model_role",
}

// backgroundWorkProgramSettingDefinitions declares the settings above.
func backgroundWorkProgramSettingDefinitions() []servicesettings.Definition {
	const (
		text     = msg.ServiceSettingValueTypeString
		integer  = msg.ServiceSettingValueTypeInteger
		list     = msg.ServiceSettingValueTypeStringList
		duration = msg.ServiceSettingValueTypeDuration
	)
	const dateOrOffset = " A date (2006-01-02) or an offset from the day of the run, such as -60 days, +1 day or +2 years, worked out in the server's own time zone."
	return []servicesettings.Definition{
		backgroundWorkSetting(SettingBackgroundWorkRecordsOwnerPrincipalID, text,
			"The principal whose records the connected-records tasks import and pass over, principal-store's id (principal_000001). Each of their runs gets it as LLM_BRIDGE_RECORDS_OWNER_PRINCIPAL_ID, which the programs send as owner_principal_id; empty stops those runs. No shell job named it, so the server never seeds it."),
		backgroundWorkSetting(SettingBackgroundWorkRecordsOwnerPersonID, text,
			"The records owner's own people-store person (person_000001): the -operator, -self-person and -operator-person-id the photo, message and journal tasks pass."),
		backgroundWorkSetting(SettingBackgroundWorkRecordsOwnerDiscordUserID, text,
			"The records owner's Discord user id: the -operator-discord-id the Discord journal timeline and the time ledger import pass."),
		backgroundWorkSetting(SettingBackgroundWorkRecordsOwnerCalendarID, text,
			"The calendar-store calendar (calendar_000001) the Google sync, the calendar journal timeline and the time ledger import read: their -calendar."),
		backgroundWorkSetting(SettingBackgroundWorkRecordsOwnerTimeZone, text,
			"The records owner's time zone (an IANA name such as America/Los_Angeles): the -time-zone the calendar journal timeline and the time ledger import pass."),
		backgroundWorkSetting(SettingBackgroundWorkDashURL, text,
			"Where dash answers, as DASH_URL for the tasks that read Google Calendar through it. Their dash token is read from dash's running unit at each run and never stored."),

		backgroundWorkSetting(SettingBackgroundWorkKanbanCuratorBoardIDs, list,
			"The kanban boards the curator closes cards on, comma-separated board ids; each run curates each board in turn."),
		backgroundWorkSetting(SettingBackgroundWorkKanbanScoperBoardID, text, "The kanban board whose goal cards the scoper splits (-board-id)."),
		backgroundWorkSetting(SettingBackgroundWorkKanbanDispatcherBoardID, text, "The kanban board whose Backlog the dispatcher starts sessions for (-board-id)."),
		backgroundWorkSetting(SettingBackgroundWorkEmailClassifierBoardID, text, "The kanban board the email classifier files mail onto (-board-id)."),
		backgroundWorkSetting(SettingBackgroundWorkDemoRepository, text, "The repository the demo work loop writes mail about and works in (-repo)."),
		backgroundWorkSetting(SettingBackgroundWorkDemoEmailBoardID, text, "The kanban board the demo work loop files its mail onto (-board-id, -email-board-id)."),
		backgroundWorkSetting(SettingBackgroundWorkDemoWorkBoardID, text, "The kanban board the demo work loop's workers take cards from (-work-board-id)."),
		backgroundWorkSetting(SettingBackgroundWorkDemoMailsPerRun, integer, "How many messages the demo mail generator writes each run (-count)."),
		backgroundWorkSetting(SettingBackgroundWorkDemoClassifyMaximum, integer, "The most messages the demo loop's email classifier files each run (-max)."),
		backgroundWorkSetting(SettingBackgroundWorkDemoWorkerMaximum, integer, "The most cards each demo worker step takes each run (-max)."),
		backgroundWorkSetting(SettingBackgroundWorkContactReviewAgentJobID, integer, "The scheduler agent job the contact review trigger starts when people wait for review."),
		backgroundWorkSetting(SettingBackgroundWorkMatrixComposeDirectory, text, "The folder of the Docker Compose project that runs Synapse and the mautrix bridges (MULTICHAT_COMPOSE_DIR)."),
		backgroundWorkSetting(SettingBackgroundWorkMatrixBackupDirectory, text, "The folder the Matrix stack update writes its backups into before it updates (MATRIX_BACKUP_DIR)."),
		backgroundWorkSetting(SettingBackgroundWorkPhotoFacesPython, text, "The Python interpreter, with the face libraries installed, that runs the face finder."),
		backgroundWorkSetting(SettingBackgroundWorkPhotoFacesThreads, integer, "How many threads the face finder uses (--threads)."),
		backgroundWorkSetting(SettingBackgroundWorkPhotoFacesModelChecks, integer, "The most photos with undecided people photo-match-people shows a model each run (-model-check)."),
		backgroundWorkSetting(SettingBackgroundWorkPhotoFacesDescribeLimit, integer, "The most new photos photo-describe describes each run (-limit)."),
		backgroundWorkSetting(SettingBackgroundWorkPhotoFacesGuessLimit, integer, "The most face groups photo-guess-face-groups asks a model about each run (-limit)."),
		backgroundWorkSetting(SettingBackgroundWorkMultichatImportWindow, duration, "How far back each multichat message import reads (-window)."),
		backgroundWorkSetting(SettingBackgroundWorkMultichatImportServers, list, "The Discord servers whose channels the multichat message import keeps, comma-separated server ids (one -discord-server each)."),
		backgroundWorkSetting(SettingBackgroundWorkMultichatImportRooms, list, "Other Matrix rooms the multichat message import keeps, comma-separated room ids (one -room each)."),
		backgroundWorkSetting(SettingBackgroundWorkDiscordBotAccounts, list, "The auth-store accounts of the Discord bots whose messages are imported and read again, comma-separated; each run imports each in turn (-credential-account)."),
		backgroundWorkSetting(SettingBackgroundWorkDiscordTimelineHomeserver, text, "The Matrix homeserver whose Discord bridge names the operator's account (-matrix-homeserver)."),
		backgroundWorkSetting(SettingBackgroundWorkDiscordTimelineGuilds, list, "Which journal timeline each Discord server's events go on, comma-separated server=entry pairs (one -guild-timeline each)."),
		backgroundWorkSetting(SettingBackgroundWorkCalendarTimelineEntryID, text, "The journal entry whose timeline every past calendar event goes on (-timeline)."),
		backgroundWorkSetting(SettingBackgroundWorkLocationMatchFrom, text, "The first day location-match-calendar reads (-from)."+dateOrOffset),
		backgroundWorkSetting(SettingBackgroundWorkLocationMatchTo, text, "The last day location-match-calendar reads (-to)."+dateOrOffset),
		backgroundWorkSetting(SettingBackgroundWorkPhonePointsDays, integer, "How many days of phone points each run turns into visits (-days)."),
		backgroundWorkSetting(SettingBackgroundWorkGoogleSyncFrom, text, "The first day the Google calendar sync reads (-from)."+dateOrOffset),
		backgroundWorkSetting(SettingBackgroundWorkGoogleSyncTo, text, "The last day the Google calendar sync reads (-to)."+dateOrOffset),
		backgroundWorkSetting(SettingBackgroundWorkTimeLedgerReviewMaximum, integer, "The most time entries each review run asks a model about (-max-entries)."),
		{Key: SettingBackgroundWorkTimeLedgerReviewRole, EnvironmentVariable: backgroundWorkSettingVariable(SettingBackgroundWorkTimeLedgerReviewRole), Kind: msg.ServiceSettingKindBehavior, ValueType: msg.ServiceSettingValueTypeModelRole, Editable: true, Required: true, Default: "time-entry-reviewer",
			Description: "The model-store role whose models review time entries (time-ledger-review -role). Read at each run."},

		backgroundWorkModelRole(SettingBackgroundWorkEmailClassifierModelRole, workermodelroles.DefaultEmailClassifier, false,
			"The role email-classifier's filing pass and deadline backfill ask for, in the email classifier and the demo work loop. It reads each batch of new mail and decides which card it joins or whether it starts one. Default, not efficient: telling a task from a record is the judgment the cheap tier got wrong."),
		backgroundWorkModelRole(SettingBackgroundWorkEmailClassifierMergeModelRole, workermodelroles.DefaultEmailClassifierMerge, false,
			"The role email-classifier's card-merge pass asks for. It makes one call per fifty cards, so it is where a cheaper role pays most; the efficient tier answered fifty-card batches with an empty list on 2026-09-24."),
		backgroundWorkModelRole(SettingBackgroundWorkKanbanClassifierModelRole, workermodelroles.DefaultKanbanClassifier, false,
			"The role kanban-classifier asks for when it files an agent session onto the board."),
		backgroundWorkModelRole(SettingBackgroundWorkKanbanScoperModelRole, workermodelroles.DefaultKanbanScoper, false,
			"The role kanban-scoper asks for when it splits a goal card into sub-cards."),
		backgroundWorkModelRole(SettingBackgroundWorkDemoMailGeneratorModelRole, workermodelroles.DefaultDemoMailGenerator, false,
			"The role demo-mail-generator asks for when it writes the demo mailbox's messages."),
		backgroundWorkModelRole(SettingBackgroundWorkAutoworkerAnthropicModelRole, workermodelroles.DefaultAutoworkerAnthropic, true,
			"The role autoworker's Claude Code lane starts its worker sessions on."),
		backgroundWorkModelRole(SettingBackgroundWorkAutoworkerCodexModelRole, workermodelroles.DefaultAutoworkerCodex, true,
			"The role autoworker's Codex lane starts its worker sessions on. The codex harness runs only OpenAI models."),
		backgroundWorkModelRole(SettingBackgroundWorkKanbanDispatcherModelRole, workermodelroles.DefaultKanbanDispatcher, true,
			"The role kanban-dispatcher starts a session on for a board's Backlog card. It outranks the model of the bundle the board gives the card; a card whose instance's harness cannot run the role's first model is not dispatched."),
		backgroundWorkModelRole(SettingBackgroundWorkDemoWorkerModelRole, workermodelroles.DefaultDemoWorker, true,
			"The role demo-worker starts its dispatch and review sessions on. It outranks the model of the bundle the board names."),
	}
}

// backgroundWorkModelRole declares a model role a worker program reads from
// this server's settings when it starts.
func backgroundWorkModelRole(key, defaultRole string, startsSessions bool, description string) servicesettings.Definition {
	how := " A model-store role: its models are tried in order, one call after another. Read by the program each time it starts, so a change applies to the next run."
	if startsSessions {
		how = " A model-store role: the session runs on the role's first model, with no fallback to the rest, and is not started when its harness cannot run that model. Read when each session is started."
	}
	return servicesettings.Definition{
		Key: key, EnvironmentVariable: backgroundWorkSettingVariable(key),
		Kind: msg.ServiceSettingKindBehavior, ValueType: msg.ServiceSettingValueTypeModelRole, Editable: true, Required: true, Default: defaultRole,
		Description: description + how,
	}
}

// backgroundWorkSetting declares one argument a task passes its program. It
// starts empty, which leaves the argument out, so the program's own default
// applies, or, for one the program cannot do without, stops the runs and says
// so on the task.
func backgroundWorkSetting(key string, valueType msg.ServiceSettingValueType, description string) servicesettings.Definition {
	return servicesettings.Definition{
		Key: key, EnvironmentVariable: backgroundWorkSettingVariable(key),
		Kind: msg.ServiceSettingKindBehavior, ValueType: valueType, Editable: true,
		Description: description + " Read at each run. The server seeds it once, from the shell job it takes over; empty leaves the argument out.",
	}
}

// backgroundWorkSettingVariable is the variable that seeds key once:
// LLMBRIDGE_ and the key in capitals, its dots as underscores.
func backgroundWorkSettingVariable(key string) string {
	return "LLMBRIDGE_" + strings.ToUpper(strings.ReplaceAll(key, ".", "_"))
}

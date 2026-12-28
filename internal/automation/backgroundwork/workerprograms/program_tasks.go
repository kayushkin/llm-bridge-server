package workerprograms

import (
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/automation/backgroundwork"
	"github.com/kayushkin/llm-bridge-server/internal/config"
)

// programTask is a task that runs one or more programs, in order, with
// arguments it keeps in stored settings. Each replaced a shell job whose
// command passed those arguments; the server takes the job over at start,
// seeding the settings from its command (program_commands.go).
type programTask struct {
	taskKey     string
	title       string
	description string
	group       backgroundwork.Group
	schedule    string
	timeout     time.Duration
	// steps run in order, and a run stops at the first that fails.
	steps []programStep
	// mergesMatchingJobs: several switched-on shell jobs ran the program,
	// one item each (a board, an account), and the task takes them all,
	// keeping each item in its list setting.
	mergesMatchingJobs bool
	// startsSessions: a program starts sessions, which run as
	// scheduler.agent_job_principal_id.
	startsSessions bool
	// actsForRecordsOwner: the programs work on connected records, for the
	// owner background_work.records_owner.principal_id names.
	actsForRecordsOwner bool
	// readsAuthStore: a program reads a credential from auth-store, at the
	// address and with the token this server holds.
	readsAuthStore bool
	// programsDirectoryOnPath: a program runs others by name (gh, the
	// programs beside it), so the programs directory leads PATH.
	programsDirectoryOnPath bool
	// modelRoleSettingKeys are model roles a program reads from this
	// server's settings itself, shown on the task.
	modelRoleSettingKeys []string
}

// programStep is one program a task runs.
type programStep struct {
	// fileName is the program's name in the programs directory, and what an
	// older shell job's command names it by.
	fileName  string
	arguments []stepArgument
	// interpreterSettingKey, when set, names the setting holding the
	// interpreter that runs fileName, a script, with interpreterFlags first.
	interpreterSettingKey string
	interpreterFlags      []string
	// niceness, when above zero, runs the step under nice -n niceness.
	niceness int
	// newerThanShellJobs is set on a step added since the task took over its
	// shell job, so no older command holds it.
	newerThanShellJobs bool
}

// stepArgument is one argument a step passes, and how an older command
// passed it.
//
//sumtype:decl
type stepArgument interface{ stepArgument() }

// fixedFlag is a flag the step always passes, with no value. A command
// recognized as the step must pass it too.
type fixedFlag struct{ flag string }

// settingFlag passes "flag value" with the setting's value, and leaves the
// flag out when the setting is empty. A command's value seeds the setting.
type settingFlag struct {
	flag       string
	settingKey string
	required   bool
}

// listSettingFlag passes the flag once for each item of a list setting. A
// command's repeated flag seeds the list.
type listSettingFlag struct {
	flag       string
	settingKey string
}

// perItemSettingFlag runs the step once for each item of a list setting,
// passing "flag item". Each merged command adds its value to the list.
type perItemSettingFlag struct {
	flag       string
	settingKey string
}

// dateSettingFlag passes "flag 2006-01-02", the setting's date or the day
// its offset names counted from the run. A command's literal date or
// $(date -d '<offset>' +%F) seeds the setting.
type dateSettingFlag struct {
	flag       string
	settingKey string
}

// serverSettingFlag passes "flag value" with a setting this server already
// holds for another reason. A command's value is set aside: the server's is
// the one source.
type serverSettingFlag struct {
	flag       string
	settingKey string
}

// serverAddressFlag passes "flag <this server's address><path>". A command's
// value is set aside.
type serverAddressFlag struct {
	flag string
	path string
}

// positionalSetting passes the setting's value as a word with no flag.
type positionalSetting struct {
	settingKey string
	required   bool
}

// seededVariable sets NAME=value in the step's environment from a setting.
// A command's NAME=value assignment seeds the setting.
type seededVariable struct {
	name       string
	settingKey string
	required   bool
}

// serverSettingVariable sets NAME=value from a setting this server already
// holds. A command's assignment is set aside.
type serverSettingVariable struct {
	name       string
	settingKey string
}

// serverAddressVariable sets NAME=<this server's address><path>. A command's
// assignment is set aside.
type serverAddressVariable struct {
	name string
	path string
}

// dashTokenVariable sets DASH_TOKEN to the token dash's running unit holds,
// read at each run and never stored. A command's assignment is set aside.
type dashTokenVariable struct{}

func (fixedFlag) stepArgument()             {}
func (settingFlag) stepArgument()           {}
func (listSettingFlag) stepArgument()       {}
func (perItemSettingFlag) stepArgument()    {}
func (dateSettingFlag) stepArgument()       {}
func (serverSettingFlag) stepArgument()     {}
func (serverAddressFlag) stepArgument()     {}
func (positionalSetting) stepArgument()     {}
func (seededVariable) stepArgument()        {}
func (serverSettingVariable) stepArgument() {}
func (serverAddressVariable) stepArgument() {}
func (dashTokenVariable) stepArgument()     {}

const dashTokenVariableName = "DASH_TOKEN"

// dashURLVariable is where the programs that read Google Calendar find dash.
var dashURLVariable = seededVariable{name: "DASH_URL", settingKey: config.SettingBackgroundWorkDashURL}

// programTasksInPageOrder is every task that runs programs with arguments.
var programTasksInPageOrder = []programTask{
	{
		taskKey: "autoworker", title: "Autoworker", group: backgroundwork.GroupProjectsAndWork,
		description: "Starts a budgeted worker session on an open todo when a subscription's usage is behind its reset curve, one lane for Claude Code and one for Codex. Off, no todo is worked on unasked.",
		schedule:    "*/5 * * * *", timeout: 15 * time.Minute, startsSessions: true,
		steps:                []programStep{{fileName: "autoworker"}},
		modelRoleSettingKeys: []string{config.SettingBackgroundWorkAutoworkerAnthropicModelRole, config.SettingBackgroundWorkAutoworkerCodexModelRole},
	},
	{
		taskKey: "autoworker_reviewer", title: "Autoworker reviewer", group: backgroundwork.GroupProjectsAndWork,
		description: "Nudges a finished autoworker session to finish the obvious work it left before the curator closes its card. Off, a worker that stopped short stays stopped.",
		schedule:    "*/5 * * * *", timeout: 10 * time.Minute,
		steps: []programStep{{fileName: "autoworker-reviewer"}},
	},
	{
		taskKey: "kanban_curator", title: "Kanban curator", group: backgroundwork.GroupProjectsAndWork,
		description: "Closes the cards of agent runs whose sessions have ended, on each board it is given. Off, finished runs stay in progress on their boards.",
		schedule:    "*/5 * * * *", timeout: 5 * time.Minute, mergesMatchingJobs: true,
		steps: []programStep{{fileName: "kanban-curator", arguments: []stepArgument{
			perItemSettingFlag{flag: "-board-id", settingKey: config.SettingBackgroundWorkKanbanCuratorBoardIDs},
		}}},
	},
	{
		taskKey: "kanban_classifier", title: "Kanban classifier", group: backgroundwork.GroupProjectsAndWork,
		description: "Files chat sessions worth tracking onto the agent runs board as cards, with a cheap model. Off, new sessions get no card.",
		schedule:    "*/15 * * * *", timeout: 15 * time.Minute,
		steps:                []programStep{{fileName: "kanban-classifier"}},
		modelRoleSettingKeys: []string{config.SettingBackgroundWorkKanbanClassifierModelRole},
	},
	{
		taskKey: "kanban_scoper", title: "Kanban scoper", group: backgroundwork.GroupProjectsAndWork,
		description: "Splits each new goal card on its board into sub-cards a worker can take, one model call per goal. Off, goals wait unsplit and the dispatcher has nothing to start.",
		schedule:    "*/5 * * * *", timeout: 5 * time.Minute,
		steps: []programStep{{fileName: "kanban-scoper", arguments: []stepArgument{
			settingFlag{flag: "-board-id", settingKey: config.SettingBackgroundWorkKanbanScoperBoardID, required: true},
		}}},
		modelRoleSettingKeys: []string{config.SettingBackgroundWorkKanbanScoperModelRole},
	},
	{
		taskKey: "kanban_dispatcher", title: "Kanban dispatcher", group: backgroundwork.GroupProjectsAndWork,
		description: "Starts or continues a session for each sub-card in its board's Backlog, and rolls a parent card up once its children settle. Off, the Backlog waits.",
		schedule:    "*/5 * * * *", timeout: 5 * time.Minute, startsSessions: true,
		steps: []programStep{{fileName: "kanban-dispatcher", arguments: []stepArgument{
			settingFlag{flag: "-board-id", settingKey: config.SettingBackgroundWorkKanbanDispatcherBoardID, required: true},
		}}},
		modelRoleSettingKeys: []string{config.SettingBackgroundWorkKanbanDispatcherModelRole},
	},
	{
		taskKey: "email_classifier", title: "Email classifier", group: backgroundwork.GroupProjectsAndWork,
		description: "Files new mail onto cards of its board: each message joins the card it belongs to or starts one. Off, mail arrives with no card. It reads mail as its own service principal, which reaches only the mail accounts it holds can_read_mail on.",
		schedule:    "*/15 * * * *", timeout: 15 * time.Minute,
		steps: []programStep{{fileName: "email-classifier", arguments: []stepArgument{
			settingFlag{flag: "-board-id", settingKey: config.SettingBackgroundWorkEmailClassifierBoardID, required: true},
		}}},
		modelRoleSettingKeys: []string{config.SettingBackgroundWorkEmailClassifierModelRole, config.SettingBackgroundWorkEmailClassifierMergeModelRole},
	},
	{
		taskKey: "demo_work_loop", title: "Demo work loop", group: backgroundwork.GroupProjectsAndWork,
		description: "Runs the simulated team of the demo repository: writes work mail about it, files the mail onto the demo email board, promotes cards to the work board, dispatches workers and reviews their work, stopping at the first step that fails. Off, the demo stands still.",
		schedule:    "*/30 8-16 * * 1-5", timeout: 15 * time.Minute, startsSessions: true, programsDirectoryOnPath: true,
		steps: []programStep{
			{fileName: "demo-mail-generator", arguments: []stepArgument{
				settingFlag{flag: "-count", settingKey: config.SettingBackgroundWorkDemoMailsPerRun},
				settingFlag{flag: "-repo", settingKey: config.SettingBackgroundWorkDemoRepository, required: true},
			}},
			{fileName: "email-classifier", arguments: []stepArgument{
				settingFlag{flag: "-board-id", settingKey: config.SettingBackgroundWorkDemoEmailBoardID, required: true},
				settingFlag{flag: "-max", settingKey: config.SettingBackgroundWorkDemoClassifyMaximum},
			}},
			demoWorkerStep("-promote"),
			demoWorkerStep("-dispatch"),
			demoWorkerStep("-review"),
		},
		modelRoleSettingKeys: []string{
			config.SettingBackgroundWorkDemoMailGeneratorModelRole, config.SettingBackgroundWorkEmailClassifierModelRole,
			config.SettingBackgroundWorkEmailClassifierMergeModelRole, config.SettingBackgroundWorkDemoWorkerModelRole,
		},
	},
	{
		taskKey: "discord_emoji_refresh", title: "Discord emoji catalog", group: backgroundwork.GroupRecords,
		description: "Refreshes multichat's catalog of the custom emoji in the Discord servers the bridge sees. Off, new emoji show as their names.",
		schedule:    "17 6 * * *", timeout: 5 * time.Minute,
		steps: []programStep{{fileName: "refresh-discord-emoji.sh", arguments: []stepArgument{
			serverAddressVariable{name: "MULTICHAT_URL", path: "/messaging"},
		}}},
	},
	{
		taskKey: "contact_review_trigger", title: "Contact review trigger", group: backgroundwork.GroupRecords,
		description: "Starts the contact review agent job when chat contacts wait for someone to say who they are. Off, they wait until a person looks.",
		schedule:    "*/5 * * * *", timeout: 2 * time.Minute,
		steps: []programStep{{fileName: "contact-review-trigger.sh", arguments: []stepArgument{
			positionalSetting{settingKey: config.SettingBackgroundWorkContactReviewAgentJobID, required: true},
		}}},
	},
	{
		taskKey: "chat_short_names", title: "Chat short names", group: backgroundwork.GroupRecords,
		description: "Gives every chat that has none a short name to type in a page address. Off, new chats have none.",
		schedule:    "17 * * * *", timeout: 30 * time.Minute,
		steps: []programStep{{fileName: "assign-short-names.sh", arguments: []stepArgument{
			serverAddressVariable{name: "MULTICHAT_URL", path: "/messaging"},
		}}},
	},
	{
		taskKey: "people_multichat_import", title: "People from chat contacts", group: backgroundwork.GroupRecords,
		description: "Proposes a people-store suggestion for each chat contact multichat reports that no person holds yet, for a person to decide. Off, new contacts are not proposed.",
		schedule:    "7 * * * *", timeout: 10 * time.Minute, actsForRecordsOwner: true,
		steps: []programStep{{fileName: "people-import-multichat"}},
	},
	{
		taskKey: "photo_faces", title: "Faces in photos", group: backgroundwork.GroupRecords,
		description: "Describes and tags new photos and marks private papers, finds the faces in them, proposes who each is, gathers the unnamed ones into groups and asks a model to guess who each group is, stopping at the first step that fails. Off, new photos get no description, faces or names.",
		schedule:    "23 * * * *", timeout: 55 * time.Minute, actsForRecordsOwner: true,
		steps: []programStep{
			// First, so that a private paper is marked before any other pass
			// could link people to it or show it to a model.
			{fileName: "photo-describe", newerThanShellJobs: true, arguments: []stepArgument{
				settingFlag{flag: "-limit", settingKey: config.SettingBackgroundWorkPhotoFacesDescribeLimit},
			}},
			{fileName: "find_faces.py", interpreterSettingKey: config.SettingBackgroundWorkPhotoFacesPython, interpreterFlags: []string{"-I"}, niceness: 10,
				arguments: []stepArgument{
					serverAddressFlag{flag: "--store-url", path: "/photos"},
					settingFlag{flag: "--threads", settingKey: config.SettingBackgroundWorkPhotoFacesThreads},
				}},
			{fileName: "photo-match-people", arguments: []stepArgument{
				settingFlag{flag: "-operator", settingKey: config.SettingBackgroundWorkRecordsOwnerPersonID, required: true},
				settingFlag{flag: "-model-check", settingKey: config.SettingBackgroundWorkPhotoFacesModelChecks},
			}},
			{fileName: "photo-group-faces"},
			{fileName: "photo-guess-face-groups", arguments: []stepArgument{
				settingFlag{flag: "-operator", settingKey: config.SettingBackgroundWorkRecordsOwnerPersonID, required: true},
				settingFlag{flag: "-limit", settingKey: config.SettingBackgroundWorkPhotoFacesGuessLimit},
			}},
		},
	},
	{
		taskKey: "multichat_message_import", title: "Chat messages from multichat", group: backgroundwork.GroupRecords,
		description: "Copies the recent messages of direct chats, small groups and the named Discord servers and rooms from multichat into message-store. Off, message-store falls behind the chats.",
		schedule:    "17 * * * *", timeout: 15 * time.Minute, actsForRecordsOwner: true,
		steps: []programStep{{fileName: "message-import-multichat", arguments: []stepArgument{
			settingFlag{flag: "-window", settingKey: config.SettingBackgroundWorkMultichatImportWindow},
			settingFlag{flag: "-self-person", settingKey: config.SettingBackgroundWorkRecordsOwnerPersonID, required: true},
			listSettingFlag{flag: "-discord-server", settingKey: config.SettingBackgroundWorkMultichatImportServers},
			listSettingFlag{flag: "-room", settingKey: config.SettingBackgroundWorkMultichatImportRooms},
		}}},
	},
	{
		taskKey: "discord_bot_message_import", title: "Discord bot messages", group: backgroundwork.GroupRecords,
		description: "Imports what each Discord bot account sent and could read since its last import into message-store, one account after another. Off, the bots' channels fall behind.",
		schedule:    "7-59/10 * * * *", timeout: 30 * time.Minute, actsForRecordsOwner: true, readsAuthStore: true, mergesMatchingJobs: true,
		steps: []programStep{{fileName: "message-import-discord-bot", arguments: []stepArgument{
			perItemSettingFlag{flag: "-credential-account", settingKey: config.SettingBackgroundWorkDiscordBotAccounts},
		}}},
	},
	{
		taskKey: "discord_bot_message_reread", title: "Discord bot messages, read again", group: backgroundwork.GroupRecords,
		description: "Reads every channel of each Discord bot account again from the start, to catch edits and deletions the regular import cannot see. Off, those changes are missed.",
		schedule:    "30 11 * * *", timeout: 3 * time.Hour, actsForRecordsOwner: true, readsAuthStore: true, mergesMatchingJobs: true,
		steps: []programStep{{fileName: "message-import-discord-bot", arguments: []stepArgument{
			perItemSettingFlag{flag: "-credential-account", settingKey: config.SettingBackgroundWorkDiscordBotAccounts},
			fixedFlag{flag: "-full"},
		}}},
	},
	{
		taskKey: "journal_discord_timeline", title: "Discord events on journal timelines", group: backgroundwork.GroupRecords,
		description: "Puts the Discord events the records owner went to on the journal timeline of each server and of each person who went. Off, new events are left off the timelines.",
		schedule:    "20 */3 * * *", timeout: 10 * time.Minute, actsForRecordsOwner: true,
		steps: []programStep{{fileName: "journal-timeline-discord-events", arguments: []stepArgument{
			serverSettingFlag{flag: "-discord-signup-store-url", settingKey: config.SettingMessagingDiscordSignupStoreURL},
			settingFlag{flag: "-operator-discord-id", settingKey: config.SettingBackgroundWorkRecordsOwnerDiscordUserID, required: true},
			settingFlag{flag: "-matrix-homeserver", settingKey: config.SettingBackgroundWorkDiscordTimelineHomeserver},
			listSettingFlag{flag: "-guild-timeline", settingKey: config.SettingBackgroundWorkDiscordTimelineGuilds},
		}}},
	},
	{
		taskKey: "journal_calendar_timeline", title: "Calendar events on journal timelines", group: backgroundwork.GroupRecords,
		description: "Puts past calendar events on the calendar's journal timeline and on the timeline of each person an event is linked to. Off, new events are left off the timelines.",
		schedule:    "40 9 * * *", timeout: 10 * time.Minute, actsForRecordsOwner: true,
		steps: []programStep{{fileName: "journal-timeline-calendar-events", arguments: []stepArgument{
			settingFlag{flag: "-calendar", settingKey: config.SettingBackgroundWorkRecordsOwnerCalendarID, required: true},
			settingFlag{flag: "-timeline", settingKey: config.SettingBackgroundWorkCalendarTimelineEntryID, required: true},
			settingFlag{flag: "-operator-person-id", settingKey: config.SettingBackgroundWorkRecordsOwnerPersonID, required: true},
			settingFlag{flag: "-time-zone", settingKey: config.SettingBackgroundWorkRecordsOwnerTimeZone},
		}}},
	},
	{
		taskKey: "location_calendar_match", title: "Calendar events and places", group: backgroundwork.GroupRecords,
		description: "Ties the Google Calendar events of a window of days to where the records owner was for them: a visit, a flight, a journey. Off, new events stay unplaced.",
		schedule:    "10 15 * * *", timeout: 15 * time.Minute, actsForRecordsOwner: true,
		steps: []programStep{{fileName: "location-match-calendar", arguments: []stepArgument{
			dashURLVariable, dashTokenVariable{},
			dateSettingFlag{flag: "-from", settingKey: config.SettingBackgroundWorkLocationMatchFrom},
			dateSettingFlag{flag: "-to", settingKey: config.SettingBackgroundWorkLocationMatchTo},
		}}},
	},
	{
		taskKey: "location_phone_points", title: "Visits and journeys from phone points", group: backgroundwork.GroupRecords,
		description: "Turns the points the phone sent into visits and movements, names the town of each new place offline, and groups the time away from home into journeys, stopping at the first step that fails. Off, phone points pile up unread.",
		schedule:    "25 */3 * * *", timeout: 15 * time.Minute, actsForRecordsOwner: true,
		steps: []programStep{
			{fileName: "location-segment-phone-points", arguments: []stepArgument{
				settingFlag{flag: "-days", settingKey: config.SettingBackgroundWorkPhonePointsDays},
			}},
			{fileName: "location-name-localities", arguments: []stepArgument{
				serverSettingVariable{name: "LOCATION_STORE_GEONAMES_DIRECTORY", settingKey: config.SettingLocationsGeonamesDirectory},
			}},
			{fileName: "location-group-journeys"},
		},
	},
	{
		taskKey: "calendar_google_sync", title: "Google Calendar into calendar-store", group: backgroundwork.GroupRecords,
		description: "Imports the events of the records owner's Google calendar, read through dash, into calendar-store, each series once with its changed and deleted dates. Off, calendar-store falls behind the calendar.",
		schedule:    "20 9 * * *", timeout: 10 * time.Minute, actsForRecordsOwner: true,
		steps: []programStep{{fileName: "calendar-store-sync-google", arguments: []stepArgument{
			dashURLVariable, dashTokenVariable{},
			settingFlag{flag: "-calendar", settingKey: config.SettingBackgroundWorkRecordsOwnerCalendarID, required: true},
			dateSettingFlag{flag: "-from", settingKey: config.SettingBackgroundWorkGoogleSyncFrom},
			dateSettingFlag{flag: "-to", settingKey: config.SettingBackgroundWorkGoogleSyncTo},
		}}},
	},
	{
		taskKey: "time_ledger_import", title: "Time ledger import", group: backgroundwork.GroupRecords,
		description: "Brings into the time ledger what the records owner planned or did: journeys, calendar events and the Discord events they went to. Off, the ledger falls behind.",
		schedule:    "0 10 * * *", timeout: 30 * time.Minute, actsForRecordsOwner: true,
		steps: []programStep{{fileName: "time-ledger-import", arguments: []stepArgument{
			settingFlag{flag: "-calendar", settingKey: config.SettingBackgroundWorkRecordsOwnerCalendarID, required: true},
			settingFlag{flag: "-operator-discord-id", settingKey: config.SettingBackgroundWorkRecordsOwnerDiscordUserID},
			settingFlag{flag: "-time-zone", settingKey: config.SettingBackgroundWorkRecordsOwnerTimeZone},
		}}},
	},
	{
		taskKey: "time_ledger_gather_evidence", title: "Time ledger evidence", group: backgroundwork.GroupRecords,
		description: "Links to each time entry the visits, photos and spending that show where the records owner was and what it cost. Off, new entries have no evidence for the review.",
		schedule:    "15 10 * * *", timeout: 30 * time.Minute, actsForRecordsOwner: true,
		steps: []programStep{{fileName: "time-ledger-gather-evidence"}},
	},
	{
		taskKey: "time_ledger_review", title: "Time ledger review", group: backgroundwork.GroupRecords,
		description: "Asks a model, for each ended time entry with evidence no review has seen, whether the records owner did it, and keeps the answer for a person to decide. Off, entries wait unreviewed.",
		schedule:    "30 10 * * *", timeout: 30 * time.Minute, actsForRecordsOwner: true,
		steps: []programStep{{fileName: "time-ledger-review", arguments: []stepArgument{
			settingFlag{flag: "-max-entries", settingKey: config.SettingBackgroundWorkTimeLedgerReviewMaximum},
			settingFlag{flag: "-role", settingKey: config.SettingBackgroundWorkTimeLedgerReviewRole, required: true},
		}}},
	},
	{
		taskKey: "matrix_stack_update", title: "Matrix stack update", group: backgroundwork.GroupUpkeep,
		description: "Backs up Synapse and the mautrix bridges, pulls their newest images, restarts them and checks every bridge answers. Off, the chat bridges fall behind their releases.",
		schedule:    "0 11 * * 2", timeout: 30 * time.Minute,
		steps: []programStep{{fileName: "update-matrix-stack.sh", arguments: []stepArgument{
			seededVariable{name: "MULTICHAT_COMPOSE_DIR", settingKey: config.SettingBackgroundWorkMatrixComposeDirectory, required: true},
			seededVariable{name: "MATRIX_BACKUP_DIR", settingKey: config.SettingBackgroundWorkMatrixBackupDirectory, required: true},
		}}},
	},
}

// demoWorkerStep is one of the demo worker's three steps, which differ only
// in the flag that picks the step.
func demoWorkerStep(stepFlag string) programStep {
	return programStep{fileName: "demo-worker", arguments: []stepArgument{
		fixedFlag{flag: stepFlag},
		settingFlag{flag: "-email-board-id", settingKey: config.SettingBackgroundWorkDemoEmailBoardID, required: true},
		settingFlag{flag: "-work-board-id", settingKey: config.SettingBackgroundWorkDemoWorkBoardID, required: true},
		settingFlag{flag: "-repo", settingKey: config.SettingBackgroundWorkDemoRepository, required: true},
		settingFlag{flag: "-max", settingKey: config.SettingBackgroundWorkDemoWorkerMaximum},
	}}
}

// programTaskOfKey answers the task of a key among programTasksInPageOrder.
func programTaskOfKey(taskKey string) (programTask, bool) {
	for _, task := range programTasksInPageOrder {
		if task.taskKey == taskKey {
			return task, true
		}
	}
	return programTask{}, false
}

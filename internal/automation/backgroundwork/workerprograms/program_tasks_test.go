package workerprograms

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/config"
)

const wrapped = "set -a; . $HOME/.config/workers/tools.env; set +a; "

// The commands older shell jobs ran the program tasks with, with made-up
// paths, ids and boards.
var programTaskCommands = map[string][]string{
	"autoworker":          {wrapped + "exec $HOME/bin/autoworker"},
	"autoworker_reviewer": {wrapped + "exec /opt/bridge/bin/autoworker-reviewer"},
	"kanban_curator": {
		wrapped + "exec $HOME/bin/kanban-curator -board-id board-a",
		wrapped + "exec $HOME/bin/kanban-curator -board-id board-b",
	},
	"kanban_classifier": {wrapped + "exec $HOME/bin/kanban-classifier"},
	"kanban_scoper":     {wrapped + "exec $HOME/bin/kanban-scoper -board-id board-a"},
	"kanban_dispatcher": {wrapped + "exec $HOME/bin/kanban-dispatcher -board-id=board-a"},
	"email_classifier":  {wrapped + "exec $HOME/bin/email-classifier -board-id mail-board"},
	"demo_work_loop":    {demoLoopCommand},
	"discord_emoji_refresh": {
		wrapped + `MULTICHAT_URL="$LLM_BRIDGE_URL/messaging" exec $HOME/bin/refresh-discord-emoji.sh`,
	},
	"contact_review_trigger": {wrapped + "exec $HOME/bin/contact-review-trigger.sh 7"},
	"chat_short_names": {
		wrapped + `MULTICHAT_URL="$LLM_BRIDGE_URL/messaging" exec $HOME/bin/assign-short-names.sh`,
	},
	"people_multichat_import": {wrapped + `exec "$HOME/bin/people-import-multichat"`},
	"photo_faces":             {photoFacesCommand},
	"multichat_message_import": {
		wrapped + `exec "$HOME/bin/message-import-multichat" -window 72h -self-person person_000001 -discord-server 111 -discord-server 222 -room "!room:chat.example"`,
	},
	"discord_bot_message_import": {
		wrapped + `exec "$HOME/bin/message-import-discord-bot" -credential-account first`,
		wrapped + `exec "$HOME/bin/message-import-discord-bot" -credential-account second`,
	},
	"discord_bot_message_reread": {
		wrapped + `exec "$HOME/bin/message-import-discord-bot" -credential-account first -full`,
	},
	"journal_discord_timeline": {
		wrapped + "$HOME/bin/journal-timeline-discord-events -discord-signup-store-url http://localhost:1 -operator-discord-id 123 -matrix-homeserver chat.example -guild-timeline 9=entry_000001 -guild-timeline 8=entry_000002",
	},
	"journal_calendar_timeline": {
		wrapped + "$HOME/bin/journal-timeline-calendar-events -calendar calendar_000001 -timeline entry_000003 -operator-person-id person_000001 -time-zone Europe/Lisbon",
	},
	"location_calendar_match": {locationMatchCommand},
	"location_phone_points": {
		"set -e; " + wrapped + `$HOME/bin/location-segment-phone-points -days 3; LOCATION_STORE_GEONAMES_DIRECTORY="$HOME/geonames" $HOME/bin/location-name-localities; $HOME/bin/location-group-journeys`,
	},
	"calendar_google_sync": {
		wrapped + `DASH_URL=http://localhost:2 DASH_TOKEN=$(grep -oP '^Environment=DASH_TOKEN=\K.*' $HOME/.config/systemd/user/dash.service) $HOME/bin/calendar-store-sync-google -calendar calendar_000001 -from 2000-01-01 -to $(date -u -d '+2 years' +%F)`,
	},
	"time_ledger_import": {
		wrapped + "$HOME/bin/time-ledger-import -calendar calendar_000001 -operator-discord-id 123 -time-zone Europe/Lisbon",
	},
	"time_ledger_gather_evidence": {wrapped + "$HOME/bin/time-ledger-gather-evidence"},
	"time_ledger_review":          {wrapped + "$HOME/bin/time-ledger-review -max-entries 60"},
	"matrix_stack_update": {
		wrapped + "MULTICHAT_COMPOSE_DIR=$HOME/compose MATRIX_BACKUP_DIR=$HOME/backups exec $HOME/bin/update-matrix-stack.sh",
	},
}

const demoLoopCommand = `export PATH="$HOME/bin:$PATH"; set -e; echo '== generate =='; ` +
	`(set -a; . $HOME/.config/workers/demo.env; set +a; exec $HOME/bin/demo-mail-generator -count 2 -repo $HOME/repos/demo); ` +
	`echo '== classify =='; (exec $HOME/bin/email-classifier -board-id demo-mail -max 5); ` +
	`(exec $HOME/bin/demo-worker -promote -email-board-id demo-mail -work-board-id demo-work -repo $HOME/repos/demo -max 1); ` +
	`(exec $HOME/bin/demo-worker -dispatch -email-board-id demo-mail -work-board-id demo-work -repo $HOME/repos/demo -max 1); ` +
	`(exec $HOME/bin/demo-worker -review -email-board-id demo-mail -work-board-id demo-work -repo $HOME/repos/demo -max 1)`

const photoFacesCommand = `set -e; ` + wrapped + `cd /tmp; nice -n 10 "$HOME/venv/bin/python" -I "$HOME/src/face-finder/find_faces.py" --store-url "$LLM_BRIDGE_URL/photos" --threads 4; ` +
	`"$HOME/bin/photo-match-people" -operator person_000001 -model-check 30; "$HOME/bin/photo-group-faces"; "$HOME/bin/photo-guess-face-groups" -operator person_000001 -limit 15`

const locationMatchCommand = wrapped + `DASH_URL=http://localhost:2 DASH_TOKEN=$(grep -oP '^Environment=DASH_TOKEN=\K.*' $HOME/.config/systemd/user/dash.service) ` +
	`$HOME/bin/location-match-calendar -from $(date -d '-60 days' +%F) -to $(date -d '+1 day' +%F)`

// Commands that run a program task's program, but not as the task does, so
// no task may take them over.
var commandsNoProgramTaskTakes = []string{
	"exec $HOME/bin/kanban-curator -board-id board-a -unknown-flag",
	"exec $HOME/bin/kanban-curator -board-id",
	`exec $HOME/bin/message-import-discord-bot -credential-account first -window 3h`,
	"$HOME/bin/autoworker; $HOME/bin/kanban-curator -board-id board-a",
	"SOMETHING=1 exec $HOME/bin/autoworker",
	"exec $HOME/bin/autoworker | tee /tmp/log",
	"$HOME/bin/location-segment-phone-points -days 3",
	"$HOME/bin/demo-worker -dispatch -email-board-id a -work-board-id b -repo c",
}

func setSetting(t *testing.T, f *fixture, key, value string) {
	t.Helper()
	if err := f.settings.Set(key, value); err != nil {
		t.Fatal(err)
	}
}

func settingOf(f *fixture, key string) string {
	for _, setting := range f.settings.Describe().Settings {
		if setting.Key == key {
			return setting.Value
		}
	}
	return ""
}

// Taking a job over keeps what its command passed in the task's settings,
// with $HOME and ~/ made the home folder; the commands of merged jobs make a
// list; and seeding again changes nothing.
func TestSeedingKeepsTheArgumentsOfTheCommandsTakenOver(t *testing.T) {
	f := newFixture(t)
	programs := f.programsStartedAt(t, time.Now())
	seed := func(key string, commands ...string) {
		t.Helper()
		if err := taskOf(t, programs, key).SeedFromAdoptedCommands(commands); err != nil {
			t.Fatalf("seed %s: %v", key, err)
		}
	}
	seed("demo_work_loop", demoLoopCommand)
	seed("kanban_curator", programTaskCommands["kanban_curator"]...)
	seed("photo_faces", photoFacesCommand)
	seed("location_calendar_match", locationMatchCommand)
	seed("multichat_message_import", programTaskCommands["multichat_message_import"]...)
	seed("matrix_stack_update", programTaskCommands["matrix_stack_update"]...)
	seed("discord_bot_message_import", programTaskCommands["discord_bot_message_import"]...)
	want := map[string]string{
		config.SettingBackgroundWorkDemoRepository:            "/home/someone/repos/demo",
		config.SettingBackgroundWorkDemoEmailBoardID:          "demo-mail",
		config.SettingBackgroundWorkDemoWorkBoardID:           "demo-work",
		config.SettingBackgroundWorkDemoMailsPerRun:           "2",
		config.SettingBackgroundWorkDemoClassifyMaximum:       "5",
		config.SettingBackgroundWorkDemoWorkerMaximum:         "1",
		config.SettingBackgroundWorkKanbanCuratorBoardIDs:     "board-a,board-b",
		config.SettingBackgroundWorkPhotoFacesPython:          "/home/someone/venv/bin/python",
		config.SettingBackgroundWorkPhotoFacesThreads:         "4",
		config.SettingBackgroundWorkRecordsOwnerPersonID:      "person_000001",
		config.SettingBackgroundWorkPhotoFacesModelChecks:     "30",
		config.SettingBackgroundWorkPhotoFacesGuessLimit:      "15",
		config.SettingBackgroundWorkLocationMatchFrom:         "-60 days",
		config.SettingBackgroundWorkLocationMatchTo:           "+1 day",
		config.SettingBackgroundWorkDashURL:                   "http://localhost:2",
		config.SettingBackgroundWorkMultichatImportWindow:     "72h",
		config.SettingBackgroundWorkMultichatImportServers:    "111,222",
		config.SettingBackgroundWorkMultichatImportRooms:      "!room:chat.example",
		config.SettingBackgroundWorkMatrixComposeDirectory:    "/home/someone/compose",
		config.SettingBackgroundWorkMatrixBackupDirectory:     "/home/someone/backups",
		config.SettingBackgroundWorkDiscordBotAccounts:        "first,second",
		config.SettingBackgroundWorkRecordsOwnerPrincipalID:   "",
		config.SettingBackgroundWorkTimeLedgerReviewMaximum:   "",
		config.SettingBackgroundWorkContactReviewAgentJobID:   "",
		config.SettingBackgroundWorkKanbanDispatcherBoardID:   "",
		config.SettingBackgroundWorkRecordsOwnerDiscordUserID: "",
	}
	for key, value := range want {
		if got := settingOf(f, key); got != value {
			t.Errorf("%s = %q, want %q", key, got, value)
		}
	}
	// The re-read takes the same accounts, which the import already keeps.
	seed("discord_bot_message_reread", programTaskCommands["discord_bot_message_reread"][0], strings.Replace(programTaskCommands["discord_bot_message_reread"][0], "first", "second", 1))
	seed("demo_work_loop", demoLoopCommand)
	if got := settingOf(f, config.SettingBackgroundWorkDemoRepository); got != "/home/someone/repos/demo" {
		t.Fatalf("seeding again changed the repository to %q", got)
	}
}

// A seed writes nothing when any value cannot be kept: a setting that holds
// something else, commands that disagree, or an expansion the server cannot
// read. The refusal shows as the task's problem.
func TestSeedingRefusesWhatItCannotKeepAndWritesNothing(t *testing.T) {
	f := newFixture(t)
	programs := f.programsStartedAt(t, time.Now())
	setSetting(t, f, config.SettingBackgroundWorkRecordsOwnerPersonID, "person_000009")
	task := taskOf(t, programs, "photo_faces")
	err := task.SeedFromAdoptedCommands([]string{photoFacesCommand})
	if err == nil || !strings.Contains(err.Error(), config.SettingBackgroundWorkRecordsOwnerPersonID) {
		t.Fatalf("error %v, want the person setting named", err)
	}
	if got := settingOf(f, config.SettingBackgroundWorkPhotoFacesThreads); got != "" {
		t.Fatalf("threads were kept as %q though the seed was refused", got)
	}
	if problem := task.Problem(); !strings.Contains(problem, "could not keep the arguments") {
		t.Fatalf("problem %q", problem)
	}

	disagreeing := []string{
		wrapped + "exec $HOME/bin/kanban-scoper -board-id board-a",
		wrapped + "exec $HOME/bin/kanban-scoper -board-id board-b",
	}
	if err := taskOf(t, programs, "kanban_scoper").SeedFromAdoptedCommands(disagreeing); err == nil {
		t.Fatal("two commands passing two boards to a task that takes one were seeded")
	}
	unreadable := wrapped + "MULTICHAT_COMPOSE_DIR=$COMPOSE MATRIX_BACKUP_DIR=$HOME/backups exec $HOME/bin/update-matrix-stack.sh"
	if err := taskOf(t, programs, "matrix_stack_update").SeedFromAdoptedCommands([]string{unreadable}); err == nil {
		t.Fatal("a value naming another variable was seeded")
	}
	if got := settingOf(f, config.SettingBackgroundWorkMatrixBackupDirectory); got != "" {
		t.Fatalf("backups were kept as %q though the seed was refused", got)
	}
}

// installArgumentRecorder installs a stand-in that prints its arguments and
// writes its environment beside itself.
func (f *fixture) installArgumentRecorder(t *testing.T, fileName string) {
	t.Helper()
	f.installProgram(t, fileName, `env > "$0.environment"; echo "$(basename "$0") $*"`)
}

// A run passes each setting as its flag, runs a step once per item of its
// list, and gives every program what the task's programs need beside the
// server's address and token.
func TestARunPassesTheSettingsAsArgumentsAndEnvironment(t *testing.T) {
	f := newFixture(t)
	f.installArgumentRecorder(t, "message-import-discord-bot")
	programs := f.programsStartedAt(t, time.Now())
	setSetting(t, f, config.SettingBackgroundWorkDiscordBotAccounts, "first,second")
	setSetting(t, f, config.SettingBackgroundWorkRecordsOwnerPrincipalID, "principal_000003")
	if problem := taskOf(t, programs, "discord_bot_message_import").Problem(); !strings.Contains(problem, config.SettingAuthStoreToken) {
		t.Fatalf("problem %q, want the auth-store token named", problem)
	}

	f.settings = newSettings(t, map[string]string{"AUTH_STORE_TOKEN": "an auth-store token"})
	programs = f.programsStartedAt(t, time.Now())
	setSetting(t, f, config.SettingBackgroundWorkDiscordBotAccounts, "first,second")
	setSetting(t, f, config.SettingBackgroundWorkRecordsOwnerPrincipalID, "principal_000003")
	output := runTask(t, programs, "discord_bot_message_import")
	want := "== message-import-discord-bot -credential-account first ==\nmessage-import-discord-bot -credential-account first\n" +
		"== message-import-discord-bot -credential-account second ==\nmessage-import-discord-bot -credential-account second\n"
	if output != want {
		t.Fatalf("output %q, want %q", output, want)
	}
	environment := f.recordedEnvironment(t, "message-import-discord-bot")
	for name, value := range map[string]string{
		recordsOwnerPrincipalIDVariable: "principal_000003",
		authStoreTokenVariable:          "an auth-store token",
		authStoreURLVariable:            "http://127.0.0.1:8303",
		bridgeURLVariable:               testServerURL,
	} {
		if got := environment[name]; len(got) != 1 || got[0] != value {
			t.Errorf("%s: the program got %v", name, got)
		}
	}

	f.installArgumentRecorder(t, "location-match-calendar")
	setSetting(t, f, config.SettingBackgroundWorkLocationMatchFrom, "-60 days")
	setSetting(t, f, config.SettingBackgroundWorkLocationMatchTo, "2031-01-02")
	setSetting(t, f, config.SettingBackgroundWorkDashURL, "http://localhost:2")
	if output := runTask(t, programs, "location_calendar_match"); output != "location-match-calendar -from 2030-01-14 -to 2031-01-02\n" {
		t.Fatalf("output %q", output)
	}
	dashEnvironment := f.recordedEnvironment(t, "location-match-calendar")
	if got := dashEnvironment[dashTokenVariableName]; len(got) != 1 || got[0] != f.dashToken {
		t.Errorf("DASH_TOKEN: the program got %d values", len(got))
	}
	if got := dashEnvironment["DASH_URL"]; len(got) != 1 || got[0] != "http://localhost:2" {
		t.Errorf("DASH_URL: %v", got)
	}

	f.installArgumentRecorder(t, "refresh-discord-emoji.sh")
	runTask(t, programs, "discord_emoji_refresh")
	if got := f.recordedEnvironment(t, "refresh-discord-emoji.sh")["MULTICHAT_URL"]; len(got) != 1 || got[0] != testServerURL+"/messaging" {
		t.Errorf("MULTICHAT_URL: %v", got)
	}
}

// The face finder runs under nice through the interpreter the setting names,
// with the server's photo address; the steps after it run in order.
func TestAScriptStepRunsThroughItsInterpreter(t *testing.T) {
	f := newFixture(t)
	interpreter := filepath.Join(t.TempDir(), "python")
	if err := os.WriteFile(interpreter, []byte("#!/bin/sh\necho \"python $*\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.programsDirectory, "find_faces.py"), []byte("print()\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, fileName := range []string{"photo-describe", "photo-match-people", "photo-group-faces", "photo-guess-face-groups"} {
		f.installArgumentRecorder(t, fileName)
	}
	programs := f.programsStartedAt(t, time.Now())
	setSetting(t, f, config.SettingBackgroundWorkPhotoFacesPython, interpreter)
	setSetting(t, f, config.SettingBackgroundWorkPhotoFacesThreads, "4")
	setSetting(t, f, config.SettingBackgroundWorkPhotoFacesDescribeLimit, "25")
	setSetting(t, f, config.SettingBackgroundWorkRecordsOwnerPersonID, "person_000001")
	setSetting(t, f, config.SettingBackgroundWorkRecordsOwnerPrincipalID, "principal_000003")
	output := runTask(t, programs, "photo_faces")
	script := filepath.Join(f.programsDirectory, "find_faces.py")
	for _, line := range []string{
		"photo-describe -limit 25",
		"python -I " + script + " --store-url " + testServerURL + "/photos --threads 4",
		"photo-match-people -operator person_000001",
		"photo-group-faces ",
		"photo-guess-face-groups -operator person_000001",
	} {
		if !strings.Contains(output, line) {
			t.Errorf("output %q lacks %q", output, line)
		}
	}
}

// A failing step ends the run there, and the error carries what ran.
func TestAFailingStepEndsTheRun(t *testing.T) {
	f := newFixture(t)
	f.settings = newSettings(t, map[string]string{"LLMBRIDGE_LOCATIONS_GEONAMES_DIRECTORY": "/srv/geonames"})
	f.installProgram(t, "location-segment-phone-points", "echo segmenting; exit 3")
	f.installArgumentRecorder(t, "location-name-localities")
	f.installArgumentRecorder(t, "location-group-journeys")
	programs := f.programsStartedAt(t, time.Now())
	setSetting(t, f, config.SettingBackgroundWorkRecordsOwnerPrincipalID, "principal_000003")
	_, err := taskOf(t, programs, "location_phone_points").Run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "segmenting") {
		t.Fatalf("error %v", err)
	}
	if _, statError := os.Stat(filepath.Join(f.programsDirectory, "location-name-localities.environment")); statError == nil {
		t.Fatal("the step after the failing one ran")
	}
}

// A task's problem names every setting it cannot do without that is empty.
func TestAProgramTasksProblemNamesItsEmptySettings(t *testing.T) {
	f := newFixture(t)
	f.installArgumentRecorder(t, "journal-timeline-calendar-events")
	programs := f.programsStartedAt(t, time.Now())
	problem := programs.Problem("journal_calendar_timeline")
	for _, key := range []string{
		config.SettingBackgroundWorkRecordsOwnerCalendarID, config.SettingBackgroundWorkCalendarTimelineEntryID,
		config.SettingBackgroundWorkRecordsOwnerPersonID, config.SettingBackgroundWorkRecordsOwnerPrincipalID,
	} {
		if !strings.Contains(problem, key) {
			t.Errorf("problem %q does not name %s", problem, key)
		}
	}
	if strings.Contains(problem, config.SettingBackgroundWorkRecordsOwnerTimeZone) {
		t.Errorf("problem %q names the time zone, which the program does without", problem)
	}
	if _, err := taskOf(t, programs, "journal_calendar_timeline").Run(context.Background()); err == nil {
		t.Fatal("a run with empty settings went ahead")
	}
}

// Every program a task runs is one deploy.sh installs.
func TestEveryProgramATaskRunsIsInstalledByDeploy(t *testing.T) {
	installed := map[string]bool{}
	for _, list := range []string{"job-programs.txt", "job-scripts.txt"} {
		text, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "scripts", list))
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(string(text), "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			installed[filepath.Base(strings.Fields(line)[0])] = true
		}
	}
	for _, task := range programTasksInPageOrder {
		for _, step := range task.steps {
			if !installed[step.fileName] {
				t.Errorf("task %s runs %s, which neither job list installs", task.taskKey, step.fileName)
			}
		}
	}
}

func TestADateSettingIsADateOrAnOffsetFromTheRun(t *testing.T) {
	now := time.Date(2030, time.March, 15, 12, 0, 0, 0, time.UTC)
	for value, want := range map[string]string{
		"2000-01-01": "2000-01-01", "-60 days": "2030-01-14", "+1 day": "2030-03-16", "+2 years": "2032-03-15", "-1 week": "2030-03-08",
	} {
		if got, err := dayOfDateSetting(value, now); err != nil || got != want {
			t.Errorf("%q: %q, %v; want %q", value, got, err, want)
		}
	}
	for _, value := range []string{"yesterday", "2030-13-01", "-60 fortnights"} {
		if _, err := dayOfDateSetting(value, now); err == nil {
			t.Errorf("%q was read as a date", value)
		}
	}
}

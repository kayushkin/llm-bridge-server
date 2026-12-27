// Package servertasks is this server's background work: the built-in
// scheduler jobs it ships and the passes that run inside it, as one
// backgroundwork.Registry. The composition builds it once at start, before
// the scheduler starts. internal/automation/backgroundwork/README.md is the
// contract.
package servertasks

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/automation/backgroundwork"
	"github.com/kayushkin/llm-bridge-server/internal/automation/backgroundwork/repositorytasks"
	"github.com/kayushkin/llm-bridge-server/internal/config"
	"github.com/kayushkin/llm-bridge-server/internal/repositories/repos"
	"github.com/kayushkin/llm-bridge-server/postgresstorage/postgresdumps"
	"github.com/kayushkin/llm-bridge/servicesettings"
)

// Dependencies is what the tasks read from the server that runs them.
type Dependencies struct {
	// Settings is the server's settings registry, with its stored values
	// attached. Every task reads it at the time of use.
	Settings *servicesettings.Registry
	// HTTPClientToThisServer answers a client that carries a call to any
	// route of this server to its handler in this process, as the internal
	// service, and the base URL its requests name.
	HTTPClientToThisServer func(timeout time.Duration) (string, *http.Client)
	// PostgresURL is the database the dump tasks dump and restore.
	PostgresURL string
	// SpendRefreshProblem says why spend refresh can do nothing on this
	// server whatever its switch says, or "" when it can.
	SpendRefreshProblem string
	// WorkerProgramTasks are the scheduled tasks that run the worker
	// programs deploy.sh installs, built by the server that holds their
	// principals and tokens.
	WorkerProgramTasks []backgroundwork.Task
	// HarnessTasks are the Harnesses group's tasks (package harnesstasks):
	// the watcher of sessions run outside the bridge, and each harness's
	// switch and updater.
	HarnessTasks []backgroundwork.Task
	// Repositories is absent on servers without the repository module.
	Repositories *repos.Store
}

// postgresDumpTimeout bounds one dump or restore check. A restore check
// tries the scratch database's drop for 15 minutes on its own, and a dump of
// a large database runs for many minutes.
const postgresDumpTimeout = 6 * time.Hour

// conversationArchiveTimeout bounds one conversation archive pass, which
// exports, writes and reads back every conversation it moves.
const conversationArchiveTimeout = 3500 * time.Second

// NewRegistry builds every task and checks each setting a task names against
// the server's declared settings.
func NewRegistry(dependencies Dependencies) (*backgroundwork.Registry, error) {
	tasks := append(scheduledTasks(dependencies), dependencies.WorkerProgramTasks...)
	tasks = append(tasks, continuousTasks(dependencies)...)
	tasks = append(tasks, dependencies.HarnessTasks...)
	tasks = append(tasks, orchestratorTasks(dependencies)...)
	if dependencies.Repositories != nil {
		updates, err := repositorytasks.Tasks(dependencies.Repositories)
		if err != nil {
			return nil, err
		}
		tasks = append(tasks, updates...)
	}
	registry, err := backgroundwork.NewRegistry(tasks...)
	if err != nil {
		return nil, err
	}
	if err := registry.CheckSettings(config.SettingDefinitions()); err != nil {
		return nil, err
	}
	return registry, nil
}

func commandContains(fragments ...string) func(command string) bool {
	return func(command string) bool {
		for _, fragment := range fragments {
			if strings.Contains(command, fragment) {
				return true
			}
		}
		return false
	}
}

func scheduledTasks(dependencies Dependencies) []backgroundwork.Task {
	settings := dependencies.Settings
	dumpsDirectorySet := settings.String(config.SettingPostgresDumpsDirectory) != ""
	dumpsDirectoryProblem := func() string {
		if settings.String(config.SettingPostgresDumpsDirectory) == "" {
			return config.SettingPostgresDumpsDirectory + " is not set, so a run fails: set it where the server is started, and restart."
		}
		return ""
	}
	return []backgroundwork.Task{
		{
			Key:   "session_archive",
			Title: "Archive quiet sessions",
			Description: "Moves every session not updated for sessions.archive_inactive_days days, and in no active state, into the Archive folder, " +
				"whatever folder it was in; switched off, old sessions stay where they are until a person moves them.",
			Group:             backgroundwork.GroupSessions,
			Kind:              backgroundwork.KindScheduled,
			DefaultSchedule:   "0 4 * * *",
			DefaultEnabled:    false,
			RecognizesCommand: commandContains("/admin/archive-old"),
			Run: func(ctx context.Context) (string, error) {
				days := settings.Integer(config.SettingSessionsArchiveInactiveDays)
				if days < 1 {
					return "", fmt.Errorf("%s is %d; a session must be quiet at least 1 day to be archived", config.SettingSessionsArchiveInactiveDays, days)
				}
				return postToThisServer(ctx, dependencies, "/admin/archive-old", archiveOldRequest{InactiveDays: days})
			},
			SettingKeys: []string{config.SettingSessionsArchiveInactiveDays},
		},
		{
			Key:   "prompt_file_scan",
			Title: "Carry prompt-file edits back",
			Description: "Reads every rendered prompt file and carries an edit back into agent-store's sections: changed text at once, added sections once they are tagged, " +
				"and removed sections or renamed headings only after a person approves them on the Files page; switched off, an edit made in a file stays only there.",
			Group:             backgroundwork.GroupUpkeep,
			Kind:              backgroundwork.KindScheduled,
			DefaultSchedule:   "*/15 * * * *",
			DefaultEnabled:    true,
			RecognizesCommand: commandContains("/files/scan"),
			Run: func(ctx context.Context) (string, error) {
				return postToThisServer(ctx, dependencies, "/files/scan", nil)
			},
		},
		{
			Key:   "conversation_archive",
			Title: "Archive old conversation files",
			Description: "Moves the Claude Code conversation files nobody changed for conversation_archives.untouched_days days into compressed archives, checked before the files are removed, " +
				"and a session gets its conversation back before it resumes; switched off, the files stay on disk.",
			Group:             backgroundwork.GroupUpkeep,
			Kind:              backgroundwork.KindScheduled,
			DefaultSchedule:   "30 4 * * *",
			DefaultEnabled:    true,
			DefaultTimeout:    conversationArchiveTimeout,
			RecognizesCommand: commandContains("/conversation-archives/passes"),
			Run: func(ctx context.Context) (string, error) {
				return postToThisServer(ctx, dependencies, "/conversation-archives/passes", nil)
			},
			SettingKeys: []string{config.SettingConversationArchiveUntouchedDays, config.SettingConversationArchiveDirectory},
			Problem: func() string {
				if days := settings.Integer(config.SettingConversationArchiveUntouchedDays); days <= 0 {
					return fmt.Sprintf("%s is %d, so every pass is refused.", config.SettingConversationArchiveUntouchedDays, days)
				}
				return ""
			},
		},
		{
			Key:   "postgres_dump",
			Title: "Dump the database",
			Description: "Dumps the whole Postgres database, with every table's row count and the roles, into a new folder under database.dumps.directory, " +
				"and removes the oldest beyond database.dumps.keep; the host's file backup takes the dumps off the machine.",
			Group:           backgroundwork.GroupUpkeep,
			Kind:            backgroundwork.KindScheduled,
			DefaultSchedule: "30 3 * * *",
			DefaultEnabled:  dumpsDirectorySet,
			DefaultTimeout:  postgresDumpTimeout,
			RecognizesCommand: func(command string) bool {
				return strings.Contains(command, "postgres-dump") && !strings.Contains(command, "postgres-restore-check")
			},
			Run: func(ctx context.Context) (string, error) {
				var log bytes.Buffer
				dumpSettings, err := postgresDumpSettings(dependencies, &log)
				if err != nil {
					return "", err
				}
				folder, err := postgresdumps.Dump(ctx, dumpSettings)
				if err != nil {
					return "", fmt.Errorf("%s%w", log.String(), err)
				}
				return fmt.Sprintf("%sdump: %s\n", log.String(), folder), nil
			},
			SettingKeys: []string{config.SettingPostgresDumpsDirectory, config.SettingPostgresDumpsKeep, config.SettingPostgresDumpsMinimumFreeGigabytes},
			Problem:     dumpsDirectoryProblem,
		},
		{
			Key:   "postgres_restore_check",
			Title: "Check the newest dump restores",
			Description: "Restores the newest dump into a scratch database, leaving out the schemas database.restore_check.exclude_schemas names, compares every table's row count with the dump's, " +
				"and drops the scratch database, so a dump that cannot be restored is found before it is needed.",
			Group:             backgroundwork.GroupUpkeep,
			Kind:              backgroundwork.KindScheduled,
			DefaultSchedule:   "30 5 * * 0",
			DefaultEnabled:    dumpsDirectorySet,
			DefaultTimeout:    postgresDumpTimeout,
			RecognizesCommand: commandContains("postgres-restore-check"),
			Run: func(ctx context.Context) (string, error) {
				var log bytes.Buffer
				dumpSettings, err := postgresDumpSettings(dependencies, &log)
				if err != nil {
					return "", err
				}
				result, err := postgresdumps.RestoreCheck(ctx, dumpSettings, settings.StringList(config.SettingPostgresRestoreCheckExcludeSchemas))
				for _, mismatch := range result.Mismatches {
					fmt.Fprintf(&log, "MISMATCH %s\n", mismatch)
				}
				if err != nil {
					return "", fmt.Errorf("%s%w", log.String(), err)
				}
				return fmt.Sprintf("%srestore check of %s: %d tables, every count the same (left out: %s)\n",
					log.String(), result.Dump, result.TablesCompared, strings.Join(result.SchemasLeftOut, ", ")), nil
			},
			SettingKeys: []string{config.SettingPostgresDumpsDirectory, config.SettingPostgresRestoreCheckExcludeSchemas, config.SettingPostgresDumpsMinimumFreeGigabytes},
			Problem:     dumpsDirectoryProblem,
		},
		{
			Key:   "session_review",
			Title: "Review recent chats",
			Description: "Counts the failures the turn judge found in the last 28 days' chats by kind, and drafts a change proposal for each kind found in three or more chats; " +
				"groups the time the profiler found wasted in those days by kind of waste, and drafts one for each group that cost two hours or more across three or more sessions. " +
				"At most three of each a run, which only a person accepts or dismisses; nothing it writes changes a prompt, a skill or code.",
			Group:             backgroundwork.GroupSessions,
			Kind:              backgroundwork.KindScheduled,
			DefaultSchedule:   "0 9 * * 1",
			DefaultEnabled:    false,
			RecognizesCommand: commandContains("/session-review/runs"),
			Run: func(ctx context.Context) (string, error) {
				return postToThisServer(ctx, dependencies, "/session-review/runs", struct{}{})
			},
			SettingKeys: []string{config.SettingSessionReviewProposalModelRole, config.SettingSessionReviewOrganizationID, config.SettingOneShotInstanceByProvider},
			Problem: func() string {
				if settings.ModelRole(config.SettingSessionReviewProposalModelRole) == "" || settings.String(config.SettingSessionReviewOrganizationID) == "" {
					return fmt.Sprintf("%s or %s is empty, so a run counts findings and drafts no proposal.",
						config.SettingSessionReviewProposalModelRole, config.SettingSessionReviewOrganizationID)
				}
				return ""
			},
		},
	}
}

// archiveOldRequest is the body of POST /admin/archive-old.
type archiveOldRequest struct {
	InactiveDays int `json:"inactive_days"`
}

// postgresDumpSettings reads the dump settings at the time of the run.
func postgresDumpSettings(dependencies Dependencies, log io.Writer) (postgresdumps.Settings, error) {
	directory := dependencies.Settings.String(config.SettingPostgresDumpsDirectory)
	if directory == "" {
		return postgresdumps.Settings{}, fmt.Errorf("%s is not set, so there is nowhere to keep dumps: set it where the server is started, and restart", config.SettingPostgresDumpsDirectory)
	}
	if dependencies.PostgresURL == "" {
		return postgresdumps.Settings{}, fmt.Errorf("%s is not set, so there is no database to dump", config.PostgresURLEnvironmentVariable)
	}
	return postgresdumps.Settings{
		PostgresURL:      dependencies.PostgresURL,
		Directory:        directory,
		Keep:             dependencies.Settings.Integer(config.SettingPostgresDumpsKeep),
		MinimumFreeBytes: int64(dependencies.Settings.Integer(config.SettingPostgresDumpsMinimumFreeGigabytes)) * 1e9,
		Log:              log,
	}, nil
}

// postToThisServer posts body, or nothing when it is nil, to one of this
// server's routes in process as the internal service, and answers the body
// the route answered; a status outside 2xx is an error carrying the body.
func postToThisServer(ctx context.Context, dependencies Dependencies, path string, body any) (string, error) {
	const method = http.MethodPost
	var requestBody io.Reader = http.NoBody
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return "", fmt.Errorf("encoding the body of %s %s: %w", method, path, err)
		}
		requestBody = bytes.NewReader(encoded)
	}
	baseURL, client := dependencies.HTTPClientToThisServer(0)
	request, err := http.NewRequestWithContext(ctx, method, baseURL+path, requestBody)
	if err != nil {
		return "", err
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := client.Do(request)
	if err != nil {
		return "", fmt.Errorf("%s %s: %w", method, path, err)
	}
	defer response.Body.Close()
	answer, err := io.ReadAll(response.Body)
	if err != nil {
		return string(answer), fmt.Errorf("%s %s answered %d and its body could not be read: %w", method, path, response.StatusCode, err)
	}
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return "", fmt.Errorf("%s %s answered %d: %s", method, path, response.StatusCode, answer)
	}
	return string(answer), nil
}

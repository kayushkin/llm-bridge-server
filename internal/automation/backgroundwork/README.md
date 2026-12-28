# Background work

Everything this server does on its own, without a person asking, is one row
here: the jobs it runs on a schedule and the passes that run inside it all the
time or at the end of every turn. A fresh server gets every row from its
binary, so nothing has to be added by hand after a deploy, and the Background
work page in bridge-ui shows each row with its on/off switch, its schedule,
its last run and the model role it calls.

Until 2026-12-10 the server's own upkeep — archiving old sessions, carrying
prompt-file edits back, archiving old conversation files, the Postgres dump
and its restore check, the reminder coordinator and five more — was scheduler
rows and env files that existed only on the host that first ran them. A
second server got none of them.

## Two kinds of task

- **Scheduled.** A scheduler job of type `builtin` whose `builtin_task` names
  the task's key. The server creates the job at start when no job names that
  key, with the task's default schedule and on/off. After that the job row is
  the record: a person changes its schedule, switches it off, holds it or runs
  it now through the scheduler's own routes, and the server never changes
  those again. A built-in job cannot be deleted (409 `builtin_job`) and its
  `type`, `builtin_task`, `name` and `description` cannot be changed (409
  `builtin_job_field`); switch it off instead. Its runs are ordinary scheduler
  runs, with their output, and run now hands back the run while it runs, as
  for an agent job.
- **Continuous.** Work that runs inside the server and is not a scheduler job:
  a loop (the session filer, the rules reactor, git-activity ingest, usage
  refreshes, evaluation runs, messaging background work, the orchestrator,
  whose sweep and machine watch are the scheduled tasks `orchestrator_sweep`
  and `orchestrator_machine_watch`) or a pass at the end
  of a turn (the renamer, the turn-end classifier and its brief pass, question
  triage, the drift tagger, first-message placement, the command reviewer, the
  goal checker). Its on/off is a stored behavior setting, or for a pass that
  only calls a model, its model-role setting: an empty role switches it off.

## Adopting an older shell job

On a server that ran a task as a shell job before this existed, the first
start converts that job instead of adding a second one, so its id, schedule,
on/off, hold and run history carry over. Each scheduled task says which shell
commands are its own (`RecognizesCommand`: the route or program it called).
Exactly one matching shell job is converted in place: type `builtin`,
`builtin_task` set, `command` emptied, the name set to the task's title, and
the old command and description kept in the job's description and in the log.
When several match and exactly one of them is switched on, that one is
converted and the others are left as they are. Otherwise two or more matching
jobs convert none: the task gets no job, the log says `ERROR` with their ids,
and the task's row on the page shows the problem until a person deletes or
switches off the extras and the server starts again. This match runs at each
start, per task, only while no job names its key, in one transaction that
locks the jobs table.

A task whose settings hold a list (boards, accounts) that older jobs each ran
one item of sets `MergesMatchingJobs`: every matching job that is switched on
becomes its one job at once. The first by id is converted in place as above,
keeping its schedule, switch and runs, with every command in its description
and a timeout the sum of theirs when each had one (else 0, the task's
default); the others are switched off and left as shell jobs, each with a
note naming the job that runs it now. A matching job that was off is left
alone; when every match is off, all of them merge into one job that stays
off.

A task with `SeedFromAdoptedCommands` keeps what the commands passed: before
anything is written, the server hands it every command it is about to take
over, and the task stores their arguments in its settings. A seed that
refuses (an argument it cannot read, commands that disagree, a setting that
already holds something else) writes nothing: the jobs stay shell jobs, the
task gets no job, the log says `ERROR` with the reason, and the task's row
shows it until the next start takes the jobs over. Settings are written
outside the jobs' transaction, so a start that fails after seeding leaves
the settings seeded; the next start finds the same values and goes on.

## The registry

`backgroundwork.Registry` holds every `Task` in the order the page shows them.
The server's composition builds it once, from code, before the scheduler
starts: `servertasks.NewRegistry` lists this server's tasks, and
`Registry.CheckSettings` refuses a task that names a setting the server does
not declare, or a switch that is not a boolean (`setting`) or a model role
(`model_role`). A task is:

| Field | Meaning |
|---|---|
| `Key` | Stable snake_case id, the job's `builtin_task`. Rename only with `FormerKeys`. |
| `Title`, `Description` | What the page shows. The description says what the task changes and what switching it off stops. |
| `Group` | The page's section: `sessions`, `models`, `projects_and_work`, `upkeep`, `records`, `harnesses`, `repositories`. |
| `RepositoryID` | The ID in the repository store, required for the `repositories` group. |
| `Harness` | Optional, `harnesses` group only: the harness whose part of the group shows the task. |
| `ActsAsPrincipal` | The task's runs act as a service principal of their own (*Worker programs*), which the view reports and a person can change. |
| `FormerKeys` | Scheduled only: keys the task had before a rename. At start, while no job names `Key`, a built-in job naming one of them becomes the task's job, keeping its id, schedule, switch, hold and runs. No two tasks may share a former key. |
| `Kind` | `scheduled` or `continuous`. |
| `DefaultSchedule`, `DefaultEnabled`, `DefaultTimeout` | Scheduled only: what the job is created with. |
| `RecognizesCommand` | Scheduled only: adoption of an older shell job, above. |
| `MergesMatchingJobs` | Scheduled only: several switched-on matching jobs become the one job, above. Needs `SeedFromAdoptedCommands`. |
| `SeedFromAdoptedCommands` | Scheduled only, optional: keeps the arguments of the commands taken over, before the adoption is written. An error writes nothing. |
| `Run` | Scheduled only: does one run and returns its output, or an error whose text is the run's output. Gets a context cancelled at the job's timeout. |
| `SwitchedBy` | Continuous only: `setting`, `model_role` or `always`. |
| `EnabledSettingKey` | Continuous with `SwitchedBy` `setting` or `model_role`: the stored setting that switches it. |
| `AppliesAtRestart` | Continuous only: the setting is read when the server starts, so a change takes effect at the next restart. |
| `SettingKeys` | Every stored setting the task reads, model roles among them, which the page shows and edits in the task's row. |
| `Problem` | Optional: why the task cannot work as its row shows right now, or `""`. Go only; the view answers it in `problem`. |

## GET /background-work

Operator route. Answers `backgroundwork.View`: every task in registry order,
each with what the page needs and nothing it must compute:

- `enabled`: the job's `enabled` for a scheduled task; the setting's value for
  `setting`; whether the role is non-empty for `model_role`; true for `always`.
- `switched_by`: `scheduler_job` for a scheduled task (the page sends
  `PATCH /scheduler/api/jobs/{job.id} {"enabled"}`), else the task's own.
- `job`: id, schedule, enabled, hold_until, timeout_seconds and next_run_at,
  for a scheduled task that has its job.
- `last_run`: id, status, started_at and finished_at of its newest run. Its
  output is read from `GET /scheduler/api/jobs/{id}/runs`, never copied here.
- `settings`: each of `SettingKeys` exactly as `GET /settings` describes it
  (`msg.ServiceSetting`), so the page edits it with `PUT /settings/{key}` and
  the helpers the Service settings page already uses.
- `problem`: why the row cannot work as shown, or empty: scheduler runs are
  switched off on this server; the task has no job because adoption found
  several; a setting the run needs is not set (the task's `Problem`); or, for
  an `AppliesAtRestart` task, a setting changed since the server started,
  which applies only at the next start.
- `harness`: the task's `Harness`, or absent.
- `acts_as_principal` and `principal`: for a task whose runs act as a service
  principal, the one recorded for it (`id`, and `display_name` for display
  only), absent until its first run makes one. A principal principal-store no
  longer lists among those that hold service principal tokens, or has
  disabled, is a `problem`.

Beside the tasks the view answers:

- `principal_choices`: every principal principal-store marks
  `holds_service_principal_tokens` and not disabled, in principal-store's
  order, which the page offers for a task's principal.
- `harnesses`: one head for each harness a task names, in the order the
  tasks first name them (*Harnesses*, below).

Writes go to the routes that own each record: the scheduler's for a job,
`PUT /settings/{key}` for a setting. This route writes nothing.

## Repository updates

At start, `repositorytasks` lists live repositories that the repository store
marks `ours`, with a local home, an absolute path, a registered remote and
a `deploy.sh`. Each gets a job keyed by `repository_update_<repository ID>`.
New jobs start off, with daily schedules five minutes apart from 05:00 in
the scheduler's time zone. A rename keeps the job, schedule and history.
If the repository no longer qualifies at startup, the server switches off
the job and keeps its history. The page filters by name. Each card carries `repository_id` and, when the
ledger has a deployment, its latest `deployed_commit`. Reading the page
does not contact the remote.

**Run now** works even with the schedule off. It can restart services.
The job rechecks ownership, retirement, location and origin. It asks origin
which branch is the default, fetches that branch, checks that the commit
contains a regular executable `deploy.sh` and fast-forwards only a clean
main clone on that branch. It refuses untracked files and local commits.
It never resets a checkout, stashes changes or switches branches.

The job skips deployment only when the latest deployment already names
that commit. A failed deploy therefore retries on the next run even after
a successful pull. The job runs the checkout's `./deploy.sh` in a login
shell with the scheduler's process and secret handling. The script runs
the shared deploy gate. For a detached deploy, including this server's,
a successful run means the script accepted the request. Check the deployed
revision after the restart. The run output distinguishes a handoff from a
deploy the ledger already confirms.

## Harnesses

The `harnesses` group is built by `harnesstasks` and holds the work the server
does for each harness. Which harnesses get a part is read from
`harnesscatalog`: every harness with the capability `report_changed_sessions`
(Claude Code, Codex and Devin today), and every harness whose program an
updater keeps. Nothing lists them by hand.

- `external_session_watcher`, the whole group's task, always on: every
  `external_activity.poll_interval` it asks the wrapper of each harness whose
  session files it may read which sessions changed on disk, and brings them
  into the session list, owned by `discovery.principal_id`. An interval of 0s
  pauses it, which its row shows as a problem.
- `harness_log_sync_<harness>`, one per harness that reports changed
  sessions, switched by the stored boolean
  `external_activity.<harness>.enabled` (on by default). Off, the watcher,
  startup discovery and the discovery the watcher drives skip that harness's
  files, and so does the Codex history sync: a discovered Codex session then
  shows the history already brought in, and its rollout file is not read when
  the session is opened or its event stream runs. `GET /sessions/discover`,
  which a person asks for, still reads every harness. Its row has a problem
  when the harness's wrapper is not installed, since the watcher then skips
  it whatever the switch says.
- `harness_update_<harness>`, one per harness whose program the updater knows
  (`programs.go`: Claude Code and Codex from npm, Devin by its own `update`
  command). Daily at 04:15, 04:20 and 04:25 by default, ten minutes at most,
  switched on when it is made only where the harness's wrapper is installed.
  A run reads the newest release (`npm view <package> version`, or Devin's
  release manifest) and the installed one (`<program> --version`) through a
  login shell, so it finds the program where a person's shell would; installs
  only when they differ; records both in `harness_program_versions`
  (bridge_core); and fails unless the program then reports the newest
  release. Claude Code's updater was `harness_cli_update` until 2026-12-11,
  which updated Claude Code and Codex together through
  `update-harness-clis.sh`; its job became `harness_update_claude_code` by
  `FormerKeys`, with its id, schedule, switch and runs. A run also reads the
  harness's model list again, below.
- `harness_models_<harness>`, one per harness with the capability
  `list_models` (Claude Code and Codex): what its program offers to run on.
  It asks the harness's wrapper (`<wrapper> -models`, a
  `msg.HarnessModelList`) for each model, the efforts it takes, lowest first,
  and whether it has persistent mode, and records the answer in
  `harness_model_lists` (bridge_core). Every 6 hours by default, at 35 and 40
  minutes past; the server also asks at start for a harness it holds no list
  of. The run's output says what changed since the last one. `GET /harnesses`
  carries the list as `model_list`, which every picker of a model or an effort
  draws from, and `internal/sessions/settings_for_model.go` holds a session's
  settings to it. A run fails, after recording the list, when the program
  offers a model the model registry does not have, naming it: a session cannot
  be put on that model until the registry's sync adds it.

Each harness's head in the view (`backgroundwork.HarnessView`) carries the
catalog's label, emoji and tint, the program, the installed version read at
most a minute ago (or why it could not be read), and the newest release the
updater last recorded, with when.

## Worker programs

Every scheduled task in `workerprograms` runs a program that `deploy.sh`
builds from the same commit and installs beside the server
(`scripts/job-programs.txt`, `scripts/job-scripts.txt`). Each was a shell job
that read its address and token from an env file only the first host had. As
a built-in task each gets them from the server, so a fresh server runs them
with no env file. Five run their program with no arguments (below); the
program tasks run one or more programs with arguments kept in settings
("Program tasks", after them).

| Task | Program | Default schedule | Timeout | Starts sessions |
|---|---|---|---|---|
| `reminder_coordinator` | `reminder-coordinator` | `*/15 * * * *` | 5 min | yes, through ask |
| `spend_ceiling_guard` | `spend-ceiling-guard` | `*/5 * * * *` | 5 min | no |
| `prediction_resolve_sweep` | `prediction-resolve-sweep.sh` | `0 9 * * *` | 2 min | no |
| `model_poll` | `model-poll` | `0 6 * * *` | 5 min | yes, through ask |
| `harness_tool_review` | `harness-tool-review.sh` | `30 8 * * *` | 10 min | no |

All five are on by default. A shell job adopts into its task when some word
of its command, or the value a `NAME=value` word assigns, is the program's
file name or ends in `/<file name>`; quoted text is one word, so a title that
mentions a program does not count.

**A run** executes `<background_work.programs_directory>/<program>` directly,
with no shell. The folder defaults to `productiondefaults.JobProgramsDirectory`
(`~/bin`), the folder `deploy.sh` installs into; change both together. A
missing program fails the run naming the folder, before any principal or
token is made. The program leads a process group of its own, killed at the
job's timeout and again when the program exits
(`executor.RunProgramInItsOwnProcessGroup`). Its output is stdout and stderr
together; a non-zero exit is an error whose text is that output and the exit
status.

**Its environment** is the server's without its secrets
(`childprocessenv`; `LLMBRIDGE_POSTGRES_URL` is one), plus, replacing any
value the server's own environment holds:

- `LLM_BRIDGE_URL`: `httproutes.PublicBaseURL` of the listen address, the
  address a harness child gets too. The server composes it once, in
  `internal/server/background_work_worker_programs.go`.
- `LLM_BRIDGE_SERVICE_PRINCIPAL_TOKEN`: the task's token, below.
- For the two that start sessions, `LLM_BRIDGE_START_SESSIONS_AS_PRINCIPAL_ID`
  from `scheduler.agent_job_principal_id`, read at each run; empty fails the
  run naming the setting, before a token is issued. And `ASK_BIN`, the `ask`
  in the same folder.

`PATH` is the server's. `harness-tool-review.sh` puts mise's shims first
itself, since `codex`, `node` and `npm` live under mise's Node and the
server's `PATH` does not carry them.

**Each task acts as its own principal**, recorded in
`background_work_principals` (`task_key`, `principal_id`, `recorded_by`,
`recorded_at`; bridge_core). The first run of a task with none makes one in
principal-store: kind `service` (which holds tokens), named
`Background work: <title>`, then made an administrator, and recorded with
`recorded_by` `llm-bridge-server background work`; the log names it. If making
it an administrator fails, the principal is recorded for nothing, the log
says so, and the next run makes another. `PUT /background-work/tasks/{key}/principal
{"principal_id"}` (operator route) points a task at another principal from its
next run and records the administrator who did; it is 403
`background_work_change_requires_a_principal` with no principal named, 404
`unknown_task` for a task that runs no program, 400 `unknown_principal`, 403
`principal_does_not_hold_service_principal_tokens` for anything but a service,
and 400 `principal_disabled`. It answers the record and revokes the token held
for the former principal. A principal named this way keeps its own grants: it
needs no administrator flag, but it must reach what its program calls. The
Background work page shows each such task's principal in its card and offers
the view's `principal_choices` to change it.

**Tokens.** A task's first run in a process mints a token for its principal
through the code `POST /service-principal-tokens` uses
(`login.Service.IssueServicePrincipalToken`), with `created_by`
`llm-bridge-server background work` and `background_work_task` set to the
task's key on its `service_principal_tokens` row. The token is held in memory
only: never written to disk, a log or a run's output. Every later run in the
process carries it, after reading its row; one an administrator revoked is
replaced. At start, before the scheduler runs anything, the server revokes
every live token whose `background_work_task` is set and that was issued
before the process started (`revoked_by` the same marker), and logs each.
`GET /service-principal-tokens` lists them with every other token.

**model-poll** needs no database address: it syncs through
`POST /models/api/sync {"providers"}` and changes costs, priorities and
switches through `POST /models/api/models/cost`, `/priority` and `/toggle`.

**Model roles.** The only role the five ask for is the scheduler's stored
`herald_model_role`, which `ask` reads from `GET /scheduler/settings` when the
reminder coordinator or model-poll starts a session. It is not one of the
server's own settings, so no task lists it in `SettingKeys`.

### Program tasks

Twenty-five more tasks (`program_tasks.go`) each run one or more programs, in
order, stopping at the first that fails, with arguments the server keeps in
stored settings. Each replaced a shell job, or several, whose command passed
those arguments. Every one starts off on a fresh server, since its arguments
name things only a host has (boards, accounts, folders); the adoption keeps
each old job's switch.

| Task | Group | Programs | Took over |
|---|---|---|---|
| `autoworker` | projects and work | `autoworker` | one job |
| `autoworker_reviewer` | projects and work | `autoworker-reviewer` | one job |
| `kanban_curator` | projects and work | `kanban-curator`, once per board | one job per board, merged |
| `kanban_classifier`, `kanban_scoper`, `kanban_dispatcher` | projects and work | the program of the name | one job each |
| `email_classifier` | projects and work | `email-classifier` | one job |
| `demo_work_loop` | projects and work | `demo-mail-generator`, `email-classifier`, `demo-worker` three times | one job |
| `discord_emoji_refresh`, `chat_short_names`, `contact_review_trigger` | records | multichat's scripts | one job each |
| `people_multichat_import`, `multichat_message_import` | records | the importers | one job each |
| `photo_faces` | records | `photo-describe`, `find_faces.py`, `photo-match-people`, `photo-group-faces`, `photo-guess-face-groups` | one job |
| `discord_bot_message_import` | records | `message-import-discord-bot`, once per account | one job per account, merged |
| `discord_bot_message_reread` | records | the same with `-full` | one job per account, merged |
| `journal_discord_timeline`, `journal_calendar_timeline` | records | the timeline programs | one job each |
| `location_calendar_match`, `location_phone_points`, `calendar_google_sync` | records | the location and calendar programs | one job each |
| `time_ledger_import`, `time_ledger_gather_evidence`, `time_ledger_review` | records | the time ledger programs | one job each |
| `matrix_stack_update` | upkeep | `update-matrix-stack.sh` | one job |

**Arguments live in settings, not on the job.** Each flag a program takes
from the host is a stored behavior setting, `background_work.<task>.<name>`,
declared in `internal/config/background_work_program_settings.go`, shown and
edited in the task's row and read at each run; an empty one leaves the flag
out, so the program's own default applies. A setting several tasks pass, such
as the records owner's person, calendar and time zone, is one setting under
`background_work.records_owner.*`. A list setting (boards, accounts, Discord
servers) is comma-separated: a step that runs once per item runs every item
and then fails if any did. Dates are a date or an offset (`-60 days`,
`+2 years`) counted from the day of the run in the server's time zone. The
settings were chosen over arguments kept on the job because a person can see
and change each one, typed, on the page, and one value several tasks share is
kept once.

**Recognizing an older command is strict.** A command is a task's only when
its programs, in order, are the task's steps, each passed only flags its step
knows and every fixed flag the step passes (`-full`, `-promote`), and nothing
else runs but the plumbing older jobs wrapped programs in (sourcing an env
file, `set`, `cd`, `echo`, `export PATH=…`, `exec`, `nice -n N`). A
`NAME=value` assignment must be one the step knows. So a job that does more,
or runs the program another way, stays a shell job.

**Seeding** stores each argument the commands passed, with a leading `~/` or
`$HOME` made the home folder; any other shell expansion is refused, since the
server could only guess what it stood for. `$(date -d '<offset>' +%F)` seeds
the offset. Values the server already holds for another reason are set
aside, and the server's own passed instead: `-discord-signup-store-url` from
`messaging.discord_signup_store_url`, `LOCATION_STORE_GEONAMES_DIRECTORY`
from `locations.geonames_directory`, the face finder's `--store-url` and
`MULTICHAT_URL` from the server's own address, and `DASH_TOKEN` from dash.

**A run's environment** is the five's (address and token), plus what the
task's programs need:

- `LLM_BRIDGE_START_SESSIONS_AS_PRINCIPAL_ID` for the autoworker, the
  dispatcher and the demo loop, from `scheduler.agent_job_principal_id`.
- `LLM_BRIDGE_RECORDS_OWNER_PRINCIPAL_ID` for every connected-records task,
  from `background_work.records_owner.principal_id`. No shell job named it, so
  nothing seeds it: set it once, or the records tasks report it empty.
- `AUTH_STORE_URL` and `AUTH_STORE_TOKEN` for the Discord bot imports, from
  this server's own `auth_store.url` and `auth_store.token`.
- `DASH_TOKEN` for the two tasks that read Google Calendar through dash, read
  from dash's running unit at each run (`workers/shared/dashunittoken`, the
  reader the reminder coordinator uses) and never stored; `DASH_URL` from
  `background_work.dash_url` when set.
- For the demo loop, `PATH` with the programs folder first, as its job had.

**Secrets.** No task stores a secret in a setting. The one secret an older
job sourced beyond its token, the Discord bot imports' auth-store token, is
the same credential the server already holds as `auth_store.token` (a secret
setting, set where the server starts), so the task passes that. dash's token
stays in dash's unit.

**Model roles.** The model roles the autoworker, the kanban workers, the email
classifier and the demo programs read are this server's settings
(`background_work.<task>.*model_role`, named in `workers/shared/workermodelroles`),
listed on each task, and each program reads them from `GET /settings` with its
own token (`workers/shared/storedmodelroles`). Until 2026-12-11 they were the
scheduler's; the scheduler's start moves each stored value across once and
deletes its row. `time_ledger_review` passes its role as `-role`.

## Switches that used to be environment-only

`scheduler.runs.enabled`, `projects.session_filer.enabled`,
`rules.reactor.enabled`, `git_activity.ingest.enabled`,
`usage.limits_refresh.enabled`, `usage.spend_refresh.enabled` and
`evaluations.runs.enabled` are stored, editable settings, read each time the
loop would act, and on by default. Each loop starts whatever its switch says,
and the work only it does at start (closing the runs a stopped process left
going) happens whatever its switch says. Spend refresh looks for the
Anthropic admin key once, at start, whenever `auth_store.token` is set; with
none found the switch does nothing until a restart finds one, and its row says
so. The environment seeds each switch once, as for every stored setting.
`messaging.background_work.enabled` and the budget passes are stored and
editable too but read at start (`AppliesAtRestart`), and stay off by default,
since they need configuration a fresh server lacks. Turning one on is refused
when the next start would refuse its settings: messaging background work with
`messaging.sending.enabled` off, bank sync with no Plaid environment, trip
matching with no home markers or time zone.

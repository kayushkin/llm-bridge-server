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
  refreshes, evaluation runs, messaging background work) or a pass at the end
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
| `Group` | The page's section: `sessions`, `models`, `projects_and_work`, `upkeep`, `records`, `harnesses`. |
| `Harness` | Optional, `harnesses` group only: the harness whose part of the group shows the task. |
| `ActsAsPrincipal` | The task's runs act as a service principal of their own (*Worker programs*), which the view reports and a person can change. |
| `FormerKeys` | Scheduled only: keys the task had before a rename. At start, while no job names `Key`, a built-in job naming one of them becomes the task's job, keeping its id, schedule, switch, hold and runs. No two tasks may share a former key. |
| `Kind` | `scheduled` or `continuous`. |
| `DefaultSchedule`, `DefaultEnabled`, `DefaultTimeout` | Scheduled only: what the job is created with. |
| `RecognizesCommand` | Scheduled only: adoption of an older shell job, above. |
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
  `FormerKeys`, with its id, schedule, switch and runs.

Each harness's head in the view (`backgroundwork.HarnessView`) carries the
catalog's label, emoji and tint, the program, the installed version read at
most a minute ago (or why it could not be read), and the newest release the
updater last recorded, with when.

## Worker programs

Five scheduled tasks run a program that `deploy.sh` builds from the same commit
and installs beside the server (`scripts/job-programs.txt`,
`scripts/job-scripts.txt`). Until 2026-12-10 each was a shell job that read
its address and token from an env file only the first host had. As a
built-in task (`workerprograms`) each gets them from the server, so a fresh
server runs them with no env file.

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

**Model roles.** The only role these programs ask for is the scheduler's
stored `herald_model_role`, which `ask` reads from `GET /scheduler/settings`
when the reminder coordinator or model-poll starts a session. It is not one of
the server's own settings, so no task lists it in `SettingKeys`.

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

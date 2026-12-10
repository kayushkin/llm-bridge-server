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
| `Key` | Stable snake_case id, the job's `builtin_task`. Never renamed. |
| `Title`, `Description` | What the page shows. The description says what the task changes and what switching it off stops. |
| `Group` | The page's section: `sessions`, `models`, `projects_and_work`, `upkeep`, `records`. |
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

Writes go to the routes that own each record: the scheduler's for a job,
`PUT /settings/{key}` for a setting. This route writes nothing.

## Worker programs

Six scheduled tasks run a program that `deploy.sh` builds from the same commit
and installs beside the server (`scripts/job-programs.txt`,
`scripts/job-scripts.txt`): the reminder coordinator, the prediction sweep,
model-poll, the harness tool review, the spend-ceiling guard and the nightly
claude and codex update. Until now each read its address and token from an
env file under `~/.config/llm-bridge-workers/`. As a built-in task it gets
them from the server instead (`workerprograms`): `LLM_BRIDGE_URL` is this
server's own loopback address, and `LLM_BRIDGE_SERVICE_PRINCIPAL_TOKEN` is a
token the server mints for the task's own service principal, keeps in memory
only, and revokes when it starts again. Each task acts as its own principal,
recorded in `background_work_principals` (task key → principal id); the
server creates one in principal-store the first time a task runs with none,
and an administrator can point a task at an existing one with
`PUT /background-work/tasks/{key}/principal {"principal_id"}`.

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

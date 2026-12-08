# Scheduler

> **In llm-bridge-server.** This copy runs inside llm-bridge-server on a
> Postgres module (`scheduler`), not as a service of its own: its routes are
> the server's `/scheduler/<path>` (this README's `<path>`), operator only, and
> the server authorizes each request, so `SCHEDULER_TOKEN` is gone. It runs no
> job while the server's `scheduler.runs.enabled` is off: a stored setting, on
> by default, read at every cron tick, run now and triggered run, so `PUT
> /settings/scheduler.runs.enabled` applies at once. Off, the jobs, holds,
> runs and stored model roles are read and written, run now answers 503, and
> a message that would trigger a job is passed over, not kept for later. The
> server closes every run the last process left going as `interrupted` at
> start, whether runs are on or off, since only it runs jobs.
> `scheduler.notes_url` gives the address agent prompts name; empty, it is the
> server's own `/notes` at its listen address. **Built-in jobs** (type
> `builtin`, field `builtin_task`) are the server's own scheduled work, listed
> in `internal/automation/backgroundwork`: the server makes one per scheduled
> task at start, or takes over the one shell job that ran the task's command,
> and a run calls the task in process with a context cancelled at the job's
> timeout (`timeout_seconds`, else the task's default, else 5 minutes). Its
> output is what the task answered, or its error's text. `POST /api/jobs`
> refuses to make one and `DELETE` refuses to remove one (409 `builtin_job`),
> and `PATCH` refuses a change to its `type`, `builtin_task`, `name` or
> `description` (409 `builtin_job_field`); its schedule, switch, hold and
> timeout stay a person's to change. **Event
> triggers** read the server's `incoming_messages` module: a job's
> `event_trigger` names a message kind (`{"message_kind":
> "chat_message_received", "conditions": […]}`; `GET
> /scheduler/api/event-trigger-message-kinds` lists each kind's fields), the
> reader keeps its position per kind in `event_trigger_reader_positions`, and
> a message a busy job could not take waits in `event_trigger_retries` and is
> handled again 30 s later. Two kinds come from the server itself:
> `session_stopped_working`, a session whose turn ended, that waits on a
> person, or that ended, which never starts a job when the scheduler started
> that session or the root of its tree (`origin` or `root_origin`
> `scheduler`); and `scheduler_run_finished`, a run that finished, which a
> trigger takes only when it names one job that exists
> (`{"field":"job_id","equals":76}`, 400 otherwise) and which never starts the
> job whose run it was; a create or patch that would close jobs following each
> other's runs into a ring is 400 too, disabled jobs included. The
> scheduler hands a run over only when an enabled job's trigger or an open
> session subscription follows its job. Until 2026-11-29 a trigger named the NATS subject
> `messaging.inbound`; migration 0002 rewrote stored triggers, and
> `import-scheduler` rewrites a standalone file's. The bus commands
> (`scheduler.commands`) and the `scheduler.runs` publisher are gone, and the
> run log is lines starting `scheduler log:` in the server's journal instead of
> `logs.scheduler` for logstack. An agent job starts
> its session through the server's session core in Go (the functions
> `POST /sessions` and `/send` call), as the principal
> `scheduler.agent_job_principal_id` names, so its agent gets
> `LLM_BRIDGE_PRINCIPAL_TOKEN` and `LLM_BRIDGE_GATEWAY_URL`; a job with a
> workspace fails its run while that setting is empty. A job's own
> `session_principal_id` (agent jobs only, a principal-store id) overrides the
> setting for that job: a job whose prompt reads messages strangers write runs
> as a principal holding only the grants it needs, never the operator.
> `GET /scheduler/settings` describes only the stored model roles.
> `llm-bridge-server import-scheduler -sqlite <copy> [-newest-runs-per-job N]`
> copies a standalone scheduler in, keeping every job id, hold and run. The
> standalone daemon (`cmd/scheduler`) and its `deploy.sh` are gone from this
> copy. The job binaries a shell job runs (autoworker, kanban-dispatcher,
> reminder-coordinator and the rest) are not part of the scheduler any more:
> each is in `internal/automation/workers/<name>/cmd/<name>`, with the packages
> only it uses beside it and the shared ones in `internal/automation/workers/shared`.
> They reach every store as a path under llm-bridge-server (`LLM_BRIDGE_URL`)
> with a service principal token (`LLM_BRIDGE_SERVICE_PRINCIPAL_TOKEN`), and the
> ones that start sessions (`ask`, `autoworker`, `kanban-dispatcher`) call
> `POST /sessions` and `/send` as the principal
> `LLM_BRIDGE_START_SESSIONS_AS_PRINCIPAL_ID` names, which their own principal
> must hold `can_start_sessions_as` on unless it is an administrator; see
> `workers/shared/workersettings` and `workers/shared/bridgestores`. Everything
> below about SQLite, the port, the unit and the binaries' old store addresses
> describes the standalone service.

Centralized job scheduler for the inber ecosystem.

## Architecture
- Go service with robfig/cron for scheduling
- SQLite for job storage + run history
- REST API for management
- Google Calendar API integration

## API
- `GET /api/jobs` — list jobs
- `POST /api/jobs` — create job
- `GET /api/jobs/:id` — one job
- `PATCH /api/jobs/:id` — edit any job field. Send only the fields you are
  changing; the rest are left alone. A field the API does not recognize, an
  unparseable cron expression, or an edit that would leave the job unrunnable
  (a shell job with no command, an agent job with no prompt) is a 400 — nothing
  is accepted and then quietly dropped. A successful edit reloads the cron
  schedule, so it takes effect on the next tick rather than the next restart.
- `POST /api/jobs/:id/hold` / `DELETE /api/jobs/:id/hold` — pause a job until a
  future time, or clear the hold
- `DELETE /api/jobs/:id` — delete job
- `GET /api/jobs/:id/runs` — run history, newest first; `?limit=` 1 to 100 (default 100)
- `GET /api/runs/latest` — the newest run of every job that has run, without output: `[{id, job_id, status, started_at, finished_at}]`
- `POST /api/jobs/:id/run` — trigger now
- `GET /api/calendar/events` — Google Calendar events
- `POST /api/calendar/events` — create calendar event
- `GET /settings` — the service's settings (llm-bridge `servicesettings`): each
  variable, its value in force and where the value came from, a secret's value
  withheld. At the root, not under `/api`, and behind the same bearer.
- `PUT /settings/{key}` with `{"value":"balanced"}` — change a stored setting:
  the model role a job binary asks for or a session starts on. 409 for a setting read where the
  process starts, 400 for a role model-store does not list, 502 while
  model-store cannot be asked.

## Configuration

The service (`cmd/scheduler`) reads these, declared once in
`internal/config/settings.go`. A test fails on any `os.Getenv` in the service's
packages that the declarations do not name. A set variable starting with
`SCHEDULER_PORT`, `SCHEDULER_LISTEN`, `SCHEDULER_DB` or `SCHEDULER_TOKEN` that is not declared (a
misspelling such as `SCHEDULER_DB_PATH`) stops the start; `SCHEDULER_URL`, which
jobs read to find the scheduler, is not the service's and is left alone.

| variable | default | |
|---|---|---|
| `SCHEDULER_LISTEN_HOST` | `127.0.0.1` | the interface to listen on; loopback, because with no token any caller can run shell jobs |
| `SCHEDULER_PORT` | `8092` | a whole number, or the start is refused |
| `SCHEDULER_DB` | `~/.scheduler/scheduler.db` | required; with no home directory the start is refused |
| `SCHEDULER_TOKEN` | unset | the bearer for every route but `/health` |
| `LLMBRIDGE_URL` | `http://localhost:8160` | where agent jobs find a harness instance |
| `NOTEBOARD_URL` | `http://localhost:8191` | written into an agent job's working-memory preamble |
| `MODEL_STORE_URL` | `http://localhost:8155` | where a new model role is checked (`GET /api/roles`) before it is stored, and where an agent job's role is resolved (`GET /api/roles/{role}`) before its session starts. `ask`, `autoworker`, `kanban-dispatcher` and `demo-worker` read the same variable |

### Model roles: stored by the service, read by the jobs

Each job binary that calls a model asks for a model-store **role** (`best`,
`default`, `balanced`, `efficient`), never a model or an instance. The
scheduler service stores the role in its database (`service_settings`), shows
it at `GET /settings` and changes it at `PUT /settings/{key}`; dash's settings
page reaches both through `/api/scheduler/settings`. The binary reads its role
from `GET $SCHEDULER_URL/settings` each time it starts, so a change takes
effect on its next run. No flag or variable of a binary names a model: an old
one such as `KANBAN_SCOPER_MODEL`, left set, stops the binary.

The `SCHEDULER_…_MODEL_ROLE` variable seeds the stored value once, on the first
start after the setting exists; after that it is ignored, and `GET /settings`
says so in the setting's notes.

| key (variable to seed it) | seeded with | asked for before | used by |
|---|---|---|---|
| `email_classifier_model_role` (`SCHEDULER_EMAIL_CLASSIFIER_MODEL_ROLE`) | `default` | `claude-sonnet-4-6` | email-classifier filing and deadline backfill, as `llm.completion` operations |
| `email_classifier_merge_model_role` (`SCHEDULER_EMAIL_CLASSIFIER_MERGE_MODEL_ROLE`) | `balanced` | `balanced` | email-classifier card-merge pass, as `llm.completion` operations |
| `kanban_classifier_model_role` (`SCHEDULER_KANBAN_CLASSIFIER_MODEL_ROLE`) | `efficient` | `claude-haiku-4-5-20251001` on `-oneshot-instance` | kanban-classifier, through the bridge's `POST /oneshot` |
| `kanban_scoper_model_role` (`SCHEDULER_KANBAN_SCOPER_MODEL_ROLE`) | `efficient` | `claude-haiku-4-5-20251001` on `-oneshot-instance` | kanban-scoper, through `POST /oneshot` |
| `demo_mail_generator_model_role` (`SCHEDULER_DEMO_MAIL_GENERATOR_MODEL_ROLE`) | `default` | `claude-sonnet-4-6` on `inst-cc-local` | demo-mail-generator, through `POST /oneshot` |

`POST /oneshot` tries the role's models in order, each on the instance that
serves its provider, and names every attempt when all fail. An `llm.completion`
operation calls the role's first model only, and holds the call to the board
organization's budget.

### Model roles for the sessions the scheduler starts

A session started without naming a model runs on the bridge's per-harness
default (`bridge-prefs.defaults.<harness>.model` on the bridge's Settings
page), one value shared by every session on that harness; on 2026-09-30 it was
set to Haiku for 14 hours and the agent jobs and herald ran on Haiku with
nothing here saying so. So every session the scheduler starts names a role, sent
as `harness_config.model`. The bridge pins the session to the role's **first**
model and never falls back to the rest, and it does not check at create that
the harness can run that model, so the scheduler checks first: it resolves the
role with model-store (`GET /api/roles/{role}`), reads the harness's
`supported_providers` from the bridge's `GET /harnesses`, and starts no session
when the harness cannot run the model's provider. The run fails, or the
autoworker lane records a shortfall, naming the role, the model and the harness.

| key (variable to seed it) | seeded with | ran on before (the bridge's harness default) | used by |
|---|---|---|---|
| `autoworker_anthropic_model_role` (`SCHEDULER_AUTOWORKER_ANTHROPIC_MODEL_ROLE`) | `default` | `claude-opus-5-5` | autoworker's anthropic lane (claude_code, `autoworker-anthropic-…`), read when the lane fires |
| `autoworker_codex_model_role` (`SCHEDULER_AUTOWORKER_CODEX_MODEL_ROLE`) | `balanced` | `gpt-5.6-terra` | autoworker's codex lane (codex runs only openai models, `autoworker-codex-…`), read when the lane fires |
| `agent_job_model_role` (`SCHEDULER_AGENT_JOB_MODEL_ROLE`) | `default` | `claude-opus-5-5` | every `type: agent` job that names no `model_role`, read when the job runs |
| `herald_model_role` (`SCHEDULER_HERALD_MODEL_ROLE`) | `default` | `claude-opus-5-5` | `ask`'s new `herald-…` sessions; a reused `-session` keeps its model |
| `kanban_dispatcher_model_role` (`SCHEDULER_KANBAN_DISPATCHER_MODEL_ROLE`) | `default` | `claude-opus-5-5` (board instance `inst-cc-local`, no bundle model) | kanban-dispatcher's fresh `tcl-…` sessions, read once per tick; a revived sibling session keeps its model |
| `demo_worker_model_role` (`SCHEDULER_DEMO_WORKER_MODEL_ROLE`) | `default` | `claude-opus-5-5` (board instance `inst-cc-local`, bundle 9 names no model) | demo-worker's `demo-…` dispatch and review sessions, read at start |

An agent job's own `model_role` field (POST and PATCH) outranks
`agent_job_model_role`. It is checked against
model-store's roles when it is written: 400 for a role model-store does not
list, 502 while model-store cannot be asked, 400 on a shell job. It replaced the
job's `model` field, which was stored and shown but never sent to a session;
the database column was renamed, and a request that still sends `model` is a
400. A run that continues a job's `session_id` starts no session and keeps the
model that session was created on.

kanban-dispatcher and demo-worker take their instance and bundle from the
board. The role is the session's own choice, so it outranks a model the bundle
names; on 2026-09-30 no bundle in bundle-store named one. A card whose
instance's harness cannot run the role's first model is not dispatched.

The twelve job binaries under `internal/automation/workers` (`ask`,
`autoworker`, `email-classifier`, `reminder-coordinator` and the rest) serve no
HTTP, so they are not on the settings page. Each declares what it reads in
`workers/shared/workersettings` and builds its own registry at start; a test
holds every environment read in the binary and the packages it imports to that
list. A binary owns only the names that are its alone — `AUTOWORKER_`,
`DEMO_MAIL_`, `EMAIL_CLASSIFIER_` and `EMAIL_BOARD_ID`, `KANBAN_CLASSIFIER_`,
`KANBAN_SCOPER_`, `REMINDER_` — and a set variable under one of them that it
does not declare stops it with exit 1. The bridge address, its token and
`LLM_BRIDGE_START_SESSIONS_AS_PRINCIPAL_ID` are declared and owned by nobody;
no binary reads `NATS_URL` any more. A binary reads its model role from
`<bridge>/scheduler/settings`.


## Autoworker kanban contract

The autoworker dispatches budgeted agent fires using two kanban-store boards.
Both follow the same column shape (`Queued / In Progress / Blocked / Done /
Failed`); `Done` carries `auto_status=done` and `Failed` carries
`auto_status=archived`, so kanban moves keep the underlying noteboard item
status aligned with the terminal column.

| Board                 | Owner               | Role                                                                 |
|-----------------------|---------------------|----------------------------------------------------------------------|
| `Autoworker queue`    | `cmd/autoworker`    | Dispatch source. The worker selects the head of `Queued`, attaches a `bus_session` link, and moves the card to `In Progress`. |
| `Agent runs`          | `cmd/autoworker`    | Per-fire telemetry card created on each dispatch (provider, harness, instance, model role, queue card id, target/actual). |

The `cmd/kanban-curator` job watches `In Progress` cards on a single board and
moves them when the linked bridge session reaches a terminal state. Each board
that needs closure registers its own curator cron job:

```bash
# Default — closes the "Agent runs" telemetry board
kanban-curator -register

# Closes "Autoworker queue" cards once their bridge session ends
kanban-curator -register -board="Autoworker queue"

# Closes "Task completion loop" board
kanban-curator -register -board="Task completion loop"
```

Without `-job-name`, the registered job name is `kanban-curator-tick` for the
default board, or `kanban-curator-<slug>-tick` derived from the board name
otherwise. The registered command preserves the `-board="..."` flag so each
tick targets the right board. Re-running `-register` is idempotent — it skips
when a job with the same name already exists.

### Verification paths (no live fire required)

- `autoworker -dry-run` — evaluates fire decisions for every provider and, on
  any tick where no provider fires, logs the head card of `Autoworker
  queue → Queued` (selection observability).
- `kanban-curator -dry-run -board="Autoworker queue"` — lists every `In
  Progress` card with a `bus_session` link, shows the bridge session state, and
  reports which terminal column it would move to without writing.

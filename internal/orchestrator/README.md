# The orchestrator

One agent that knows the state of every session, todo and card on this server, dispatches workers, and interrupts sparingly. Its persona is in `persona/persona.md`. Until 2026-12 it was a service of its own, orchestratord, on port 8310; it now runs in this server, switched by the stored setting `orchestrator.enabled` (off by default). While the switch is off, every route under `/orchestrator/` answers 503 `orchestrator_off`, the sweep does nothing, and an approved request or patch from a connected server needs an instance a person names.

## How it works

The orchestrator lives in one long-lived chat, its **home session** (`homesession`). It runs as `orchestrator.home_session_principal_id` on the first model of `orchestrator.home_session_model_role` at `orchestrator.home_session_effort`. The model's provider selects an enabled local instance through `oneshot.instance_by_provider`. The home session supports Claude Code and Codex.

To change just this chat, assign a model to the `orchestrator` role with `POST /models/api/roles`, set `orchestrator.home_session_model_role` to `orchestrator` and read `GET /orchestrator/home-session`. The orchestrator checks the model, effort and remaining weekly budget on each use. A change of directory, instance or harness files the old chat in the Archive folder and starts a new one. The old chat stays readable, and its open signals and loose ends still count until someone answers or dismisses them. The week retains its spend. A missing chat (404 `session not found`) also starts a new one.

The orchestrator writes its persona in the home directory outside every repo. Both harnesses call `POST /orchestrator/home-session/changes` on `UserPromptSubmit` and send their session id in `X-Orchestrator-Session`. The server rejects an old session's hook before it can advance the current chat's cursor.

- Claude Code reads `CLAUDE.md` and gets plain text through the hook in `.claude/settings.json`.
- Codex reads `AGENTS.md`. The bridge adds the turn hook alongside its permission gate at spawn. The hook requests `?format=codex` for `hookSpecificOutput.additionalContext`.

Every call the persona and the hook make carries the session's own `$LLM_BRIDGE_PRINCIPAL_TOKEN`. The routes are operator routes, so that principal must be an administrator.

The answer to that call is the turn's context, held to `orchestrator.home_session_inline_bytes` (9,000 bytes):

- one `## INPUTS` line, which names every input that is failing or stale;
- the last sweep's receipt;
- the line changes since the previous turn in three **context parts**: `agents` (sessions here and on each connected server, with their cards, briefs and remarks), `tasks` (open todos: counts and ten by name) and `leftovers`.

The parts are read only when a turn, a sweep or a person asks, never on a timer. A part's version is recorded only when its text changed.

The **sweep** is the `orchestrator_sweep` background work task, every two hours. It takes over the scheduler job that ran `orchestrator-tick`, keeping its id. A sweep does no model work:

1. It reads which chats finished since the last sweep.
2. It works out what each of them, and each session behind an open leftover, left unlanded in git (`aftermath`).
3. It keeps one leftover per problem (`leftover_000001`) until a later sweep finds the problem gone.
4. It writes a receipt.
5. While autonomous mode is on and the week's limit is not spent, it sends the home session one message about new leftovers. The home session then offers a button for each, or dismisses it.

Autonomous mode and the weekly limit are the orchestrator's own record (`PUT /orchestrator/config`), not settings. The week starts on Monday at 00:00 UTC.

The orchestrator reads the rest of the server through the server's own routes, in process, as the internal service (`HTTPClientToThisServer`):

- sessions, briefs and peer connections;
- `/models/` for the model role;
- `/issues/items` for todos and `/issues` for cards;
- `/git-activity/` and `/repos/` for git moves and deploys.

Its records are in the Postgres module `orchestrator` (`orchestratorstore`), which holds:

- the settings row, the sweep cursor and the home session;
- remarks (`remark_000001`) and leftovers with the sessions that left them;
- sweep receipts and the input board;
- the delivery cursor and every version of every context part;
- the one-shot runs and their conversation from before the home session, which nothing adds to.

## Routes

Every route is an operator route; README's route table describes each.

| Route | What it does |
|---|---|
| `GET /orchestrator/home-session` | the home session's id, creating it when there is none |
| `POST`/`GET /orchestrator/home-session/changes` | take (the hook) or peek at a turn's changes |
| `POST /orchestrator/home-session/messages` | `{"message","trigger"}`; 409 `autonomous_mode_off`, 429 `week_limit_reached` |
| `POST`/`GET /orchestrator/sweeps` | run a sweep; the newest 100 receipts |
| `GET /orchestrator/leftovers`, `POST …/{id}/dismiss` | leftovers by `state`; dismiss with `{"because"}` |
| `GET`/`POST /orchestrator/remarks`, `POST …/{id}/close` | the orchestrator's notes on sessions, beside each chat's brief |
| `GET /orchestrator/brief`, `/agent-summary`, `/task-history/{item}` | what the parts are made from |
| `GET /orchestrator/context`, `POST …/snapshot`, `GET …/{part}/history`, `…/{part}/version/{id}` | the parts and their versions |
| `GET`/`PUT /orchestrator/config`, `POST …/reset-week`, `GET /orchestrator/cost`, `GET /orchestrator/runs` | autonomous mode, the weekly limit and spend |
| `GET /orchestrator/input-health` | each input's last read; 503 while any is failing or stale |

Errors use the server's envelope, `{"error":{"code","message"}}`, except that `?format=text` on the changes routes answers a `WARNING:` line the hook prints.

## Handing approved work to the orchestrator

While `orchestrator.enabled` is on, a connected server's request or patch is approved with `{}`. The peers service (`internal/peers`) calls `Service.SendToHomeSession` in process with the placement message, as a person's message (trigger `user`), held to the weekly limit. The home session then names the instance with `bridge-peer place`.

## Settings

All of these are stored and editable, and are read at the time of use:

| Setting | What it sets |
|---|---|
| `orchestrator.enabled` | the switch |
| `orchestrator.home_session_principal_id` | the administrator the home session runs as |
| `orchestrator.home_session_model_role` | the model role |
| `oneshot.instance_by_provider` | the provider's local instance, shared with one-shot calls |
| `orchestrator.home_session_effort` | the effort |
| `orchestrator.persona_name` | the persona's name |
| `orchestrator.home_session_inline_bytes` | the size of a turn's context |
| `orchestrator.input_stale_after` | how long before an input counts as stale |

Two more are paths, set only where the server starts: `orchestrator.home_session_directory` and `orchestrator.changelog_path`.

## Moving a standalone orchestratord in

Run this once, with orchestratord stopped and the server's database reachable:

```
llm-bridge-server import-orchestrator -state-directory <dir>
```

It copies the state directory into the module in one transaction and keeps every remark, leftover and context part id. It refuses a module that already holds rows, and an unknown field in any file. It does not copy `changelog.md` or `home-session/`, which stay where the paths name them.

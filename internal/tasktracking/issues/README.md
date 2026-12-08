# issues (formerly kanban-store)

`internal/tasktracking/issues`, package `issues`. It was the standalone kanban-store until it moved into llm-bridge-server; on 2026-11-27 its package, route prefix, Postgres module, settings and import subcommand took the name `issues`. Its record ids did not change.

> **In llm-bridge-server.** This copy runs inside llm-bridge-server on a
> Postgres module (`issues`; `kanban` before 2026-11-27, renamed at start),
> not as a service of its own. Its routes are the server's `/issues/<rest>`
> (this store's `/<rest>`, so its boards are `/issues/boards`: the paths below
> lost their `/api` on 2026-11-27, so `/api/boards` is `/boards`). The server names the caller in the
> request context from the credential it verified, so `X-Principal-Id` and
> `X-Kanban-Store-Service-Token` below name nobody: a principal comes from a
> login or a session agent token, and the internal service is the server's own
> service token. There is no `GET /settings`, no unit and no environment of the
> store's own; the server's `issues.*`, `multichat.url`, `auth_store.*`,
> `files.*` and `reference_store.url` settings wire it. principal-store,
> grant-store, bundle-store, agent-store and harness-store are asked in the
> same process. `llm-bridge-server import-issues -sqlite <file>` copies a
> standalone database in. The rest of this file describes the standalone
> service, which still runs until the landing day.
>
> **Since 2026-11-27 this module owns the whole issue.** What the rest of this
> file calls "the noteboard item" of a card is now the issue's content, kept
> in this module's own `items` and `item_revisions` tables (migration 0002,
> `issueitems`), read and written by `internal/tasktracking/items`, the store
> notes uses too, and served at the server's `/issues/items` (operator only;
> `/items`, `/items/{id}`, `/items/{id}/hold` and the rest, as noteboard's
> `/api/items…`). An issue need not be on a board: a card is an issue that
> is, and a card's id is its issue's id, as before. The boards call the
> content through `issuecontent.Contents` (the package was `noteboard`), in
> Go. Notes, ranked lists and workspaces are notes
> (`internal/tasktracking/notes`, `/notes/`). The todos of an install's
> noteboard module move here at its first start, and `import-noteboard`
> splits a standalone noteboard file between the two
> (`internal/tasktracking/noteboardsplit`); run `import-issues` first.

A kanban service that stores **where a card sits and what has happened to it**.

Boards, columns and placements live here. Card *content* — title, body, tags,
priority, due date, hold state — lives in a separate [noteboard][noteboard]
service, and kanban-store holds only the noteboard item id. One item can sit on
several boards at once; editing it anywhere changes it everywhere, because there
is only ever one copy.

Its history lives here, though. Every action on a card — created, mail attached,
handed to an agent, note written, moved, held, finished — is one row in an
append-only log, and each row carries what that action meant for the card's
clock. That log is what answers *how long has this taken, how much of it was time
the work could actually be done, and is that inside the limit its priority sets*.
See [Time accounting](#time-accounting).

On top of that it keeps three cross-cutting indexes: **card links**, pointing a
card at an external entity (a repo, a machine, an agent session), **card
assignments**, saying which principals are on a card, and **entity tags**, which
tag those same entities without involving a card at all.

It is deliberately dumb. It does not proxy to the services those entities belong
to, and it does not check that an entity ref exists. It publishes a registry of
entity types so a client can resolve refs itself. The one exception is a card
assignment, which is checked against principal-store before it is written — see
[Card assignments](#card-assignments) for why that one reference is different.

[noteboard]: https://github.com/kayushkin/noteboard

## Why the split

A card on a board and a todo in a list are the same object seen from two angles.
Storing the text in the board makes the board the owner, and then every other
view of that work — a todo list, a search, an agent picking up a task — is
either a copy that drifts or a query that has to know about kanban. Keeping the
text in noteboard and only the *position* here means a card can be created,
completed or held by something that has never heard of a board.

The cost is a hard runtime dependency, described in full under
[The noteboard contract](#the-noteboard-contract).

## Requirements

- Go 1.24+
- A C compiler — the SQLite driver is [`mattn/go-sqlite3`][sqlite3], which is cgo
- A running noteboard (or anything implementing the seven endpoints below)

[sqlite3]: https://github.com/mattn/go-sqlite3

## Running it

```sh
make build
KANBAN_NOTEBOARD_URL=http://localhost:8191 ./bin/kanban-store
```

| Variable | Default | Meaning |
|---|---|---|
| `KANBAN_PORT` | `8305` | Port to listen on; a value that is not a whole number stops the start |
| `KANBAN_DB` | `$HOME/.kanban-store/kanban-store.db` | SQLite file; created with its schema on first run. With no home directory and no value the service refuses to start |
| `KANBAN_NOTEBOARD_URL` | `http://localhost:8191` | Base URL of the noteboard service |
| `PRINCIPAL_STORE_URL` | `http://127.0.0.1:8314` | Base URL of principal-store: the calling principal is read there, and a principal is checked there before a card assignment |
| `LLM_BRIDGE_URL` | `http://127.0.0.1:8160` | Base URL of llm-bridge-server, asked before a board's default agent or instance is written |
| `BUNDLE_STORE_URL` | `http://127.0.0.1:8307` | Base URL of bundle-store, asked before a board's default bundle is written |
| `FILE_STORE_URL` | none | Base URL of file-store. Unset, every attachment route answers 503 |
| `FILE_STORE_SERVICE_TOKEN` | none | Secret. Required when `FILE_STORE_URL` is set |
| `MULTICHAT_URL` | none | Base URL of multichat. Unset, message triggers are recorded `not_configured` and nothing is sent |
| `AUTH_STORE_URL` | `http://127.0.0.1:8303` | Base URL of auth-store, where multichat's API token is resolved |
| `AUTH_STORE_TOKEN` | none | Secret. Required when `MULTICHAT_URL` is set |
| `KANBAN_STORE_SERVICE_TOKEN` | none, required | Secret, at least 32 characters: what internal services present |
| `GRANT_STORE_URL` | none, required | Base URL of grant-store, where board access is read |
| `GRANT_STORE_SERVICE_TOKEN` | none, required | Secret, at least 32 characters: what grant-store asks of this service |

These fourteen are every environment variable the process reads. Each is declared
once, in `internal/config/settings.go`, with llm-bridge's `servicesettings`; the
command reads its configuration from that registry, `GET /settings` describes the
service from it, and a test fails on any `os.Getenv` the declarations do not
name. A set variable that starts with `KANBAN_PORT`, `KANBAN_DB`,
`KANBAN_NOTEBOARD` or `KANBAN_STORE_SERVICE_TOKEN` and is not declared stops the
start and is named in the log: `KANBAN_DB_PATH` is a misspelling, and someone
believes it does something. The service does not own all of `KANBAN_`, because
`KANBAN_STORE_URL` and `KANBAN_URL` are how other services find it.

`systemd/kanban-store.service` is a `--user` unit. `deploy.sh` reads the binary
path, port and database path back *out of* that unit rather than restating them,
builds, runs the test suite, builds the settings registry from the running
service's environment (so a variable that would stop the new binary is found
before the old one is stopped), runs an end-to-end smoke on a throwaway database,
installs, restarts, and rolls back to a timestamped backup if the new binary
will not answer.

⚠️ **`deploy.sh` will not complete a first-ever deploy against an empty
database.** Its final assertion is that `/health` reports more than zero boards,
which exists to catch a binary that silently opened the wrong database file.
On a fresh install that assertion is a false alarm and the deploy rolls back.
Create a board first, or drop that check.

## Security

**Every request except `/health` and `OPTIONS` must carry credentials**: the
service token (`X-Kanban-Store-Service-Token`, internal services) or
`X-Principal-Id`. Anything else is a 401. The rules are in
[Who may see which board](#who-may-see-which-board).

The principal id is trusted as sent. So the store must be reached only through a
gateway that strips any `X-Principal-Id` or service token a client sent and sets
its own from a verified identity; llm-bridge-server's `/kanban/` proxy does. The
server still binds every interface, not loopback (`cmd/kanban-store/main.go`),
and `Access-Control-Allow-Origin` is `*`, so **do not expose the port**: a caller
who can reach it directly can claim to be anyone.

Until 2026-09-18 this section said "there is no authentication and no
authorization". That was true before the access gate and false after it.

## HTTP API

All request and response bodies are JSON.

### Health

| Method | Path | Notes |
|---|---|---|
| `GET` | `/health` | `{"status":"ok","counts":{…}}` — row counts per table |

### Settings

| Method | Path | Notes |
|---|---|---|
| `GET` | `/settings` | What the process was started with: every declared setting, its kind (`wiring`, `path`, `secret`, `behavior`), the value in force and whether it came from the environment or the default. A secret shows only whether it is set. **The service token or an administrator only**: a member is 403 whatever boards they hold, and no caller is 401 |

Nothing is editable, so there is no `PUT /settings/{key}`: a setting changes in
the unit or a drop-in, and takes effect on restart.

### Boards

| Method | Path | Notes |
|---|---|---|
| `GET` | `/boards` | `?include_archived=true` to include archived boards |
| `POST` | `/boards` | `{"name":…,"description":…}`; `name` required |
| `GET` | `/boards/{id}` | |
| `PATCH` | `/boards/{id}` | Any of `name`, `description`, `archived`, `business_hours`, `default_principal_id`, `default_agent_id`, `default_instance_id`, `default_bundle_id`, `classifier`, `assignment_pool`, `organization_id` — see [Board settings](#board-settings). `taxonomy` is refused here with a 400: see [Board classification](#board-classification) |
| `GET` `PUT` | `/boards/{id}/tag-rules` | The board's ordered tag rules — see [Tag rules](#tag-rules) |
| `GET` | `/boards/{id}/effective-defaults?tag=…&tag=…` | What a card carrying these tags gets on this board, each default with its source |
| `GET` | `/boards/{id}/cards/{card_id}/effective-defaults` | The same, with the card's tags read from noteboard |
| `DELETE` | `/boards/{id}` | |

### Board classification routes

See [Board classification](#board-classification) for what these mean.

| Method | Path | Notes |
|---|---|---|
| `GET` | `/boards/{id}/classification` | Taxonomy, `taxonomy_revision`, policy, `supported_modes` and `caller_actions`. Writes nothing. `can_view` |
| `PUT` | `/boards/{id}/classification/taxonomy` | `{"taxonomy":{…}}` or `{"taxonomy":null}`, with **`If-Match: "taxonomy-<revision>"`** (428 without, 412 stale). Answers the settings and an affected-work `preview`. `can_administer` |
| `PUT` | `/boards/{id}/classification/policy` | `{"axis_policies":{"<axis id>":{"mode":"off\|discovery\|assisted"}}}`, with **`If-Match: "policy-<revision>"`**. `can_administer` |
| `GET` | `/boards/{id}/classification/decisions` | Newest first, without source text. `?card_id=`, `?review_state=unreviewed\|reviewed\|needs_review`, `?axis_id=` (and `&value_id=`), `?source_digest=`, `?operation_id=`, `?limit=` (1–100, default 50), `?cursor=`. `total` counts every match. `can_view` |
| `POST` | `/boards/{id}/classification/decisions` | A classifier publishes one decision: llm-bridge's `msg.BoardClassificationDecisionPublication`. **Service token only**; 201 new, 200 the same payload again, 409 a different payload under the same key |
| `GET` | `/boards/{id}/classification/decisions/{decision_id}` | The decision with its source text and the taxonomy revision it was made under, every review, and the card's labels now. `can_view` |
| `POST` | `/boards/{id}/classification/decisions/{decision_id}/reviews` | Accept, correct or reject, by a person (`X-Principal-Id`; the service token is 403). 201 new, 200 a replay. `can_edit` |
| `GET` | `/boards/{id}/cards/{card_id}/classification` | The card's labels on this board and their `revision`. `can_view` |

### Suggestion routes

See [Suggestions](#suggestions) for what these mean. Off until the server
names a model role in `issues.suggestions.model_role`.

| Method | Path | Notes |
|---|---|---|
| `GET` | `/suggestion-kinds` | The kinds (`summary`, `checklist`, `reply_draft`, `labels`), the shape each proposes, what accepting each does, and the states. Open to any signed-in caller |
| `GET` | `/cards/{id}/suggestions` | The card's suggestions, newest first. `?kind=`, `?state=`, `?limit=` (1–200, default 50). Settles any still being written first. `can_view` on one of the card's boards |
| `POST` | `/cards/{id}/suggestions` | `{"kind":…}`, and `"board_id"` when the card sits on more than one board. Submits the operation that writes it and answers **202** `{"suggestion":{…},"operation_id":…}`. `can_edit` on every board the card sits on |
| `GET` | `/suggestions/{id}` | One suggestion (`suggestion_000001`), settled if its operation has ended. `can_view` |
| `POST` | `/suggestions/{id}/accept` | `{"expected_item_updated_at":…, "proposal":{…}, "note":…}`, all optional. **A person only.** 201 the first time, 200 when the same person repeats it. `can_edit` on every board the card sits on |
| `POST` | `/suggestions/{id}/dismiss` | `{"note":…}`. **A person only.** 201, then 200. `can_edit` on every board the card sits on |

### Support duty and routing routes

See [Support duty and routing](#support-duty-and-routing) for what these mean.
All but `GET /routing-vocabulary` and `GET /boards/{id}/routing` are a 503
`support_routing_off` until the server setting `issues.support_routing.enabled`
is `true`, and a board routes nothing until a person activates a revision on it.

| Method | Path | Notes |
|---|---|---|
| `GET` | `/routing-vocabulary` | Every value the records below can carry: candidate sources, strategies, outcomes, exclusion reasons, hold close reasons, duty claim states and end reasons, and the bounds of the heartbeat time. Open to any signed-in caller |
| `GET` | `/boards/{id}/duty` | The board's duty settings and every open claim with what it amounts to **now** (`state`, `expires_at`, `not_on_duty_reason`). `?include_ended=true&limit=` adds ended claims, newest first. `ETag: "duty-settings-<revision>"`. `can_edit` |
| `PUT` | `/boards/{id}/duty/settings` | `{"enabled":…,"heartbeat_ttl_seconds":…}`, both required (30 to 86400 seconds), with **`If-Match: "duty-settings-<revision>"`** (428 without, 412 stale; `"duty-settings-0"` for a board that has none). `can_administer` |
| `POST` | `/boards/{id}/duty/claims` | Go on duty. No body. **A person only**, who has `can_edit` on the board. 201 a new claim, 200 the open one with its heartbeat refreshed. 409 `duty_not_enabled` while the board's duty is off |
| `POST` | `/duty-claims/{id}/heartbeat` | Still here. **Only the person on duty.** 200 the claim; 409 `duty_claim_ended` carrying the claim when it had ended, expired, or its person may no longer take the board's cards |
| `POST` | `/duty-claims/{id}/release` | Go off duty. The person, or someone who administers the board. 200 the ended claim; repeating it answers the same claim |
| `GET` | `/boards/{id}/routing` | `{"enabled":…,"policy":…,"routes":…}`: the server's switch, the board's policy with its active revision and last activation, and whether cards are routed now. Answers with the switch off. `ETag: "routing-activation-<sequence>"`. `can_edit` |
| `GET` `POST` | `/boards/{id}/routing/revisions` | List the revisions, newest first, or write the next one: `{"definition":{"stages":[…],"when_no_candidate":"hold\|leave_unassigned"}}`. Writing a revision routes nothing. `can_edit` to read, `can_administer` to write |
| `GET` | `/boards/{id}/routing/revisions/{n}` | One revision by its number. `can_edit` |
| `POST` | `/boards/{id}/routing/activate` | `{"revision":n,"note":…}` with **`If-Match: "routing-activation-<sequence>"`** (428 without, 412 stale). **A person only**, `can_administer`. Open holds are then looked at again |
| `POST` | `/boards/{id}/routing/deactivate` | `{"note":…}` with the same `If-Match`. **A person only**, `can_administer`. The board goes back to its arrival rule; 409 `routing_not_active` when nothing is active |
| `POST` | `/boards/{id}/routing/simulate` | `{"revision":n,"card_id":…}` or `{"revision":n,"tags":[…]}`; `revision` defaults to the active one. Answers what the revision would decide now, stage by stage, and stores nothing. `can_administer` |
| `GET` | `/boards/{id}/routing/decisions` | Decisions, newest first. `?card_id=`, `?before=<decision id>`, `?limit=` (1–200, default 50). `can_edit` |
| `GET` | `/routing-decisions/{id}` | One decision (`routing_decision_000001`). `can_edit` on its board |
| `GET` | `/boards/{id}/routing/holds` | Open routing holds, oldest first; `?state=all` lists every hold, newest first. `?limit=` (1–200, default 50). `can_edit` |
| `POST` | `/boards/{id}/routing/holds/reevaluate` | `{"idempotency_key":…}`. Looks at up to 100 open holds again, each as a new decision; `remaining` counts the ones not reached. The same key decides each hold once. `can_administer` |
| `POST` | `/boards/{id}/routing/holds/{hold_id}/cancel` | `{"note":…}`. Closes the hold as `cancelled`; the card stays unassigned. `can_administer` |
| `GET` | `/cards/{id}/routing?board_id=` | The card's open hold on that board, if any, and its decisions, newest first. `can_edit` on the board |
| `POST` | `/cards/{id}/routing/evaluate` | `{"board_id":…,"idempotency_key":…}`. Routes the card now under the active revision. 201 a new decision, 200 `"replayed":true` for a key already decided, 409 `routing_not_active`. `can_edit` on the board: it assigns only as the active revision would, on its activator's standing |

### Contractual SLA routes

See [Contractual SLA](#contractual-sla) for what these mean. All but
`GET /sla-vocabulary` and `GET /boards/{id}/sla` are a 503 `sla_off` until the
server setting `issues.sla.enabled` is `true`, and a board promises nothing
until a person publishes a revision on it.

| Method | Path | Notes |
|---|---|---|
| `GET` | `/sla-vocabulary` | Every value the records below can carry: weekdays, reopen rules, milestone kinds and states, no-target and not-governed reasons, pause reasons, start evidence, evidence gaps, export formats, states and error codes, and every bound. Open to any signed-in caller |
| `GET` | `/boards/{id}/sla` | `{"board_id","enabled","policy","governs_new_tickets"}`: the policy with its `published_revision` and `last_publication`. Answers with the switch off, which is how a client learns it is off. `ETag: "sla-publication-<sequence>"`. `can_view` |
| `GET` | `/boards/{id}/sla/revisions` | Every revision, newest first. `can_view` |
| `POST` | `/boards/{id}/sla/revisions` | `{"definition":{…},"note":…}`. Writes the next revision and publishes nothing. 400 names what the definition leaves unstated. `can_administer` |
| `GET` | `/boards/{id}/sla/revisions/{number}` | One revision. `can_view` |
| `POST` | `/boards/{id}/sla/publish` | `{"revision":N,"note":…}` with **`If-Match: "sla-publication-<sequence>"`** (428 without, 412 stale; `"sla-publication-0"` for a policy never published). **A person only.** 409 `sla_revision_already_in_force` for the revision in force. `can_administer` |
| `POST` | `/boards/{id}/sla/withdraw` | `{"note":…}`, the same `If-Match`. **A person only.** Tickets opened from then on are not governed; tickets opened before keep their revision. 409 `sla_not_published` when nothing is in force. `can_administer` |
| `GET` | `/boards/{id}/sla/publications` | Every publication and withdrawal, newest first: the policy's history. `can_view` |
| `POST` | `/boards/{id}/sla/preview` | `{"revision":N \| "definition":{…}, "starts_at":…}`: the deadline each priority would get for a clock starting then, with nothing paused. Stores nothing. `can_administer` |
| `GET` | `/boards/{id}/sla/report` | `?opened_from=&opened_to=` (RFC 3339; default the last 30 days; at most 366 days) `&limit=` (1–200, default 50) `&offset=`. `provenance`, `totals` of the whole window, and one page of `tickets`, newest opened first. 422 `sla_report_too_large` over 2000 tickets. `can_view` |
| `GET` | `/boards/{id}/sla/exports` | The caller's own export jobs on the board, newest first (`?limit=`, 1–200). The internal service and an administrator see everyone's. `can_view` |
| `POST` | `/boards/{id}/sla/exports` | `{"opened_from":…,"opened_to":…,"format":"csv"\|"json"}`. **202** with the job, `queued`, and `Location: /sla-exports/{id}`. The internal service is 403 `principal_required`. `can_view` |
| `GET` | `/sla-exports/{id}` | The job (`sla_export_000001`): state, error, provenance, ticket count, size and SHA-256. Only to the person who asked, while they may still view the board; anyone else gets the 404 of a job that is not there |
| `GET` | `/sla-exports/{id}/content` | The content, as `text/csv` or `application/json`, with `ETag: "sha256-<hex>"`. The same rule, checked again at each download. 409 `sla_export_not_completed` for a job with none |
| `GET` | `/cards/{id}/sla` | `{"card_id","as_of","boards":[…]}`: how the ticket stands on each board it sits on that the caller may view; `?board_id=` for one. 404 `not_a_ticket_on_a_board` for a card that is no ticket. `can_view` |

### Classification learning routes

See [Classification learning](#classification-learning) for what these mean.
Every route but `GET /classification-learning-vocabulary` is a 503
`classification_learning_off` until the server setting
`issues.classification_learning.enabled` is `true`. Promotion and replay are
also a 503 `classification_promotion_off` until
`issues.classification_learning.promotion_enabled` is `true`. Running an
evaluation or a replay is a 503 `model_operations_unavailable` on a server
that runs no model operations for issues.

| Method | Path | Notes |
|---|---|---|
| `GET` | `/classification-learning-vocabulary` | Exclusion reasons, evaluation states and outcomes, replay item states, stale-card reasons, every bound, and each switch with whether it is on. Open to any signed-in caller |
| `GET` `POST` | `/boards/{id}/classification/datasets` | List the board's datasets, or make one: `{"name":…,"axis_ids":[…]}`, axes of the current taxonomy, not archived. 409 `dataset_name_taken`. `can_view` to read, `can_administer` to make |
| `GET` | `/classification-datasets/{id}` | One dataset (`classification_dataset_000001`) with `latest_revision`. `can_view` on its board |
| `GET` `POST` | `/classification-datasets/{id}/revisions` | List its revisions, newest first, or freeze the next: `{"taxonomy_revision":N}`, the board's revision now (409 `taxonomy_revision_moved` otherwise). 201 a new revision; 200 the latest when the labels are unchanged. `can_view` to read, `can_administer` to freeze |
| `GET` | `/classification-dataset-revisions/{id}` | One revision: taxonomy revision and digest, item count and digest, and what was left out and why. `can_view` |
| `GET` | `/classification-dataset-revisions/{id}/items` | Its items in id order: card, axis, expected value ids, and the review, reviewer and decision behind each. `?limit=` (1–200, default 50), `?cursor=`. `can_view` |
| `GET` `POST` | `/boards/{id}/classification/candidates` | List or add a candidate: `{"model":…,"note":…}`, a model-store model or role. `can_view` to read, `can_administer` to add |
| `GET` | `/classification-candidates/{id}` | One candidate. `can_view` |
| `GET` `POST` | `/boards/{id}/classification/evaluations` | List the newest (`?limit=`), or run a candidate over a dataset revision: `{"candidate_id":…,"dataset_revision_id":…,"retry_of":…}`. 201 a new attempt, running; 200 the attempt that already stands. 409 `evaluation_failed` (name it in `retry_of`), `evaluation_attempts_exhausted`, `dataset_revision_empty`; 404 `candidate_not_on_board`, `dataset_revision_not_on_board`. `can_administer` |
| `GET` | `/classification-evaluations/{id}` | One evaluation, settled from its operation when it has ended: state, attempt, error, and `metrics` (per axis: agreed, disagreed, unanswered, source removed, and the most common confusions). `can_view` |
| `GET` | `/classification-evaluations/{id}/results` | What the candidate answered for each item. `?outcome=`, `?limit=`, `?cursor=`. `can_view` |
| `GET` | `/boards/{id}/classification/promotion` | `{"promotion_sequence","in_force","candidate","enabled"}`, with `ETag: "classification-promotion-<sequence>"`. `can_view` |
| `GET` | `/boards/{id}/classification/promotion/history` | Every promotion and withdrawal, newest first. `can_view` |
| `POST` | `/boards/{id}/classification/promotion/promote` | `{"candidate_id":…,"evaluation_id":…,"note":…}` with **`If-Match: "classification-promotion-<sequence>"`** (428 without, 412 `promotion_moved`). **A person only.** The evaluation must be the candidate's, succeeded, on a revision frozen under the board's taxonomy now. `can_administer` |
| `POST` | `/boards/{id}/classification/promotion/withdraw` | `{"note":…}`, the same `If-Match`. **A person only.** 409 `nothing_promoted`. `can_administer` |
| `GET` `POST` | `/boards/{id}/classification/replays` | List the newest (`?limit=`, 1–50, default 20), or ask for one: `{"idempotency_key":…,"candidate_id":…,"card_ids":[…],"reviewed_cards":"skip"\|"include"}`, at most 100 cards. **A person only.** 201 a new replay; 200 the same key and request again; 409 `idempotency_key_reused`, `candidate_not_promoted`, `classification_not_configured`; 412 `classification_moved`. `can_view` to read, `can_administer` to ask |
| `GET` | `/classification-replays/{id}` | One replay with each card's state, settled from its operation. `can_view` |
| `GET` | `/boards/{id}/classification/stale-cards` | Cards whose newest decision was not made under the board's taxonomy and policy now, from the card's text now, oldest placement first, each with its reason and whether it carries a label. `?limit=`. `total` counts all. `can_view` |
| `GET` | `/boards/{id}/classification/reports/disagreement` | `?from=&to=` (RFC 3339, at most 366 days). What people did with each decision on each axis, grouped by taxonomy, policy and prompt revision and the model that answered. 400 `report_window_too_large` over 20000 decisions. `can_view` |
| `GET` | `/boards/{id}/classification/reports/drift` | The same, with `&period_days=N`, split into periods from `from`. `can_view` |

### Support intelligence routes

See [Support intelligence](#support-intelligence) for what these mean. Every
route but `GET /support-intelligence-vocabulary` is a 503
`support_intelligence_off` until the server setting
`issues.support_intelligence.enabled` is `true`.

| Method | Path | Notes |
|---|---|---|
| `GET` | `/support-intelligence-vocabulary` | The rule names, evidence kinds, verdicts and the next-work ordering. Open to any signed-in caller |
| `GET` | `/boards/{id}/intelligence/incident-candidates` | `?axis_id=&from=&to=&gap_minutes=&minimum_cards=&evidence=reviewed_labels\|reviewed_labels_and_proposals`, all required; at most 31 days and 5000 cards. Groups of tickets sharing one value set on the axis and placed close together, largest first, each with its key, version, members and their evidence, and people's feedback. `can_view` |
| `POST` | `/boards/{id}/intelligence/incident-candidates/feedback` | `{"query":{…},"group_key":…,"group_version":…,"verdict":"same_incident"\|"not_same_incident","note":…}`. **A person only.** 412 `group_changed` (with `current`) when the group is no longer the version named. `can_edit` |
| `GET` | `/boards/{id}/intelligence/next-work` | For the caller: open cards nobody holds and the caller's own, the caller's first, then highest priority, then earliest placed, at most 50, each with a `recommendation_version` and the caller's own feedback. **A person only.** `can_edit` |
| `POST` | `/boards/{id}/intelligence/next-work/feedback` | `{"card_id":…,"recommendation_version":…,"verdict":"useful"\|"not_useful","note":…}`. **A person only.** 412 `recommendation_changed` when the card is no longer offered to the caller as that version. `can_edit` |

### Columns

| Method | Path | Notes |
|---|---|---|
| `GET` | `/boards/{id}/columns` | In `position` order |
| `POST` | `/boards/{id}/columns` | `{"name":…,"position":…,"color":…,"wip_limit":…,"auto_status":…,"budget_clock_state":…,"lifecycle_state":…,"work_state":…}` |
| `POST` | `/boards/{id}/columns/reorder` | `{"columns":[{"id":…,"position":…}]}`; returns the reordered set |
| `GET` `PATCH` `DELETE` | `/columns/{id}` | |
| `GET` | `/columns/{id}/cards` | One column a page at a time: `?limit=&offset=`, with the column's `total` |

`position` is a float, so inserting between two columns means averaging their
positions rather than renumbering the rest.

`auto_status`, when set to `open`, `done` or `archived`, patches the noteboard
item's status whenever a card is created in or moved into that column. This is
how a "Done" column completes the underlying todo.

`wip_limit` is enforced on create, attach and any move that crosses into the
column — over the limit returns **409**. Moving a card *within* a column it
already occupies is not checked, so a full column can still be reordered.

`work_state` maps the column onto the one vocabulary every board shares —
see [Shared work states](#shared-work-states). Every column carries it, `null`
when nobody has mapped the column; a `PATCH` with `""` clears it.

`budget_clock_state` is what landing in this column means for the card's clock:
`running` (the work is ours to do), `paused` (someone else has the ball) or
`stopped` (it is finished). Unset means a move here says nothing about the clock
and leaves it where it was — the honest default for a column nobody has
classified, and the reason moving between two unclassified columns never invents
a change.

### Cards

A card is a noteboard item plus a placement. Board-scoped operations:

| Method | Path | Notes |
|---|---|---|
| `GET` | `/boards/{id}/access` | What the caller of this request may do on the board: `{"principal_id":…,"unrestricted":…,"relations":["can_view","can_edit"]}`. `relations` is every relation that holds, weakest first, with the inclusion rule already applied — ask whether the one you need is in it. Needs `can_view`; **404** otherwise |
| `GET` | `/boards/{id}/cards` | The assembled board: columns, each with its cards in order, plus `orphans`. Each card carries its shared `work_state` and `work_state_source` — see [Shared work states](#shared-work-states). `?limit=` caps **each column**; `?assignee=`, `?unassigned=`, `?tickets_only=`, `?requester=`, `?channel=`, `?tag=`, `?priority=`, `?status=`, `?due_before=` keep matching cards and `?sort=` orders each column — see [Filtering a board](#filtering-a-board) |
| `GET` | `/boards/{id}/card-page` | One global page across columns; required `limit`, optional `offset`. Returns board/column metadata, complete page cards and exact matching `total`. Same board view grants as `/cards` |
| `POST` | `/boards/{id}/cards` | Creates the noteboard item **and** places it; `title` and `column_id` required |
| `PUT` | `/boards/{id}/cards/{cardID}` | Attaches an *existing* noteboard item; 404 if that item does not exist |
| `DELETE` | `/boards/{id}/cards/{cardID}` | Detaches from this board only; the item survives |

Card-scoped operations, across every board the card is on:

| Method | Path | Notes |
|---|---|---|
| `GET` | `/cards/{id}` | One card read through the gate: `item`, the `placements` the caller can view, `links`, `assignments`, `ticket`, its shared `work_state` with `work_state_source`, and `access` — what the caller may do to it. **404** for an id that is on no board, so this is not a way to read any noteboard item. noteboard checks no caller, so a client that must not see every item reads a card's body here |
| `PATCH` | `/cards/{id}` | Forwarded to noteboard unchanged — edit title, body, tags, anything. Send `If-Match: "<the item's updated_at>"` to refuse saving over someone else's change: it goes to noteboard as sent, and noteboard's **412** `{"error":…,"current":{the item as it is now}}` comes back unchanged, with nothing written. No header saves whatever the version |
| `DELETE` | `/cards/{id}` | Reversible; `?hard=true` purges the item and drops every placement |
| `POST` | `/cards/{id}/move` | `{"board_id":…,"column_id":…,"position":…}` |
| `GET` | `/cards/{id}/placements` | Every board this card appears on |
| `POST` | `/cards/{id}/hold` | `{"reason":…}` — park the work |
| `POST` | `/cards/{id}/unhold` | Release it |

**Hold is the stop/play button, and it lives on the noteboard item, not on the
board.** That is what lets a card be parked in *any* column instead of only by
being dragged into a designated gate, and what makes the pause bind on the
noteboard discovery path — where an agent looks for work and never sees a board
at all. A held card stays visible on its board, since a board is the surface a
human uses to find parked work and resume it.

Held-ness is inherited down noteboard's `parent_id`, and so is the
`auto_hold_at_usd` spend ceiling passed through on create. A sub-card created
without `parent_id` escapes both.

### One command, many cards

| Method | Path | Notes |
|---|---|---|
| `GET` | `/bulk-card-commands` | The vocabulary: `{"commands":["move","assign","unassign","hold","unhold","add_tags","remove_tags"],"max_cards":200}` |
| `POST` | `/bulk-card-commands` | `{"card_ids":[…],"command":…}` plus the one field the command reads: `move` (`{"board_id":…,"column_id":…,"position":…}`), `principal_id` (assign, unassign), `reason` (hold), `tags` (add_tags, remove_tags) |

```json
{"command":"move","succeeded":1,"failed":2,"results":[
  {"card_id":"…","status":200,"response":{"placement":{…}}},
  {"card_id":"…","status":404,"response":{"error":"not found"}},
  {"card_id":"…","status":409,"response":{"error":"column … is at its WIP limit"}}]}
```

**It re-implements no rule.** For each card it builds the request the
single-card route takes and runs it through the same access rules and the same
handler, as the same caller. So a bulk move obeys the WIP limit, applies the
column's `auto_status`, writes its own `card_moved` event naming the caller, and
fires the board's message triggers, card by card; and each `status` and
`response` is that route's own answer, unchanged.

**It is not one transaction.** Each card is its own command, exactly as if sent
alone. A card that is refused undoes nothing done to the others; the answer
says which is which, and the request itself is **200** whenever it was well
formed. A request that is wrong as a whole — no cards, more than `max_cards`, a
card named twice, an unknown command, a field its command does not read — is a
**400** and touches nothing.

`add_tags` and `remove_tags` exist because noteboard's `PATCH` replaces the whole
tag list. They read the card, change only the tags named, and save against the
version they read (`If-Match`), so a card someone else saved in between answers
**412** for that card and keeps their tags. A bulk move puts the first card at
`position` and each one after it one further on, so the cards keep the order
they were sent in.

### Card links

| Method | Path | Notes |
|---|---|---|
| `GET` `POST` | `/cards/{id}/time-entries` | Time people log by hand, as `time_logged` events; a correction names the entry it replaces — see [Time people log by hand](#time-people-log-by-hand) |
| `GET` `POST` | `/cards/{id}/events` | The action log. `POST {"kind":…,"clock_state":…,"occurred_at":…,"actor":…,"summary":…}` |
| `GET` `POST` | `/cards/{id}/notes` | Status updates and summaries written onto the card. Each carries `visibility` — see [Who a note is for](#who-a-note-is-for); `GET ?visibility=requester` keeps only those |
| `GET` | `/note-visibilities` | The vocabulary: `["internal","requester"]` |
| `GET` | `/cards/{id}/timeline` | `?board_id=` — every action in order, with the time between them and the totals |
| `DELETE` | `/notes/{noteID}` | Removes the note's text; its `note_added` event stays |
| `GET` `PUT` | `/boards/{id}/priority-levels` | The board's priority ladder |
| `GET` `POST` | `/cards/{id}/links` | `{"entity_type":…,"entity_ref":…,"label":…,"occurred_at":…,"clock_state":…}` |
| `DELETE` | `/links/{linkID}` | |
| `GET` | `/entities/{type}/{ref}/cards` | Reverse lookup: every card linked to this entity, oldest link first, as `{"card_id":…,"item":{…},"work_state":…,"work_state_source":{…}}` |

`entity_type` is not validated against the registry and `entity_ref` is never
resolved. `(card_id, entity_type, entity_ref)` is unique, which makes repeated
linking idempotent.

The reverse lookup returns `card_id`/`item` pairs so a caller can spot
orphans — a `null` item means the noteboard item is gone but the link is not.
The item is noteboard's, unchanged, so it carries the card's `title` and
noteboard `status`; beside it is the card's shared `work_state`. That makes one
call enough for a rollup — project-store reads
`/api/entities/project/project_000001/cards` and counts the open cards by
state. However many cards the entity has, the answer costs one query here (the
links with every placement and column) and one noteboard call
(`POST /api/items/query`); it used to be one noteboard read per card, and one
visibility query per card for a principal.

### Files on a card

| Method | Path | Notes |
|---|---|---|
| `GET` | `/cards/{id}/attachments` | `[{"card_id":…,"file_id":"file_000001","visibility":…,"attached_by":…,"created_at":…,"file":{…}}]`, oldest first. `?visibility=requester` keeps only those |
| `POST` | `/cards/{id}/attachments?filename=…[&visibility=…]` | The body is the file's bytes and `Content-Type` is what they are. **201** and the attachment |
| `GET` | `/cards/{id}/attachments/{file_id}/content[?inline=true]` | The bytes, with file-store's headers as it sent them. Range requests work |
| `DELETE` | `/cards/{id}/attachments/{file_id}` | **204**. The file comes off the card and is deleted in file-store, reversibly there |

**file-store owns the file; this store owns that it hangs on the card.**
file-store (`127.0.0.1:8317`) keeps the bytes and the record — name, size,
declared and detected type, hash — and `file` on an attachment is that record
passed through unchanged; `null` means file-store no longer has it. This store
keeps which card a file is on, who put it there, and `visibility`, which is a
note's vocabulary and means the same: `internal`, or `requester` as well, and
`internal` when left out.

**A file is reached only through its card.** file-store hands a file to whoever
holds its service token and decides nothing about who may read it, so this store
is the only thing between a person and somebody else's attachment. The routes
sit under `/api/cards/{id}/`, so the gate has held the caller to that card —
`can_view` to list and download, `can_edit` on every board it sits on to attach
and remove — and the download checks that the file hangs on **the card in the
path**: a file id from another card is **404**, however much the caller may see
elsewhere. There is no route that takes a file id alone.

file-store's refusals are the uploader's to read and come through as it wrote
them — **400** for no filename or no content type, **413** over its size limit,
which it serves at `GET /limits`. Its failures are **502**, and leave no row
here. Attaching and removing are `attachment_added` and `attachment_removed`
events on the timeline, carrying the filename, size, type and visibility in
`detail`; neither moves the clock.

**Purging a card destroys its files first** (`DELETE /api/cards/{id}?hard=true`):
a card that is gone can no longer say who may read them. That is every file
file-store holds for the card, **including the ones taken off it earlier**,
which have no row here and which file-store keeps so a removal can be undone. If file-store cannot
destroy them, the answer is **502** and the card is not purged. A reversible
delete of a card leaves its files alone, as it leaves its placements.

Without `FILE_STORE_URL` this store has no attachments and every route above is
**503**: a card's files are then unknown, which is not the same as none. The
token reads every file, so it comes from `~/.config/file-store-tokens.env`
through a host-local drop-in (`kanban-store.service.d/file-store.conf`) — not
the tracked unit, and not the shared principal-gating file, whose variables
every agent session inherits.

⚠️ A browser reaches these routes through a proxy, and a proxy has its own body
limit — nginx's default is 1 MB. An upload refused there never reaches this
store and answers **413** with nginx's page, not file-store's words.

### Time people log by hand

| Method | Path | Notes |
|---|---|---|
| `GET` | `/cards/{id}/time-entries` | `{"card_id":…,"active_seconds":…,"entries":[…]}`, oldest first. `?active=true` leaves out the replaced ones; `active_seconds` is the card's total either way |
| `POST` | `/cards/{id}/time-entries` | `{"seconds":2700,"summary":…,"worked_at":…,"worker_principal_id":…,"board_id":…,"supersedes_event_id":…}` → **201** and the entry |

**A time entry is an event.** It is a `time_logged` event on the card's
timeline, beside the moves and the notes, with `detail`
`{"seconds":…,"worker_principal_id":…,"worked_at":…}`. `worker_principal_id` is
who did the work — a principal-store **human**, checked on write as an assignee
is (400 unknown, disabled, or a group or contact; 502 when principal-store
cannot answer; nothing written). It defaults to the calling principal, and a
caller that is not one must name it. The event's `actor` is who logged it, which
is not always the same person.

**A correction is a new entry that names the one it replaces**
(`supersedes_event_id`). The log stays append-only: the old entry is never
touched, stays on the timeline exactly as it was logged, and is inactive
*because* the new one points at it — `superseded_by_event_id` on the entry and on
its timeline row is computed from that pointer, not stored. Follow the pointers
either way to read an entry's history. Only active entries count, in
`active_seconds` here and in `logged_seconds` on the card's time summary (board
view, column page and timeline). **Withdrawing** an entry is a correction to
`"seconds":0`, which is the one place zero is allowed.

An entry can be replaced **once** — a unique index, so it is a rule of the
database and not of the code that writes. Two corrections of the same entry made
at once cannot both land: one is **201**, the other **409** naming the entry
that won, which is the one to correct instead. A correction takes the board of
the entry it replaces.

**It moves no clock.** Saying how long something took says nothing about whether
the work is runnable, so the event carries the clock state the card was already
in, as an assignment does; logging time on a card that is waiting on its
requester leaves it waiting. And the event happens **when it is logged**: the
clock is the walk of the events in order, and an entry backdated to yesterday
would split an interval already accounted for. When the work was done is
`worked_at`, which may be in the past and not in the future.

`seconds` is at most 31 days, which is there to catch milliseconds sent as
seconds. `POST …/events` refuses `kind: time_logged` and names this route, so
the generic route is not a way around these rules.

### Who a note is for

A note carries `visibility`: `internal`, for the people working the card, or
`requester`, which may also be shown to the person who asked. It is set when the
note is written and never changed. **Left out, it is `internal`** — and so is
every note written before the field existed — because the other default would
show a requester something by omission. A value outside
`GET /api/note-visibilities` is a **400**, on a write and on the `?visibility=`
filter alike: a filter that was dropped would answer the internal notes to a
reader that asked for the requester's.

**This store does not hide internal notes from anyone who can view the card.**
The people working a ticket need those most, and the requester is a
principal-store contact who never calls this store. The field is for a
requester-facing reader — a portal, a reply sent by mail — which asks for
`?visibility=requester` and passes on nothing else.

⚠️ **The timeline carries note text.** A `note_added` event's `summary` is the
note's body, so the event's `detail` is `{"visibility":…}` and a timeline entry
carries the joined note. A requester-facing reader of `/events` or `/timeline`
must drop `note_added` events whose detail is not `requester` — and events
written before 2026-09-18 have no detail, which means `internal`.

### Card assignments

Who is on a card. An assignment is its own fact about the card and not a card
link: a link's `label` is a display name and its uniqueness is per entity ref,
and neither is what "assigned" means. Principals are owned by the
`principal-store` service; kanban-store stores the id it minted
(`principal_000001`) and never the name. There is no role — version one answers
"who is assigned", and owner versus reviewer is a later question.

| Method | Path | Notes |
|---|---|---|
| `GET` | `/cards/{id}/assignments` | `[{"card_id":…,"principal_id":…,"assigned_by":…,"created_at":…}]`, oldest first |
| `PUT` | `/cards/{id}/assignments/{principal_id}` | Idempotent: **201** + the row when this call created it, **200** + the unchanged row when it was already there. `assigned_by` is `?actor=` |
| `DELETE` | `/cards/{id}/assignments/{principal_id}` | **204**; **404** if the principal was not on the card |
| `GET` | `/assignments?principal_id=…` | Reverse lookup: every card this principal is on, across every board, oldest first. **400** without the parameter |

`GET /api/cards/{id}/assignments` returns an `ETag` for the exact assignment snapshot.
Automatic owners can send that value as `If-Match` on the assignment `PUT`.
The snapshot check and insert share a SQLite writer transaction; if any assignment
was added, removed, or replaced, the write returns **412** without adding the owner.
An omitted header retains the existing idempotent assignment behavior. Clients
must not silently retry a 412 with a fresh snapshot: re-evaluate the ownership rule.

Assignments ride along on every card view — `assignments` on each card in
`GET /api/boards/{id}/cards` and `GET /api/columns/{id}/cards` — and the field is
omitted when nobody is on the card.

**This is the one write on which kanban-store checks a reference against the
service that owns it.** On `PUT`, `principal_id` must match `^principal_\d{6,}$`
(**400** otherwise, before anything is called), and then
`GET {PRINCIPAL_STORE_URL}/principals/{principal_id}` is asked, with a 3-second
timeout:

- **404** from principal-store → **400** `principal_id principal_000099 does not exist in principal-store`
- `disabled_at` set → **400** `principal_id … is disabled in principal-store`
- unreachable, timed out, or any other non-200 → **502** `principal-store check failed: …` carrying the transport error verbatim, and **the row is not written**

A link to a session that has gone is a dangling pointer a reader can notice; an
assignment to a principal that does not exist is a silently wrong row forever,
reported by the reverse lookup as work for someone who is not there. Refusing
the write when the check cannot run is the point, not a limitation — the store
never accepts an assignment because it could not ask.

Assigning and unassigning are actions on the card and join its timeline as
`assigned` / `unassigned` events: `summary` is the principal id, `detail` is
`{"principal_id":…}`, and neither carries a board because who is on the card is
true wherever it sits. Only the **201** path of a `PUT` logs one. Neither moves
the clock — see [What each action means for the clock](#what-each-action-means-for-the-clock).

### Entity tags

Tag any `(entity_type, entity_ref)` pair without involving a card — mark a
session `p0`, a machine `lab`.

| Method | Path | Notes |
|---|---|---|
| `GET` `POST` | `/entities/{type}/{ref}/tags` | `{"tag":…}` |
| `DELETE` | `/entities/{type}/{ref}/tags/{tag}` | |
| `GET` | `/tags` | Every tag with its count; `?tag=…&entity_type=…` searches instead |

### Discovery and search

| Method | Path | Notes |
|---|---|---|
| `GET` | `/entity-types` | The registry: `[{"type":…,"service":…,"search":…,"get":…,"id_patterns":[…],"search_results":…,"label_field":…}]` |
| `GET` | `/assignment-strategies` | How a board's `assignment_pool` may choose: `["least_open_cards","round_robin"]` |
| `GET` | `/work-states` | The shared work-state vocabulary, each with its meaning: `[{"work_state":"not_started","meaning":…},…]` — see [Shared work states](#shared-work-states) |
| `GET` | `/search?q=…` | Full-text, delegated to noteboard; `&limit=`, `&board_id=`, `&on_board=true` |

`/api/entity-types` is how a client discovers where to resolve a ref it finds in
a link or a tag: which service owns that type, and what to append a query to. An
empty `service` means kanban knows the type but no upstream can autocomplete it
— `git_repo` is a remote URL. A `repo` link's ref is a filesystem path; the
`repo` row's `get` and `id_patterns` serve the chat's `repo:<name>` mention
instead, which is the only form its pattern matches. A `commit` is
`<repo>@<sha>` or `<owner>/<repo>@<sha>`, looked up in work-graph-store. An empty `search` on a
type that *has* a service means that service has no search route, so advertising
one would promise a lookup that does not exist. `search_results` and
`label_field` let a client offer a type's records as mentions with no per-type
code: `search_results` is the key of the search answer's object that holds the
array of records (`predictions` for prediction-store's
`{"predictions":[…],"total":n}`), and empty means the answer is itself the
array; `label_field` is the field of each record, in the search answer and in
the `get` answer, that names it for a person (`title`, `display_name`, `name`,
`claim`). Each record's id is its `id` field. Every row with `search`, `get`
and `id_patterns` carries a `label_field`, read off the live service. `session`
has no `search`: llm-bridge-server has no route that filters sessions by `q`
and answers records with an `id`. Edit
`internal/config/entity_types.go` to match your own stack; the list shipped here
is the author's.

`/api/search` passes the query to noteboard and, with `board_id` or
`on_board=true`, keeps only results that are actually placed somewhere.

## Shared work states

**Boards are views, not containers.** One card can sit on several boards, and
each board names its columns its own way — Support Desk's "Waiting on reply",
Northwind's "Blocked". A column's `work_state` maps its name onto one
vocabulary every board shares, so a reader that spans boards — a project
rollup, an orchestrator counting what is waiting on someone — counts cards
without knowing any board's column names.

| `work_state` | Means |
|---|---|
| `not_started` | accepted as work, and nobody has begun it |
| `working` | someone is doing it now |
| `waiting` | blocked on a person or on another piece of work |
| `done` | finished |
| `dropped` | will not be done |

`GET /api/work-states` serves this list; it is the only place the words live.
A value outside it is a **400** on `POST /api/boards/{id}/columns` and
`PATCH /api/columns/{id}`, naming the list, and nothing is written. The word is
taken exactly as written — `Working` is refused, not folded to `working`.

**A card's shared state is the column it last moved into, on any board.** Each
placement's `updated_at` is set when the card is placed on a board and on every
move there (a reorder within a column counts); the placement with the latest
one wins, and a tie goes to the lower board id so every read agrees. The
winner's column decides even when it has no `work_state`: the card then says
`null`, though an older placement's column has one, because the latest move is
the last thing anyone said about the work. The rule is `model.SharedWorkState`.

Cards carry it as `work_state` (`null` when that column has none) and
`work_state_source` — `board_id`, `column_id`, `column_name` and `moved_at` —
on `GET /api/cards/{id}`, on every card of `GET /api/boards/{id}/cards` and
`GET /api/columns/{id}/cards`, on a newly created card, and on each row of
`GET /api/entities/{type}/{ref}/cards`. The state is the card's and every
reader gets it, but **a board the caller cannot view is not named**: its
`board_id`, `column_id` and `column_name` are left out and only `moved_at`
remains. A card on no board has `work_state: null` and no source.

**`work_state` does not touch `auto_status`, and neither implies the other.**
`auto_status` writes noteboard's `open`/`done`/`archived` onto the item when a
card lands in the column; `work_state` writes nothing anywhere and is only
read. Coupling them would make mapping a column silently start editing
noteboard items, and a `dropped` column may or may not want its todos
archived. A column that should also close its todos sets both.

## Time accounting

Three numbers, from one log.

A card's events are walked in order, and **the time between one event and the
next belongs to the state that event put the card into**. Summing the `running`
stretches gives the time the work was actually available to be done; summing
everything gives wall-clock elapsed; the difference is time spent waiting on
somebody else.

The worked example, which lives as a test:

| At | Action | Clock |
|---|---|---|
| 09:00 | mail arrives on a P0 card | running |
| 09:30 | replied, waiting on legal | paused |
| 09:30 **+24h** | legal answers | running |
| +1h | answered the client, done | stopped |

**25.5 hours elapsed. 1.5 hours on the budget clock. A 2-hour limit, met.**
Judging that card on elapsed time alone would have called it thirteen times over
its limit.

Nothing is stored but the events. Every figure is recomputed on read, so there
are no totals to drift out of step with the log, and reclassifying a column
changes what happens next rather than rewriting what already did — each event
keeps the clock state that was true when it happened.

### What each action means for the clock

Everything that puts work in front of us runs the clock (`card_created`,
`card_attached`, `email_received`, `agent_dispatched`, `agent_finished`,
`note_added`, `card_unheld`, `waiting_ended`); everything that hands the ball over
pauses it (`card_held`, `waiting_started`, and `email_sent`, a reply of ours
leaving for the requester); only finishing stops it
(`card_completed`, `card_detached`). A move takes its state from the destination
column, because that is where a column's classification is for.

`assigned`, `unassigned` and `assignment_skipped` say who is on the card, not whether the work is
runnable, so they carry the clock forward unchanged: each is recorded with the
state the card is already in, and a paused card stays paused and a finished card
stays finished through either. "Already in" means the card's most recent action
on any board; for a card with no history yet — most cards here predate the log —
it is the classification of the column the card sits in, and only a card with no
history in an unclassified column is recorded `running`, the same answer the
store gives any first action on such a card. Like `card_moved`, the two kinds
have no default of their own — posting one by hand to `/events` without a
`clock_state` is a **400**.

`kind` is deliberately open — record an action this service has never heard of and
it is kept. What an unknown kind **cannot** do is guess its own clock state, so
one without an explicit `clock_state` is a **400** rather than a silently invented
budget figure.

Attaching mail or a session is an action and joins the timeline. `email_msgid` is
the same arrival under its RFC identity and would double-count it, `email_sender`
is a learned affinity rather than an event, and a repo or machine link is a fact
about the card — none of the three is logged.

`occurred_at` on a link backdates that action, for the same reason the field
exists on an event: a classifier reads a mailbox on a cadence, so the mail it
files arrived before anything here heard about it. Without it, attaching
week-old mail reported it as arriving now, and a card built by filing a backlog
carried a timeline that began the moment it was filed.

It does **not** move the link's own `created_at`. When the link was recorded and
when the thing happened are two different facts, and events here already keep
them apart as `recorded_at` and `occurred_at`.

`clock_state` overrides what the arrival means for the clock. The link type
already implies one — mail arriving is work landing in front of you, so it runs
the clock — and that is right for a card someone works and wrong for a bucket.
A hundred build digests filed on one No-action card are not a hundred arrivals
of work, and letting them run the clock reports a card nobody has ever touched
as having consumed weeks of budget.

Sending either field with a link type that records no action is a **400**, not a
no-op. Backdating a `repo` link is a caller misunderstanding what the link is,
and answering 201 would let it believe it had moved something on a timeline it
never touched.

### Priority ladders

A board's ladder maps a noteboard priority onto a name and a time limit:

```sh
curl -X PUT localhost:8305/api/boards/$BOARD/priority-levels -d '{"levels":[
  {"priority_value":5,"label":"P0","budget_seconds":7200},
  {"priority_value":4,"label":"P1","budget_seconds":28800},
  {"priority_value":3,"label":"P2","budget_seconds":86400},
  {"priority_value":2,"label":"P3","budget_seconds":604800},
  {"priority_value":1,"label":"P4","budget_seconds":2592000}]}'
```

**P0 is the top rung, and the top rung is the HIGHEST `priority_value`.** noteboard
sorts priority descending and every list view in the stack depends on that, so the
P-number is a label on a rung, not the number in the database.

⚠️ **`priority_value` 0 is reserved and rejected with a 400.** Zero is where
noteboard leaves every card nobody has ranked — the large majority of them — so a
level defined there would promote the entire unranked backlog to most-urgent. An
unranked card gets no rung, no label and no limit.

Each board sets its own ladder, and **a board with no levels ignores priorities
entirely**: its cards carry no limit, whatever their stored priority.

#### Default spend ceiling per rung

A rung may also carry `default_auto_hold_at_usd`: the dollar spend ceiling a card
**starts with** at that priority. It is a default, not a limit the ladder
enforces — kanban-store writes it onto the card's noteboard `auto_hold_at_usd`,
where it stays editable per card, and the scheduler's `spend-ceiling-guard` and
`autoworker` read only the card.

```sh
{"priority_value":5,"label":"P0","budget_seconds":7200,"default_auto_hold_at_usd":20}
```

It is written when:

- a card is created on the board with a priority and no `auto_hold_at_usd`;
- a card with a priority and no ceiling is attached to the board;
- `PATCH /api/cards/{id}` changes `priority` without also sending
  `auto_hold_at_usd`, and the card has no ceiling **or still carries the default
  of the rung it is leaving**. Any other number counts as set by hand and stays.

A rung with no default changes nothing. Editing the ladder does not touch cards
that already exist, and a priority changed in noteboard directly never passes
through kanban-store, so it gets no default. A card on several boards takes the
**lowest** default any of them gives its priority.

### Business hours

These are the board's **operational** hours: they shape the budget clock's
figures and nothing else. A promise made to requesters has its own versioned
calendar; see [Contractual SLA](#contractual-sla).

A board may declare a working week, and then reports the same elapsed figures a
second way alongside the wall-clock ones — never instead of them:

```sh
curl -X PATCH localhost:8305/api/boards/$BOARD -d '{"business_hours":
  {"tzid":"America/Los_Angeles","days":["MO","TU","WE","TH","FR"],"start":"09:00","end":"17:00"}}'
```

`tzid` is mandatory and never defaulted, for the reason noteboard's recurrence
rules demand one: an offset is not a zone, and hours anchored to one drift an hour
twice a year. A board without hours reports no business figures at all rather than
a guessed nine-to-five. Send `{"business_hours":{}}` to clear them.

**Holidays** are dates on which no business time counts, however the week is
drawn: `"holidays":["2026-11-26","2026-12-25"]` inside `business_hours`. A date
is written `YYYY-MM-DD` and read in the board's own zone, so a holiday starts and
ends at that zone's midnight; anything else, or a date listed twice, is a **400**.
They are stored sorted, at most 500.

⚠️ **Absent and empty differ.** `business_hours` sent *without* `holidays` keeps
the stored ones; `"holidays":[]` clears them. The object is otherwise replaced
whole, and a client that edits only the working week — bridge-ui's settings form
is one — would wipe every holiday on its first save if leaving the field out
meant "none". Clearing the business hours clears the holidays too: they are
dates in its zone.

### Board settings

A board carries the defaults a dispatcher or classifier used to take as flags
on a cron job, so the board is the one place the answer lives and the scheduler
owns only *when* a job runs:

```sh
curl -X PATCH localhost:8305/api/boards/$BOARD -d '{
  "default_principal_id": "principal_000004",
  "default_agent_id":     "17",
  "default_instance_id":  "inst-cc-local",
  "default_bundle_id":    "6",
  "classifier": {"vocabulary":"work","mail_account_ids":["demo-work"],"hold_new_cards":true}}'
```

| Field | Owner asked before the write | Read by |
|---|---|---|
| `default_principal_id` | principal-store (`PRINCIPAL_STORE_URL`) — must exist and not be disabled | kanban-store itself, see below |
| `default_agent_id` | llm-bridge-server (`LLM_BRIDGE_URL`) `GET /agents` — agent-store's **numeric id**, never the slug, which is renameable | the dispatcher that spawns sessions for the board's cards |
| `default_instance_id` | llm-bridge-server `GET /instances/{id}` | the same dispatcher |
| `default_bundle_id` | bundle-store (`BUNDLE_STORE_URL`) `GET /bundles/{id}` — the **numeric id**, not the bundle's name | the dispatcher, which sends it as `bundle_id` on llm-bridge-server's `POST /sessions`; the spawn resolves it through bundle-store and provisions the bundle's tools |
| `classifier.vocabulary` | nobody here — email-classifier owns its vocabularies and refuses a board naming one it lacks (`email-classifier -list-vocabularies`) | email-classifier |
| `classifier.mail_account_ids` | nobody here — mailstack is behind a token this store does not hold; the classifier checks them at run time. Explicit, never "every account" | email-classifier |
| `classifier.hold_new_cards` | — | email-classifier |
| `assignment_pool.principal_id` | principal-store — must be a group and not disabled | kanban-store itself, see below |
| `assignment_pool.strategy` | nobody here — one of `GET /api/assignment-strategies`, else a 400 | kanban-store itself |
| `organization_id` | principal-store — must be a group and not disabled | llm-bridge-server, whose operations classifying the board run under that organization's budget and grants; kanban-store copies it onto every decision. Separate from `classifier.organization_id`, which belongs to mail filing |

An owner that says the id does not exist is a **400** and an owner that could
not be asked is a **502**; nothing is written on either. An empty string clears
an id, `{"classifier":{}}` clears the classifier, `{"assignment_pool":{}}`
clears the pool; a cleared setting is absent
from the board on the wire, not an empty string. Omitting a field leaves it
alone.

**The default principal is applied by kanban-store, not by the caller.** When
a card is created on the board or attached to it and has no assignee, the
board's default goes on it — as an assignment row and an `assigned` event whose
detail says `"source":"board_default"`, with `assigned_by` the creating actor.
A card that already has someone on it is left alone: a default fills a blank
and never overrides a person's choice. The default is re-checked with
principal-store on every application, before the noteboard item is created, so
a person disabled since the setting was made refuses the card with a 400 that
names `default_principal_id` rather than filing new work to someone who has
left.

**An assignment pool hands new work to someone who is working.** With
`"assignment_pool":{"principal_id":"principal_000030","strategy":"least_open_cards"}`,
a card that arrives with no assignee is decided in this order:

1. A tag rule that names a principal wins — it is a per-card override.
2. Otherwise kanban-store asks principal-store which members of the group are
   available now (`GET /principals/{group}/members?available_at=`). Availability
   is each person's own declared week and time off, kept in principal-store;
   this store keeps no hours. One member is chosen by the strategy and the
   `assigned` event's detail says `"source":"pool"`, the strategy, the pool and
   how many `candidates` there were.
   - `least_open_cards` — fewest assignments on this board's cards that sit in
     a column that does not stop the clock (`budget_clock_state` other than
     `stopped`); ties go the round-robin way.
   - `round_robin` — the member whose newest assignment on this board is
     oldest; someone never assigned here first.
   - A tie that remains goes to the lower principal id.
3. Nobody available: the board's `default_principal_id`, with
   `"source":"board_default","pool_empty":true` in the detail.
4. Nobody available and no default: the card arrives unassigned and the log
   gets an `assignment_skipped` event on the board with
   `{"reason":"pool_empty","pool_principal_id":…}`, so the board can show why.

A principal-store that cannot say who is available is a **502** and the card is
not created, the same as for the default principal. Without a pool, nothing
above changes.

### Board classification

A board keeps a classification **taxonomy** — axes, each with values — and a
**policy** saying what happens on each axis. A classifier publishes one
immutable **decision** per card it classified; people add **reviews**; a
card's **labels** on the board are what the reviews set. The shapes a
classifier reads and sends are llm-bridge's (`msg.BoardClassification`,
`msg.BoardClassificationPolicy`, `msg.BoardClassificationDecisionPublication`);
the rest are in `internal/model/classification.go`.

**Ids, not names.** Every axis and value has an id this store hands out
(`classification_axis_000001`, `classification_value_000001`). A PUT sends the
whole taxonomy: an entry with an id keeps it, an entry without one gets a new
one, an id from another board or moved to another axis is a 400, and an id the
current taxonomy has may not be left out — send it with `"archived":true` to
retire it. An archived entry stays so history resolves and can never be chosen
again; a classifier is shown `Selectable()`, which leaves it out. Renaming a
value keeps its id, so every decision on it still means the same thing.

**Revisions.** `taxonomy_revision` counts the board's taxonomies from 1 (0:
never had one) and moves only when the taxonomy does — renaming the board does
not. The same taxonomy sent again writes nothing. Each revision also has
`taxonomy_digest`, llm-bridge's versioned `SemanticDigest` of what a classifier
is shown (the taxonomy's own name is not part of it). Revisions are never
rewritten. A board whose taxonomy was stored by name before revisions existed
was moved once, at start-up, to revision 1 with fresh ids; the table
`classification_taxonomy_migrations` records which name got which id, and a
stored taxonomy that did not parse would have stopped the start.

**Policy.** Per axis id: `off`, `discovery` (proposals recorded and shown,
never reviewed or applied) or `assisted` (a person's review sets the label).
There is no `auto`. An axis the policy does not name is off; a board with no
policy says `"policy": null` and borrows nobody's. The policy is held to the
current taxonomy, an archived axis may only be off, and a taxonomy change that
would break the policy is a 409 until the policy changes first. Changing either
never touches existing decisions or starts any classification.

**Decisions** come only from a classifier with the service token, for an
initiating principal who must hold `can_edit` on the board **when the decision
is published**, not only when the run began. The store refuses one for a
board with no `organization_id`, a card not on the board, a taxonomy revision
or digest it does not have, a policy revision it does not have, an axis that
policy revision has off, a value the taxonomy does not have or has archived,
or a `source_digest` that is not the digest of the `source` sent. The
publication key — operation, card, source digest, taxonomy, policy and prompt
revisions — makes a second publication of the same payload return the first
decision (200) and a different payload under the same key a 409. The source is
kept exactly as sent and returned only by the single decision read; purging a
card removes the source text of every decision about it and keeps the digest.
`model_reported_confidence` is the model's own number for the whole card — not
per axis and not a measured accuracy.

**Reviews and labels.** Only a person's review sets a label: a new decision
never changes one. A review names the axes it looked at (`axis_ids`) — accepting
one says nothing about the others — and sends `expected_labels_revision`, the
card's labels revision it saw; any other is a 409 with the labels as they are
now, and nothing is written. Accept takes the decision's values, correct the
reviewer's, and reject changes nothing. A label another review set can only be
replaced by a review naming that review in `supersedes_review_ids` (409
`supersedes_required` otherwise), so nobody's correction is overwritten by
someone who did not see it. Only an `assisted` axis is reviewed. Reviews are
never changed or removed, and `idempotency_key` — the reviewer's own — makes a
repeated review return the first; the same key with another body is a 409.

Errors on these routes carry `code` beside `error`: a stable word such as
`taxonomy_revision_moved`, `identifier_left_out`, `publication_key_reused`,
`labels_revision_moved` or `supersedes_required`, and `current` where there is
a state to send against. `PATCH /api/boards/{id}` refuses `taxonomy` with a
400 naming the route above.

### Suggestions

A model proposes; a person disposes. A **suggestion** is one thing a model
wrote for one card — a summary, a checklist, a reply draft, or labels — which
does nothing until a person accepts it. It is distinct from a note an agent
publishes as its finished report: that is work the person asked for, not a
proposal awaiting a decision.

**Off by default.** Nothing asks a model until an administrator stores a
model-store role in the server setting `issues.suggestions.model_role`
(`PUT /settings/issues.suggestions.model_role`). While it is empty, `POST
/cards/{id}/suggestions` is a 503 `suggestion_generation_off`, and reading,
accepting and dismissing still work. A suggestion is written only when someone
asks for one: no board setting, rule or arrival starts one.

**The record.** `id` (`suggestion_000001`), `card_id`, `board_id`, `kind`,
`state`, `requested_by`, `organization_id`, `operation_id`,
`source_item_updated_at`, `proposal`, and once decided `decided_by`,
`decided_at`, `decision_note`, `accepted_proposal` and `effect`. For `labels`
also `source_labels_revision` and `source_taxonomy_revision`. A failed one
carries `failure_code` and `failure_message`. The model, its cost and its
trace are **not** copied here: they stay on the operation `operation_id`
names (`GET /operations/{id}` on the server).

**States.** A row is never deleted, and `proposal` never changes once stored.

```
generating → proposed | failed
proposed   → accepted | dismissed | superseded
```

A card has at most one `proposed` suggestion of a kind and at most one
`generating`; two partial unique indexes hold that in the database. When a
newer one of the same kind becomes `proposed`, the older one becomes
`superseded` and names it in `superseded_by`. Asking again after a failure
makes a new suggestion; nothing retries one in place. Asking while one of the
same kind is still being written is a 409 `suggestion_already_generating`
carrying it.

**Who writes it.** The run is an llm-bridge-server operation submitted as the
person who asked, under the board's `organization_id` (a board with none is a
409 `board_has_no_organization`), with the idempotency key
`issues-suggestion:<suggestion id>`. The three text kinds are an
`llm.completion` held to the kind's JSON shape; `labels` is the board's own
`board_classification.run`, so the proposal is a classification decision and
the taxonomy, policy and budget rules of [Board
classification](#board-classification) apply unchanged. The card's title,
tags, body and notes go to the model marked as data, and the operation's
stored input therefore holds that text. A submission the operations service
refuses is a suggestion that `failed`, with the refusal as its reason and
status.

**No callback, no poller.** A `generating` suggestion is settled from its
operation's receipt whenever it is listed, read, decided, or asked for again:
a succeeded operation whose result fits the kind's shape makes it `proposed`,
any other end makes it `failed` (`proposal_invalid` when the model's answer
does not fit). An operation that cannot be read is a 502
`operation_unreadable`, never a quiet stale answer. A suggestion with no
operation recorded two minutes after it was asked for was cut off mid-request
and fails with `operation_not_recorded`.

**Accepting is one transaction.** `POST /suggestions/{id}/accept` locks the
suggestion and the card's content row, checks the content is still the
version the model read, makes the effect, records the events and marks the
suggestion `accepted` — and commits them together or not at all. So a crash
leaves either nothing or everything, and there is no half-made acceptance to
reconcile.

| Kind | `proposal` | Accepting it |
|---|---|---|
| `summary` | `{"text":…}` | writes an internal card note of kind `summary` |
| `checklist` | `{"items":[…]}` | writes an internal card note of kind `checklist`, one `- [ ]` line per item |
| `reply_draft` | `{"body":…}` | writes an internal card note of kind `reply_draft`. **It sends nothing**: no mail leaves from here |
| `labels` | `{"decision_id":…,"selections":{…},"rationale":…}` | a classification review (`accept`) by the accepting person of that decision, on every axis the board's current policy has a person review, with `idempotency_key` the suggestion's id and `expected_labels_revision` the revision the proposal was made against |

- **Stale content is a 412** `card_content_changed`, carrying `suggestion`
  (still `proposed`) and `current`, the card's content as it is now. The same
  when the request's `expected_item_updated_at` is not the card's version.
  Nothing retries against the new content: dismiss it, or ask for a new one.
- **Repeats make no second effect.** The same person accepting again is
  answered 200 with the stored suggestion and its `effect`. Anyone else, and
  any decision on a suggestion that is not `proposed`, is a 409
  `suggestion_not_proposed` carrying the suggestion. Many presses at once
  leave one note and one `suggestion_accepted` event.
- **A text proposal may be edited** by sending `proposal` in the kind's
  shape; what the person accepted is kept in `accepted_proposal`, beside the
  model's own. A `labels` proposal is accepted as decided (400
  `proposal_not_editable`); to set other labels, dismiss it and review the
  decision with `correct`.
- **A labels acceptance the classification rules refuse** is answered as the
  review route answers it (`labels_revision_moved`, `supersedes_required`,
  `no_assisted_axis`), and the suggestion stays `proposed`.
- **`effect`** is the answer of the write the acceptance made, as it was
  given: the note, or the classification review with the labels after it.
- The card's timeline gains `suggestion_accepted` or `suggestion_dismissed`
  (and `note_added` for a note). Neither kind can be written through `POST
  /cards/{id}/events`.

**Only a person decides.** Accept and dismiss are refused with 403
`person_required` for the internal service, for a session's agent acting as
its session's principal, and for a principal that is a group, a contact or a
service. The caller's grants are read for that request, so edit access taken
away after a proposal was shown no longer accepts it. This rule guards these
two routes; it is not a wall around an administrator, whose own session could
still write a note or a review through the routes that do that.

### Support duty and routing

**Duty** is a claim a person makes: "I am taking tickets on this board now".
**Routing** is a board's ordered list of stages that picks who gets a card
nobody is on. A card no stage can place waits in a **routing hold** and is
looked at again when the answer could have changed.

**Off three times over.** Nothing here runs until all three are true, and
each is a separate act:

1. The server setting `issues.support_routing.enabled` is `true` (`PUT
   /settings/issues.support_routing.enabled`). It is `false` by default, and
   while it is, every route but the two reads above is a 503
   `support_routing_off` and every board assigns on arrival as it always did,
   whatever policy it has stored.
2. A person who administers the board activates a revision of its policy.
   Writing a revision does nothing by itself. A board with no active revision
   keeps its tag rule, assignment pool and default assignee, and writes no
   decision.
3. Each stage says, in so many words, whether it requires duty and whether it
   requires declared hours. A revision that leaves either out is a 400.

**Duty is claimed, never inferred.** An open browser tab, an agent that could
run and a person's declared working hours are each a different fact, and none
of them is duty. Only a person signed in as themselves can go on duty or send
a heartbeat: the internal service, a session's agent and a principal that is a
group, a contact or a service are 403 `person_required`.

- **Expiry is worked out when duty is read.** A claim stores when it was made
  and its last heartbeat, and nothing else. It counts until
  `last_heartbeat_at` plus the board's `heartbeat_ttl_seconds` **in force at
  the read**, so a change to that time applies to every open claim at once: a
  longer time makes a lapsed claim count again, and a shorter one lapses it.
  No sweeper runs and no expiry is stored. A lapsed claim's row is ended, as
  `expired`, by the next heartbeat or claim that finds it so.
- **Standing is read every time.** A claim counts only while principal-store
  says its person exists, is a person and is not disabled, and grant-store
  says they may edit the board. A person who lost any of those reads as
  `ineligible` with the reason, is passed over by routing from that moment,
  and has their claim ended (`revoked` or `disabled`) by their next heartbeat.
  Getting the grant back does not put them back on duty; they claim again.
- **One open claim** per person and board, held by a unique index. Claiming
  again while on duty refreshes the heartbeat and answers the same claim.
- **A board with duty off has nobody on duty**, whatever claims are open.

A claim's `state` is one of `on_duty`, `expired`, `ineligible` and `ended`;
its `end_reason` one of `released`, `expired`, `revoked`, `disabled` and
`duty_switched_off`.

**A policy is a list of revisions**, numbered from 1 and never changed. One
board has one policy. A revision's `definition`:

```json
{
  "stages": [
    {"name": "on duty", "candidates": {"source": "duty_claims"},
     "require_duty": true, "require_available": false, "strategy": "round_robin"},
    {"name": "billing team in hours", "candidates": {"source": "group", "principal_id": "principal_000060"},
     "require_duty": false, "require_available": true, "strategy": "weighted",
     "weights": {"principal_000051": 2, "principal_000052": 1}, "require_tags": ["billing"]}
  ],
  "when_no_candidate": "hold"
}
```

- `candidates.source` is `duty_claims` (everyone with an open claim on the
  board), `group` (the active members of one principal-store group) or
  `principal` (one person). Every id is checked with principal-store before
  the revision is stored: a group must be a group and a person a person.
- `require_duty` keeps only people on duty on this board now, and
  `require_available` only people principal-store says are in their declared
  hours now. A person with no declared hours is unknown, and unknown is not
  available.
- `strategy` is `least_open_cards` or `round_robin`, which choose as the
  board's assignment pool does, or `weighted`, which gives the next card to
  whoever this revision has routed the fewest cards to per unit of weight.
  Ties fall to whoever was assigned longest ago, then to the lower id, so the
  same history always gives the same choice. A candidate `weights` does not
  name is dropped as `not_weighted`, never given a default.
- `require_tags` limits a stage to cards carrying every tag named.
- `when_no_candidate` is `hold` or `leave_unassigned`. It is required.

Activation and deactivation are rows too (`last_activation`), each made
against the activation the caller read, so two administrators cannot switch a
policy over one another.

**When a card is routed.** On a board that routes, in place of the arrival
rule: when a card is created on it or moved onto it (`card_arrival`), when a
person releases a card they had parked (`card_unheld`), when someone asks
(`manual_request`), and when an open hold is looked at again
(`hold_reevaluation`). Stages run in order, and the first that keeps anyone
chooses. Routing only ever assigns a card **nobody** is on: a card with any
assignee is `already_assigned` and untouched.

**A decision is one immutable row** (`routing_decision_000001`) holding what
caused it (`trigger_kind`, `trigger_ref`, `card_event_id`), the revision it
ran under, the `outcome`, and an `evaluation` that explains it without being
run again: the card's tags, the duty settings in force, whose authority it
ran under, and for each stage every candidate it looked at with either the
reason it was dropped or the figures it was ranked on (`open_cards`,
`newest_assignment_at`, `weight`, `routed_count`, `rank`). `effect` is the
assignment row or the hold the decision wrote.

| `outcome` | What happened |
|---|---|
| `assigned` | A stage chose `chosen_principal_id`; the assignment row names the decision in `assigned_by` |
| `held` | No stage kept anyone and the revision says `hold`: a hold was opened, or an open one kept |
| `left_unassigned` | No stage kept anyone and the revision says `leave_unassigned` |
| `already_assigned` | Someone was on the card; nothing was done |
| `assignment_changed` | The card's assignments changed between the read and the write; nothing was done |
| `source_unavailable` | An owner a stage needed could not answer; nothing was done. `evaluation.source_unavailable` carries the stage, what was asked and the owner's error as given |
| `refused_authority` | Whoever activated the revision no longer administers the board; nothing was done |
| `card_not_routable` | The card left the board, sits in a column that stops the clock, or is parked (`not_routable_reason`) |
| `hold_already_closed` | The hold this look was for had been closed meanwhile |

A candidate is dropped as `principal_not_found`, `principal_disabled`,
`not_a_person`, `no_board_access`, `not_on_duty`, `duty_expired`,
`duty_not_enabled`, `off_hours`, `time_off`, `no_schedule` or `not_weighted`.

**Nothing is widened.** When principal-store or grant-store cannot answer a
question a stage asks, the decision is `source_unavailable` and **no later
stage is tried in its place**: a card is not handed to the second line because
the first could not be listed. No hold is opened either, because "could not
ask" is not "nobody"; the card stays unassigned until someone routes it again
with `POST /cards/{id}/routing/evaluate`. A stage that requires duty on a
board whose duty is off keeps nobody, never everybody.

**Authority is the activator's, read at each decision.** A revision routes on
the standing of the person who activated it. Every decision asks grant-store
whether that person still administers the board, and when they do not, it is
`refused_authority` and assigns nobody. A candidate's own right to the board
is read at each decision too.

**One cause, one decision.** A decision is unique on the card, the board, the
trigger and the revision, held by a unique index. An arrival is keyed by its
`card_arrived` event, a release by its `card_unheld` event, a request by its
`idempotency_key`, and a look at a hold by the hold and what woke it. Asking
again finds the first decision (`"replayed":true`) and assigns nobody twice.

**Two routers, or a router and a person.** A decision is written in one
transaction that reads the card's assignments again under the store's write
lock. When they are not what the evaluation saw, the decision is stored as
`assignment_changed` or `already_assigned` and writes no assignment. So of
two routers deciding at once one assigns and the other records that it did
not, and a person's assignment made while routing was thinking always stands.

**Holds.** A routing hold (`routing_hold_000001`) is its own record: it is
not the card's hold flag, which is a person parking work, and it does not
change the card's content or stop its clock. A card has at most one open hold
on a board. Open holds are looked at again, oldest first, when someone goes
on duty on the board (a new claim, not a refreshed one), when the board's
duty is switched on or its heartbeat time changes, when a revision is
activated, and when an administrator asks. Each look is a **new decision**
naming the one that opened the hold (`reevaluates_decision_id`); the earlier
decisions are never changed. A look that still finds nobody keeps the hold,
and one under a revision that says `leave_unassigned` closes it.

**A hold never overrides a person.** Any assignment made outside routing
closes the card's open hold in the same transaction, as
`assigned_outside_routing`, and a closed hold is never looked at again. A
hold also closes as `assigned`, `policy_leaves_unassigned`, `card_left_board`,
`card_finished` or `cancelled`.

**On the card's timeline.** A routed assignment is an `assigned` event whose
detail is `{"source":"routing","principal_id":…,"routing_decision_id":…,
"policy_revision_id":…}`; a hold opening and closing are `routing_held` and
`routing_hold_closed`. Neither of the last two can be written through `POST
/cards/{id}/events`. A routed `assigned` event fires the board's message
triggers on `assigned` as an arrival assignment does, so a board with such a
trigger that opts in to routing sends for routed cards too.

**What it does not do.** A card that is unassigned later, or moved back out
of a finished column, is not routed again by itself; `POST
/cards/{id}/routing/evaluate` does it. A `source_unavailable` decision is not
retried. Routing is not automation: it adds no tags, moves no card and sends
nothing.

### Contractual SLA

A board can publish a promise to the people who write in: a first response
and a resolution within so many working hours, by priority, on a calendar
with its own time zone, working intervals and holidays. Each ticket is then
judged against the promise that was in force when it was opened.

**This is not the board's operational timing.** The budget clock, the priority
ladder's `budget_seconds` and the board's `business_hours`
([Time accounting](#time-accounting)) say how long work was ours to do, and
pause whenever anybody else has the ball. The SLA says what the requester was
promised: it runs from when they wrote, on the policy's own calendar, and
pauses only for what the policy's rules name. Both are worked out from the
same event log and never from each other. Every SLA answer carries the
operational figures beside it under `operational`, so a report shows both
without mixing them, and changing a ladder or `business_hours` moves no SLA
deadline.

**Off three times over.** Nothing here is computed unless all of these hold:

1. The server setting `issues.sla.enabled` is `true` (`PUT
   /settings/issues.sla.enabled`). It is `false` by default.
2. A person who administers the board has published a revision of its policy.
3. The ticket was opened on the board at or after that publication.

SLA writes nothing to a card, an event, an assignment or a ticket, and stores
no deadline. Every answer is computed at the read. Turning the switch off
changes no record, and turning it on again answers exactly what it would have.

#### The policy, its revisions and its publications

A board has one policy (`sla_policy_000001`). A **revision**
(`sla_policy_revision_000001`) is one immutable definition:

```json
{
  "calendar": {
    "tzid": "America/Chicago",
    "week": [
      {"day": "MO", "intervals": [{"start": "09:00", "end": "12:00"}, {"start": "13:00", "end": "17:00"}]},
      {"day": "SA", "intervals": [{"start": "22:00", "end": "24:00"}]}
    ],
    "holidays": [{"date": "2026-12-25", "name": "Christmas Day"}]
  },
  "targets": [
    {"priority_value": 1, "first_response_seconds": 3600, "resolution_seconds": 28800},
    {"priority_value": 2, "resolution_seconds": 86400}
  ],
  "first_response_evidence": [
    {"event_kind": "note_added", "note_visibility": "requester"}
  ],
  "rules": {
    "pause_resolution_while_waiting_on_requester": true,
    "pause_resolution_while_card_held": true,
    "arriving_mail_ends_requester_wait": true,
    "arriving_mail_reopens_resolved": true,
    "reopen": "resume"
  }
}
```

- **`calendar`**: `tzid` is an IANA zone and is required; an offset is refused.
  A day lists one or more intervals by the wall clock of that zone, in order
  and not overlapping; `24:00` ends an interval at midnight, and working time
  that runs past midnight is two intervals, one on each day. A day left out
  has no working time. A holiday is a date in the calendar's zone.
- **Daylight saving.** An interval is every real instant whose wall-clock time
  falls in it, so the office opens at 09:00 by the wall clock the morning
  after a change. On the day clocks go forward, an interval over the skipped
  hour is that much shorter; on the day they go back, one over the repeated
  hour is that much longer.
- **`targets`** are working seconds on the calendar, per `priority_value`, the
  card's stored priority number. An absent target is no promise, never a
  default. A priority the policy does not list, and an unranked card, have no
  target.
- **`first_response_evidence`** names the card event kinds that count as
  answering the requester, since the event log's kinds are open and the mail
  workstream adds its own. It is required when any target promises a first
  response. `note_visibility` narrows `note_added` to notes written for that
  reader. An event whose actor is the ticket's requester never counts, and
  `card_created`, `card_attached` and `email_received` are refused as evidence.
- **`rules`**: all five must be stated. None has a default.

A revision is never changed. Publishing and withdrawing each add a
**publication** (`sla_publication_000001`); a withdrawal is one with no
revision. Publications are never changed or deleted, and their order is the
policy's history. Publishing and withdrawing are a person's own act under
their own sign-in (the internal service and a session's agent are 403
`person_required`) on the policy as they read it (`If-Match`).

#### Which revision governs a ticket

A ticket on a board is **opened** at the later of two times the store wrote:
when the card became a ticket and when the card was placed on that board
(`opened_at`). The publication in force then, the newest at or before it,
governs the ticket for good. So:

- A new publication moves no deadline that exists. A ticket opened under
  revision 1 is judged by revision 1 after revision 2 is published.
- Nothing is backfilled. A ticket opened before the board's first publication,
  or while the policy was withdrawn, answers `governed: false` with
  `not_governed_reason: "no_policy_published_when_opened"` and no deadline.
- The answer is derived from immutable rows each time, not stored, so it
  cannot drift.

Removing a card from a board and placing it again, or deleting the ticket and
writing it again, opens it anew: `opened_at` moves, and with it which
publication governs.

#### How a ticket stands

`GET /cards/{id}/sla` and each row of a report answer:

```json
{
  "card_id": "…", "board_id": "…", "requester_principal_id": "principal_000080", "channel": "email",
  "opened_at": "…", "governed": true,
  "policy_revision_id": "sla_policy_revision_000001", "policy_revision": 1, "publication_id": "sla_publication_000001",
  "started_at": "…", "start_evidence": "source_event", "start_event_id": "…",
  "priority_value": 1,
  "first_response": {"kind": "first_response", "state": "met", "cycle": 1, "started_at": "…",
    "target_seconds": 3600, "counted_seconds": 1200, "remaining_seconds": 2400,
    "due_at": "…", "reached_at": "…", "reached_by_event_id": "…"},
  "resolution": {"kind": "resolution", "state": "paused", "cycle": 1, "started_at": "…",
    "target_seconds": 28800, "counted_seconds": 7200, "remaining_seconds": 21600,
    "paused_since": "…", "pause_reasons": ["waiting_on_requester"]},
  "reopen_count": 0, "evidence_gaps": [], "events_recorded_through": "…",
  "operational": {"clock_state": "paused", "elapsed_seconds": 9000, "budget_clock_seconds": 7200, "waiting_seconds": 1800, "logged_seconds": 0}
}
```

- **The start.** When the ticket names the record it came from
  (`source_entity_type`, `source_entity_ref`) and the card's log has the event
  of that record arriving, dated at or before `opened_at`, the clocks start
  when it arrived (`start_evidence: "source_event"`): mail that waited a day to
  be filed has waited a day. Otherwise they start at `opened_at`
  (`"ticket_opened"`).
- **First response** is the first event at or after the start that the
  revision counts as a response. Its clock never pauses.
- **Resolution** runs while the ticket is neither resolved nor paused. Where
  the ticket is comes from the events alone: every card event that puts the
  card in a column now carries **`lifecycle_state`**, the column's ticket
  lifecycle state as it was classified when the event was written, set by the
  store and never by a caller. `resolved` and `closed` stop the clock.
  `waiting_on_requester` pauses it when the rule says so, and so does a
  person's hold on the card (`card_held` to `card_unheld`). A routing hold is
  a different record and never pauses an SLA.
- **Arriving mail** (an `email_received` event that runs the budget clock,
  after the start) ends a requester wait, and reopens a ticket in a `resolved`
  column, each when its rule says so. A `closed` ticket is reopened only by
  being moved. A later move says where the ticket stands from then on, so a
  ticket mail had reopened is resolved again when someone puts it in a
  resolved column again.
- **Reopening.** `reopen: "resume"` carries on the one clock: the time spent
  resolved does not count and the ticket is judged once on all the time
  counted. `"restart"` starts a new cycle with the whole target from the
  reopening, and the earlier cycles keep their results in
  `earlier_resolution_cycles`.
- **States.** `running`, `paused` (no `due_at`: a stopped clock has no
  deadline until it runs again), `overdue` (not reached, deadline passed),
  `met`, `missed` (reached after the deadline), and `no_target` with a
  `no_target_reason` of `card_unranked`, `priority_not_in_policy`,
  `milestone_not_promised` or `card_content_missing`. A deadline that has
  passed stays passed: a pause or a reopening afterwards does not undo it. A
  `no_target` milestone still reports what happened (`reached_at`,
  `counted_seconds`) with no verdict.
- **Order, lateness and repeats.** Events are read by when they happened, then
  when they were recorded, then by id, so an event that reaches the log late
  is read where it belongs and the answer is recomputed with it. The same
  state said twice running is one state, and mail delivered twice ends a wait
  once. An event another event replaced (`supersedes_event_id`) is not read.
  `events_recorded_through` is the newest `recorded_at` read, so an answer that
  differs from an earlier one can be told from one that saw the same evidence.
- **Gaps.** What the log cannot say is reported, not guessed, in
  `evidence_gaps`: `column_not_classified` (a move into a column with no
  lifecycle state; the ticket stays where the last event that did say put it)
  and `lifecycle_never_stated` (no event of the card on the board carries a
  state; the clock runs, because nothing says the ticket is resolved).

Limits, each a consequence of reading only what was recorded:

- **Priority has no history.** The event log does not record priority changes,
  so targets follow the priority the card has when the answer is computed. A
  ticket re-ranked after it was answered is re-judged at its new priority.
- **A column's classification is read when a card moves into it.** Classifying
  a column later does not rewrite the events of cards already sitting in it;
  each takes the new meaning at its next move. Events written before the
  `lifecycle_state` column existed carry none.
- **A card on two boards** has one standing per board, each from that board's
  policy and that board's columns.

#### Reports and exports

`GET /boards/{id}/sla/report` reads the tickets the board opened in a window
and answers `provenance` (the board, `as_of`, the window, the policy, the
revisions that governed at least one ticket, `events_recorded_through`),
`totals` of the whole window (tickets, governed, not governed, each milestone
by state, reopened, with evidence gaps), and one page of rows. A row is ids,
states, times and counts: never a card's title or body, a name or an address.
A window of more than 2000 tickets is refused, and an export takes it.

An **export** is the same answer for up to 20000 tickets, collected apart from
the request. `POST /boards/{id}/sla/exports` records the job and answers 202;
`GET /sla-exports/{id}` says how it went (`queued`, `running`, `completed`,
`failed` with `error_code` and `error_detail`), with what its content was
computed from and its SHA-256; `GET /sla-exports/{id}/content` is the CSV or
JSON. JSON content is the report's own shape with every row.

- **Authority is the requester's, read three times.** The gate checks
  `can_view` when the job is asked for. The job checks it again when it
  collects the rows: a grant taken away in between fails the job
  `refused_authority`, and one that cannot be read fails it
  `authority_unknown`, with nothing collected. And each read of the job or its
  content checks it again, so a finished export is not handed over after its
  requester can no longer view the board.
- **Only the requester reads it.** Another person, whatever they hold on the
  board, gets the 404 of a job that does not exist, and does not see it
  listed. The internal service and an administrator are not narrowed.
- **An owner that cannot answer fails the job** `source_unavailable`, with the
  owner's error as given. `too_many_tickets` and `sla_off` are the other two
  ways a collection ends without content.
- **A job runs in the process that accepted it.** One still unfinished 15
  minutes after it was asked for, which is what a restart mid-export leaves,
  reads as `failed`, `interrupted`; ask again. No job is retried by itself.

### Classification learning

People's reviews of a board's classification decisions are the only ground
truth here. A model's decision is a proposal; it becomes evaluation data only
through a person's review, and only as the label that review set.

**Off until configured, twice over.** `issues.classification_learning.enabled`
turns on datasets, candidates, evaluations, stale cards and the reports.
`issues.classification_learning.promotion_enabled` turns on promotion and
replay. Both are `false` by default, and nothing here runs on a timer: every
evaluation and replay is a request someone makes.

**Datasets.** A dataset names axes of a board. Freezing a revision reads the
board's labels on those axes, each joined to the review that set it (`accept`
or `correct`) and to the decision that review judged, under the taxonomy
revision the caller names, which must be the board's now. Labels on an
archived axis or value, labels whose judged decision's source was purged, and
labels past 1000 are left out and counted by reason in `exclusions`. A
revision keeps ids only, never text. Freezing the same labels under the same
taxonomy revision answers the latest revision and writes nothing.

**Candidates and evaluations.** A candidate is a model or model-store role
the board classifier could be asked to use. An evaluation runs a candidate
over a dataset revision as one `classification.run` operation: the taxonomy
is the revision's, without archived entries, holding only the dataset's
axes; each item shown is a judged decision's source, as the board classifier
shows a card. Nothing polls: reading the evaluation settles it from the
operation's receipt, compares each answer with the label (`agreed`,
`disagreed`, `unanswered`, `source_removed`), and stores the results and
`metrics`. **The metrics are counts over the dataset, not probabilities**, and
nothing here turns a model's reported confidence into one. A failed attempt
stays failed; another is asked for only by naming it in `retry_of`, three
attempts at most per candidate and revision.

**Promotion.** A person who administers the board promotes a candidate on the
strength of one of its succeeded evaluations, against the promotion they read
(`If-Match`), and may withdraw it. Promotion changes which model a replay asks
for and nothing else: it does not change suggestions
(`issues.suggestions.model_role` still names their role), does not classify
anything, and does not touch a label.

**Policy candidates are not a record here.** A board's policy is already
revisioned, every decision names the policy revision it was made under, and
the reports group by it, so a policy change is compared by the reports before
and after it rather than by a second policy store.

**Replay.** A person asks for named cards to be classified again with the
promoted candidate. The replay is idempotent on the requester's key. Each card
gets its own `board_classification.run`, which publishes a decision like any
other and **never changes a label**: a corrected card keeps its correction,
and the new decision is one more to review. A card is skipped, with the reason
on its item, when it is not on the board, has no body, carries a label and the
replay said `skip`, or its newest decision was made from the same text under
the same revisions asking for the same model. A **version** of a card is its
board, id, text digest, taxonomy and policy revisions and the model asked for;
at most one replay item per version is ever live (a unique index), and a
version that failed three times is skipped until something in it changes.
Nothing retries a failure by itself. `GET /boards/{id}/classification/stale-cards`
lists the cards worth replaying. Scheduled replay is not built.

**Reports.** The disagreement report counts, for each decision published in a
window and each axis it answered, what people did with it last (accepted,
corrected, rejected, or not reviewed), with the most common corrections,
grouped by taxonomy, policy and prompt revision and the model that answered.
The drift report splits the same into periods. A window holding more than
20000 decisions is refused, never cut short.

### Support intelligence

Advice, computed at each read from the board's records under the caller's
board access, under a named rule. Nothing here assigns, moves or declares
anything, and no number in it is a probability. The only writes are people's
feedback, each naming the exact version of what they saw, so stale feedback is
refused (412) rather than attached to something else. Off until
`issues.support_intelligence.enabled` is `true`.

**Incident candidates** (`shared-label-burst-v1`). Tickets placed on the board
in a window that share exactly one value set on an axis, each placed within
`gap_minutes` of the one before. Only a label a person set counts, unless the
query asks for `reviewed_labels_and_proposals`, which adds an unreviewed
decision's choice for a card with no label and marks the member
`model_proposal`. **A ticket's subject and text are never read**, so tickets
that share only a generic subject are never grouped by it. A group's key
follows its axis, value set and first member; its version follows every
member and its evidence.

**Next work** (`next-work-v1`). For the person asking: open cards on the board
(content open and not held, in a column that is not resolved, closed, done or
dropped) that nobody holds or that they hold, theirs first, then highest
priority, then earliest placed, then card id. **A card another person holds is
never offered.** It is an order, not a score.

### Message triggers

A board can send a text message through **multichat** (WhatsApp, Telegram,
Signal, Meta) when something happens to a card on it — a P0 is created, a card
lands in Done, a card is resolved. Triggers are board settings, edited on the
board's settings page; no agent is involved, so a send does not wait for a
permission prompt.

```sh
curl -X POST localhost:8305/api/boards/$BOARD/message-triggers -d '{
  "name":              "P0 created → on-call",
  "event_kind":        "card_created",
  "priority_value":    5,
  "recipient_user_id": "@whatsapp_15551234567:chat.kayushkin.com",
  "recipient_display_name": "On-call",
  "message_template":  "{{.PriorityLabel}} on {{.BoardName}}: {{.Title}} ({{.ColumnName}})"}'
```

| Route | |
|---|---|
| `GET`, `POST /api/boards/{id}/message-triggers` | a board's triggers; create one (enabled) |
| `GET`, `PATCH`, `DELETE /api/message-triggers/{id}` | one trigger; PATCH merges what is sent, `{"enabled":false}` is the off switch, `{"clear_priority":true}` drops the priority filter |
| `GET /api/boards/{id}/message-deliveries?limit=100` | what the triggers did, newest first |
| `GET /api/message-trigger-options` | `event_kinds` a trigger may name, `column_filter_event_kinds` (the ones `to_column_id` applies to), `template_fields` a template may use, and `delivery_configured` |

- **`event_kind`** is one of `card_created`, `card_moved`, `card_completed`,
  `assigned`, `card_held` — served by the options route, never hardcoded in a UI.
  A card-wide event (`card_completed`, `assigned`) is matched against the
  triggers of every board the card is on.
- **`to_column_id`** narrows `card_moved` to moves *into* that column, and must be
  a column of this board; on any other kind it is a 400.
- **`priority_value`** is a rung on this board's ladder — the rung's value, not its
  label, which is renameable. The response carries `priority_label` for display.
  A value that is not a rung is a 400 naming the rungs.
- **`recipient_user_id`** is multichat's id for the person, the bridge puppet id from
  multichat's `GET /contacts/unified`. `recipient_display_name` is display only.
- **`message_template`** is a Go `text/template` over `CardID`, `Title`, `BoardName`,
  `ColumnName`, `FromColumnName`, `PriorityLabel`, `EventKind`, `Actor`, `Summary`,
  `AssigneeIDs`, `OccurredAt`. A template that does not parse is a 400; a field it
  names that does not exist fails at delivery and is recorded as such.
- Unknown JSON fields are a 400.

**Delivery.** Recording a card event never waits on a message: the event is
written, the write answers, and the triggers fire in the background. Each
trigger that matches writes one row to `message_deliveries`, unique on
`(trigger_id, event_id)` so an event is delivered at most once per trigger:
`sent` (with multichat's `room_id` and `matrix_event_id`), `failed` (with the
error — multichat refused, auth-store refused, the template named a missing
field, the card could not be read), `pending` (claimed and handed to multichat
with no answer recorded — kanban-store stopped mid-send), or `not_configured`.

**Wiring.** In llm-bridge-server, kanban-store calls multichat's
`POST /messages/send` in the same process, with no token, when the server's
message triggers are on and multichat runs there. With no sender wired,
triggers still match and render, and every delivery is recorded as
`not_configured` with the message it would have sent.

### Tag rules

A board's tag rules override its defaults for cards carrying particular tags —
the card's noteboard tags, matched exactly:

```sh
curl -X PUT localhost:8305/api/boards/$BOARD/tag-rules -d '{"rules":[
  {"tags":["cat:product","urgency:high"], "default_instance_id":"inst-cc-local"},
  {"tags":["cat:product"], "default_bundle_id":"6", "default_agent_id":"12"}]}'
```

- **A rule matches a card that carries every tag it names.** `["cat:product","urgency:high"]`
  does not match a card tagged only `cat:product`.
- **Order decides, per field.** For each of `default_principal_id`, `default_agent_id`,
  `default_instance_id` and `default_bundle_id`, the first matching rule that sets it
  wins; a field it leaves blank falls through to the next matching rule, and past the
  last to the board's own default. Above, a card tagged `cat:product` and `urgency:high`
  runs on `inst-cc-local` (first rule) with bundle `6` and agent `12` (second rule).
- **PUT replaces the whole list, in order.** Send a rule's `id` back to keep it (and its
  `created_at`); omit it to create one. `[]` removes every rule.
- Refused with a **400**: a rule with no tags, a tag with surrounding whitespace, a tag
  named twice, two rules with the same tag set (merge them), a rule setting no default,
  an `id` that is not one of this board's rules, and any unknown JSON key. Every id a
  rule names is checked with its owner exactly as the board's own defaults are — 400
  naming `rules[i]` and its tags when the owner says no, 502 when it cannot answer —
  and nothing is written.

**The resolution lives here and nowhere else.** Ask for it rather than re-implementing it:

```sh
curl "localhost:8305/api/boards/$BOARD/cards/$CARD/effective-defaults"
{"board_id":"…","card_id":"…","tags":["cat:product","urgency:high"],
 "matched_rule_ids":["…","…"],
 "defaults":{
   "default_instance_id":{"value":"inst-cc-local","source":{"kind":"tag_rule","rule_id":"…","rule_tags":["cat:product","urgency:high"],"rule_position":0}},
   "default_bundle_id":{"value":"6","source":{"kind":"tag_rule","rule_id":"…","rule_tags":["cat:product"],"rule_position":1}},
   "default_agent_id":{"value":"12","source":{"kind":"tag_rule","rule_id":"…","rule_tags":["cat:product"],"rule_position":1}}}}
```

A default absent from `defaults` has no value anywhere. `GET
/api/boards/{id}/effective-defaults?tag=…&tag=…` answers the same for a tag list
without reading a card.

**A rule's principal applies on arrival only**, like the board's: when a card is created
on or attached to the board with no assignee, the resolved principal goes on it, and the
`assigned` event's detail says `"source":"tag_rule"` with the `rule_id` and `rule_tags`
(or `"source":"board_default"`). A tag added to a card later assigns nobody.

### Paging a board

Every column carries a `total`, so a client can say *showing 25 of 6,466* rather
than presenting a page as the whole column. `?limit=` on the board view caps each
column; `/api/columns/{id}/cards?limit=&offset=` fetches the rest.

Without a limit the board view still returns everything, so existing callers are
unaffected — but on this host's largest board that is **12 MB and 1.6 seconds per
read**, on a page that polls every fifteen seconds.

**Paging is in stored order unless `?sort=` says otherwise.** What a client
sorts by — priority, due date, title — lives in noteboard, and until 2026-09-20
sorting a whole column meant fetching every item in it, so a client sorted the
page it had. `?sort=` now sends the column's ids to noteboard's
`POST /api/items/query`, which orders the whole column and answers one page of
it — see [Filtering a board](#filtering-a-board). Without `?sort=` a page is
still in stored order and costs nothing extra.

### Filtering a board

`GET /api/boards/{id}/cards` and `GET /api/columns/{id}/cards` take the same
filter. A card must match every parameter sent:

| Parameter | Keeps |
|---|---|
| `assignee=principal_000001` | cards that principal is assigned to |
| `unassigned=true` | cards nobody is assigned to |
| `tickets_only=true` | cards that are tickets |
| `requester=principal_000010` | tickets that contact asked for |
| `channel=email` | tickets that arrived that way, from `GET /api/ticket-channels` |

The filter runs in the query that pages the column, so a page is cut **after**
the filter and each column's `total` counts what the filter keeps — *showing 25
of 310 matching* stays true. A value that cannot mean anything — an id of the
wrong shape, a channel outside the vocabulary, `unassigned=yes`, `assignee`
together with `unassigned=true` — is a **400** naming what would. It is not
dropped: a dropped filter answers every card, which reads as "all of these
match".

A ticket's lifecycle state is not a parameter because it is already a column:
read the columns whose `lifecycle_state` is the one you want.

**By what a card says.** Tags, priority, status and due date live in noteboard,
so those filters — and sorting — are noteboard's to answer:

| Parameter | Keeps or does |
|---|---|
| `tag=billing&tag=urgent` | cards carrying **all** of these tags, matched exactly |
| `priority=3&priority=2` | cards whose priority is **any** of these (a ladder rung's value) |
| `status=open` | cards whose noteboard status is any of these |
| `due_before=2026-09-20T17:00:00-07:00` | cards due before that instant |
| `sort=priority` | the order of each column: one of noteboard's `GET /api/items/query-options` — `given`, `priority`, `due_at`, `updated_at`, `created_at`, `title`. Ties keep the column's stored order |

When any of these is set, a column's card ids — already narrowed by the
parameters above, which run in this store's own SQL — go to noteboard's
`POST /api/items/query`, which filters, sorts and pages them and answers the
page's items in the same call. The page is cut **after both** halves and
`total` counts what matched both. Measured 2026-09-20 on this host's largest
board, 9,506 cards: about 100 ms. When none is set, noteboard is not asked to
filter anything and a read costs what it did before.

This store judges what it can without asking — that a `priority` is a number
and `due_before` an RFC 3339 time — and refuses those itself (**400**). **What a
sort or a status may be is noteboard's vocabulary, and this store keeps no copy
of it**: they go through as written, and noteboard's refusal comes back
unchanged, **400**, in its words. A card whose noteboard item is gone cannot
match such a query, so a filtered or sorted read reports no `orphans`; an
unfiltered one still does.

A page of a column carries each card's `ticket`, as the board view does. It did
not until 2026-09-18, so a ticket list lost its requesters on page two.

## The noteboard contract

kanban-store calls **eight** noteboard endpoints through **nine** client methods — the
table below has nine rows because a plain `DELETE` and `DELETE …?hard=true` are the same
endpoint with a different query. Eight is the number to implement; count
`http.NewRequest` in `internal/noteboard/client.go` to check it. Anything that answers
these can stand in for noteboard — point `KANBAN_NOTEBOARD_URL` at it. Items are treated
as opaque JSON and passed through untouched, so an implementation may carry any
extra fields it likes; the only one kanban-store reads is `id`.

| Called as | Endpoint | Expects | Used for |
|---|---|---|---|
| `CreateItem` | `POST /api/items` | **201**, the created item with an `id` | Creating a card |
| `GetItem` | `GET /api/items/{id}` | **200**, the item; **404** if missing | Assembling a board, verifying an attach |
| `PatchItem` | `PATCH /api/items/{id}` | **200**, the updated item | `PATCH /api/cards/{id}`, and `auto_status` on move |
| `DeleteItem` | `DELETE /api/items/{id}` | **200** | Deleting a card |
| `DeleteItem(hard)` | `DELETE /api/items/{id}?hard=true` | **200** | Purging a card |
| `HoldItem` | `POST /api/items/{id}/hold` | **200**, the item | Parking work |
| `UnholdItem` | `POST /api/items/{id}/unhold` | **200**, the item | Releasing it |
| `Search` | `GET /api/search?q=…&include_held=true&limit=…` | **200**, an array of items | `/api/search` |
| `QueryItems` | `POST /api/items/query` | **200**, `{"total","ids","items","missing_ids"}`; **400** for a filter or sort it refuses | Filtering, sorting and paging a column; the entity reverse lookup's items in one call |

Behaviors it relies on:

- **`POST /api/items` accepts** `type`, `title`, `body`, `tags`, `priority`,
  `list_id`, `due_at`, `parent_id`, `hold`, `hold_reason`, `auto_hold_at_usd`,
  and returns the stored item. Cards are created with `type: "todo"`.
- **`status` takes `open`, `done` or `archived`** — those are the values
  `auto_status` patches, and the only ones a column will accept.
- **A plain `DELETE` is reversible**: it hides the item from reads without
  destroying the row, and does not change its status. kanban-store leaves the
  placements in place on a plain delete precisely because the delete can be
  undone, and drops them only on `?hard=true`. Until a restore, the card still
  holds its slot with a `null` item.
- **`include_held=true` reveals held items in search.** kanban-store always sets
  it: a board must be able to show the work parked on it, or a card could never
  be un-parked.
- **Batch item reads use `POST /api/items/batch {"ids":[…]}`.** The result is
  `{"items":[…]}` in input order, including duplicate ids and null slots for
  missing/deleted records. Full content and held items survive unchanged.
  A failed or malformed batch is an error, never a board full of orphans.
  Deploy noteboard with batch support alongside this client.
  `POST /api/items/query` — which answers the named ids that are live, held
  ones included, in the order sent, and lists the rest in `missing_ids` —
  serves filtered and sorted reads and the entity reverse lookup.

## Development

```sh
make test            # go test ./...
# scripts/e2e-smoke.sh is gone: it booted the standalone binary.
./deploy.sh          # vet, test, smoke, install, restart, verify, roll back on failure
```

The end-to-end smoke starts the compiled binary on a throwaway database with a
stub noteboard, then exercises the board lifecycle over real HTTP. It is what
catches the failures `go build` cannot: a Go 1.22+ `ServeMux` route conflict
compiles green and panics at boot.

## License

MIT — see [LICENSE](LICENSE).

## Tickets

A ticket is a card that came from outside. The card is still the card — title,
body and tags in noteboard, placement and history here — and the ticket adds
the facts a card has no room for:

| Field | Meaning |
|---|---|
| `requester_principal_id` | the principal-store **contact** who asked. Checked on write: an unknown or disabled principal is a 400, a principal-store that cannot answer is a 502 and nothing is written, and a `human` or `group` is a 400 telling the caller to resolve the address with principal-store's `POST /contacts/resolve` first |
| `channel` | how it reached us, from `GET /api/ticket-channels` — email, portal, chat, phone, agent. Anything else is a 400 naming the vocabulary |
| `source_entity_type`, `source_entity_ref` | the record that made the card a ticket — for email, `email` and the mailstack locator `<account_id>:<message id>`, the pair the card's email link carries. Optional, and sent together or not at all; the type must be in `GET /api/entity-types`. **Written once**: a write that omits the pair keeps the stored one, the same pair again is accepted, a different pair is a **409**. The card's links show where its mail sits now and merges move them; this shows where the ticket came from. Empty on tickets written before 2026-09-21 that nobody backfilled |

**There is no status field.** A ticket's lifecycle is the column it sits in: a
column carries `lifecycle_state` from `GET /api/ticket-lifecycle-states` (new,
open, waiting_on_requester, resolved, closed), and moving the card is what
changes the ticket's state. A second writable status would disagree with the
column within a week.

A column nobody classified reports **no** state rather than a guessed one —
starting an SLA clock on a guess is worse than reporting nothing — and a card
that sits on two boards answers **both** states, naming each board and column,
because the mail board and the team board can disagree and this store does not
pick between them.

| Route | |
|---|---|
| `GET /api/cards/{id}/ticket` | the ticket, the requester's display name (for rendering only; the id is the handle) and one state per placement. 404 when the card is not a ticket |
| `PUT /api/cards/{id}/ticket` | upsert; an unknown field is a 400, not a silent drop |
| `DELETE /api/cards/{id}/ticket` | the card stops being a ticket and stays exactly where it is |
| `GET /api/tickets` | every ticket the caller can view, newest first, across boards — the conversion log. Each entry is the ticket view above plus `card_created_at`, the card's `card_created` event, so a ticket that arrived as a new card (the two times match) is told apart from an existing card that became one. Absent for cards older than that event (2026-08-21). `?channel=` narrows, `?limit=` (1–200, default 50) and `?before=` (the previous page's `next_before`) page it |
| `GET /api/ticket-channels`, `GET /api/ticket-lifecycle-states` | the vocabularies |

A board view carries each card's ticket, read in one query with the links and
assignments, so a board of thousands of cards is not thousands of reads.
Reading a ticket needs `can_view` on a board the card sits on and writing one
needs `can_edit` on every board it sits on — the same rule as any other card
write.

## Who may see which board

There is no off switch: a store that cannot authorize a caller does not serve
boards. Three settings are required at startup, none with a default:

| Variable | Meaning |
|---|---|
| `KANBAN_STORE_SERVICE_TOKEN` | at least 32 characters; internal services send it as `X-Kanban-Store-Service-Token` and are unrestricted |
| `GRANT_STORE_URL` | where board grants are read, once per request |
| `GRANT_STORE_SERVICE_TOKEN` | sent to grant-store as `X-Grant-Store-Service-Token`; required when grant-store itself enforces principals, or every principal request is a 502 |

Every request except `/health` and `OPTIONS` must carry either the service
token or `X-Principal-Id`; anything else is **401**. **An administrator** —
principal-store's `is_administrator` on a human — is unrestricted, like the
service token: every board, every card, every list, granted or not. It is read
from principal-store on each request, so a demotion bites at once, and a
principal-store that cannot answer is a 502. The principal id is
trusted as sent, so **users must never reach this store except through a
gateway** that removes any `X-Principal-Id` or service token the client sent and
sets its own from a verified login (llm-bridge-server's demo login does this).
grant-store must be given the same token as `KANBAN_STORE_SERVICE_TOKEN`, or it
cannot check that a board exists before granting on it.

Access is per board, from grant-store's `can_view`, `can_edit` and
`can_administer` (each includes the one before it; groups are expanded by
grant-store):

- **Boards**: listing shows only boards the principal can view. Reading a board,
  its columns, cards, ladder, tag rules and defaults needs `can_view`; creating,
  moving, attaching or detaching cards needs `can_edit`; changing the board, its
  columns, ladder or tag rules, and anything about message triggers, needs
  `can_administer`. A principal who creates a board is granted `can_administer`
  on it; if that grant fails the board is deleted again and the answer is 502.
- **Classification**: reading the settings, decisions and labels needs
  `can_view`; reviewing needs `can_edit`; the taxonomy and policy need
  `can_administer`. Publishing a decision takes the service token and no
  principal, an administrator included; the store then checks that the
  decision's initiating principal holds `can_edit` on the board at that moment.
- **Cards**: visible when on at least one board the principal can view;
  changeable only with `can_edit` on **every** board the card sits on, because
  the content is one noteboard item shared by all of them. Attaching an existing
  item needs it to be a card the principal can already see.
- **What may I do?** `GET /api/boards/{id}/access`, and `access` on
  `GET /api/cards/{id}`, answer with the relations that hold for the caller, so
  a client offers only the commands the store would accept. A card's answer
  follows the rule above: a card that also sits on a board the caller cannot
  view is `can_view` only, and that board is not named — not in `placements`,
  and not in the ticket's `states`.
- **Lists** (`/api/search`, `/api/assignments`, `/api/entities/*/cards`, a card's
  placements) are filtered to what the principal can see.
- A board or card the principal cannot view is **404**, the same as one that does
  not exist. One it can view but not change enough is **403**.
- The event log's actor is the principal, whatever `?actor=` says.
- Entity tags and `/api/tags` span every board and are **403** for principals.
- Any route without a rule in `internal/api/principal_access.go` is **403**, so a
  new route stays closed until someone decides who may use it.
- grant-store unreachable is **502**; nothing is served on a guess.

### Global board pages

`GET /api/boards/{id}/card-page?limit=25&offset=0&sort=updated_at` filters and
sorts the entire authorized board before paging. Placement/assignment filters
use this store; the matching ids go to noteboard once, and only the requested
page's complete content comes back. It supports the existing content filters,
plus literal Unicode-insensitive `q`, inclusive RFC3339 `created_from` and
`created_to`, repeated `lifecycle` or `exclude_lifecycle`, exact `card_id`, and
`priority_label` resolved from this board's ladder (mutually exclusive with
numeric `priority`). An unset lifecycle remains eligible unless an inclusion
filter asks for a specific state. `sort` passes to noteboard unchanged, including
`updated_asc`. Ties retain column/placement order. Missing/deleted items are not
matches; the full `/cards` view continues to report them as orphans.

### Conditional board updates

`GET /api/boards/{id}` and successful `PATCH` responses return an `ETag`:
that board's quoted `updated_at` timestamp. Send that exact value in `If-Match`
on a board `PATCH` to reject a stale save with HTTP 412. This endpoint accepts
one quoted board ETag or `*`; malformed/unsupported conditions return 400.
An omitted header preserves the existing API, but a write racing another board
update is rejected with 409. Every update compares the version read in its
SQL UPDATE, so the comparison and write are atomic; even legacy callers cannot
silently replace fields read before another update. A failed save changes nothing.

# projects (formerly project-store)

`internal/tasktracking/projects`, package `projects`. It was the standalone project-store until it moved into llm-bridge-server; on 2026-11-27 its package, route prefix, Postgres module, settings and import subcommand took the name `projects`. Its record ids did not change.

Projects: what each is for, the goals it wants reached, and what it owns in
other stores by their ids.
`CONTRACT.md` is the route table.

## Where it runs

project-store is a module of llm-bridge-server. Its records live in the
Postgres module `projects` (role `projects_module`), built by the migrations in
`migrations/`, and the server answers its routes under `/projects/` with
the same paths behind the prefix. The server's `database.postgres_url`
(`LLMBRIDGE_POSTGRES_URL`) names the Postgres; with it empty the routes answer
503 `project_store_off`. Ids keep their form: `project_000001`, `goal_000001`,
`suggestion_000001`, `session_filing_000001` and `decision_000001` are `FormatRecordID` over the
row's identity number, and only an id of exactly that form names a record.

Every route is an operator route: the service token, an administrator, or an
administrator's session agent token. No row has an owner, and links name
sessions, people and notes.

`llm-bridge-server import-projects -sqlite <file>` copies a standalone
project-store's SQLite file (a copy made with `sqlite3 .backup`) into an empty
module, keeping every id, number and time, and numbers on from the last number
the standalone store handed out.

## What it calls

- **noteboard, in the same process** (`NoteboardModule` over the noteboard
  module's store): a note link's title, the items a project's note links name,
  and the todo a next step makes.
- **this server's own routes, over HTTP with the service token**: the sessions
  a link names and the session filer reads (`/sessions/…`, `/session-briefs`)
  and the one-shot router (`/oneshot`). The server's own address is taken from
  `listen_address`. The filer's passes belong to bridge-worker in the end,
  another process, so they call the routes rather than the server's code.
- **the stores that stay their own services**, over HTTP at the server's
  settings: repo-store (`repo_store.url`), kanban-store (`kanban_store.url`
  and `kanban_store.service_token`), scheduler (`scheduler.url`), healthcheck
  (`healthcheck.url`), principal-store (`principal_store.url`) and
  work-graph-store (`work_graph_store.url`). A call to a store whose address is
  not set is 502, naming the route it was for.

## Rollups worked out ahead

A rollup reads kanban-store, work-graph-store, repo-store and noteboard, and
takes from 20 ms to 800 ms a project. So `RollupCache` (`rollup_cache.go`)
keeps every live project's rollup in memory and `GET /projects/rollups`
answers them all from there at once; the projects page draws from that one
answer instead of asking for 26 rollups four at a time. The server works them
all out at start and then every `projects.rollup_refresh_interval` (default
5m; 0 for only when asked), four at a time (`RollupCacheConcurrency`).
`?fresh=true` waits for a refresh, sharing one already running. The cache is
not kept across a restart; the start's refresh fills it.

## The session filer

`POST /projects/session-filings/run` runs one pass, as before. With
`projects.session_filer.enabled` on (off by default) the server also runs
a pass every `projects.session_filer.interval` (default 5m), logging each
pass and every session it could not judge. Its role, the odds under which it
marks a filing unsure, wait before filing without a brief, window and sessions
per pass are the `projects.session_filer.*` settings, and the suggestions' role is
`projects.suggestion_model_role`; all are read at start.

The model is shown the projects that take chats, grouped by area, each with its
`chat_scope` or else its goal, and at most twelve of the person's messages: the
first, the last and an even spread between (`messagesForTheFiler`). To judge the
whole history again after the projects change, call the route with `since_days`
365 and `judged_before` the time you start, and repeat the same call until it
judges none; two calls run at once, so a thousand chats take most of an hour.

## A person's responses and the project context

Every `projects.person_responses.interval` (default 1m) while
`projects.person_responses.enabled` is on (off by default: set the owner of
unowned history first, since the first passes read the whole history), the
server runs one recording pass
(`person_response_recorder.go`) and one summary pass
(`person_response_summarizer.go`); `POST /projects/person-responses/run` runs
the pair. A recording pass reads at most 20 spans of 100,000 session-log event
ids, so the first few passes read the whole history and later ones only what is
new. The recorder reads the session log and the sessions through `Bridge`
(`UserMessagesInEventRange`, `PreviousUserMessageEventID`,
`AssistantTextBetween`, `NewestEventIDRecordedBefore`). The summary role, the
owner of a chat that runs as no principal, and the context's switch and size
are stored settings read each time they are used. `project_context.go` builds
the section llm-bridge-server's `InjectPromptContext` adds at each start, and
`session_filer_first_message.go` files a chat from its first message for the
send path (`internal/sessions/project_context.go`). The CONTRACT says which
messages count as a person's and why.

## Tests

`go test ./internal/tasktracking/projects/` with
`POSTGRESTEST_ADMINISTRATOR_URL` set (`scripts/test-postgres.sh start` from the
repo root). `server_test.go` runs every route against fake owners.

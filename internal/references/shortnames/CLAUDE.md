# About short-name-store

## What it owns

`127.0.0.1:8325`, unit `short-name-store.service`. The names a person types to reach a page on dash: `messages/kat`, `messages/nyc`, `messages/20s30s/general`. Each short name is a `namespace` (the page, `messages`) plus a `path` of one to three segments, and points at a record by the id that record's own store gave it (`entity_type` `multichat_room`, `entity_id` the Matrix room id). It owns the names and nothing else: it never reads the record a name points at and never stores the record's display name. Ids are `short_name_000001`. `CONTRACT.md` is the route table. The operator asked for it on 2026-10-20 so they could type a chat's address instead of `?room=%21ajEaMHbxIuMmkiFuEj%3Achat.kayushkin.com`.

## Where this prompt lives

These sections are stored in agent-store as a project prompt collection and rendered, with identical text, to `AGENTS.md` and `CLAUDE.md` at the root of this repo, so that whichever file a harness reads it gets the same thing. Edit them on dash `/files`, or edit either rendered file: the 15-minute scan carries the edit back into the sections and out to the other file. The host prompt keeps one row for this repo with only what an agent elsewhere needs.

# How it works

## Two rules every write keeps

**A path is never reused.** `UNIQUE (namespace, path)` holds over superseded rows too, so once `messages/kat` names a room it names that room for good: a bookmark can go stale but can never open someone else. **A record has one current name per namespace** (a partial unique index on `superseded_at = 0`). `POST /short-names` with a new path makes it current and marks the old one superseded, with `superseded_by` naming the new row; the old path still resolves, and `GET /short-names/resolve` answers both the name asked for and the current one so a page can put the current one in the address bar. Posting a path the same record already holds is a 200 and, if it was superseded, makes it current again. A path another record holds is a 409 that names the holder. Every name carries `created_by` (`operator`, or the command that chose it) and a required `reason`.

## Namespaces and reserved segments

A namespace is created or replaced with `PUT /namespaces/{name} {description, reserved_segments}`. `reserved_segments` are first segments no short name may start with, because the page uses them for sub-pages of its own; reserving one that a name already starts with is a 409 listing those names. `messages` reserves `search`, `contacts`, `discord`, `emoji` and `auto-reactions`, which are the `/messages/…` routes in bridge-ui's `src/context.ts` (`defaultRoutes`). **That route table is the truth**: whoever adds a sub-page under `/messages` adds its segment here in the same change. A name that slipped past would not open the wrong chat — bridge-ui's static routes win — it would just be unreachable.

# Access and operations

## Bind, callers and data

**No auth, so the bind is `127.0.0.1` and that is part of the contract**; `deploy.sh` fails if it listens anywhere else. dash is the front door: it proxies the reads and `POST /short-names` at `/api/short-names/*` and sets `created_by` to `operator` itself. multichat's short-name pass (`POST /api/short-names/assign` in multichat, run by a scheduler job) writes the `messages` names as `multichat-short-namer`; read multichat's prompt for how it picks them. SQLite at `~/.config/short-name-store/short-name-store.db` (`SHORT_NAME_STORE_DATA_DIR`), WAL. Every environment variable is declared in `settings.go` (llm-bridge `servicesettings`) and served at `GET /settings`; a set `SHORT_NAME_STORE_` variable nobody declared stops the start.

# Working in this repo

## Build, test and deploy

Module `github.com/kayushkin/short-name-store`, root package `shortnamestore`, server in `cmd/short-name-store`; `replace` on `../llm-bridge`, so that sibling clone must be present. `go test ./...` needs no build tag. Deploy with `./deploy.sh` from the main clone on `main`: it runs the shared deploy gate, tests, builds, checks the running service's environment against the declared settings before stopping it, installs the unit and binary, smoke-checks `/health`, `/namespaces` and `/settings`, checks the loopback bind and records the deploy in repo-store's ledger. Pushes to `github.com/kayushkin/short-name-store` (private).

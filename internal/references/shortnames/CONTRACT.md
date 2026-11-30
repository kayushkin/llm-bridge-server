# short-name-store — API contract

`127.0.0.1:8325`. The names a person types to reach a page: `messages/kat`,
`messages/nyc`, `messages/20s30s/general`. A short name points at a record by
the id the record's own store gave it (a Matrix room id, a `person_000001`),
never by the record's name. This store owns the names and nothing else: it does
not know what a room or a person is, and it never reads the record a name
points at.

Since 2026-11-30 this is package `internal/references/shortnames` of
llm-bridge-server, mounted at `/short-names/` with the paths below behind the
prefix, its names in the server's Postgres (module `short_names`). Until then
it was its own service with SQLite at `<data dir>/short-name-store.db`.

**No auth, so the bind is `127.0.0.1` and that is part of this contract.**
dash is the front door. All bodies are JSON; all timestamps are epoch seconds
(0 = unset). Errors are `{"error": "…"}`. An unknown JSON key on any write is a
400.

| Status | Means |
|---|---|
| 400 | the body or a parameter is wrong |
| 404 | no such record |
| 409 | the path belongs to another record, or a reserved segment is in use |

## Two rules

**A path is never reused.** Once `messages/kat` names a record, it names that
record for good, even after the record gets a newer name. An old link or a
bookmark can go stale, but it can never open someone else.

**A record has one current name per namespace.** Giving it a new name makes the
new one current and marks the old one superseded; the old one still resolves,
and the answer says which name is current so a page can show that one.

## Records

### Namespace

A page that has short names under it. `{name, description, reserved_segments, created_at, updated_at}`.
`name` is one path segment (below). `reserved_segments` are first segments no
short name may start with, because the page uses them for its own sub-pages
(`messages` reserves `search`, `contacts`, `discord`, `emoji`,
`auto-reactions`). The page's own route table is the truth about which these
are; whoever adds a sub-page updates the namespace.

### ShortName

| Field | Meaning |
|---|---|
| `id` | `short_name_000001` |
| `namespace` | a namespace's `name` |
| `path` | one to three segments joined by `/`. A segment is lowercase ASCII letters and digits in words joined by single hyphens (`kat`, `kat-moreno`, `20s30s`), 1–40 characters |
| `entity_type` | what kind of record it points at, lowercase with underscores: `multichat_room` |
| `entity_id` | the owning store's id for that record, verbatim |
| `created_by` | who chose the name: `operator`, or the command that chose it (`multichat-short-namer`) |
| `reason` | why, in the chooser's words. Required |
| `created_at` | |
| `superseded_at`, `superseded_by` | 0 and `""` while current; when a newer name replaces it, the time and the newer name's id |

## Routes

| Method | Path | Parameters / body | Answers |
|---|---|---|---|
| GET | `/health` | | `{"status":"ok","counts":{namespaces, short_names, current_short_names}}` |
| GET | `/settings` | | llm-bridge `servicesettings` description; nothing is editable |
| GET | `/namespaces` | | `[Namespace]` by name |
| GET | `/namespaces/{name}` | | Namespace |
| PUT | `/namespaces/{name}` | `{description, reserved_segments}` | Namespace; 201 when new. Reserving a segment a short name already starts with is a 409 naming the names |
| GET | `/short-names` | `namespace`, `entity_type`, `entity_id` (needs `entity_type`), `include_superseded=true`, `limit` (default 100, max 1000), `offset` | `[ShortName]` by namespace, then path. Current names only unless asked |
| GET | `/short-names/resolve` | `namespace`, `path` (both required) | `{short_name, current}`: the name asked for and the record's current name, the same row when it is current. 404 when no record has that path |
| GET | `/short-names/{id}` | | ShortName |
| POST | `/short-names` | `{namespace, path, entity_type, entity_id, created_by, reason}` | ShortName, current. **201** when the path is new. **200** when this record already holds the path: it becomes current again if it was superseded. **409** when another record holds it, current or superseded |

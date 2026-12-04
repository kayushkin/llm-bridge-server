# references (formerly reference-store)

`internal/references`, package `references`. It was the standalone reference-store until it moved into llm-bridge-server; on 2026-11-27 its package, route prefix, Postgres module, settings and import subcommand took the name `references`. Its record ids did not change.

> **In llm-bridge-server.** This package is reference-store moved into the bridge, served under `/references/`: the catalog is open, and lookups run as the verified caller from the request context. It reads the stores the bridge runs in process by Go calls, one reader per type (`internal/server/reference_readers.go`), and asks the rest over HTTP at `references.service_urls`. The type list stays in code (`types.go`); there is no table of types. Where this README says `:8343`, `X-Principal-Id` or a service token, it describes the standalone service.

What an id written in prose names, who may see it, and where its page is.

Chats and pages draw ids such as `prediction_000012`, `repo:dash` or `dash@8487d32` as chips. reference-store holds the one list of those reference types — how each id looks, which service owns it, which field names a record, a few fields worth showing, its page — and looks ids up in the stores that own them, for a caller, under that caller's access.

```bash
curl -s localhost:8343/types | jq '.types[0]'
curl -s -X POST localhost:8343/resolve -H 'X-Reference-Store-Service-Token: …' \
  -d '{"ids":["prediction_000012","repo:dash"]}'
```

`POST /resolve` answers `{"results": {"<id>": [match, …]}, "errors": […]}`, with every id asked about present in `results`: an empty list means nothing holds the id. A match carries the owning store's record unchanged in `data`, and the `label` and `page_url` read from it; a record the caller may not see is `{"type", "service", "refused": true}` and nothing more.

- **A record over 1 MiB** (`maxCarriedRecordSize`) **is answered without `data`.** The match still carries its `label` and `page_url`, and `data_too_large_bytes` gives the record's size, so a chip can name it and link to the page that shows the rest. Who may see it is decided as for any other record. Until 2026-12-04 such a record was a lookup error, and a chip for a long note never drew.
- **A record over 16 MiB** (`maxReadableRecordSize`) **is not read at all** and is listed in `errors`: its name could only be read from all of it.
- **`errors` lists each store that could not say whether it holds an id** (`{"id", "type", "error"}`): a store that is down, one that answered something that is not JSON, a record over the 16 MiB limit. An error is never cached and never means the id names nothing.

It has no database. It trusts `X-Principal-Id`, so it listens on loopback and is reached through llm-bridge-server's gateway. `AGENTS.md` says how it works.

`go.mod` points at [llm-bridge](https://github.com/kayushkin/llm-bridge) in a folder beside this one, so clone both side by side before you build:

```bash
git clone https://github.com/kayushkin/llm-bridge
git clone https://github.com/kayushkin/reference-store
cd reference-store && go test ./...
```

Deployments may configure only their own services in `REFERENCE_STORE_SERVICE_URLS`. The catalog stays complete; resolving or searching an unconfigured service returns an error, never a missing-record answer. Missing page-site addresses leave page links empty. Configured addresses must be absolute HTTP or HTTPS URLs.

MIT licensed.

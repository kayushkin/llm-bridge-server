# short-name-store

The names a person types to reach a page on dash (`messages/kat`), each pointing at a record by its owning store's id. See `CONTRACT.md` for the routes. Since 2026-11-30 it runs inside llm-bridge-server: the routes are at `/short-names/` (operator routes), the names are in its Postgres (module `short_names`, `migrations/`), and `llm-bridge-server import-short-names -sqlite <file>` copies a standalone file in, keeping every id.

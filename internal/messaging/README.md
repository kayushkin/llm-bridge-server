# multichat

One inbox for WhatsApp, Telegram, Signal, Messenger, Instagram, Discord, Slack and Google Messages. The mautrix bridges carry each network into a Matrix homeserver (Synapse); multichat reads and sends through Matrix and serves the result as an HTTP API, an MCP server and a few command-line tools.

## In llm-bridge-server

Since 2026-11-30 multichat runs inside llm-bridge-server, from this folder: its routes are at `/messaging/` (the paths `docs/api.md` lists under `/api`), its records are in the server's Postgres (module `messaging`, built by `db/migrations`), and it calls the server's people records, message-store, short names and model router in Go. `service` starts it, `messagingroutes` mounts it, and the server's `internal/config/messaging_settings.go` declares its settings (`messaging.*`). Synapse and the mautrix bridges still run outside; the homeserver's name comes from Synapse's whoami. `googlemessagesweb` is gmessages-web-bridge, at `/google-messages-web/`. `standinsynapse` and `cmd/messaging-stand-in-synapse` are a stand-in homeserver with made-up rooms, for checks and measurements.

## License

MIT; see `LICENSE`.

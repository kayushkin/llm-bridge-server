# mail (formerly mailstack)

`internal/mail`, package `mail`. It was the standalone mailstack until it moved into llm-bridge-server; on 2026-11-27 its package, route prefix, Postgres module, settings and import subcommand took the name `mail`. Its record ids did not change.

Read and write email across Gmail, Outlook (Microsoft Graph) and IMAP accounts, plus local accounts this module owns outright. It runs inside llm-bridge-server, mounted at `/mail/` with its own paths behind the prefix, and keeps its records in the Postgres module `mail` (role `mail_module`, migrations in `mailmodule/migrations`).

Until the move it was a service of its own on `:8195` with two SQLite files, `accounts.db` and `local-mail.db`. `llm-bridge-server import-mail -accounts-sqlite <file> [-local-mail-sqlite <file>]` copies both into the module, keeping every row and number.

## Who may call it

The server it runs in names the caller in the request context (`ContextWithCaller`); no header names it. The internal service — the server's service token, naming nobody — is unrestricted. A principal is checked on every call against principal-store, grant-store and kanban-store in the same process (`PeopleDirectory`):

- an administrator passes everything;
- `can_read_mail` on resource type `mail_account` opens an account's folders, threads, lists and messages; `can_import_mail` also opens imports and mailbox changes, and includes `can_read_mail`;
- with no grant, a person reads only messages linked as `email` (`<account>:<id>`) to a ticket on a board they may view. An ordinary card does not grant mail access;
- a **service principal** (a worker program's own login, such as the email classifier's) reaches only the accounts its grants name, as far as each grant goes: `can_read_mail` the account's folders, lists, threads and messages, `can_import_mail` its imports and mailbox changes too, and the three reads whose answer is narrowed to its accounts (`GET /api/accounts`, `POST /api/messages/resolve`, `POST /api/search/similar`). Its administrator flag counts for nothing here, a ticket shows it nothing, and the routes that decide for a person (ticket intake, reply drafts, outbound mail) or are for the internal service refuse it (403 `route_not_open_to_principal`);
- `POST /api/search/similar` answers a person or a service from the accounts they hold a grant on; the internal service and administrators search every account;
- everything else is for the internal service and administrators (403 `route_not_open_to_principal`).

An unreadable message is 404, exactly like a missing one. A store that cannot answer is 502, never "holds nothing". `POST /api/ingress/deliveries` and `POST /api/ingress/reconciliations` take no caller: a sender presents `X-Mailstack-Ingress-Token`, a credential minted by `POST /api/ingress/credentials` and bound to local accounts.

`can_send_mail` on a `mail_account` lets a person authorize a reply to leave from that account (*Ticket mail*, below). It takes no `*` and includes no right to read. A session's agent reads and drafts as its session's principal and is refused every decision (403 `person_required`).

## Reaching mail providers

Gmail, Outlook and IMAP accounts reach their providers only when the server is built with provider connections on (`mail.provider_connections.enabled` in the bridge, off by default). Off, every read or change on such an account answers 503 `mail_provider_connections_off` and no token is asked of auth-store; local accounts answer either way. Nothing here fetches mail on a timer. The only route that can send is a person's authorization of a reply draft, and it sends nothing until `mail.outbound.enabled` is on and the server is built with an outbound transport; none exists yet.

## What it keeps

- **The message index** (`messages`): what has been seen of each message, filled as reads happen, for Message-ID lookups and threads.
- **Recorded bodies** (`message_bodies`): the bodies of messages fetched in full, only to back `GET /api/search` and `POST /api/search/similar`. Both rank with BM25, computed in SQL as FTS5's `bm25()` was, with field weights subject 8, sender address 6, sender name 2, body 1; the score is negative and lower is better. Text Postgres cannot hold (bytes that are not UTF-8, a NUL) is kept with U+FFFD in their place.
- **Local accounts**: messages, bodies (text and HTML apart, absent distinct from empty), earlier revisions, import sources, ingress credentials and receipts, purge tombstones and the outbox (`GET /api/events`).
- **Attachments** of local messages: the bytes are in the file-store module, reached in the same process; `local_message_attachments` keeps which file hangs on which revision and never hands a file-store id out.
- **IMAP logins** (`imap_creds`), with their passwords, as the standalone store kept them.
- **Ticket mail**: the intake ledger (`ticket_intake_messages`, with the reader's position), reply drafts and their immutable revisions, and outbound messages with their delivery attempts and reconciliations. None copies a message body the mailbox holds or anything issues owns.

## Ticket mail

Package `ticketmail` and the `ticket_*`, `reply_draft_*` and `outbound_*` handlers tie local mail to the cards of issues. `docs/TICKET-MAIL-CONTRACTS.md` is the contract: who owns what, every state, who may call, and what is not built. In short:

- **Intake** (`mail.ticket_intake.enabled`, off by default). `POST /api/ticket-intake/process` reads the mailbox's event outbox from a saved position, keeps one ledger row per message, and links a message to a card when one of its exact ids leads to exactly one card: an existing link, a reply this module sent, In-Reply-To, References, or the provider's thread id within the account. Anything else waits for a person (`…/messages/{id}/link`, `/dismiss`, `/reopen`). Nothing is matched by subject or sender, and intake never opens a ticket.
- **Reply drafts** (`mail.reply_drafts.enabled`, off by default). `POST /api/reply-drafts` and `…/{id}/revisions` keep each revision with the SHA-256 of its exact payload. A person's `take-over` ends an agent's control for good. `hand-off` gives the draft to the person's own mail client and says what this server then cannot know.
- **Sending** (`mail.outbound.enabled`, off by default, and a transport, which does not exist yet). `…/{id}/authorize` names a revision and its hash; one outbound message is written with a Message-ID minted here, and sent once in that request. A send nobody can vouch for is `uncertain` and is never repeated until a provider lookup, the reply's own copy arriving in the Sent folder, or a person settles it. No timer or pass ever sends.
- **A source's check.** `POST /api/ingress/reconciliations` tells a source, by its own message ids and revision markers, what the mailbox holds.

The request and answer types are in `ticketmail/wire.go`; `./generate-ts.sh` renders them to `ts/`.

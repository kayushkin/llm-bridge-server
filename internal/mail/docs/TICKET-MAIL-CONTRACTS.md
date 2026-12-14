# Ticket mail: intake, reply drafts and delivery

Status, 2026-12-04: **built in this module and off by default.** Three stored
settings turn the parts on, and no outbound transport exists, so a server
with every setting on still sends nothing. This is the mail side of the
ticketing plan whose issues side is
`internal/tasktracking/issues/docs/TICKETING-BACKEND-CONTRACTS.md`.

The wire types are the Go structs in `internal/mail/ticketmail` (`wire.go`
names every request and answer). `internal/mail/ts/ticket-mail.ts` is a
render of them; regenerate it with `internal/mail/generate-ts.sh`.

## Who owns what

| Record | Owner | How ticket mail refers to it |
|---|---|---|
| A message, its body, attachments, revisions, purge tombstones | this module (`local_messages` and its tables) | `account_id` and the message id; as a locator, `<account>:<id>` |
| A ticket, its content, links and events | issues | `card_id` must name a ticket placed on a board. Ordinary cards cannot confer mail access, match threads, receive intake links or carry reply drafts. An `email` link names the message locator. |
| A person, an administrator | principal-store | `principal_…` id |
| Who may read, import or send | grant-store | relations on `mail_account` |
| Who may view or change a card | issues, from its board grants | asked per call, never cached |

Ticket mail keeps five records of its own, in the `mail` Postgres module
(migration `0003_create_ticket_intake_and_reply_outbox.sql`): the **intake
ledger**, **reply drafts** with their immutable **revisions**, **outbound
messages** with their **delivery attempts** and **reconciliations**. None
holds a message body that the mailbox holds, a card's content, a person's
name or a grant. A draft holds the text a person or an agent wrote for a
reply, which exists nowhere else until it is sent.

Every join is by an id its owner issued. Nothing is matched by subject,
sender, display name or time.

## The three switches

Each is a stored behavior setting, default `false`, changed with
`PUT /settings/{key}` and read at every use, so a change needs no restart.

| Setting | Off | On |
|---|---|---|
| `mail.ticket_intake.enabled` | the intake pass and a person's link, dismiss and reopen answer 503 `mail_ticket_intake_off` | a pass called by the service links replies to cards |
| `mail.reply_drafts.enabled` | every draft write answers 503 `mail_reply_drafts_off` | people and agents write drafts; people hand them off |
| `mail.outbound.enabled` | authorize, retry and provider lookup answer 503 `mail_outbound_off` | a person holding `can_send_mail` may authorize a draft, if the server has a transport |

Reads answer with any switch off. A server built with no ticket mail store
answers 503 `ticket_mail_unavailable` on all of it.

**No transport is registered.** `mail.OutboundTransport` is an interface with
no implementation outside the tests, so with all three settings on an
authorization answers 503 `mail_outbound_no_transport` and writes nothing.
Sending needs a transport built, reviewed and wired in `cmd/llm-bridge-server`
first; see *What is not built*.

**No timer calls anything.** The intake pass and the outbox pass run only when
a caller asks. Nothing in this server schedules them.

## Who may call

The caller is the one the bridge verified; no header names it. Three kinds
matter here:

- **The internal service** (the bridge's service token naming nobody), and a
  human administrator: run the passes, read everything.
- **A person** (a human principal): narrowed as below.
- **A session's agent** (a session agent token): reads and drafts as its
  session's principal, and is refused every decision with 403
  `person_required`, naming the session.

A service principal is not a person and mail refuses it ("only a person reads
mail"), so a scheduled caller of the passes must hold the service token or be
an administrator.

| A person may… | when they hold |
|---|---|
| list intake rows of an account, read a row | `can_read_mail` on the account |
| link a waiting message to a card, dismiss or reopen it | `can_read_mail` on the account, and for a link, edit rights on the card |
| read a card's drafts and outbound messages | view rights on the card |
| write, revise, take over, discard or hand off a draft | edit rights on the card |
| authorize a draft, retry a failed send | edit rights on the card and `can_send_mail` on the account |
| state what happened to an uncertain message | edit rights on the card and `can_send_mail` on the account |
| look an uncertain message up at the provider, cancel one that has not left | edit rights on the card |

`can_send_mail` is a grant-store relation on `mail_account`. It takes no `*`,
holding none allows nothing, and it includes no right to read: a person who
may send from an account and holds no `can_read_mail` still reads only the
messages their tickets link.

Every card in the table above is a ticket placed on a board. A card the caller
may not view answers 404 `ticket_card_not_found`, as a missing card does, and
so does an ordinary card, whatever the caller may do with it on its board. A row or draft the caller may not read answers 404. Issues
not answering is 502 `ticket_owner_unavailable`; a refusal by issues is
relayed with issues' own status and message as `ticket_owner_refused`.

## Intake

### Where messages come from: push now, poll as a boundary

A source **pushes** messages with `POST /mail/api/ingress/deliveries`, which
existed before this work: it presents an ingress credential
(`X-Mailstack-Ingress-Token`) bound to named local accounts, each delivery
carries the provider's message id and the source's revision marker, a repeat
is recorded once, and each stored message is announced in the mailbox's event
outbox (`GET /mail/api/events`).

A source that **polls** a provider is the same thing from this module's side:
a program outside this server that reads the provider on its own schedule
and pushes what it finds. That keeps provider credentials, queues, endpoints
and schedules out of this repo. A Databricks job, a Microsoft Graph delta
reader and an IMAP reader are each one optional source holding one ingress
credential; none is required and none is named in the code.

A source checks its own work with `POST /mail/api/ingress/reconciliations`
(same credential, no login): it sends up to 1000
`{provider_message_id, source_revision}` pairs for one account and learns,
for each, `current`, `replaced` (a newer revision is stored),
`revision_unknown` (stored, but that revision never was), `missing` or
`purged`. It reads nothing but ids and revision markers. A source re-pushes
what is `missing` and stops pushing what is `purged`.

### The ledger and the pass

`POST /mail/api/ticket-intake/process` (service or administrator) does one
bounded pass:

1. **Take in events.** Read the mailbox's outbox after the intake reader's
   saved position and write one ledger row per message, `pending`, in the
   same transaction that saves the new position. A crash loses nothing and
   repeats nothing. The first pass must say where to start
   (`start_after_seq`, or `start_at_newest`); without one it answers 409
   `ticket_intake_position_not_set`, and naming one later is 409
   `ticket_intake_position_already_set`. Nothing assumes a start.
2. **Settle** rows a dead request left in `linking`, by asking issues for the
   same link again; issues answers the existing link.
3. **Decide** pending rows, oldest first.

A decision reads the message's own ids from the mailbox and asks, tier by
tier, which cards those ids lead to. The first tier that names any card
decides:

| Tier | The id | Leads to |
|---|---|---|
| `existing_link` | the message's locator | a card that already links it |
| `outbound_message` | its Message-ID, In-Reply-To or References | an outbound message this module sent, by the Message-ID minted for it |
| `in_reply_to` | its In-Reply-To | a stored message of the account that a card links |
| `references` | each id in References | the same |
| `provider_thread` | the provider's thread id, within the same account | the same |

One card: link the message to it. Several: the row waits as
`ambiguous_thread`, naming the cards. None: it waits as `no_thread_match`.
A message that cannot be parsed waits as `message_unreadable`, and issues not
answering as `owner_unavailable`, which the next pass tries again. A purged
message's row becomes `purged`. **Intake never opens a ticket**: a message
that starts a thread waits for a person, because issues has no idempotent
"open a ticket for this source record" command yet.

The link is an effect in another module, so the ledger records the intent
first (`linking`, with the card and why), then calls issues, then records the
answer (`linked`, with issues' link id). Issues' link is idempotent per card
and locator, and records one `email_received` event (clock running) for a
received message or one `email_sent` event (clock paused) for a sent copy,
with the mail's own time.

A row is decided once. `retry_unmatched` looks again at rows waiting as
unmatched, which is how a reply filed before its thread's first message was
linked gets picked up.

### What a person decides

`GET /mail/api/ticket-intake/messages?account=&state=&pending_reason=&card_id=&after=&limit=`
lists rows. `GET …/messages/{id}` adds the message's ids and the candidate
cards the caller may view. `POST …/{id}/link {"card_id","reason"}` files a
waiting message under a card; `POST …/{id}/dismiss {"reason"}` marks it
`not_a_ticket`; `POST …/{id}/reopen` puts a dismissed row back. Each records
who decided and why, and answers 409 `intake_state_changed` with the row as
it is when it moved meanwhile.

`GET /mail/api/ticket-intake/drift` (service or administrator) compares a
page of linked rows with issues and lists those whose card no longer links
the message. It changes nothing; a person decides what a removed link means.

## Reply drafts

A draft answers one stored message that its card links
(409 `message_not_linked_to_card` otherwise) from one local account. Its
content is `to`, `cc`, `bcc`, `subject`, `body_text` and optional
`body_html`; at most 100 recipients, a 998-byte subject and a 2 MiB body.
Attachments on a reply are not supported.

- `POST /mail/api/reply-drafts` creates revision 1. `provenance_kind` and
  `provenance_ref` say what wrote it (a suggestion's id, a playbook step);
  they are stored and never interpreted.
- `POST …/{id}/revisions {"expected_revision","content"}` adds a revision. A
  stale `expected_revision` is 412 `stale_revision` with the draft as it is.
  Revisions are immutable rows, each with the SHA-256 of its exact payload.
- **Human takeover.** A draft an agent wrote is `controlled_by: agent`, and
  agents may keep revising it. `POST …/{id}/take-over` by a person makes it
  `controlled_by: person`, for good: every later agent revision is 409
  `reply_draft_taken_over`. A person's own revision takes it over too.
- `POST …/{id}/discard {"reason"}` closes it.

### Handing a draft to a mail client (the native Outlook route)

`POST …/{id}/hand-off {"method":"native_mail_client","expected_revision","reason"}`
closes the draft as `handed_off` and answers the content with the Message-ID
to answer and the References to carry, for a client that opens it as a draft
in the person's own mail program. This keeps the existing workflow, and the
answer states its limits in `handoff.limits`:

> This server sends nothing for a handed-off draft and cannot say whether it
> was sent, when, or with what changes: the mail client assigns its own
> Message-ID, so the sent message is never matched to this draft. If the
> account's Sent folder is delivered here, intake links the sent copy to the
> card by its In-Reply-To or its provider thread id, as it would any message
> of the thread.

A handed-off draft never enters the outbox.

## Authorizing and delivering a reply

`POST /mail/api/reply-drafts/{id}/authorize {"revision","payload_sha256"}`
is a person saying "send exactly this". The hash is the SHA-256 of the
canonical JSON of `{account_id, in_reply_to_message_id, content}`, which
each revision carries as `payload_sha256`. A hash that is not the named
revision's is 409 `payload_mismatch`; a revision that is no longer the
newest is 412 `stale_revision`.

One transaction then marks the draft `authorized` and writes one **outbound
message** holding the revision, the hash, who authorized it, and a
Message-ID this module mints (`reply.<32 hex digits>@<domain of the
account's address>`). One revision can be queued once
(`UNIQUE(draft_seq, draft_revision)`). The same person sending the same
authorization again gets the stored outbound message back with
`"replayed": true`, and nothing is handed over twice. Six authorizations at
once send one message.

The send happens inline, in the authorizing person's request:

1. Write a **delivery attempt** with a lease, and move the message to
   `sending`. Verify the stored revision still hashes to what was authorized.
2. Call the transport, outside the request's cancellation, with a time limit
   shorter than the lease.
3. Record what came back:
   - taken by the provider → `sent`, with the provider's ids;
   - refused before it was taken → `failed`; a person may `retry` or
     `cancel`;
   - anything else, or a lease that ran out with no answer written →
     **`uncertain`**.

**An uncertain message is never handed over again** until it is settled, by
any route: `retry` answers 409 `outbound_uncertain`. It is settled by

- `POST /mail/api/outbound/{id}/lookup`: ask the provider for the minted
  Message-ID. `found` → `sent`; `absent` → `not_sent`; `unknown` stays
  uncertain. Each lookup is a reconciliation row;
- the reply's own copy arriving in the account's `SENT` folder through
  intake, recognized by the minted Message-ID → `sent`;
- `POST /mail/api/outbound/{id}/reconcile
  {"result":"confirmed_sent"|"confirmed_not_sent","detail"}`: a person says
  what happened, and is recorded as having said it.

`not_sent` and `failed` may be retried by a person holding the grant, which
makes a new attempt of the same message with the same Message-ID, or
cancelled, which reopens the draft. `sent` is final.

`POST /mail/api/outbound/process` (service or administrator) is the only
unattended pass. It marks attempts whose lease ran out `uncertain`, looks
uncertain messages up when sending is on and a transport exists, and links
sent copies to their cards. **It never sends**: no timer, pass or service
retries a message. Only a person's authorize or retry does.

### Sent-message linkage

When the sent copy is stored in the mailbox (a transport that stores one, or
the provider's Sent folder delivered by a source), the outbound message
records its id and locator and asks issues to link it to the card as a sent
message, which records `email_sent`. `link_state` is `linked`, or `failed`
with the reason, which the outbox pass tries again. A customer's answer to
the reply reaches the card through the `outbound_message` tier even before
any copy is stored.

## Access, attachments, sealing and retention

Access is enforced here, in the owner, on every call, as above. Attachments
of received mail were already handled: bytes in the file-store module, read
through `GET /mail/api/messages/{id}/attachments/{attachment}` after the
message check, and never addressed by a file-store id.

**Content sealing and retention are not built, and nothing here purges.** The
existing `purge` route, its tombstones and the `purged` states above are the
mechanism a policy would use; no policy calls it, and this work adds no
deletion. A design, for a separate decision:

- A retention policy is a revisioned record per account (keep bodies N days
  after the card closes; keep headers and ids for good), inactive until an
  administrator activates a revision, like a routing policy.
- A pass proposes purges as rows a person can read before anything is
  removed, and purges only what an activated revision names. The ledger,
  drafts' hashes, outbound ids and tombstones stay, so linkage and audit
  outlive the body.
- Sealing (encrypting bodies at rest under a key outside the database)
  belongs in `localmail`'s body reads and writes, behind a setting that is
  off until a key is configured. A sealed body that cannot be opened is an
  error, never an empty body.

## Playbook drafts: an opt-in design, not built

A playbook would write drafts, never send them. Nothing here implements one.
The contracts above are what it would stand on:

- A playbook step creates a draft as an agent or service, with
  `provenance_kind: playbook_step` and the step's id, so every draft says
  what wrote it.
- **Bounded follow-ups**: the playbook's own record counts drafts per card
  and stops at its limit; the count is its record, read before each draft.
- **Collected fields**: a versioned schema on the playbook; values a customer
  supplied are stored with the message id they were read from.
- **Human takeover**: `take-over` already stops every later agent revision,
  and a playbook must treat 409 `reply_draft_taken_over` as the end of its
  work on that card.
- **Sending stays a person's act.** A worker must not approve its own draft.
  If unattended sending is ever wanted, it should be a separate, explicit
  design: a grant naming the playbook revision and the account, a per-card
  and per-day ceiling, a recorded authorization row naming the policy instead
  of a person, and its own off-by-default setting. It should not be an
  exception inside `authorize`.

## What exists, and what a client still has to build

**Already on the main server before this work:** local accounts; pushed
delivery with ingress credentials, receipts and idempotency; message
revisions; purge tombstones; the mailbox event outbox; attachments in the
file-store module; per-person read access by grant or by ticket link;
issues' `email` card links.

**Added by this work:** everything above.

**Needs local integration** on a machine that uses it:

- a source that pushes the support mailbox (and its Sent folder) with an
  ingress credential;
- a caller for the two passes, holding the service token or an
  administrator's credential;
- a client that shows waiting messages, drafts and the outbox from the
  generated types;
- the existing "open as an Outlook draft" step, fed from `hand-off` instead
  of a structured export.

## What is not built

- **Outbound transports** (Graph, Gmail, SMTP) and a relay protocol by which
  a machine holding the provider login sends on this server's behalf. Until
  one exists nothing can be sent, and it needs a test mailbox to build
  against.
- **Attachments on replies.**
- **Sealing and retention** (design above).
- **Playbooks** (design above).
- **Opening a ticket from a message.** Issues needs an idempotent command
  keyed by the message's locator first.
- **Reference types** for `mail_intake_…`, `reply_draft_…` and
  `outbound_mail_…` ids, and any user interface.
- **A scheduled caller** of the passes.

## Known limits

- Issues writes a card link and its event in two steps. A crash between them
  leaves the link with no `email_received` or `email_sent` event, and the
  retry finds the link and writes no event.
- Two first links of one message to one card made at the same instant by
  different callers could each record an event. The intake pass serializes
  per ledger row; a person linking by hand at that instant is the gap.
- `email_sent` is recorded when a stored sent copy is linked. With a
  transport that stores no copy and no Sent folder delivered, a sent reply
  shows in the outbox and not in the card's events.
- A message that several cards already link is recorded in the ledger under
  the first.

## Turning it on

1. Deploy a build that contains this module's migration `0003`.
2. Leave the three settings off until each is wanted.
3. For intake: have a source push the mailbox; turn on
   `mail.ticket_intake.enabled`; call the pass once with `start_at_newest`
   or `start_after_seq`; then call it on whatever schedule suits.
4. For drafts: turn on `mail.reply_drafts.enabled`.
5. For sending: build and wire a transport, grant `can_send_mail` on the
   account to the people who may send, then turn on `mail.outbound.enabled`.

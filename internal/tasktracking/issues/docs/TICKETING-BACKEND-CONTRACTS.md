# Ticketing backend: contracts

Status, 2026-12-03: **section 1 (AI suggestions) is built**, in this module.
Sections 2 to 4 are still proposed and nothing of them is built. The place
these records live is decided (see *Where these records live*).

The plan this answers is "LLM bridge and email ticketing update plan",
2026-10-19. Its phases 3 and 5 needed four things no store had: a ledger of AI
suggestions, scoped automation rules, support duty, and routing that can hold
work. Mail intake and reply delivery (phase 4) are the mail module's and are
not specified here.

**Names changed since this was first written.** Every store named below now
runs inside llm-bridge-server on Postgres. kanban-store is this module,
**issues**, and it also keeps what noteboard kept for a ticket: its content
and the content's version, in its own `items` table. Where the text below
says kanban-store or noteboard for a ticket, read issues.

## What already exists, and is reused rather than copied

Measured in this repo and its siblings on 2026-10-19.

| Need | Owner today | What it gives |
|---|---|---|
| Ticket content and its version | noteboard | `PATCH` with `If-Match: "<updated_at>"`; a stale write is a 412 carrying the current item, relayed unchanged by `PATCH /api/cards/{id}` |
| Placement, assignment, timing | kanban-store | `card_events` log; assignment `PUT` is idempotent (201 then 200); moves have **no** version check |
| Classification | kanban-store | revisioned taxonomy (`If-Match: "taxonomy-<rev>"`), immutable decisions keyed by publication key, append-only reviews with `idempotency_key` and `expected_labels_revision` |
| Rule-like behavior | kanban-store | tag rules override four board defaults on arrival; message triggers on five event kinds, with `message_deliveries` unique on `(trigger_id, event_id)` |
| Assignment on arrival | kanban-store | tag rule → pool (`least_open_cards` / `round_robin` over principal-store `available_at`) → board default; recorded on the `assigned` event with its source |
| Declared working hours | principal-store | `availability` and `time_off`; "no schedule is unknown, and unknown is never available" |
| Who may do what | grant-store, `is_administrator` | per-resource relations; read at the moment of each effect |
| Agent runs, progress, cancellation | llm-bridge-server | sessions, durable operations with SSE, budgets |
| Sign-in | principal-store identity bindings + llm-bridge-server login sessions | Entra `tid`/`oid` linked to a human by an administrator |

The ticketing backend therefore **never** stores ticket content, placement,
assignees, labels, identities or grants. It stores only its own four records
below, and changes a ticket only by calling the owner with the owner's version
precondition.

## Rules that bind every record below

1. **Effects go through owner commands.** A suggestion accepted, a rule fired
   or a route decided becomes a call to noteboard or kanban-store, never a
   write to a copy. The owner's answer is stored as returned.
2. **Authority is checked when the effect happens, not when it was planned.**
   A rule written by someone who has since lost `can_edit` on the board does
   nothing, and its run records `refused_authority`. A preview is not a grant.
3. **Every effect has an idempotency key**, derived from what caused it
   (`rule_revision_id + card_event_id`, `suggestion_id + accept`), and the
   owner call carries it or is made idempotent by the owner's uniqueness. A
   replay finds the earlier run and does nothing.
4. **Stale is a 412, not a merge.** An effect planned against
   `updated_at = X` sends `If-Match: X`; a 412 records `stale_version` on the
   run with the owner's current item and stops. Nothing retries with a fresh
   version automatically, because the human or rule decided against the old
   content.
5. **Nothing is deleted.** Records move through states; history is rows.
6. **Ids are prefixed** (`suggestion_000001`, `automation_rule_000001`,
   `duty_claim_000001`, `routing_decision_000001`) and registered in this
   repo's entity-type registry, so cards can link to them.

## 1. AI suggestions (built)

A model proposes; a person disposes. Built on 2026-12-03 as the `suggestions`
table and the routes `GET /suggestion-kinds`, `GET` and `POST
/cards/{id}/suggestions`, `GET /suggestions/{id}`, `POST
/suggestions/{id}/accept` and `POST /suggestions/{id}/dismiss`. The record,
the states, every refusal and what each kind does when accepted are in the
module's README under *Suggestions*; that is the contract, and this section
only records how the build met the rules above and where it differs from the
proposal.

- **States** are `generating → proposed | failed` and `proposed → accepted |
  dismissed | superseded`. `generating` is new: the suggestion is stored
  before its operation is submitted, so a refused or failed run is a row with
  its reason, and a retry is a new row.
- **Rule 1, effects through owner commands.** A text suggestion becomes a card
  note through the note write the notes route uses; a `labels` suggestion
  becomes a classification review through the review command, as the
  accepting person. A `reply_draft` becomes an internal note and sends
  nothing.
- **Rule 2, authority at the effect.** The gate reads the caller's grants for
  the accept request itself: edit access on every board the card sits on.
  Only a person may accept or dismiss; the internal service and a session's
  agent are refused.
- **Rules 3 and 4, one effect and no stale write.** The content, the notes,
  the reviews and the suggestions are all in this module's database, so an
  acceptance is **one transaction** rather than a call with an idempotency
  key: it locks the suggestion and the content row, compares the content's
  version with the one the model read, and commits the effect, the events and
  the state together. A crash leaves nothing or everything, so there is no
  uncertain effect to reconcile and no effect ledger. A repeat by the same
  person reads the stored answer. The `labels` review still carries
  `idempotency_key = suggestion id` and `expected_labels_revision`.
- **Rule 6, ids.** `suggestion_000001`. It is not yet a reference type, and
  cards do not link to suggestions; a card's suggestions are read by card id.
- **Not copied:** the model, its cost and its trace stay on the operation
  `operation_id` names. The operation's stored input does hold the ticket
  text the model was given.
- **Generation** is an `llm.completion` operation for the text kinds and the
  board's `board_classification.run` for `labels`, submitted as the person
  who asked under the board's organization. No callback or poller: a
  suggestion is settled from its operation's receipt when it is next read.
- **Off until configured:** the server setting `issues.suggestions.model_role`
  is empty by default, and nothing asks a model while it is.

## 2. Automation rules

Generalises kanban-store's message triggers to more effects, with audiences
and history. Tag rules stay where they are: they choose defaults on arrival,
which is a different job.

**Record `automation_rule`** — `id`, `audience` (`personal` with a principal
id, `team` with a group id, `organization` with the org group id), `board_id`,
`author_principal_id`, `state` (`draft` \| `active` \| `paused` \| `retired`).

**Record `automation_rule_revision`** — immutable: `rule_id`, `revision`,
`trigger` (a kanban-store event kind from its served list, plus filters on
column, priority, labels), `conditions`, `effects` (ordered list from a served
vocabulary: `add_tags`, `remove_tags`, `move_to_column`, `assign`,
`request_suggestion`, `add_internal_note`), `created_by`, `created_at`.
Activating a revision is its own act.

**Record `automation_run`** — `rule_revision_id`, `card_event_id`, unique on
the pair; `state` `applied` \| `no_match` \| `refused_authority` \|
`stale_version` \| `failed`; per-effect owner responses.

**Invariants**
- Audience is enforced in the backend: a personal rule acts only on cards
  assigned to its owner; a team rule needs the author to be in the group
  **now**; an organization rule needs an administrator to have activated it.
- The author's authority on the board is checked on every run (rule 2).
- **Loops:** a run caused by an event that another automation run wrote is
  recorded and does not fire rules again. kanban-store must mark such events
  (an `actor` of kind `automation` on `card_events`); this is the one change
  this design asks of kanban-store.
- `POST /automation-rules/{id}/preview {revision}` evaluates against the last
  N events and reports what would have happened. It applies nothing and is
  not stored as permission.
- The local tag/participant routing script is retired by porting its rules in
  as `draft` revisions, running both side by side with the script's writes
  switched off, then activating. Its own write path is removed in the same
  change that activates the port.

## 3. Support duty

Being on duty is a claim a person makes, not something inferred. Browser
presence and agent availability are not duty. principal-store's declared
availability says when someone works; duty says they are taking tickets now.

**Record `duty_claim`** — `principal_id`, `queue` (a board id, or a board plus
label filter), `claimed_at`, `last_heartbeat_at`, `ended_at`, `end_reason`
(`released` \| `expired` \| `revoked` \| `disabled`).

**Invariants**
- Expiry is computed from the **current** policy (`heartbeat_ttl_seconds` on
  the queue), never stored on the claim, so a policy change applies at once.
- A claim needs `can_edit` on the board when made, and is ended with
  `revoked` the moment a heartbeat finds it gone.
- One open claim per `(principal_id, queue)`. A heartbeat on an ended claim
  is a 409, and the client must claim again.

## 4. Routing

Replaces assignment-on-arrival only for boards that opt in; boards that do not
keep kanban-store's current behavior unchanged.

**Record `routing_policy`** (revisioned like rules): ordered stages, each
`{candidates: duty_claims | group | principal, strategy: least_open_cards |
round_robin, require: [label conditions]}`, and `when_no_candidate: hold |
leave_unassigned`.

**Record `routing_decision`** — `card_id`, `card_event_id` that caused it,
`policy_revision`, each stage's candidates and why each was dropped, the
chosen principal or `held`, and the kanban-store assignment response.

**Invariants**
- One decision per `(card_event_id, policy_revision)`. Replays find it.
- The assignment is a kanban-store `PUT …/assignments/{pid}`; two routers
  racing on one card both see the assignment already present, and the loser
  records `already_assigned`. kanban-store needs no change for this.
- `held` uses noteboard's hold flag on the card, with the decision id in the
  hold note. Held work is reevaluated when a duty claim starts or a policy
  revision activates, each as a new decision.
- Every decision is explainable from its own row without rerunning it.

## Where these records live

Decided on 2026-12-03: **in this module**, as tables in its Postgres schema,
not in a separate ticket-store. When this was an open question the stores were
separate services, and a ticket-store would have kept policy apart from
placement. Since the stores moved into llm-bridge-server, a ticket's content,
placement, events and classification share one database, and keeping the
policy records beside them is what lets an effect and its check be one
transaction. Rule-store (`internal/automation/rules`) stays what it is, rules
about sessions; ticket rules about cards belong here.

## What this module still needs for sections 2 to 4

1. An `actor` on `card_events` that can say `automation` with the rule
   revision id (loop prevention, rule 2 above).
2. Optionally a version precondition on moves (`If-Match` on the placement's
   `updated_at`), so a rule's `move_to_column` cannot overwrite a person's
   move made after the rule read the card. Today a move has none.

# Ticketing backend: contracts

Status, 2026-12-07: **sections 1 (AI suggestions), 3 (support duty), 4
(routing), 5 (contractual SLA) and 6 (classification learning and support
intelligence) are built**, in this module. Section 2
(automation rules) is still proposed and nothing of it is built. The place these records live is decided
(see *Where these records live*).

The plan this answers is "LLM bridge and email ticketing update plan",
2026-10-19. Its phases 3 and 5 needed four things no store had: a ledger of AI
suggestions, scoped automation rules, support duty, and routing that can hold
work. Mail intake and reply delivery (phase 4) are the mail module's and are
specified in `internal/mail/docs/TICKET-MAIL-CONTRACTS.md`. The mail module
asks this one four things in process (`api/in_process_calls.go`): what a
person may do with a card, whether a card is on a board, which cards link a
message, and to link a message to a card, which records `email_received` or
`email_sent` once.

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

## 3. Support duty (built)

Being on duty is a claim a person makes, not something inferred. Browser
presence and agent availability are not duty. principal-store's declared
availability says when someone works; duty says they are taking tickets now.

Built on 2026-12-03 as the tables `duty_settings_revisions` and `duty_claims`
and the routes under `/boards/{id}/duty` and `/duty-claims/{id}`. The record,
the routes and every refusal are in the module's README under *Support duty
and routing*; that is the contract. What the build decided:

- **The queue is a board.** A claim is `(principal_id, board_id)`. The
  proposal's "board plus label filter" was not built: a stage's
  `require_tags` narrows by label, so a second kind of queue would say the
  same thing twice.
- **Expiry is derived at the read**, from `last_heartbeat_at` and the board's
  `heartbeat_ttl_seconds` in force then. Nothing stores an expiry and nothing
  sweeps. A change to the heartbeat time applies to every open claim at once,
  in both directions. The row of a lapsed claim is ended by the next
  heartbeat or claim that finds it.
- **Standing is read each time**, from the owners: principal-store for
  whether the person exists, is a person and is enabled, grant-store for
  `can_edit` on the board. A claim whose person lost any of those does not
  count from that read on, and their next heartbeat ends it as `revoked` or
  `disabled`. No principal, group or grant is copied.
- **Only a person claims or beats.** The internal service and a session's
  agent are refused, as for a suggestion's acceptance.
- **Settings are revisions**, written with `If-Match` on the revision read.
- One open claim per person and board, by a unique partial index. A
  heartbeat on an ended claim is a 409 carrying it, and the client claims
  again.

## 4. Routing (built)

Replaces assignment on arrival only for boards that opt in; a board that does
not keeps the arrival rule unchanged, and a test holds that.

Built on 2026-12-03 as the tables `routing_policies`,
`routing_policy_revisions`, `routing_policy_activations`, `routing_decisions`
and `routing_holds`, and the routes under `/boards/{id}/routing`,
`/cards/{id}/routing` and `/routing-decisions/{id}`. The contract is the
README's *Support duty and routing*. How the build met the rules above, and
where it differs from the proposal:

- **Opt-in three times.** The server setting `issues.support_routing.enabled`
  is false by default; a board routes only after a person who administers it
  activates a revision; and each stage must state `require_duty` and
  `require_available`. An absent requirement is a 400, never a default.
- **Stages** draw from `duty_claims`, `group` or `principal`, and choose by
  `least_open_cards`, `round_robin` or `weighted`. The first two are the
  assignment pool's own ordering, shared in code. `weighted` reads its counts
  from the stored decisions of the revision, so a replay of the same history
  gives the same choice.
- **Rule 1, effects through owner commands.** The assignment and the events
  are this module's own records, so the effect is the store's assignment
  write inside the decision's transaction, not a call to another service.
  The assignment row names the decision in `assigned_by`.
- **Rule 2, authority at the effect.** Each decision asks grant-store whether
  the person who activated the revision still administers the board, and
  records `refused_authority` when they do not. Each candidate's standing is
  read at the decision as well.
- **Rule 3, one effect per cause.** A decision is unique on `(card, board,
  trigger kind, trigger ref, revision)`. The proposal's key, `(card_event_id,
  policy_revision)`, covers an arrival; requests, releases and looks at a
  hold have no arrival event, so each carries its own ref.
- **Rule 4, stale is not merged.** The proposal had two routers race on the
  idempotent assignment `PUT`. The build is stricter: the decision's
  transaction reads the card's assignments again and compares them with what
  the evaluation saw. A difference is stored as `assignment_changed` or
  `already_assigned` and writes nothing, so a person's assignment made
  during an evaluation stands, and of two routers one assigns.
- **Rule 5, nothing deleted.** Revisions, activations, decisions and holds
  are rows. A hold changes only by being closed; a decision never changes.
- **Rule 6, ids.** `duty_claim_000001`, `routing_policy_000001`,
  `routing_policy_revision_000001`, `routing_decision_000001`,
  `routing_hold_000001`. None is a reference type yet, and cards do not link
  to them; a card's routing is read by card id.
- **A routing hold is its own record, not the content hold flag.** The
  proposal used the card's hold flag with the decision id in its note. That
  flag is a person parking work: it hides the card from unattended workers
  and its release is a person's act. Sharing it would let routing release a
  card a person parked, or a person's release end a wait routing still
  needs. So `routing_holds` is separate, a parked card is not routed
  (`card_on_hold`), and it is routed when the person releases it.
- **A hold is looked at again** when someone goes on duty, when duty
  settings change, when a revision is activated and when an administrator
  asks. Each look is a new decision naming the one that opened the hold,
  under the authority and the card's state read at that look. An assignment
  made outside routing closes the hold in the same transaction, so an old
  hold cannot override it.
- **Nothing is widened.** An owner that cannot answer yields
  `source_unavailable` with the owner's error as given, and no later stage
  runs. Duty required on a board with duty off keeps nobody.

### Differences from the reference system, and the contract chosen

The request this answers names two places where the reference system behaves
differently. Its source was not read for this build: only the request's
description of it was used.

| Reference behavior, as described | Contract here |
|---|---|
| When presence is disabled, online gating is bypassed and everybody counts as a candidate | A requirement is never bypassed. A stage that says `require_duty` on a board whose duty is off keeps **nobody**, and each candidate is recorded as `duty_not_enabled`. To route without duty, a revision says `require_duty: false` |
| A held receipt is changed in place when held work is routed later | A decision is never changed. Each look at a hold is a new decision that names the one it follows, and the hold records which decision opened it and which closed it |

## 5. Contractual SLA (built)

Asked for on 2026-11-10 as the `sla` workstream of "Ticketing P2: versioned
SLA calendars and permission-scoped reporting". Built on 2026-12-04 as the
tables `sla_policies`, `sla_policy_revisions`, `sla_policy_publications` and
`sla_exports`, the column `card_events.lifecycle_state`, the package
`slatiming`, and the routes under `/boards/{id}/sla`, `/cards/{id}/sla` and
`/sla-exports/{id}`. The contract is the README's *Contractual SLA*.

### What was already there, and is reused

| Need | What existed | How the SLA uses it |
|---|---|---|
| What happened to a ticket, and when | `card_events`, append-only, with `occurred_at` apart from `recorded_at` | The only evidence. Nothing about a ticket's standing is stored |
| Where a ticket is in its life | A column's `lifecycle_state`; the ticket has no status of its own | Stamped on each event that puts a card in a column (new in this build), so history can be read |
| A person parking work | `card_held` and `card_unheld` events | An optional pause rule |
| Who asked | The ticket's `requester_principal_id`, a principal-store id | An event of the requester's is never a response |
| Where the ticket came from | The ticket's `source_entity_type` and `source_entity_ref`, and the link event carrying the same pair | Where the clocks start |
| Priority | The issue's content, read by card id | Which target applies |
| Operational timing | `timeaccounting`, the priority ladder, the board's `business_hours` | Reported beside the SLA as `operational`, never mixed in |
| Versioned policy with a person's switch | Routing's policy, revisions and activations | The same shape: policy, revisions, publications |
| Who may see a board | The gate, reading principal-store and grant-store at each request | Every SLA read; an export reads it again when it collects |

What did not exist: a calendar with a history (the board's `business_hours`
is one interval a day, replaced in place), any first-response or resolution
milestone, any record of what a column meant when a card moved into it, and
any report or export of tickets over a period.

### How the build met the rules above

- **Rule 1, effects through owner commands.** The SLA has no effects. It
  writes its own policy and export rows and nothing else: no card, event,
  assignment, ticket or mail is written or changed, and a test holds that a
  publication leaves a card's events as they were.
- **Rule 2, authority when the effect happens.** A publication is a person's
  act under their own sign-in. An export is collected under its requester's
  `can_view` as read at collection, and handed back under it as read at each
  download; revoked in between, the job fails `refused_authority` or the
  download is a 404.
- **Rule 3, one effect per cause.** A ticket's governing revision is derived
  from the publications' times and never written, so there is nothing to
  write twice. The walk over events is insensitive to repeats.
- **Rule 4, stale is not merged.** Publishing and withdrawing take
  `If-Match: "sla-publication-<sequence>"`; a stale one is a 412.
- **Rule 5, nothing deleted.** Revisions and publications are rows, never
  changed. A withdrawal is a publication with no revision.
- **Rule 6, ids.** `sla_policy_000001`, `sla_policy_revision_000001`,
  `sla_publication_000001`, `sla_export_000001`. None is a reference type
  yet.

### Decisions the request left open

- **No deadline is stored.** A stored deadline has to be recomputed whenever
  an event arrives late, and is wrong until it is. Computing at the read from
  immutable inputs gives one answer, and makes "preserve historical results
  after a new publication" true by construction: the inputs of an old ticket
  do not change when a revision is published.
- **A ticket is governed by the publication in force when it was opened on
  the board**, and by no later one. This is the migration plan the request
  asks for before any real deadline is altered: there is no backfill, a board
  starts governing from its first publication, and existing tickets stay
  ungoverned. To bring older tickets under a policy would be a separate,
  explicit act that does not exist.
- **Publication times are the store's clock**, as a ticket's and a
  placement's are, taken inside the store's write lock, so "the newest
  publication at or before the opening" has one answer.
- **Lifecycle evidence is stamped on the event.** A column can be
  reclassified at any time, so the column's meaning today is not evidence of
  what a move meant last month. The stamp is taken from the column when the
  event is written. Events from before the stamp carry none, and are not
  guessed at.
- **What counts as a first response is the policy's to say.** The event log's
  kinds are open, and the mail workstream owns the kinds mail adds, so a
  revision lists the kinds that count and nothing is assumed to be one. This
  keeps the SLA from depending on another workstream's names.
- **Pauses are named, each stated.** Waiting on the requester and a person's
  hold are the two. Operational `clock_state` is not read as an SLA pause: it
  pauses whenever anyone else has the ball, which is a different question.
  A routing hold never pauses an SLA: it is us not having placed the work.
- **Exports run in the process that accepted them**, with their state in the
  database. This is not the operations coordinator: an operation's result is
  a receipt, not a file, and the content would have needed a second home. The
  cost is that a restart loses a running job, which then reads `interrupted`.
- **Content sits in the job's row**, bounded by 20000 tickets, rather than in
  file-store, whose files hang on a card.

### Limits

- Priority changes are not in the event log, so a target follows the card's
  priority at the read.
- A reclassified column takes effect for a card at its next move.
- No retention is set for export content; rows stay until someone decides.
- An export is not retried by the server.
- The reference system's source was not read for this build. Only the
  request's description of it was used.

### What the other workstreams need from this one, and it from them

- **mail**: nothing is required either way. When mail writes an event for a
  reply sent to the requester, a board's next revision names that kind in
  `first_response_evidence`. The start already reads the arrival event of the
  ticket's source record.
- **automation**: an SLA approaching or passing its deadline is not an event
  today, because nothing is stored to fire one. A rule that wants one reads
  `GET /cards/{id}/sla` or a report. An escalation trigger would be built on
  the automation side, on a timer of its own.
- **UI**: the generated types in `ts/model.ts` (`SLAPolicyDefinition`,
  `BoardSLA`, `TicketSLA`, `SLAReport`, `SLAExport`, `SLAVocabulary`) and
  `GET /sla-vocabulary` are the contract for a configuration page, a
  dashboard and a report page. `operational` in each row is what lets a page
  label the two kinds of timing apart.

## 6. Classification learning and support intelligence (built)

Asked for on 2026-12-07 as the `learning` workstream of "Ticketing P3:
reviewed classification learning and advisory support intelligence". Built on
2026-12-07 as migration 0006 (tables `classification_datasets`,
`classification_dataset_revisions`, `classification_dataset_items`,
`classification_candidates`, `classification_evaluations`,
`classification_evaluation_results`, `classification_promotions`,
`classification_replays`, `classification_replay_items`,
`incident_group_feedback`, `next_work_feedback`), the packages
`classificationlearning` and `supportintelligence`, and the routes under
`/boards/{id}/classification/{datasets,candidates,evaluations,promotion,replays,stale-cards,reports}`,
`/boards/{id}/intelligence`, `/classification-datasets/{id}`,
`/classification-dataset-revisions/{id}`, `/classification-candidates/{id}`,
`/classification-evaluations/{id}` and `/classification-replays/{id}`. The
contract is the README's *Classification learning* and *Support
intelligence*. The suggestion adapter in the server was renamed to say what
it now does: `suggestiongeneration` is `modeloperations`, and
`issuesSuggestionOperations` is `issuesModelOperations`.

### What was already there, and is reused

| Need | What existed | How learning uses it |
|---|---|---|
| Taxonomy with history | `classification_taxonomy_revisions`, stable axis and value ids, archiving | A dataset revision names the taxonomy revision and digest it was frozen under; archived entries are counted out |
| Policy with history | `classification_policy_revisions` | Reports group by policy revision; a replay records the one it ran under. No second policy record |
| Model proposals | `classification_decisions`, immutable, with source, model evidence and revisions | What evaluations show and reports count; never ground truth |
| Human judgement | `classification_reviews` (accept, correct, reject) and `classification_labels`, set only by a review | The only ground truth: a dataset item is a label joined to its review and judged decision |
| Running a model | The operations service, `classification.run` and `board_classification.run`, settled on read | An evaluation is one `classification.run`; a replay card is one `board_classification.run` |
| Board access | The gate, reading principal-store and grant-store at each request | Every read and write; record routes find their board first |
| Versioned switch with a person's act | Routing's activations, SLA's publications | Promotion: rows, `If-Match`, a person only |

### How the build met the rules above

- **Rule 1, effects through owner commands.** Learning writes its own rows.
  A replay's decisions are published by `board_classification.run` through
  the existing publication route; no label, review, assignment, card or mail
  is written. Tests hold that a replay leaves a corrected card's labels and
  revision as they were, and that next work changes no assignment.
- **Rule 2, authority when the effect happens.** Every read is held to the
  caller's board access at the request; a revoked grant is a 404 at once.
  Promotion, replay and feedback are a person's act under their own sign-in
  (403 `person_required` for the service token or a session agent). An
  operation is submitted as the person or service who asked, so the
  operations service holds it to their organization, grants and budget.
- **Rule 3, one effect per cause.** An evaluation's operation carries the
  idempotency key `classification-evaluation:<id>`, a replay card's
  `classification-replay-item:<id>`. A replay is idempotent on the
  requester's key, and a unique index keeps one live item per card version.
- **Rule 4, stale is not merged.** Freezing names the taxonomy revision it
  expects (409); promotion takes `If-Match: "classification-promotion-<sequence>"`
  (412); a replay whose board moved between plan and write is a 412; feedback
  names the group or recommendation version it judged (412).
- **Rule 5, nothing deleted.** Every row here is written once, apart from an
  evaluation's and a replay item's state moving forward. A withdrawal is a
  promotion row with no candidate.
- **Rule 6, ids.** `classification_dataset_000001`,
  `classification_dataset_revision_000001`, `classification_dataset_item_000001`,
  `classification_candidate_000001`, `classification_evaluation_000001`,
  `classification_promotion_000001`, `classification_replay_000001`,
  `classification_replay_item_000001`, `incident_group_feedback_000001`,
  `next_work_feedback_000001`. None is a reference type yet.

### Decisions the request left open

- **A dataset item is a label, not a review.** The label is what people
  settled on for the card on that axis, after every later review; a review
  that a later one superseded is not ground truth any more. Unreviewed and
  rejected decisions set no label, so they cannot leak in.
- **Items keep ids, not text.** The text stays in the judged decision; a
  purged card's item is shown to no model and counted `source_removed`.
- **A candidate is a model or role**, asked through the board classifier's
  own prompt. Training a model is not built; neither is a ranking model. The
  request's first priority was durable review and evaluation contracts.
- **Promotion changes what a replay asks for, and nothing else.** It does not
  change suggestions, which keep `issues.suggestions.model_role`, and does
  not start any classification.
- **Replay takes named cards.** A board-wide replay is the caller paging
  `stale-cards` and asking for up to 100 at a time; there is no scheduled
  replay, so there is nothing to switch on by accident.
- **Failures are kept, not retried.** An evaluation is tried again only when a
  person names the failed attempt, three attempts in all. A replay version
  that failed three times is skipped until its text, the taxonomy, the policy
  or the promoted model changes.
- **No probability anywhere.** Evaluations and reports are counts. Next work
  is an order with named keys. The model-reported confidence on a decision is
  not read by anything here.
- **Incident grouping reads labels and time only.** Subjects are never read,
  so a generic subject cannot group tickets. A catch-all value on the axis
  still groups like any other; feedback is how people say so.

### Limits

- The reference system (Echo.AI.Email.SupportHub at the pinned commit) is in
  a private repository this server cannot reach. It was not read, and no
  credentials were asked for. The contracts follow the request's description.
- The Echo screens are not on this server, and the request does not name
  them, so the inventory below is by capability, not by screen.
- None of the new ids is a reference-store type; a chip will not draw them.
- A replay list does not settle its items; reading one replay does.
- An evaluation holds at most 1000 items, the most one `classification.run`
  takes.

### Capability inventory and staged wiring for the learning and intelligence screens

Each row is built and tested in this module and is off until its switch is
on. A screen keeps its fixture or "unavailable" label until the stage that
wires it is done and its switch is on for that server; the vocabulary routes
answer with every switch off and say which are on, so a screen can show the
right label without guessing.

| Capability | Routes | Generated types (`ts/model.ts`) | Switch |
|---|---|---|---|
| Reviewed-label datasets and frozen revisions | `/boards/{id}/classification/datasets`, `/classification-datasets/{id}/revisions`, `/classification-dataset-revisions/{id}/items` | `ClassificationDataset`, `ClassificationDatasetRevision`, `ClassificationDatasetItem`, `ClassificationDatasetExclusion` | `issues.classification_learning.enabled` |
| Candidates | `/boards/{id}/classification/candidates` | `ClassificationCandidate` | the same |
| Evaluations, metrics, per-item results | `/boards/{id}/classification/evaluations`, `/classification-evaluations/{id}`, `…/results` | `ClassificationEvaluation`, `ClassificationEvaluationMetrics`, `ClassificationAxisAgreement`, `ClassificationEvaluationResult` | the same |
| Disagreement and drift reports | `/boards/{id}/classification/reports/{disagreement,drift}` | `ClassificationReport`, `ClassificationReportGroup` | the same |
| Stale cards | `/boards/{id}/classification/stale-cards` | `ClassificationStaleCardPage` | the same |
| Promotion and its history | `/boards/{id}/classification/promotion…` | `BoardClassificationPromotion`, `ClassificationPromotion` | also `issues.classification_learning.promotion_enabled` to change it |
| Replay | `/boards/{id}/classification/replays`, `/classification-replays/{id}` | `ClassificationReplay`, `ClassificationReplayItem` | the same two |
| Incident candidates and feedback | `/boards/{id}/intelligence/incident-candidates…` | `IncidentCandidates`, `IncidentCandidateGroup`, `IncidentGroupFeedback` | `issues.support_intelligence.enabled` |
| Next work and feedback | `/boards/{id}/intelligence/next-work…` | `NextWork`, `NextWorkRecommendation`, `NextWorkFeedback` | the same |

Stages, in the order the request asked for:

1. **Read-only review data.** Datasets, revisions and items; the
   disagreement and drift reports. Needs only the first switch, and runs no
   model.
2. **Evaluation.** Candidates and evaluations, with results. Runs models
   through the operations service, so it spends against the organization's
   budget; turn on only with a budget set.
3. **Promotion.** A person promotes a candidate on a succeeded evaluation.
   Changes nothing until a replay is asked for.
4. **Replay.** Stale cards and replay. Publishes decisions to review; never
   changes a label or assignment.
5. **Advisory intelligence.** Incident candidates and next work, with
   feedback. Independent of stages 1 to 4 but reads the labels stage 1 makes
   valuable.

### What the other workstreams need from this one, and it from them

- **mail**: nothing either way. Incident grouping reads card placements and
  labels, not mail.
- **automation**: nothing is offered as a trigger. A rule that wants a
  learning record reads its route.
- **UI**: the generated types above and the two vocabulary routes are the
  contract.

## Automation and routing

Routing does not depend on automation rules (section 2), and none of them is
built. One thing routing does for them: every event routing writes carries
`"source":"routing"` and the decision id in its detail, so a rule engine can
tell a routed assignment from a person's and decline to act on its own
echo. A routed `assigned` event does fire the board's existing message
triggers on `assigned`, as an arrival assignment does.

## Where these records live

Decided on 2026-12-03: **in this module**, as tables in its Postgres schema,
not in a separate ticket-store. When this was an open question the stores were
separate services, and a ticket-store would have kept policy apart from
placement. Since the stores moved into llm-bridge-server, a ticket's content,
placement, events and classification share one database, and keeping the
policy records beside them is what lets an effect and its check be one
transaction. Rule-store (`internal/automation/rules`) stays what it is, rules
about sessions; ticket rules about cards belong here.

## What this module still needs for section 2

1. An `actor` on `card_events` that can say `automation` with the rule
   revision id (loop prevention, rule 2 above). Routing marks its own events
   in their detail (`"source":"routing"`).
2. Optionally a version precondition on moves (`If-Match` on the placement's
   `updated_at`), so a rule's `move_to_column` cannot overwrite a person's
   move made after the rule read the card. Today a move has none.

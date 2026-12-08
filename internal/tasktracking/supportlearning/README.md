# support learning

`internal/tasktracking/supportlearning`: classification learning and support
intelligence for issues' boards. It was built inside issues on 2026-12-07 and
moved into a store of its own the same day, so that issues keeps the boards,
cards and classification records and this store keeps only what it learns
from them.

- **Records**: its own Postgres module, `support_learning` (schema
  `support_learning`, role `support_learning_module`). Migration 0001 makes
  the eleven tables issues' migration 0006 had made. Issues' migration 0007
  drops issues' copies, and stops the start if any of them holds a row, since
  no row is copied across: each part was off until its setting was turned on.
- **Routes**: `/support-learning/<path>`, where `<path>` is what it was under
  `/issues/` (`/issues/boards/{id}/classification/datasets` is now
  `/support-learning/boards/{id}/classification/datasets`), so a client
  changes only its base path. The server registers each route itself
  (`api.Mount`), request authorization holds them to the route table as
  *principal or session agent*, and the server hands the request on as
  issues' routes are handed on: the verified caller in the request context,
  every credential header removed, the prefix stripped. Until `main` has
  opened the module and called `EnableSupportLearning`, every route answers
  503 `support_learning_off`.
- **Switches**: three stored settings, each `false` by default, changed with
  `PUT /settings/{key}` and read at each request:
  `support_learning.classification.enabled` (datasets, candidates,
  evaluations, stale cards, the reports),
  `support_learning.classification_promotion.enabled` (promotion and replay,
  with the first on too) and `support_learning.intelligence.enabled`
  (incident candidates and next work). They were
  `issues.classification_learning.enabled`,
  `issues.classification_learning.promotion_enabled` and
  `issues.support_intelligence.enabled`; `config.RenamedStoredSettingKeys`
  carries a stored value over at start. Nothing here runs on a timer.
- **Model calls** go through the operations service, as before: an
  evaluation is one `classification.run`, a replay card one
  `board_classification.run`, submitted by `issuesModelOperations` in
  `internal/server` as the person or service who asked.
- **Types**: `ts/model.ts` (`@kayushkin/support-learning-types`), generated
  from `model` by `./generate-ts.sh`.

## What it reads from issues

Everything this store knows of boards, cards, labels, reviews and decisions
comes from issues in Go, through `issuesapi.SupportLearningReads`
(`internal/tasktracking/issues/api/support_learning_calls.go`), the way mail
asks issues things in `in_process_calls.go`. It never runs SQL against
issues' schema, and none of these calls writes.

| Call | What it answers |
|---|---|
| `CallerBoardAccess(caller)` | What the caller may do on every board, read from principal-store and grant-store as issues' gate reads it; nil for the internal service or an administrator, who are held to nothing |
| `(*PrincipalBoardAccess).RequireOnBoard(board, level, what)` | Holds that access to `view`, `edit` or `administer` on one board, with issues' refusal (404 for a board the caller may not see) |
| `PersonActingUnderTheirOwnSignIn(caller, rule)` | The person behind a request, or issues' 403 `person_required` for the internal service or a session agent |
| `Board`, `BoardClassification`, `Columns`, `PriorityLadder` | A board, its taxonomy and policy now, its columns and its priority levels |
| `PlacementsOnBoard`, `CardContent`, `CardIsHeld`, `AssignmentsOfCards` | Where cards sit, their content, whether one is held, and who is on them |
| `ReviewedClassificationLabels(board, axes)` | The board's taxonomy now and every label people set on those axes, each joined to the review that set it and the decision that review judged, read in one repeatable-read snapshot so the taxonomy and the labels agree |
| `ClassificationTaxonomyAtRevision`, `ClassificationDecisionSources` | A past taxonomy revision, and the source text each named decision was made from |
| `NewestClassificationDecisions`, `LabeledCardsOnBoard`, `LabelsOnAxis` | Each card's newest decision, the cards carrying any label, and each card's label on one axis |
| `CountClassificationDecisionsPublished`, `ClassificationDecisionsPublished` | The decisions published in a window, counted, or with their reviews |

`ErrNotFound` is a board, revision or record a call names that does not
exist, and `WriteRefusal` answers one of issues' refusals as issues' routes
do. Each route holds the caller to the board it names, or to the board of the
record it names, before it reads anything, exactly as the routes did under
issues: a board the caller may not view is 404, one they may view but not
change is 403.

## Routes

The paths below are the store's own; the server answers each at
`/support-learning` followed by the path.

### Classification learning routes

See [Classification learning](#classification-learning) for what these mean.
Every route but `GET /classification-learning-vocabulary` is a 503
`classification_learning_off` until the server setting
`support_learning.classification.enabled` is `true`. Promotion and replay are
also a 503 `classification_promotion_off` until
`support_learning.classification_promotion.enabled` is `true`. Running an
evaluation or a replay is a 503 `model_operations_unavailable` on a server
that runs no model operations for issues.

| Method | Path | Notes |
|---|---|---|
| `GET` | `/classification-learning-vocabulary` | Exclusion reasons, evaluation states and outcomes, replay item states, stale-card reasons, every bound, and each switch with whether it is on. Open to any signed-in caller |
| `GET` `POST` | `/boards/{id}/classification/datasets` | List the board's datasets, or make one: `{"name":…,"axis_ids":[…]}`, axes of the current taxonomy, not archived. 409 `dataset_name_taken`. `can_view` to read, `can_administer` to make |
| `GET` | `/classification-datasets/{id}` | One dataset (`classification_dataset_000001`) with `latest_revision`. `can_view` on its board |
| `GET` `POST` | `/classification-datasets/{id}/revisions` | List its revisions, newest first, or freeze the next: `{"taxonomy_revision":N}`, the board's revision now (409 `taxonomy_revision_moved` otherwise). 201 a new revision; 200 the latest when the labels are unchanged. `can_view` to read, `can_administer` to freeze |
| `GET` | `/classification-dataset-revisions/{id}` | One revision: taxonomy revision and digest, item count and digest, and what was left out and why. `can_view` |
| `GET` | `/classification-dataset-revisions/{id}/items` | Its items in id order: card, axis, expected value ids, and the review, reviewer and decision behind each. `?limit=` (1–200, default 50), `?cursor=`. `can_view` |
| `GET` `POST` | `/boards/{id}/classification/candidates` | List or add a candidate: `{"model":…,"note":…}`, a model-store model or role. `can_view` to read, `can_administer` to add |
| `GET` | `/classification-candidates/{id}` | One candidate. `can_view` |
| `GET` `POST` | `/boards/{id}/classification/evaluations` | List the newest (`?limit=`), or run a candidate over a dataset revision: `{"candidate_id":…,"dataset_revision_id":…,"retry_of":…}`. 201 a new attempt, running; 200 the attempt that already stands. 409 `evaluation_failed` (name it in `retry_of`), `evaluation_attempts_exhausted`, `dataset_revision_empty`; 404 `candidate_not_on_board`, `dataset_revision_not_on_board`. `can_administer` |
| `GET` | `/classification-evaluations/{id}` | One evaluation, settled from its operation when it has ended: state, attempt, error, and `metrics` (per axis: agreed, disagreed, unanswered, source removed, and the most common confusions). `can_view` |
| `GET` | `/classification-evaluations/{id}/results` | What the candidate answered for each item. `?outcome=`, `?limit=`, `?cursor=`. `can_view` |
| `GET` | `/boards/{id}/classification/promotion` | `{"promotion_sequence","in_force","candidate","enabled"}`, with `ETag: "classification-promotion-<sequence>"`. `can_view` |
| `GET` | `/boards/{id}/classification/promotion/history` | Every promotion and withdrawal, newest first. `can_view` |
| `POST` | `/boards/{id}/classification/promotion/promote` | `{"candidate_id":…,"evaluation_id":…,"note":…}` with **`If-Match: "classification-promotion-<sequence>"`** (428 without, 412 `promotion_moved`). **A person only.** The evaluation must be the candidate's, succeeded, on a revision frozen under the board's taxonomy now. `can_administer` |
| `POST` | `/boards/{id}/classification/promotion/withdraw` | `{"note":…}`, the same `If-Match`. **A person only.** 409 `nothing_promoted`. `can_administer` |
| `GET` `POST` | `/boards/{id}/classification/replays` | List the newest (`?limit=`, 1–50, default 20), or ask for one: `{"idempotency_key":…,"candidate_id":…,"card_ids":[…],"reviewed_cards":"skip"\|"include"}`, at most 100 cards. **A person only.** 201 a new replay; 200 the same key and request again; 409 `idempotency_key_reused`, `candidate_not_promoted`, `classification_not_configured`; 412 `classification_moved`. `can_view` to read, `can_administer` to ask |
| `GET` | `/classification-replays/{id}` | One replay with each card's state, settled from its operation. `can_view` |
| `GET` | `/boards/{id}/classification/stale-cards` | Cards whose newest decision was not made under the board's taxonomy and policy now, from the card's text now, oldest placement first, each with its reason and whether it carries a label. `?limit=`. `total` counts all. `can_view` |
| `GET` | `/boards/{id}/classification/reports/disagreement` | `?from=&to=` (RFC 3339, at most 366 days). What people did with each decision on each axis, grouped by taxonomy, policy and prompt revision and the model that answered. 400 `report_window_too_large` over 20000 decisions. `can_view` |
| `GET` | `/boards/{id}/classification/reports/drift` | The same, with `&period_days=N`, split into periods from `from`. `can_view` |

### Support intelligence routes

See [Support intelligence](#support-intelligence) for what these mean. Every
route but `GET /support-intelligence-vocabulary` is a 503
`support_intelligence_off` until the server setting
`support_learning.intelligence.enabled` is `true`.

| Method | Path | Notes |
|---|---|---|
| `GET` | `/support-intelligence-vocabulary` | The rule names, evidence kinds, verdicts and the next-work ordering. Open to any signed-in caller |
| `GET` | `/boards/{id}/intelligence/incident-candidates` | `?axis_id=&from=&to=&gap_minutes=&minimum_cards=&evidence=reviewed_labels\|reviewed_labels_and_proposals`, all required; at most 31 days and 5000 cards. Groups of tickets sharing one value set on the axis and placed close together, largest first, each with its key, version, members and their evidence, and people's feedback. `can_view` |
| `POST` | `/boards/{id}/intelligence/incident-candidates/feedback` | `{"query":{…},"group_key":…,"group_version":…,"verdict":"same_incident"\|"not_same_incident","note":…}`. **A person only.** 412 `group_changed` (with `current`) when the group is no longer the version named. `can_edit` |
| `GET` | `/boards/{id}/intelligence/next-work` | For the caller: open cards nobody holds and the caller's own, the caller's first, then highest priority, then earliest placed, at most 50, each with a `recommendation_version` and the caller's own feedback. **A person only.** `can_edit` |
| `POST` | `/boards/{id}/intelligence/next-work/feedback` | `{"card_id":…,"recommendation_version":…,"verdict":"useful"\|"not_useful","note":…}`. **A person only.** 412 `recommendation_changed` when the card is no longer offered to the caller as that version. `can_edit` |

## Classification learning

People's reviews of a board's classification decisions are the only ground
truth here. A model's decision is a proposal; it becomes evaluation data only
through a person's review, and only as the label that review set.

**Off until configured, twice over.** `support_learning.classification.enabled`
turns on datasets, candidates, evaluations, stale cards and the reports.
`support_learning.classification_promotion.enabled` turns on promotion and
replay. Both are `false` by default, and nothing here runs on a timer: every
evaluation and replay is a request someone makes.

**Datasets.** A dataset names axes of a board. Freezing a revision reads the
board's labels on those axes, each joined to the review that set it (`accept`
or `correct`) and to the decision that review judged, under the taxonomy
revision the caller names, which must be the board's now. Labels on an
archived axis or value, labels whose judged decision's source was purged, and
labels past 1000 are left out and counted by reason in `exclusions`. A
revision keeps ids only, never text. Freezing the same labels under the same
taxonomy revision answers the latest revision and writes nothing.

**Candidates and evaluations.** A candidate is a model or model-store role
the board classifier could be asked to use. An evaluation runs a candidate
over a dataset revision as one `classification.run` operation: the taxonomy
is the revision's, without archived entries, holding only the dataset's
axes; each item shown is a judged decision's source, as the board classifier
shows a card. Nothing polls: reading the evaluation settles it from the
operation's receipt, compares each answer with the label (`agreed`,
`disagreed`, `unanswered`, `source_removed`), and stores the results and
`metrics`. **The metrics are counts over the dataset, not probabilities**, and
nothing here turns a model's reported confidence into one. A failed attempt
stays failed; another is asked for only by naming it in `retry_of`, three
attempts at most per candidate and revision.

**Promotion.** A person who administers the board promotes a candidate on the
strength of one of its succeeded evaluations, against the promotion they read
(`If-Match`), and may withdraw it. Promotion changes which model a replay asks
for and nothing else: it does not change suggestions
(`issues.suggestions.model_role` still names their role), does not classify
anything, and does not touch a label.

**Policy candidates are not a record here.** A board's policy is already
revisioned, every decision names the policy revision it was made under, and
the reports group by it, so a policy change is compared by the reports before
and after it rather than by a second policy store.

**Replay.** A person asks for named cards to be classified again with the
promoted candidate. The replay is idempotent on the requester's key. Each card
gets its own `board_classification.run`, which publishes a decision like any
other and **never changes a label**: a corrected card keeps its correction,
and the new decision is one more to review. A card is skipped, with the reason
on its item, when it is not on the board, has no body, carries a label and the
replay said `skip`, or its newest decision was made from the same text under
the same revisions asking for the same model. A **version** of a card is its
board, id, text digest, taxonomy and policy revisions and the model asked for;
at most one replay item per version is ever live (a unique index), and a
version that failed three times is skipped until something in it changes.
Nothing retries a failure by itself. `GET /boards/{id}/classification/stale-cards`
lists the cards worth replaying. Scheduled replay is not built.

**Reports.** The disagreement report counts, for each decision published in a
window and each axis it answered, what people did with it last (accepted,
corrected, rejected, or not reviewed), with the most common corrections,
grouped by taxonomy, policy and prompt revision and the model that answered.
The drift report splits the same into periods. A window holding more than
20000 decisions is refused, never cut short.

## Support intelligence

Advice, computed at each read from the board's records under the caller's
board access, under a named rule. Nothing here assigns, moves or declares
anything, and no number in it is a probability. The only writes are people's
feedback, each naming the exact version of what they saw, so stale feedback is
refused (412) rather than attached to something else. Off until
`support_learning.intelligence.enabled` is `true`.

**Incident candidates** (`shared-label-burst-v1`). Tickets placed on the board
in a window that share exactly one value set on an axis, each placed within
`gap_minutes` of the one before. Only a label a person set counts, unless the
query asks for `reviewed_labels_and_proposals`, which adds an unreviewed
decision's choice for a card with no label and marks the member
`model_proposal`. **A ticket's subject and text are never read**, so tickets
that share only a generic subject are never grouped by it. A group's key
follows its axis, value set and first member; its version follows every
member and its evidence.

**Next work** (`next-work-v1`). For the person asking: open cards on the board
(content open and not held, in a column that is not resolved, closed, done or
dropped) that nobody holds or that they hold, theirs first, then highest
priority, then earliest placed, then card id. **A card another person holds is
never offered.** It is an order, not a score.

## Contracts: decisions and limits

This was section 6 of issues' `docs/TICKETING-BACKEND-CONTRACTS.md`, which
keeps a pointer here. "The rules" below are that document's *Rules that bind
every record below*.

Asked for on 2026-12-07 as the `learning` workstream of "Ticketing P3:
reviewed classification learning and advisory support intelligence". Built on
2026-12-07 in issues (its migration 0006, the packages
`classificationlearning` and `supportintelligence`, and the routes above
under `/issues/`) and moved here the same day. The suggestion adapter in the
server was renamed when this was built, to say what it now does:
`suggestiongeneration` is `modeloperations`, and `issuesSuggestionOperations`
is `issuesModelOperations`.

### What was already there, and is reused

| Need | What existed | How learning uses it |
|---|---|---|
| Taxonomy with history | issues' `classification_taxonomy_revisions`, stable axis and value ids, archiving | A dataset revision names the taxonomy revision and digest it was frozen under; archived entries are counted out |
| Policy with history | issues' `classification_policy_revisions` | Reports group by policy revision; a replay records the one it ran under. No second policy record |
| Model proposals | issues' `classification_decisions`, immutable, with source, model evidence and revisions | What evaluations show and reports count; never ground truth |
| Human judgement | issues' `classification_reviews` (accept, correct, reject) and `classification_labels`, set only by a review | The only ground truth: a dataset item is a label joined to its review and judged decision |
| Running a model | The operations service, `classification.run` and `board_classification.run`, settled on read | An evaluation is one `classification.run`; a replay card is one `board_classification.run` |
| Board access | issues' gate, reading principal-store and grant-store at each request | Every read and write; record routes find their board first |
| Versioned switch with a person's act | Routing's activations, SLA's publications | Promotion: rows, `If-Match`, a person only |

Every one of issues' records above is read through `SupportLearningReads`.

### How the build met the rules

- **Rule 1, effects through owner commands.** Learning writes its own rows.
  A replay's decisions are published by `board_classification.run` through
  issues' existing publication route; no label, review, assignment, card or
  mail is written. Tests hold that a replay leaves a corrected card's labels
  and revision as they were, and that next work changes no assignment.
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
  names the group or recommendation version it judged (412). Since the move,
  the checks against issues' records are made at write time but not in the
  same transaction as the write: *What the split left open*, below.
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

Each row is built and tested in this store and is off until its switch is
on. A screen keeps its fixture or "unavailable" label until the stage that
wires it is done and its switch is on for that server; the vocabulary routes
answer with every switch off and say which are on, so a screen can show the
right label without guessing. Paths are under `/support-learning`.

| Capability | Routes | Generated types (`ts/model.ts`) | Switch |
|---|---|---|---|
| Reviewed-label datasets and frozen revisions | `/boards/{id}/classification/datasets`, `/classification-datasets/{id}/revisions`, `/classification-dataset-revisions/{id}/items` | `ClassificationDataset`, `ClassificationDatasetRevision`, `ClassificationDatasetItem`, `ClassificationDatasetExclusion` | `support_learning.classification.enabled` |
| Candidates | `/boards/{id}/classification/candidates` | `ClassificationCandidate` | the same |
| Evaluations, metrics, per-item results | `/boards/{id}/classification/evaluations`, `/classification-evaluations/{id}`, `…/results` | `ClassificationEvaluation`, `ClassificationEvaluationMetrics`, `ClassificationAxisAgreement`, `ClassificationEvaluationResult` | the same |
| Disagreement and drift reports | `/boards/{id}/classification/reports/{disagreement,drift}` | `ClassificationReport`, `ClassificationReportGroup` | the same |
| Stale cards | `/boards/{id}/classification/stale-cards` | `ClassificationStaleCardPage` | the same |
| Promotion and its history | `/boards/{id}/classification/promotion…` | `BoardClassificationPromotion`, `ClassificationPromotion` | also `support_learning.classification_promotion.enabled` to change it |
| Replay | `/boards/{id}/classification/replays`, `/classification-replays/{id}` | `ClassificationReplay`, `ClassificationReplayItem` | the same two |
| Incident candidates and feedback | `/boards/{id}/intelligence/incident-candidates…` | `IncidentCandidates`, `IncidentCandidateGroup`, `IncidentGroupFeedback` | `support_learning.intelligence.enabled` |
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

## What the split left open

Inside issues, every learning write took issues' one write lock, the lock
issues' own reviews, taxonomy and policy changes and decision publications
take, and made its checks against issues' records in the same transaction as
the write. Now the store writes in its own module under its own lock
(`support-learning.write-immediately`), and reads issues' records through
`SupportLearningReads` inside that transaction, just before the write. Each
check is made again at write time, but issues can commit a change between
that read and this store's commit, and nothing here sees it:

- **Making a dataset** checks its axes against the board's taxonomy read just
  before the write. An axis archived in that gap is named by the new
  dataset; freezing it later counts that axis's labels out as archived.
- **Freezing a revision** reads the taxonomy and the labels from one snapshot
  in issues and checks the taxonomy revision the caller expects against it.
  A review or taxonomy change committed after that snapshot is not in the
  revision, which is exactly what issues held at the snapshot; freezing again
  sees the change and writes the next revision.
- **Promoting** checks that the evaluation's dataset revision was frozen
  under the board's taxonomy revision, read just before the write. A
  taxonomy change committed in the gap leaves a promotion resting on an
  evaluation under the older taxonomy.
- **Asking for a replay** checks again that the board's taxonomy and policy
  revisions are those the plan was made under (412 `classification_moved`).
  A change committed in the gap leaves the replay recording the older
  revisions; each card's `board_classification.run` still reads the board's
  classification when it runs, and its decision names the revisions it ran
  under.
- **Feedback** (412 `group_changed`, `recommendation_changed`) is unchanged:
  the group or recommendation was always worked out from reads made before
  the write's transaction, inside issues too.

What would close the gap is issues holding its write lock across this
store's write: a call on `SupportLearningReads` that runs the store's write
while issues holds the lock. The move did not build it, because it would let
a slow write here stop every write in issues.

Two more differences the move made:

- A board deleted between a route's board check and a dataset's creation now
  answers 404 (issues no longer has the board) where it answered 409
  `taxonomy_missing`.
- Answers no longer carry the `Access-Control-*` headers issues' handler
  adds, and an `OPTIONS` request gets the server mux's 405, where under
  `/issues/` it got 204 with a credential and 401 without. Those headers never
  let a page on another origin read an answer through this server: a browser
  sends no credential on a preflight, which got the 401, and refuses a
  credentialed answer under `Access-Control-Allow-Origin: *`.

As before the move, the records name boards and cards by id with no foreign
key: deleting a board leaves its learning records, and a purged card's items
keep its id.

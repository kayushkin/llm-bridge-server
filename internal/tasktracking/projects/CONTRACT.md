# project-store routes

Mounted in llm-bridge-server under `/projects/`, so `GET /projects` is
`GET /projects/projects`; every route is an operator route. JSON in and
out unless a route says otherwise. Ids are
`project_000001`, `goal_000001`, `decision_000001` and `person_response_000001`, handed out once and never reused. A request body or query
with a field the route does not take is 400. Times are unix seconds.

| Method | Path | What it does |
|---|---|---|
| `GET` | `/health` | `{"status":"ok"}` |
| `GET` | `/vocabulary` | `{"kinds":[…],"stages":[…],"default_stage":…,"entity_types":[{"type","service","meaning"}],"goal_states":[…],"default_goal_state":…,"goal_link_entity_types":[{"type","service","meaning"}],…}` |
| `GET` | `/projects` | `{"projects":[…]}` by name. Query: `q` (name, goal or id), `kind`, `parent_id`, `include_archived=true` |
| `POST` | `/projects` | `name` (required), `kind` (`project` default, or `stream`), `parent_id`, `goal`, `done_when`, `stage` (`idea` default), `spend_target_share` (0–1 or null), `takes_chats` (true default; false makes it an area), `chat_scope`, `created_by`. **201** |
| `GET` | `/projects/{id}` | One project |
| `PATCH` | `/projects/{id}` | Any of the create fields but `created_by`, plus `archived` (true/false) and `changed_by`. `parent_id` `""` makes it top level; one that would make the project its own ancestor is 400. Every change is recorded |
| `GET` | `/projects/{id}/changes` | `{"changes":[{"field","old_value","new_value","changed_by","changed_at"}]}`, oldest first |
| `GET` | `/projects/{id}/links` | `{"links":[…]}` what the project owns; `?entity_type=` narrows |
| `POST` | `/projects/{id}/links` | `{"entity_type":…,"entity_ref":…,"note":…,"created_by":…}`. The ref is checked with its own store first: **400** when that store has no such thing, **502** when it cannot answer, **409** when the project already owns it. A `session` under an area is **400**. `label` is that store's name for it, kept for display |
| `DELETE` | `/projects/{id}/links/{link_id}` | **204** |
| `GET` | `/links?entity_type=…&entity_ref=…` | Reverse lookup: which projects own this. `entity_type` is required; without `entity_ref` it lists every link of that type (every filed session, to group sessions by project in one call) |
| `GET` | `/projects/{id}/rollup` | Worked out on request: `project`, `children`, `links`, `cards` (every card kanban-store links to the project: `card_id`, `title`, noteboard `status`, kanban `work_state`), `cards_by_work_state` (open cards only; `unmapped` when the card's column has no state), `repos` (each owned repo's `name` as repo-store has it now, not the link's label, then its `unmerged_branches` and `recent_commits` — the default branch's last 14 days, at most 50 — from work-graph-store, `latest_deploy` from repo-store's ledger and `open_pull_requests` from repo-store), `notes` (every note link's noteboard item: open todos, the project's next steps, first and most urgent first, then the rest newest first), `missing_note_ids` (note links whose item noteboard no longer has), `suggestions` (proposed, undecided) and `goals` (the project's `proposed` and `open` goals, parents before their children, each `{"goal","links","open_todos","done_todos","missing_note_ids"}`: the todos its note links name, counted by noteboard's status in the same noteboard call that reads the project's notes; an archived todo counts as neither), `decisions` (the newest 10 that stand, chosen as `GET /decisions?project_id=` chooses) and `recent_decisions_by_decider_kind` (the last 14 days' decisions, reversed ones too, counted by decider). A store that cannot answer fails the whole call |
| `GET` | `/rollups` | Every live project's rollup at once, as the last refresh worked them out, so a page draws from one answer: `{"computed_at","rollups":[{"project_id","rollup","error"}]}`, in `GET /projects`'s order. `computed_at` is when that refresh began (unix seconds). Each `rollup` is what `GET /projects/{id}/rollup` answers; a project whose rollup failed has `rollup` null and that route's error, word for word, in `error`, and the others still answer. The server refreshes every `projects.rollup_refresh_interval` (default 5m; 0 for never) and once at start; with nothing worked out yet, the call waits for a refresh. `?fresh=true` answers only after a refresh this call started or joined: refreshes asked for while one runs share it, and a caller that leaves does not stop it. A failure to list the projects fails the call and keeps the last answer |
| `GET` | `/projects/{id}/activity` | What happened, newest first, worked out on request: `{"since":…,"events":[ActivityEvent…]}`. `?days=` 1–90, default 14. `kind` is one of `/vocabulary`'s `activity_kinds` — field changes, links added (sessions filed, notes and next steps linked), commits on each repo's default branch (first parents, with the session work-graph-store saw make it), deploys, pull requests opened, merged and closed, todos completed, suggestions accepted and dismissed, goals created (`goal_created`), goals that changed state (`goal_state_changed`, with `field` `state`, `old_value` and `new_value`) and things linked to a goal (`goal_link_added`), the last three with `goal_id`, and decisions recorded and reversed (`decision_recorded`, `decision_reversed`, with `decision_id`, `decider_kind`, the question as `label` and the answer as `new_value`) — and says which other fields are set. A store that cannot answer fails the whole call |
| `POST` | `/projects/{id}/next-steps` | `{"title" (required),"body","priority","created_by"}`: makes a noteboard todo tagged `next-step` and links it to the project. **201** with a `LinkedNote` |
| `GET` | `/projects/{id}/suggestions` | `{"suggestions":[…]}` oldest first; `?status=` `proposed`, `accepted`, `dismissed` or `superseded` |
| `POST` | `/projects/{id}/suggestions` | `{"requested_by"}`: asks a model for up to 5 next steps, stores them as `proposed` and supersedes the undecided ones before. **201** `{"suggestions":[…]}`; **502** when no model answers or the answer does not fit |
| `POST` | `/suggestions/{id}/accept` | `{"decided_by","priority"}`: makes the suggestion a next step. **200** `{"suggestion","note"}`; **409** when already decided |
| `POST` | `/suggestions/{id}/dismiss` | `{"decided_by"}`. **200**; **409** when already decided |
| `GET` | `/projects/{id}/goals` | `{"goals":[…]}` of one project, parents before their children, the more urgent sibling first. `?state=` narrows to one state; without it, every state but `dismissed` |
| `POST` | `/projects/{id}/goals` | `statement` (required), `done_when`, `parent_goal_id`, `state` (`open` default, or `proposed`), `priority`, `target_at`, `created_by`. **201**. **400** for an archived project; **404** for an unknown one |
| `GET` | `/goals` | `{"goals":[…]}` of every project, each project's together in the same order. Query: `state` (as above), `project_id` |
| `GET` | `/goals/{id}` | One goal |
| `PATCH` | `/goals/{id}` | Any of `statement`, `done_when`, `parent_goal_id` (`""` moves it to the top), `priority`, `target_at`, `state`, plus `closed_because` and `changed_by`. A state move the rules below do not allow is **409**. Every change is recorded |
| `GET` | `/goals/{id}/changes` | `{"changes":[{"goal_id","field","old_value","new_value","changed_by","changed_at"}]}`, oldest first |
| `GET` | `/goals/{id}/links` | `{"links":[…]}` what serves the goal; `?entity_type=` narrows |
| `POST` | `/goals/{id}/links` | `{"entity_type":…,"entity_ref":…,"note":…,"created_by":…}`, `entity_type` `note` or `session`. The ref is checked with its own store first, as a project link is: **400** when that store has no such thing, **502** when it cannot answer, **409** when it already serves the goal. **201** |
| `DELETE` | `/goals/{id}/links/{link_id}` | **204** |
| `GET` | `/goal-links?entity_type=…&entity_ref=…` | Reverse lookup: which goals this serves. `entity_type` is required; without `entity_ref` it lists every goal link of that type |
| `GET` | `/decisions` | `{"decisions":[…]}` newest first by `decided_at`. Query: `session_id`, `project_id` (decisions made for the project or one of its goals, or in a session filed under it or serving one of its goals), `include_sub_projects=true` (with `project_id`; archived sub-projects too), `goal_id`, `decider_kind` or `decided_by_an_orchestrator=true`, `state` (`stands`, `reversed`), `since` (unix seconds), `limit` (default 200, at most 1000) |
| `POST` | `/decisions` | `question` and `answer` (required), `why`, `decider_kind` (`person`, `orchestrator`, `project_orchestrator`; required), `decided_by` (a principal for a person, the deciding session for an orchestrator, where it is required), at least one of `session_id`, `project_id` and `goal_id`, `source_type` and `source_ref` (together: `signal` or `loose_end` and this server's id for it), `decided_at` (unix seconds; default now), `recorded_by`. The session and the decider are checked with their own stores first. A goal's decision is filed under the goal's project. **201**; **409** when another decision already cites the source |
| `POST` | `/decisions/capture/run` | `{"since_days"}`, optional (default the last 48 hours; at most 365 days): one pass that records each question signal answered and each loose end a person answered in this server as a `person` decision citing it, once. **200** with `since`, `answered_signals`, `answered_loose_ends`, `already_recorded` and `recorded`; **502** when the signals or briefs cannot be read; **409** while another pass runs |
| `GET` | `/decisions/{id}` | One decision |
| `POST` | `/decisions/{id}/reverse` | `{"reversed_by","because"}`, both required: marks a decision `reversed`; it stays on the log. **409** when already reversed |
| `GET` | `/session-filings` | `{"session_filings":[…]}` newest first: what the session filer concluded about each chat it judged. Query: `status` (`filed`, `proposed`, `accepted`, `dismissed`, `superseded`, `nothing_to_file`, `left_as_filed`), `session_id`, `project_id` (the project picked or filed under), `limit`. `?status=proposed` is the chats no project covers |
| `GET` | `/session-filings/sessions-with-nothing-to-file` | `{"session_ids":[…]}`: the chats whose newest filing is `nothing_to_file`, but not one judged from its first message alone |
| `POST` | `/session-filings/run` | `{"since_days","limit","judged_before"}`, all optional: one filing pass over the chats llm-bridge-server changed in the window (default the last 48 hours; at most 365 days), judging at most `limit` sessions (default 20), two at once; with `judged_before` (unix seconds) also every chat whose newest filing is older. **200** with a report: `since`, `chat_sessions`, `filed_by_others`, `already_judged` (by status), `skipped` (by reason), `waiting_for_a_brief`, `judged` (the filings made), `failed` and `remaining`. **502** with the same report when it could not judge some session; **409** while another pass runs |
| `POST` | `/session-filings/{id}/accept` | `{"decided_by","project_id"}`: files the session of a `proposed` filing, or confirms or moves the session of a `filed` one, as a person's decision. `project_id` defaults to the one the filing picked and is required when it picked none; an area is 400. **200** `{"session_filing","link"}`; **409** when already decided, judged again since, or moved since |
| `POST` | `/session-filings/{id}/dismiss` | `{"decided_by"}`: leaves the session unfiled, removing the filer's own link; the filer does not ask again unless its goal changes. **200**; **409** as for accept |
| `GET` | `/session-teams` | `{"teams":[{"lead","opening_request","members"}],"questions":[…],"finished_session_ids":[…],"last_pass"}`: every team now, worked out on request. With `?lead_session_id=`, that lead's alone, whether or not it still makes a team, and as far back as the lead goes; **404** for an unknown session |
| `POST` | `/session-teams/decisions` | `{"session_id","lead_session_id","answer","decided_by"}`: a person's word. `part_of` puts the chat under that lead, `not_part_of` rules that lead out, `not_finished` (no lead) keeps the chat in the list though a model judged it done, and `withdrawn` takes back the last answer about the same pair. **201** with the decision; **404** for an unknown session |
| `POST` | `/session-teams/run` | One look at every open chat by a model now. **200** with the pass; **204** when no chat is open; **409** while one looks; **502** when the model did not answer as asked, and then nothing it said is kept |
| `GET` | `/person-responses` | `{"person_responses":[…],"summary_kinds":{kind: count},"reader":{"read_through_event_id","first_sender_stamped_event_id","updated_at"}}`, newest first: the messages people wrote in their own chats. Query: `session_id`, `project_id` (the chats filed under it), `sender_principal_id`, `summary_kind`, `before_event_id` (to page), `limit` (1–1000, default 100) |
| `POST` | `/person-responses/run` | `{"read_again_from_event_id"}`, optional: one recording pass over the session log, then one summary pass; with the field, the recorder first moves back to that event and reads the log again from there, recording only what it had not (400 for an event past where it has read). **200** `{"recorder":{…},"summarizer":{…}}`; **502** with the same report when a summary call failed; **409** while a pass runs |
| `POST` | `/person-responses/session-written` | `{"person_response_ids":[…],"session_written","reason","written_by_session_id"?,"marked_by"}`: marks responses another session's agent wrote, or with `session_written` false takes the mark back. A named writer also makes each one a message between sessions, which session teams read. **200** `{"changed","marked"}`; **400** for a mark with no reason or `marked_by`; **404** when an id names no response, and then nothing is marked. A marked response stays in the table, and every read of responses, the project context included, leaves it out |
| `GET` | `/sessions/{session_id}/context` | `{"session_id","principal_id","enabled","context":{"text","projects":[{"project_id","project_name","chats","messages","left_out"}]}}`: the project context the chat is given at its harness's next start |
| `GET` | `/digest` | Every live project's rollup as `text/plain` for an agent: one block each, children indented under their parent. Under a project, one line per open goal (id, statement, done check, target date, linked todos open and done), a child goal indented under its parent, and the proposed goals as a count, then the last 14 days' decisions counted by decider |

## What a project owns

`entity_type` is one of `repo` (repo-store's numeric id), `board` (kanban-store
board uuid), `scheduler_job` (scheduler job id), `service` (healthcheck check
name), `principal` (principal-store id), `note` (noteboard item uuid) and
`session` (llm-bridge-server session id: a chat about the project, or a worker
on it, filed because no card or branch ties it there already). One thing may
belong to several projects.

## Goals

A goal is something a project wants that finishes; a sub-project is a lasting
area with its own repos. A goal has a `statement` (one sentence: what is
wanted), `done_when` (how anyone can tell it is reached; may be empty), a
`priority` (a whole number, as noteboard's for a todo: a higher number is more
urgent, 0 by default), a `target_at` (unix seconds, 0 for no date) and an
optional `parent_goal_id`, which must name a goal of the same project and
never the goal itself or one below it (400).

`state` is one of `/vocabulary`'s `goal_states`:

| From | May become | Meaning of the move |
|---|---|---|
| `proposed` | `open`, `dismissed` | A model or an agent suggested the goal; a person accepts it or turns it down |
| `open` | `reached`, `dropped` | The goal was met, or given up |
| `reached`, `dropped` | `open` | Reopened |
| `dismissed` | nothing | A proposal turned down stays turned down |

A move to `reached`, `dropped` or `dismissed` needs `closed_because` and
`changed_by` (400 without either) and sets `closed_by`, `closed_at` and
`closed_because`; a reopen clears the three. `closed_because` with no such
move is 400. A goal is never deleted and never moves to another project.

What serves a goal is a link (`/goals/{id}/links`) to a noteboard item,
usually a todo that is a step toward it, or to a session working on it. One
thing may serve several goals. A goal link does not file its session or note
under the project; that is still a project link.

## Areas

An **area** is a project with `takes_chats` false: it groups others and takes no
chats of its own. A session link to one is 400, the filer never offers it, and it
gives no chat any project context. It can own everything else a project can. A
project's `chat_scope` is what a chat must be about to be filed there, as the
filer is told it; empty, the filer is told the `goal`, which is often narrower
than the chats that belong with it.

## Session filings

The session filer files chats by itself: a link whose `created_by` is
`project-store session filer` is one it made, and its `note` ends with the id of
the filing (`session_filing_000001`) that holds the evidence. It judges a chat
from what the person wrote in it, with llm-bridge-server's brief when there is
one, never from the chat's name alone. A filing records:

- `evidence`: `messages`, `messages_and_brief`, `brief` (no message recorded as a
  person's), `first_message`, or `none`; `name` only on filings from before the
  filer read messages. `person_message_count` is how many the person had written.
- the `goal` judged and the `repo_store_ids` the session moved refs in.
- the `project_id` the model picked (`""` when none covers the chat), its
  `confidence` from 0 to 1, the `runner_up_project_id` it would have picked next,
  `why`, and the `model`.
- `chat_kind`: what the person wanted done, one of `build`, `fix`, `ask`,
  `find_out`, `operate`, `decide`, `errand` and `create` (`chat_kinds` of
  `GET /vocabulary` says what each means).
- `status`. `filed`: the chat went under the best guess at once, and `unsure` is
  true when its odds were under the server's
  `projects.session_filer.unsure_below_confidence`. `proposed`: no project covers
  the chat, and a person decides. `nothing_to_file`: a test message, a bare
  greeting, a chat no person wrote in, or one run of a test, which is a chat whose
  only message is also the only message of four or more other chats from the same
  two days (found without a model). `left_as_filed`: someone else had filed
  the chat, so the filer recorded its own pick and the kind and changed no link.
  `accepted` and `dismissed` are a person's decisions, and `superseded` is a
  proposal a later judgment or a direct filing replaced.

The filer's own link always says what its newest judgment says: when it files the
chat elsewhere, or finds no home or nothing to file, its earlier link goes. A link
anyone else made stands. A person decides on a `proposed` or `filed` filing with
`/accept` (with `project_id` to move it; the link is theirs from then on) or
`/dismiss` (the filer's link goes). A decided filing, one judged again since and
one whose link is gone are 409. The filer never judges a decided chat again
because time passed, only when its goal changes.

Each session link in `GET /links` and `GET /projects/{id}/links` carries
`session_judgment`, from the session's newest filing: the filing's id, evidence,
confidence, runner-up and `chat_kind`, and `unsure`, true while that very link is
a guess nobody has decided on. `GET /session-filings/sessions-with-nothing-to-file`
lists the ids of the chats to fold away; one judged from its first message alone
is not among them.

A chat is judged again when its goal changes, when it was judged without a brief
and has one now, when the filing was a guess or found nothing and the person has
since written as much again, and, for a proposal, when a project is made.
`POST /session-filings/run {"since_days","limit","judged_before"}` with
`judged_before` (unix seconds) judges again every chat in the window whose newest
filing is older; the same call repeated carries on where the last pass stopped.

A chat is also filed **from its first message** (`evidence` `first_message`),
before its harness first starts: llm-bridge-server asks for it when the first
message of a chat arrives, waits at most 12 seconds, and starts the harness
either way. The call names the server's `projects.first_message_filer.model_role`
(empty switches it off). A chat filed or judged already is left alone. The passes
judge such a chat again once its brief is written.

## Session teams

A team is a lead chat and the sessions under it, for a person who sets one chat
to run others. Nothing stores a team. Each session's lead is worked out from
records when it is read, and the link says which one (`basis`), the strongest
first:

1. `person`: a person said `part_of`.
2. `run_by`: the lead's agent started the session and drives it (its manager).
3. `recruited`: at least 4 of the lead's messages to the chat open by saying
   their writer manages it. A chat with 5 or more sessions of its own is a lead
   another one writes to, and is never recruited.
4. `opened_by`: the lead's agent wrote the chat's first message.
5. `started_by_button`: a button the lead offered started the chat.
6. `forked_from`: the chat is a fork of the lead.
7. `judged`: none of these, and a model was sure to at least
   `projects.session_teams.link_from_confidence`.

A lead a person ruled out (`not_part_of`) is passed over and the next basis
counts. Of a ring of claims the weakest gives way.

**Who is in a team.** It stands under the highest chat above a session that
nobody has put away. Every chat below is a member, at any depth, and so is a
session the lead itself runs. Other sessions, and a harness's own subagents, are
`helpers` of the member that runs them, counted on its row with their spend. A
team is answered when two members are still at work, or one that is a chat and
the lead had another. Sessions put away more than 14 days ago are left out, and
so are the orchestrator's home session, which has a row of its own above every
chat, and account chats with the sessions that write their replies, which are
one person's chat with the bot.

**Finished** is `put_away` (in the Archive folder), `ended` (an agent's session
whose run is over) or `judged`: a model read that the chat's work is done, nobody
has written in it since and it has been left alone for an hour. A session at work
or with an open question is never finished. `finished_session_ids` are the chats
judged so that no team holds.

**The model** looks at the whole list of open chats at once: when what the list
holds has changed since the last look, at most once every
`projects.session_teams.interval`. It gives each session a title of at most 24
characters, a role, one line of what it is doing and whether its work is done,
and a lead with its odds only where no record names one. Odds from 0.5 up to the
link's are a question (`questions`) for the chat's row. A chat keeps the name it
has, since that is what a person calls it by; the title names only the sessions
agents run. An answer that leaves out a session, or names one it was not shown,
is refused whole. `session_team_judgements` keeps a row each time the answer on a
session changes, and `session_team_passes` every look.

## A person's responses and a chat's project context

A **person's response** is one message a person typed or said in a chat of
their own, kept with a summary of the assistant's reply it answered. The
recorder reads the session log's user messages in event order, from the first
event ever recorded, on from where its last pass stopped
(`person_response_reader`), and never reads an event younger than 30 seconds,
so a write still in flight cannot land behind it. A message is kept when its
chat is top level (no manager, not a harness's subagent) and llm-bridge's
purpose registry says its purpose and origin carry a person's own words
(`msg.SessionCarriesAPersonsOwnWords`: a chat from a frontend, a voice session
from voice-intake), it is not a harness's echo, and either the server stamped
its sender (`sender_basis` `recorded`), or it carries none and is not text a
program writes, and came before the server began stamping senders or in a
purpose that receives a person's words unstamped (voice). Then its sender is
the session's principal, or, for a chat that runs as none, the server's
`projects.person_responses.owner_of_unowned_history` (empty leaves it out), and
its `sender_basis` is `inferred`. `answering_from_event_id` is the chat's
previous user message that is not an echo: the reply the message answered is
the assistant text between the two events, read back from the session log, never
copied here.

The summarizer settles each `pending` response, newest first: `opening` (the
chat's first message), `no_reply`, `verbatim` (a reply of at most 600 characters,
kept whole in `answering_summary`), or `summary`: a model asked through the
server's `projects.person_responses.summary_model_role` writes at most three
sentences, six replies a call, shown the last 12,000 characters of each. Three
failed calls leave a response `summary_failed`.

A chat's **project context** has two parts for each project the chat is filed
under. The first is what the project is for: its goal, when it is done, what
belongs in it, the project above it with that one's goal, and its repos. The
second is what the person the chat runs as wrote in the project's other chats
(the project itself, not its sub-projects), oldest first, each message after
what it answered, grouped by chat. One person's words never reach another
person's chat, and a chat that runs as no principal gets neither part. An area
gives neither. An `unsure` filing gives the chat the first part only, called a
guess with its odds, and neither gives nor receives any messages until it is
confirmed or judged again. A message over 6,000 characters is cut
with a note saying so, and when the messages are over the server's
`projects.context.maximum_characters`, the oldest messages are left out and the
context says how many. llm-bridge-server adds it to the chat's system prompt at
every start of its harness while `projects.context.enabled` is on, so a chat
filed from its first message has it in its first reply, and a chat filed later
has it from its next start.

A **card** is not linked here. kanban-store holds card links, so a card joins a
project with `POST …/kanban/api/cards/{card_id}/links
{"entity_type":"project","entity_ref":"project_000001"}`, and the rollup reads
them back from kanban-store's reverse lookup.

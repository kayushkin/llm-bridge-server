# Session review

Finished chats teach the next ones only if someone reads them. The session
review reads each finished chat turn by the evidence it left, counts the
failures that recur across chats, drafts one change for each, and checks
whether an applied change made its failure rarer. It proposes and measures. It
never changes a prompt, a skill or code itself: a person accepts or dismisses
every proposal and makes the change.

The design came from a one-off study of four weeks of chats (note
`c2f4c55a-5565-4fd5-99d6-6147e82b3f37`). The largest group of failures was the
assistant saying something was done or live without checking. Most of the
evidence for it was already written down by the brief pass, as problems a turn
noticed and dropped, and nothing read it across chats. The failure kinds in
`vocabulary.go` are the groups that recurred there.

## How it works

1. **Turn review, at each settled chat turn.** The session core calls
   `ReviewTurnEnd` after the brief pass, in the same goroutine, so the review
   sees the loose ends the brief pass raised at this turn end. A turn is
   reviewed when it left evidence:
   - the person's follow-up: the turn began with a message the chat's own
     principal wrote, answering an earlier turn's reply. The server's stamped
     copy of a user message carries `sender_principal_id`; automated reports and
     the harness's echo do not, so they are never taken for the person.
   - dropped problems: loose ends of kind `dropped_problem` no earlier review
     took (a failed review's loose ends are taken again).

   One `llm.completion` operation judges each piece of evidence: one failure
   kind from the vocabulary, and one sentence of reason. The review is a row in
   `turn_reviews`, one per result event, and is settled from the operation's
   receipt when it is next read. A verdict that skips a piece of evidence,
   judges one it was not shown, or names a kind off the vocabulary fails the
   review: no finding stands on a partial answer.
2. **Review run, on demand or from a scheduler job.** `POST
   /session-review/runs` settles the reviews still waiting, counts the findings
   of turns that ended in the window (default 28 days) by failure kind and by
   distinct chat, and records the groups. The grouping is a count, not a
   model's judgement.
3. **Proposals.** For each kind found in at least three chats (none and other
   never count), and with no proposal still standing for it, the run drafts one
   change proposal, at most three a run, the most chats first. The draft is
   another `llm.completion` operation, shown the counts and the reviewer's
   reasons, never the chats' own text. It names a fix kind (a check in code
   first, prompt text last, a removal counted as a result), a target, and how a
   later count would show whether it worked. A proposal stands, and blocks a
   second one for its kind, while it is drafting, proposed or accepted, and for
   the whole later-check window after it is applied.
4. **Decisions.** Only a person under their own sign-in accepts or dismisses a
   proposal (`403 person_required` for the internal service acting as nobody,
   any session's agent, a connected server, a principal that is not a person,
   and a disabled one). A dismissal needs a reason. After making the change,
   anyone allowed on the route records it with `change_ref` (a commit as
   `repo@sha`, a prompt section's id, a skill's id).
5. **Later check, at each read of an applied proposal.** It compares the share
   of chats with the failure in the 14 days before `applied_at` and the 14 days
   after, by a one-sided Fisher exact test at 0.05. Chats in a window are the
   chats with at least one brief revision in it. Verdicts: `too_early`,
   `no_baseline` (turn reviews did not cover the whole window before),
   `too_few_chats` (under 10 in a window), `cut`, `worse`, `no_clear_change`. A
   change succeeded on `cut`; a prompt removal succeeded unless `worse`.

## Settings

All three are stored behavior settings, read at each use, empty by default.

- `session_review.turn_model_role`: the role that reviews turns. Empty: no
  turn is reviewed.
- `session_review.proposal_model_role`: the role that drafts proposals. Empty:
  a run groups and drafts nothing.
- `session_review.organization_id`: the principal-store group the operations
  are charged to. Empty: no model is called.

Every call is an operation with a correlation id starting
`session-review-turn:` or `session-review-proposal:`, so eval-store can import
them as cases (`POST /evaluations/suites/{id}/cases/import-operations` with
`correlation_id_prefix`) and judge which model does each job best. The review
does not judge models itself.

## Routes

All are operator routes (`internal/server/session_review_routes.go`; rules in
`internal/server/routeaccess/session_review_route_rules.go`):

| Route | What |
|---|---|
| `GET /session-review/vocabulary` | failure kinds and fix kinds |
| `GET /session-review/turn-reviews?session_id=&state=&limit=` | reviews with findings, after settling |
| `GET /session-review/turn-reviews/{id}` | one review |
| `POST /session-review/runs {"window_days"}` | run a review; 201 |
| `GET /session-review/runs?limit=` | runs with their groups |
| `GET /session-review/runs/{id}` | one run with each group's findings |
| `GET /session-review/proposals?state=&failure_kind=&limit=` | proposals, drafts settled, later checks worked out |
| `GET /session-review/proposals/{id}` | one proposal |
| `POST /session-review/proposals/{id}/accept {"note"}` | a person accepts |
| `POST /session-review/proposals/{id}/dismiss {"reason"}` | a person dismisses |
| `POST /session-review/proposals/{id}/applied {"change_ref","applied_at"}` | record the change made |

## Records

Module `session_review` (schema and role `session_review_module`). Ids are
prefix and number: `turn_review_000001`, `session_review_run_000001`,
`failure_group_000001`, `change_proposal_000001`. Findings hold the reviewer's
reason, which describes a chat in the reviewer's words; like the briefs, they
are the operator's own records and stay in the database.

## Not built yet

- A page to read and decide proposals. Today they are read and decided through
  the routes.
- reference-store types for the four ids, so they show as chips.
- Grouping repeated failed tool calls across chats, which the study also
  found; the session log holds them as `tool_result` events with `is_error`.

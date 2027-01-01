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
   `repo@sha`, a prompt section's id, a skill's id). Which decisions a state
   allows is one list, `ProposalDecisionRules`: the store's writes and the 409
   read it, and every proposal answers it as `allowed_decisions`. An
   acceptance stays on record when an accepted proposal is later dismissed.
5. **Later check, at each read of an applied proposal.** It compares the share
   of chats with the failure in the 14 days before `applied_at` and the 14 days
   after, by a one-sided Fisher exact test at 0.05. Chats in a window are the
   chats with at least one brief revision in it. Verdicts: `too_early`,
   `no_baseline` (turn reviews did not cover the whole window before),
   `too_few_chats` (under 10 in a window), `cut`, `worse`, `no_clear_change`. A
   change succeeded on `cut`; a prompt removal succeeded unless `worse`.

## Where the time went

The second half of the review asks where sessions spent their time, to find
the one build, test or deploy command of one repository that is worth making
faster, and stretches where nothing happened. It reads timing alone: the same evidence never includes a
tool's output.

1. **Profiles, a pass a minute** (`time_profiler.go`). A session is profiled
   once it changed and has been quiet five minutes; one that keeps working is
   profiled again at most hourly. Each pass looks back six hours, and once a
   day over 90 days. The profiler reads a session's `session_status` events
   (state, reason, the tools and subagents in flight), its `tool_call` events
   (tool, command, description, `run_in_background`, `timeout`) and the task
   notices in its user messages, never a `tool_result`. It keeps, per session:
   time in each state by UTC day; foreground time (the session
   waited on a call, each moment counted once, for the call in flight that
   started first) and background time by step kind; every step of 5 seconds
   or more; and silences, ten minutes or more with no event in
   `model_generating` or `compacting`. A profile is replaced whole when the
   session is read again, and never deleted. Harness subagents are left out,
   because their parent's profile counts the wait for them, and so are
   sessions with no status events.
2. **Sorting and naming steps** (`time_vocabulary.go`, served by the
   vocabulary, and `command_name.go`). The
   first step rule that matches decides a call's kind: waiting, test, build,
   deploy, render, subagent, file tool. A shell command no rule matches is
   `unsorted`, and the time table shows it as such; any other tool is
   `other_tool`. A test, build, deploy or render also gets its command's name
   in a person's words: `go test ./internal/server`, `scripts/check.sh`,
   `cargo build -p client`. The name leaves out folders, filters, flags and
   output handling, looks inside `bash -c`, `ssh` and a script that was handed
   a command, and never takes a file that is only read for one that ran. A
   step counts for the repository its command names (a path
   under a machine's reported copy of it), else the one the session's last
   command named, else its working folder's.
3. **The time table**, `GET /session-review/time?window_days=7` (whole UTC
   days, 1 to 90): coverage, states, foreground and background by kind, each
   repository and machine, and the longest steps.
4. **Wasted time, grouped by each review run** (`time_waste.go`), over the
   run's window. Three kinds are counted per command of a repository, and only
   these can earn a proposal:
   - `slow_step`: the time a test, build, deploy or render command took;
   - `rerun_without_change`: a command run again with no edit seen between;
   - `cut_off_at_time_limit`: a foreground call that ended at its tool's time
     limit.

   Three are counted and shown, and never earn one, since a count with no
   command behind it only ever led to general advice:
   - `waiting_loop`: foreground time spent waiting, by repository;
   - `machine_contention`: stretches where two or more sessions ran heavy
     steps on one machine at once, by machine;
   - `silent_turn`: silences, by harness.

   A group is kept when one session lost five minutes to it. A command earns a
   proposal when it cost one hour across three sessions that each lost five
   minutes. A command's steps each count at their whole length, so two that
   ran side by side count twice.
5. **Investigation** (`investigation.go`). A run opens at most three time
   proposals, the costliest first, in state `drafting`, and calls no model for
   them: counts say that a command is slow and never why. An agent reads each
   one (`GET /session-review/proposals?state=drafting`) and its group's
   evidence in the run, reads the command's scripts, times their parts, and
   files one of two answers:
   - `POST …/{id}/draft`: the change, the file or script it goes in, and a
     measurement: seconds now, over how many runs, seconds expected, and how
     both were found. The route refuses a draft without them.
   - `POST …/{id}/no-change`: what was measured and why no change is worth
     making. The proposal ends as `draft_failed` with code `no_change_found`.

   A proposal nobody investigates in three days fails as `not_investigated`.
   A proposal stands for its key, and blocks a second one, while it is
   drafting, proposed or accepted and for 15 days after it is applied; a
   dismissed one rests 28 days. Fix kinds include `pipeline_change`, a change
   to a build, test or deploy script. The review starts no agent itself: a
   scheduler job that runs after the review does.
6. **Later check of an applied time proposal**, at each read. It compares the
   14 whole UTC days before the applied day with the 14 after it: step
   lengths for a slow command, each session's share of the measured time for the
   other kinds. A one-sided Mann–Whitney test at 0.05 decides. Verdicts:
   `too_early`, `no_baseline` (profiles did not cover the whole window
   before), `too_few_samples` (under 10 in a window), `cut`, `worse` and
   `no_clear_change`.

What the profile cannot see:
- A step a session runs on another machine over ssh counts on the session's
  own machine.
- The parts of a command: only its whole length. Finding the slow part is the
  investigation's work.
- A command that names no repository folder counts for the last one named,
  else the working folder's.
- A path written from `~` resolves only when a machine's repositories folder
  sits directly in its home folder.
- A rerun is judged by no edit seen: a shell command can change files in ways
  no rule catches.
- A cut-off is inferred from how close a call's end came to its limit.

## Settings

All four are stored behavior settings, read at each use. The three model
settings are empty by default.

- `session_review.turn_model_role`: the role that reviews turns. Empty: no
  turn is reviewed.
- `session_review.proposal_model_role`: the role that drafts failure
  proposals. Empty: a run groups failures and drafts nothing for them. Time
  proposals need no role.
- `session_review.organization_id`: the principal-store group the operations
  are charged to. Empty: no model is called.
- `session_review.time_profiles.enabled`: whether the profiler runs, on by
  default. It calls no model. Off, the profiles already kept still read.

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
| `GET /session-review/vocabulary` | failure kinds, fix kinds, step kinds and rules, waste kinds and their bars, profile exclusions |
| `GET /session-review/time?window_days=` | where profiled sessions' time went, by repository and machine |
| `GET /session-review/turn-reviews?session_id=&state=&limit=` | reviews with findings, after settling |
| `GET /session-review/turn-reviews/{id}` | one review |
| `POST /session-review/runs {"window_days"}` | run a review; 201 |
| `GET /session-review/runs?limit=` | runs with their failure and time waste groups |
| `GET /session-review/runs/{id}` | one run with each failure group's findings and each time waste group's evidence |
| `GET /session-review/proposals?state=&failure_kind=&waste_kind=&limit=` | proposals, drafts settled, later checks worked out |
| `GET /session-review/proposals/{id}` | one proposal |
| `POST /session-review/proposals/{id}/draft {"fix_kind","title","target","body","measurement"}` | file the investigated draft of a time proposal |
| `POST /session-review/proposals/{id}/no-change {"reason"}` | close a time proposal whose investigation found no change |
| `POST /session-review/proposals/{id}/accept {"note"}` | a person accepts |
| `POST /session-review/proposals/{id}/dismiss {"reason"}` | a person dismisses |
| `POST /session-review/proposals/{id}/applied {"change_ref","applied_at"}` | record the change made |

## Records

Module `session_review` (schema and role `session_review_module`). Ids are
prefix and number: `turn_review_000001`, `session_review_run_000001`,
`failure_group_000001`, `time_waste_group_000001`, `change_proposal_000001`.
Time profiles live in `session_time_profiles`, `session_time_slices`,
`session_time_steps` and `session_time_silences`, keyed by session id;
`repository_folders_seen` keeps every folder a machine reported as a copy of a
repository, so a step in a worktree removed since still finds its repository.
A step's label is its call's description, or the first line of its command
with secrets and long opaque strings cut out. Findings hold the reviewer's
reason, which describes a chat in the reviewer's words; like the briefs, they
are the operator's own records and stay in the database.

## Not built yet

- reference-store types for the five ids, so they show as chips.
- Grouping repeated failed tool calls across chats, which the study also
  found; the session log holds them as `tool_result` events with `is_error`.

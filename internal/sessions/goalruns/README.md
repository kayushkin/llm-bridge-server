# Goal runs

A goal run keeps one session working toward an objective. At each turn end a
model (the checker, role from the stored setting
`goal_runs.checker_model_role`, default `balanced`) reads the agent's last
message and answers four questions: is everything done, does work remain, does
the agent need the person, and does it ask the person anything. The run then
sends the agent back to work, stops for the person, or finishes.

The record is `msg.GoalRun` in llm-bridge (`msg/goal_run.go`), ids
`goal_run_000001`, with one `msg.GoalRunCheck` per check
(`goal_run_check_000001`). Tables `goal_runs` and `goal_run_checks` are in
`bridge_core` (migration 0005). A session holds at most one run that has not
ended (`complete` or `stopped`).

## Persistence levels

| Level | Sends back at most | Stops for the person | After the objective is met |
| --- | --- | --- | --- |
| `careful` | 3 times | at the first need or question | finishes |
| `steady` | 10 times | after 2 checks in a row that need the person | finishes |
| `push` | 30 times | after 3 checks in a row that need the person | makes one more pass, then finishes |

Below the stopping point the agent is told to pick a sensible default, note it
and go on. These numbers are first guesses (`persistence.go`).

## Limits

Every run has a spending limit in US dollars (required), a limit on how many
times it sends the agent back (the level's number unless the request names
one) and an optional limit in minutes. Spend is the session's own spend since
the run started. **The limits are checked between turns**, so one turn can go
past the spending limit. At 80% of it the person gets one warning. A run that
hits a limit becomes `limit_reached` and resumes only after the limit is
raised (409 `limit_still_reached` otherwise).

## Routes

- `POST /sessions/{id}/goal-runs` starts a run (`msg.StartGoalRunRequest`);
  `project_goal_id` links it to an open project goal and files the session
  under that goal.
- `GET /sessions/{id}/goal-runs` lists a session's runs.
- `PATCH /sessions/{id}/goal-runs/{goal_run_id}` changes the objective, the level or the
  limits (`msg.UpdateGoalRunRequest`).
- `POST …/pause`, `…/resume {"note"}`, `…/stop`, `…/mark-undone {"note"}`.
- `GET /goal-runs?session_id=&state=&project_goal_id=` (`project_goal_id` may
  repeat) and `GET /goal-runs/{goal_run_id}`.

## Ends

- **complete**: the run marks its project goal reached and sends the person a
  signal (source `goal_run`, `request_id` the run's id) with the agent's
  report. The person may mark the run undone with a note: the run becomes
  active again, the project goal opens again, and the agent goes back to work
  with the note.
- **blocked**: the agent needs the person, the turn ended in an error, or the
  check failed. The person gets a warning signal and resumes with a note.
- **paused**: the session was stopped, or the person paused the run.
- **limit_reached** and **stopped** as above.

A turn the person starts while a run is active is checked like any other.

## In the chat

bridge-ui draws a run in two places. The project page's Goals panel
(`ProjectGoals.tsx`) lists each project goal with the runs that serve it, adds
goals, and starts a run in a new chat filed under the project. The session
shows its own run above the composer (`GoalRunStrip.tsx`), with pause, resume,
stop, mark undone and limit changes, and reads it again every 15 seconds while
the run is open, since the server sends no event for a run's changes. The
project page reads its goals and runs when it opens and after each change.

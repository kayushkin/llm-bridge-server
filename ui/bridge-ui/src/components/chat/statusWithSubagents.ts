import { isRunningState, type SessionSummary } from '@kayushkin/chat-core'

// What a session's status dot draws once its subagent SESSIONS are counted.
//
// The server's `background_tasks_running` covers subagents the harness runs inside its
// own process (Claude Code's Task tool, a backgrounded shell): the harness reports
// them and the server settles the turn to that state instead of `idle`. A delegate
// started with `bridge-agent` is a different thing — a session of its own, joined to
// its parent only by `managerSessionId` — and no harness reports it. So a parent that
// backgrounds its `bridge-agent` calls and ends its turn settles to plain `idle` while
// its delegates work, and a dot that read only the parent's own state said nothing was
// happening under a row with three delegates running.
//
// This draws that parent the way the server draws the in-process case. It changes
// what the dot SHOWS, never the session's state: the label still names the parent's
// own state first, and every other reader of `state` is untouched.

/** How many of these sessions are in the middle of a turn. */
export function countRunningSessions(sessions: readonly SessionSummary[]): number {
  let running = 0
  for (const session of sessions) if (isRunningState(session.state)) running++
  return running
}

/** The state to draw for a session whose own state is `ownState` and which has
 *  `runningSubagentCount` subagent sessions in the middle of a turn.
 *
 *  Only `idle` is redrawn, the one state the server's own rule replaces for
 *  in-process subagents and that says "nothing is happening". A running parent already
 *  shows work; a parent waiting on a person keeps its question marker, because the
 *  operator answering it is what moves the work on; and `error`, `aborted` or
 *  `completed` stay what they are, because hiding a failure behind its children's
 *  progress would be the dot lying the other way. */
export function statusDotStateWithSubagents(ownState: string, runningSubagentCount: number): string {
  return ownState === 'idle' && runningSubagentCount > 0 ? 'background_tasks_running' : ownState
}

/** The words for the extra fact, or '' when there is none: "3 subagents working". */
export function runningSubagentsText(runningSubagentCount: number): string {
  if (runningSubagentCount <= 0) return ''
  return `${runningSubagentCount} subagent${runningSubagentCount === 1 ? '' : 's'} working`
}

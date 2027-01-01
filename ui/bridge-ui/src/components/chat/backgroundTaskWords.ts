import type { SessionStatusSubagent } from '@kayushkin/chat-core'
import {
  TaskTypeLocalAgent,
  TaskTypeLocalBash,
  TaskTypeLocalWorkflow,
  TaskTypeRemoteAgent,
} from '@kayushkin/llm-bridge-types'

// The words for what a session still has running once its turn is over: which task, for
// how long, and whether it is an agent or a shell command. Pure, and the only place
// they are chosen, so the status line, the chip beside it, the header's dot and the
// sidebar's say the same thing.
//
// The wire calls every one of these a "subagent" (`SessionStatus.subagents`), because a
// harness reports them all through one list. A backgrounded shell command is not an
// agent, and on most sessions it is what is running, so nothing drawn for a person may
// call it one.

export type BackgroundTask = SessionStatusSubagent

/** `task` is a kind this page does not know: a harness that reports a new one is not
 *  guessed to mean an agent, the server's own rule (`msg.TaskTypeIsAgent`). */
export type BackgroundTaskKind = 'agent' | 'command' | 'task'

const AGENT_TASK_TYPES: ReadonlySet<string> = new Set([
  TaskTypeLocalAgent,
  TaskTypeLocalWorkflow,
  TaskTypeRemoteAgent,
])

export function backgroundTaskKind(task: BackgroundTask): BackgroundTaskKind {
  if (task.task_type === TaskTypeLocalBash) return 'command'
  // A role or a session of its own is only ever given to an agent, and a harness may
  // send either without a task type.
  if (AGENT_TASK_TYPES.has(task.task_type ?? '') || task.subagent_type || task.session_id) return 'agent'
  return 'task'
}

/** The kind in words, with an agent's role when the harness gave one: "command",
 *  "Explore agent". */
export function backgroundTaskKindText(task: BackgroundTask): string {
  const kind = backgroundTaskKind(task)
  return kind === 'agent' && task.subagent_type ? `${task.subagent_type} agent` : kind
}

/** The task's own description on one line. An agent writes one for most commands; for
 *  the rest the harness sends the command itself, line breaks and all. A task with
 *  neither is named by its kind. */
export function backgroundTaskName(task: BackgroundTask): string {
  return task.description?.replace(/\s+/g, ' ').trim() || `unnamed ${backgroundTaskKindText(task)}`
}

/** How many run, by kind, agents first: "2 agents · 1 command". '' for none. */
export function backgroundTaskCountText(tasks: readonly BackgroundTask[]): string {
  const counts: Record<BackgroundTaskKind, number> = { agent: 0, command: 0, task: 0 }
  for (const task of tasks) counts[backgroundTaskKind(task)]++
  return (['agent', 'command', 'task'] as const)
    .filter((kind) => counts[kind] > 0)
    .map((kind) => `${counts[kind]} ${kind}${counts[kind] === 1 ? '' : 's'}`)
    .join(' · ')
}

/** The order the line names them in: the newest first, as a running turn names its
 *  newest tool call. The newest is the one the turn ended on, where an old one is often
 *  a server somebody left up. */
export function newestBackgroundTasksFirst(tasks: readonly BackgroundTask[]): BackgroundTask[] {
  return [...tasks].sort((a, b) => Date.parse(b.started_at) - Date.parse(a.started_at))
}

/** Time since an RFC3339 timestamp to the minute, for a line that is read at a glance:
 *  `<1m`, `10m`, `1h 12m`, `2d 3h`. '' for a timestamp that is not one. */
export function elapsedInMinutes(sinceTimestamp: string, nowMs: number): string {
  const startedMs = Date.parse(sinceTimestamp)
  if (Number.isNaN(startedMs)) return ''
  const totalMinutes = Math.max(0, Math.floor((nowMs - startedMs) / 60_000))
  const days = Math.floor(totalMinutes / 1440)
  const hours = Math.floor((totalMinutes % 1440) / 60)
  const minutes = totalMinutes % 60
  if (days > 0) return `${days}d ${hours}h`
  if (hours > 0) return `${hours}h ${String(minutes).padStart(2, '0')}m`
  return minutes > 0 ? `${minutes}m` : '<1m'
}

/** How many tasks a hover label names before it counts the rest. */
const TASKS_NAMED_IN_A_LABEL = 3
/** Where a hover label cuts one name: a command sent as its own description can run to
 *  a whole script. */
const NAME_LENGTH_IN_A_LABEL = 100

/** What still runs, for a hover label: "still running: Wait for the test build · Film
 *  export · 2 more". '' when nothing does. */
export function stillRunningText(tasks: readonly BackgroundTask[] | undefined): string {
  if (!tasks?.length) return ''
  const named = newestBackgroundTasksFirst(tasks)
    .slice(0, TASKS_NAMED_IN_A_LABEL)
    .map(backgroundTaskName)
    .map((name) => (name.length > NAME_LENGTH_IN_A_LABEL ? `${name.slice(0, NAME_LENGTH_IN_A_LABEL - 1)}…` : name))
  const unnamed = tasks.length - named.length
  return `still running: ${[...named, ...(unnamed > 0 ? [`${unnamed} more`] : [])].join(' · ')}`
}

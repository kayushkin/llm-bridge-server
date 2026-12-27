// Goal runs: a session the server keeps working toward an objective, checked
// at each turn end (llm-bridge-server `internal/sessions/goalruns`). The
// project page lists each project goal's runs and starts new ones; the session
// shows its own run above the composer. Every rule the two components apply is
// here, so it has a test. The records are llm-bridge's own types.

import { ApiError, readableErrorBody } from '@kayushkin/chat-core'
import {
  GoalRunActive,
  GoalRunBlocked,
  GoalRunCareful,
  GoalRunComplete,
  GoalRunLimitReached,
  GoalRunPaused,
  GoalRunPush,
  GoalRunSteady,
  GoalRunStopped,
} from '@kayushkin/llm-bridge-types'
import type {
  GoalRun,
  GoalRunNoteRequest,
  GoalRunPersistence,
  GoalRunState,
  GoalRunView,
  StartGoalRunRequest,
  UpdateGoalRunRequest,
} from '@kayushkin/llm-bridge-types'

export type FetchFn = (input: string, init?: RequestInit) => Promise<Response>

/** The levels, in the order a person reads them, with what each means. The
 *  numbers behind them are the server's; a started run shows its own. */
export const GOAL_RUN_LEVELS: ReadonlyArray<{ value: GoalRunPersistence; label: string; meaning: string }> = [
  { value: GoalRunCareful, label: 'Careful', meaning: 'Few rounds; stops at the first question for you.' },
  { value: GoalRunSteady, label: 'Steady', meaning: 'Works on; stops when it needs you twice in a row.' },
  { value: GoalRunPush, label: 'Push', meaning: 'Many rounds, one extra pass after it is done.' },
]

export function goalRunLevelLabel(persistence: GoalRunPersistence): string {
  return GOAL_RUN_LEVELS.find((level) => level.value === persistence)?.label ?? persistence
}

const STATE_WORDS: Record<string, string> = {
  [GoalRunActive]: 'working',
  [GoalRunPaused]: 'paused',
  [GoalRunBlocked]: 'needs you',
  [GoalRunLimitReached]: 'at its limit',
  [GoalRunComplete]: 'done',
  [GoalRunStopped]: 'stopped',
}

/** A run's state in a word or two, for a chip. An unknown state shows as sent. */
export function goalRunStateWords(state: GoalRunState): string {
  return STATE_WORDS[state] ?? state
}

/** Whether the run still holds its session: only complete and stopped end it. */
export function goalRunIsOpen(run: GoalRun): boolean {
  return run.state !== GoalRunComplete && run.state !== GoalRunStopped
}

/** What a person may do to a run in its state. Each is one route. */
export interface GoalRunActions {
  pause: boolean
  resume: boolean
  stop: boolean
  markUndone: boolean
  edit: boolean
}

export function goalRunActions(run: GoalRun): GoalRunActions {
  const waiting = run.state === GoalRunPaused || run.state === GoalRunBlocked || run.state === GoalRunLimitReached
  return {
    pause: run.state === GoalRunActive,
    resume: waiting,
    stop: goalRunIsOpen(run),
    markUndone: run.state === GoalRunComplete,
    edit: run.state !== GoalRunStopped,
  }
}

/** "$1.20 of $5.00 · 2 of 10 rounds · 30 min limit" */
export function goalRunLimitsLine(run: GoalRun): string {
  const parts = [
    `$${run.spent_usd.toFixed(2)} of $${run.maximum_cost_usd.toFixed(2)}`,
    `${run.continuations_sent} of ${run.maximum_continuations} rounds`,
  ]
  if (run.maximum_duration_minutes > 0) parts.push(`${run.maximum_duration_minutes} min limit`)
  return parts.join(' · ')
}

/** The run a session shows: its open run, else its newest. Lists come newest
 *  first. */
export function runToShow(views: readonly GoalRunView[]): GoalRunView | null {
  return views.find((view) => goalRunIsOpen(view.run)) ?? views[0] ?? null
}

/** Runs grouped by the project goal they serve, each group newest first as
 *  the server listed them. */
export function runsByProjectGoal(runs: readonly GoalRun[]): Map<string, GoalRun[]> {
  const grouped = new Map<string, GoalRun[]>()
  for (const run of runs) {
    if (!run.project_goal_id) continue
    const list = grouped.get(run.project_goal_id) ?? []
    list.push(run)
    grouped.set(run.project_goal_id, list)
  }
  return grouped
}

/** Reads a limit typed into a box: a positive number, or the reason it is
 *  not one. `optional` lets an empty box mean "no change" or "the level's". */
export function parseLimit(text: string, what: string, options: { whole?: boolean; optional?: boolean } = {}): { value?: number; error?: string } {
  const trimmed = text.trim()
  if (trimmed === '') return options.optional ? {} : { error: `${what} is required` }
  const value = Number(trimmed)
  if (!Number.isFinite(value) || value <= 0) return { error: `${what} must be a number above zero` }
  if (options.whole && !Number.isInteger(value)) return { error: `${what} must be a whole number` }
  return { value }
}

// Paths. `basePath` is the bridge's own (useBridgeConfig().basePath).

export function sessionGoalRunsPath(basePath: string, sessionId: string): string {
  return `${basePath}/sessions/${encodeURIComponent(sessionId)}/goal-runs`
}

export function goalRunPath(basePath: string, run: Pick<GoalRun, 'id' | 'session_id'>): string {
  return `${sessionGoalRunsPath(basePath, run.session_id)}/${encodeURIComponent(run.id)}`
}

export function goalRunsOfProjectGoalsPath(basePath: string, projectGoalIds: readonly string[]): string {
  const query = new URLSearchParams()
  for (const id of projectGoalIds) query.append('project_goal_id', id)
  return `${basePath}/goal-runs?${query.toString()}`
}

/** A refused request throws an `ApiError`, so a reader can tell a refusal from a server that
 *  never answered (chat-core's `readRetryingUnanswered`). */
async function request<T>(fetchFn: FetchFn, path: string, what: string, init?: RequestInit): Promise<T> {
  const response = await fetchFn(path, init)
  if (!response.ok) {
    const body = await response.text()
    let message = readableErrorBody(body)
    try {
      const parsed = JSON.parse(body) as { error?: { message?: string } }
      if (parsed.error?.message) message = parsed.error.message
    } catch {
      // Not the JSON envelope: show the text as sent.
    }
    throw new ApiError({ message: `${what}: ${response.status}${message ? ` — ${message}` : ''}`, status: response.status, body, method: init?.method ?? 'GET', path })
  }
  return (await response.json()) as T
}

function jsonBody(method: string, body: unknown): RequestInit {
  return { method, headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) }
}

export async function listSessionGoalRuns(fetchFn: FetchFn, basePath: string, sessionId: string): Promise<GoalRunView[]> {
  return request<GoalRunView[]>(fetchFn, sessionGoalRunsPath(basePath, sessionId), 'read the goal runs')
}

export async function listGoalRunsOfProjectGoals(fetchFn: FetchFn, basePath: string, projectGoalIds: readonly string[]): Promise<GoalRun[]> {
  if (projectGoalIds.length === 0) return []
  return request<GoalRun[]>(fetchFn, goalRunsOfProjectGoalsPath(basePath, projectGoalIds), 'read the goal runs')
}

export async function startGoalRun(fetchFn: FetchFn, basePath: string, sessionId: string, start: StartGoalRunRequest): Promise<GoalRunView> {
  return request<GoalRunView>(fetchFn, sessionGoalRunsPath(basePath, sessionId), 'start the goal run', jsonBody('POST', start))
}

export async function updateGoalRun(fetchFn: FetchFn, basePath: string, run: GoalRun, update: UpdateGoalRunRequest): Promise<GoalRunView> {
  return request<GoalRunView>(fetchFn, goalRunPath(basePath, run), 'change the goal run', jsonBody('PATCH', update))
}

export type GoalRunChange = 'pause' | 'resume' | 'stop' | 'mark-undone'

export async function changeGoalRun(fetchFn: FetchFn, basePath: string, run: GoalRun, change: GoalRunChange, note?: string): Promise<GoalRunView> {
  const body: GoalRunNoteRequest = note && note.trim() ? { note: note.trim() } : {}
  return request<GoalRunView>(fetchFn, `${goalRunPath(basePath, run)}/${change}`, `${change.replace('-', ' ')} the goal run`, jsonBody('POST', body))
}

/** Creates a chat for a goal run: the request the composer sends for a new
 *  chat, with the target "+ New" would use. The server applies the saved
 *  per-harness defaults itself at create. */
export async function createChatForGoalRun(
  fetchFn: FetchFn,
  basePath: string,
  target: { harness: string; instanceId?: string; placeByFirstMessage?: boolean },
): Promise<string> {
  const created = await request<{ session_id: string }>(
    fetchFn,
    `${basePath}/sessions`,
    'create the chat',
    jsonBody('POST', {
      type: 'interactive',
      purpose: 'chat',
      origin: 'frontend',
      harness: target.harness,
      ...(target.instanceId ? { instance_id: target.instanceId } : {}),
      ...(target.placeByFirstMessage ? { place_by_first_message: true } : {}),
    }),
  )
  return created.session_id
}

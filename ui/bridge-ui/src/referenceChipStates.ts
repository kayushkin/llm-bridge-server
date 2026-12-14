// What a reference chip says about its record's state, in one word, and only
// when something is wrong: it failed, it is late, it waits on the reader, it is
// not where it should be, or it is gone. A record that is fine says nothing —
// working, idle, done, live, open, paused, held and archived are all silent —
// so a reply full of chips reads as prose and a word in it means "look here".
// The chip's panel still gives the whole state.

import type { ResolvedRefMatch } from '@kayushkin/chat-core'

/** How a state word is colored: `error` for failed or gone, `warning` for late
 *  or not where it should be, `needs-you` for waiting on the reader. */
export type ReferenceChipTone = 'error' | 'warning' | 'needs-you'

export interface ReferenceChipStateWord {
  word: string
  tone: ReferenceChipTone
}

/** A session: failed when its last activity ended in error, waiting on you
 *  when it has a question open for the reader or sits in a state that waits on
 *  a person. `awaitingOperator` is chat-core's `isSessionAwaitingOperator`,
 *  which is true only for the reader's own kind of session. */
export function sessionChipState(session: {
  state: string
  hasOpenQuestion: boolean
  awaitingOperator: boolean
}): ReferenceChipStateWord | null {
  if (session.hasOpenQuestion || session.awaitingOperator) return { word: 'waiting on you', tone: 'needs-you' }
  if (session.state === 'error') return { word: 'failed', tone: 'error' }
  return null
}

/** The parts of a note or todo its state reads. A stamp is an RFC 3339 time,
 *  absent or empty when the thing never happened. */
export interface NoteOrTodoForState {
  type?: string
  status?: string
  due_at?: string | null
  held_at?: string | null
  deleted_at?: string | null
}

/** A note or todo: deleted, or an open todo past its due time. A held todo is
 *  parked by its owner, so it is not late; a done or archived one is finished. */
export function noteOrTodoChipState(item: NoteOrTodoForState, nowMilliseconds: number): ReferenceChipStateWord | null {
  if (item.deleted_at) return { word: 'deleted', tone: 'error' }
  if (item.status !== 'open' || item.held_at || !item.due_at) return null
  const due = Date.parse(item.due_at)
  if (Number.isNaN(due) || due >= nowMilliseconds) return null
  return { word: 'overdue', tone: 'warning' }
}

/** How long a pushed commit may wait for a deploy before its chip says so. A
 *  commit about to be deployed stays quiet. */
export const NOT_LIVE_AFTER_SECONDS = 3600

/** What a commit chip's state reads from git activity's commit answer. A
 *  server too old to send `on_origin_default_branch` and `live_deploy` leaves
 *  them absent; `live_deploy` is null for a repo with no deploy on record. */
export interface CommitForState {
  commit: { committed_at: number; on_origin_branch: boolean }
  on_origin_default_branch?: boolean
  live_deploy?: { contains_commit?: boolean | null } | null
}

/**
 * A commit: unpushed when no branch on origin has it; not live when origin's
 * default branch has it, the repo's newest deploy does not hold it in its
 * history, and an hour has passed since it was committed.
 *
 * Only a commit on the default branch is expected to go live, so one pushed
 * to another branch says nothing. A repo with no deploy on record says
 * nothing (a library goes live inside its host), and so does an answer that
 * could not compare the commit with the deploy, or a server that does not
 * send the comparison.
 */
export function commitChipState(answer: CommitForState, nowSeconds: number): ReferenceChipStateWord | null {
  if (!answer.commit.on_origin_branch) return { word: 'unpushed', tone: 'warning' }
  if (answer.on_origin_default_branch !== true) return null
  if (answer.live_deploy?.contains_commit !== false) return null
  if (nowSeconds - answer.commit.committed_at < NOT_LIVE_AFTER_SECONDS) return null
  return { word: 'not live', tone: 'warning' }
}

function numberAt(data: unknown, field: string): number | null {
  if (data === null || typeof data !== 'object') return null
  const value = (data as Record<string, unknown>)[field]
  return typeof value === 'number' ? value : null
}

function stringAt(data: unknown, field: string): string | null {
  if (data === null || typeof data !== 'object') return null
  const value = (data as Record<string, unknown>)[field]
  return typeof value === 'string' ? value : null
}

/** A record whose store stamped it deleted: a non-zero `deleted_at` in unix
 *  seconds, or a non-empty time string. The stores here share that field. */
export function recordIsDeleted(data: unknown): boolean {
  const seconds = numberAt(data, 'deleted_at')
  if (seconds !== null) return seconds !== 0
  const stamp = stringAt(data, 'deleted_at')
  return stamp !== null && stamp !== ''
}

/** A prediction: overdue when it is still open past its due time. */
function predictionChipState(data: unknown, nowSeconds: number): ReferenceChipStateWord | null {
  const due = numberAt(data, 'due_at')
  if (stringAt(data, 'status') !== 'open' || due === null || due === 0 || due >= nowSeconds) return null
  return { word: 'overdue', tone: 'warning' }
}

/** A run the scheduler says went wrong: it reported a failure (`error`), ran
 *  past its limit (`timeout`) or panicked (`panic`, written by the scheduler's
 *  recordJobPanic). A run still going, one cut short by a restart
 *  (`interrupted`) and one skipped are not failures. */
export function jobRunFailed(status: unknown): boolean {
  return status === 'error' || status === 'timeout' || status === 'panic'
}

/** A scheduler job: failed when its last run failed (`jobRunFailed`). A job
 *  that never ran and a job switched off say nothing. */
function schedulerJobChipState(data: unknown): ReferenceChipStateWord | null {
  if (data === null || typeof data !== 'object') return null
  const record = data as { enabled?: unknown; last_run?: { status?: unknown } | null }
  if (record.enabled === false) return null
  if (jobRunFailed(record.last_run?.status)) return { word: 'failed', tone: 'error' }
  return null
}

/** The state of a record drawn by the generic chip, read from the store's
 *  answer: deleted for any record stamped so, and the bridge's own types whose
 *  trouble shows in the record. A type with no rule here says nothing. */
export function referenceChipState(match: ResolvedRefMatch, nowMilliseconds: number): ReferenceChipStateWord | null {
  if (recordIsDeleted(match.data)) return { word: 'deleted', tone: 'error' }
  const nowSeconds = Math.floor(nowMilliseconds / 1000)
  if (match.type === 'prediction') return predictionChipState(match.data, nowSeconds)
  if (match.type === 'scheduler_job') return schedulerJobChipState(match.data)
  return null
}

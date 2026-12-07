// A list whose every item is one todo chip, drawn as rows (reference chips,
// sheet 6, "A list of todos becomes rows"): each row keeps the title chip and
// adds where the todo sits on boards, whether it is held, its priority, its
// age, and a Mark done button. These are the rules for what a row says; the
// rows themselves are TodoReferenceRows.tsx.
//
// The todo comes from reference-store, the same lookup its chip makes, and
// where it sits comes from the issues store's placements, with each board's
// and column's name read from the store that owns it.

import type { NoteOrIssue, ResolvedRefMatch } from '@kayushkin/chat-core'
import { getBoard, getColumn, listCardPlacements, type KanbanStoreResult } from './kanbanStoreClient'
import type { FetchFn } from './types'

/** The fields of a todo a row reads. */
export interface TodoForRow {
  status: string
  priority: number
  created_at: string
  held_at?: string | null
  deleted_at?: string | null
}

/** What a row's status picture and strike say: deleted and held are stamps
 *  beside the status, so each is checked before it. */
export type TodoRowStatus = 'open' | 'held' | 'done' | 'archived' | 'deleted' | (string & {})

export function todoRowStatus(item: TodoForRow): TodoRowStatus {
  if (item.deleted_at) return 'deleted'
  if (item.status !== 'open') return item.status
  if (item.held_at) return 'held'
  return 'open'
}

/** Only an open todo nobody parked can be marked done from its row. A held
 *  one was parked on purpose, so finishing it is a decision for its page. */
export function todoRowCanBeMarkedDone(item: TodoForRow): boolean {
  return todoRowStatus(item) === 'open'
}

/** `P2`, or nothing for priority 0, which is noteboard's "none set". */
export function todoRowPriorityText(priority: number): string {
  return priority > 0 ? `P${priority}` : ''
}

/** How long ago the todo was made, in one unit: `12 m`, `5 h`, `4 d`. Empty
 *  when the time cannot be read, rather than a guess. */
export function todoRowAgeText(createdAt: string, nowMilliseconds: number): string {
  const created = Date.parse(createdAt)
  if (Number.isNaN(created)) return ''
  const minutes = Math.max(0, Math.floor((nowMilliseconds - created) / 60_000))
  if (minutes < 60) return `${minutes} m`
  const hours = Math.floor(minutes / 60)
  if (hours < 24) return `${hours} h`
  return `${Math.floor(hours / 24)} d`
}

/** The todo a lookup found, or null when the id names something else, names
 *  several records, or the reader may not see it. One id space holds notes,
 *  todos, ranked entries and workspaces, so the record's own `type` decides. */
export function todoOfMatches(matches: readonly ResolvedRefMatch[] | null): NoteOrIssue | null {
  if (!matches || matches.length !== 1) return null
  const match = matches[0]
  if (match.type !== 'note' || match.refused || match.data_too_large_bytes !== undefined) return null
  const item = match.data as NoteOrIssue | undefined
  return item && item.type === 'todo' ? item : null
}

/** One board and column a todo sits on, by name. */
export interface TodoPlacementName {
  boardId: string
  boardName: string
  columnId: string
  columnName: string
}

/** Where the row says the todo sits: `Board › Column` for each board, or "not
 *  on a board". */
export function todoRowPlacementText(placements: readonly TodoPlacementName[]): string {
  if (placements.length === 0) return 'not on a board'
  return placements.map((placement) => `${placement.boardName} › ${placement.columnName}`).join(', ')
}

/** How long a board's or column's name is kept. A list of twenty todos on one
 *  board reads its name once; a renamed column shows within a minute. */
const NAME_TTL_MILLISECONDS = 60_000

interface NameSlot {
  at: number
  promise: Promise<string>
}

const namesByKey = new Map<string, NameSlot>()

function cachedName(key: string, load: () => Promise<KanbanStoreResult<{ name: string }>>): Promise<string> {
  const now = Date.now()
  const hit = namesByKey.get(key)
  if (hit && now - hit.at < NAME_TTL_MILLISECONDS) return hit.promise
  const promise = load().then((answer) => {
    if (!answer.ok) throw new Error(answer.error)
    return answer.value.name
  })
  namesByKey.set(key, { at: now, promise })
  // A failure is not kept: the next row is free to ask again. Only this
  // promise is dropped, never a retry already in flight.
  promise.catch(() => {
    if (namesByKey.get(key)?.promise === promise) namesByKey.delete(key)
  })
  return promise
}

/** Forget every board and column name read so far. For tests. */
export function forgetTodoPlacementNames(): void {
  namesByKey.clear()
}

/** Every board and column the todo sits on, by name. A failure anywhere is
 *  the whole answer, with the store's own words: a row that named some
 *  boards and silently dropped one would say less than the truth. */
export async function readTodoPlacementNames(
  fetchFn: FetchFn,
  issuesBasePath: string,
  cardID: string,
): Promise<KanbanStoreResult<TodoPlacementName[]>> {
  const placements = await listCardPlacements(fetchFn, issuesBasePath, cardID)
  if (!placements.ok) return placements
  try {
    const named = await Promise.all(
      placements.value.map(async (placement) => ({
        boardId: placement.board_id,
        boardName: await cachedName(`${issuesBasePath}|board|${placement.board_id}`, () =>
          getBoard(fetchFn, issuesBasePath, placement.board_id),
        ),
        columnId: placement.column_id,
        columnName: await cachedName(`${issuesBasePath}|column|${placement.column_id}`, () =>
          getColumn(fetchFn, issuesBasePath, placement.column_id),
        ),
      })),
    )
    return { ok: true, value: named }
  } catch (error) {
    return { ok: false, error: error instanceof Error ? error.message : String(error) }
  }
}

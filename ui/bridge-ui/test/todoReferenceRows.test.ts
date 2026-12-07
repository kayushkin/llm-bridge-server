import { beforeEach, describe, expect, it } from 'vitest'
import type { ResolvedRefMatch } from '@kayushkin/chat-core'
import { markCardDone } from '../src/kanbanStoreClient'
import {
  forgetTodoPlacementNames,
  readTodoPlacementNames,
  todoOfMatches,
  todoRowAgeText,
  todoRowCanBeMarkedDone,
  todoRowPlacementText,
  todoRowPriorityText,
  todoRowStatus,
} from '../src/todoReferenceRows'
import type { FetchFn } from '../src/types'

const open = { status: 'open', priority: 2, created_at: '2026-12-01T00:00:00Z', held_at: null, deleted_at: null }

describe('todoRowStatus', () => {
  it('reads deleted and held stamps beside the status', () => {
    expect(todoRowStatus(open)).toBe('open')
    expect(todoRowStatus({ ...open, held_at: '2026-12-02T00:00:00Z' })).toBe('held')
    expect(todoRowStatus({ ...open, status: 'done' })).toBe('done')
    expect(todoRowStatus({ ...open, status: 'archived' })).toBe('archived')
    // Deleted wins over every status, and done over held.
    expect(todoRowStatus({ ...open, status: 'done', deleted_at: '2026-12-03T00:00:00Z' })).toBe('deleted')
    expect(todoRowStatus({ ...open, status: 'done', held_at: '2026-12-02T00:00:00Z' })).toBe('done')
  })
})

describe('todoRowCanBeMarkedDone', () => {
  it('offers Mark done only on an open todo nobody parked', () => {
    expect(todoRowCanBeMarkedDone(open)).toBe(true)
    expect(todoRowCanBeMarkedDone({ ...open, held_at: '2026-12-02T00:00:00Z' })).toBe(false)
    expect(todoRowCanBeMarkedDone({ ...open, status: 'done' })).toBe(false)
    expect(todoRowCanBeMarkedDone({ ...open, deleted_at: '2026-12-03T00:00:00Z' })).toBe(false)
  })
})

describe('todoRowPriorityText', () => {
  it('says P and the number, and nothing for none set', () => {
    expect(todoRowPriorityText(3)).toBe('P3')
    expect(todoRowPriorityText(0)).toBe('')
  })
})

describe('todoRowAgeText', () => {
  const now = Date.parse('2026-12-07T12:00:00Z')
  it('says the age in its largest whole unit', () => {
    expect(todoRowAgeText('2026-12-07T11:48:00Z', now)).toBe('12 m')
    expect(todoRowAgeText('2026-12-07T07:00:00Z', now)).toBe('5 h')
    expect(todoRowAgeText('2026-12-03T11:00:00Z', now)).toBe('4 d')
  })
  it('says nothing for a time it cannot read, and 0 m for a clock running behind', () => {
    expect(todoRowAgeText('not a time', now)).toBe('')
    expect(todoRowAgeText('2026-12-07T12:05:00Z', now)).toBe('0 m')
  })
})

describe('todoRowPlacementText', () => {
  it('names each board and column, or says the todo is on none', () => {
    expect(todoRowPlacementText([])).toBe('not on a board')
    expect(
      todoRowPlacementText([
        { boardId: 'b1', boardName: 'Autoworker', columnId: 'c1', columnName: 'Needs approval' },
        { boardId: 'b2', boardName: 'Northwind', columnId: 'c2', columnName: 'Backlog' },
      ]),
    ).toBe('Autoworker › Needs approval, Northwind › Backlog')
  })
})

describe('todoOfMatches', () => {
  const todo = { id: 't1', type: 'todo', title: 'Trim the signpost', status: 'open' }
  const match = (data: unknown, extra: Partial<ResolvedRefMatch> = {}) =>
    ({ type: 'note', service: 'notes', label: 'x', data, ...extra }) as unknown as ResolvedRefMatch

  it('finds the one todo a lookup answered', () => {
    expect(todoOfMatches([match(todo)])).toEqual(todo)
  })
  it('finds nothing in a note, a refusal, a record too large, several matches or no answer', () => {
    expect(todoOfMatches([match({ ...todo, type: 'note' })])).toBeNull()
    expect(todoOfMatches([match(todo, { refused: true } as Partial<ResolvedRefMatch>)])).toBeNull()
    expect(todoOfMatches([match(todo, { data_too_large_bytes: 2_000_000 } as Partial<ResolvedRefMatch>)])).toBeNull()
    expect(todoOfMatches([match(todo), match(todo)])).toBeNull()
    expect(todoOfMatches([])).toBeNull()
    expect(todoOfMatches(null)).toBeNull()
  })
})

/** A fetch that answers from a table of path → [status, body], and records
 *  every call it was given. */
function fakeFetch(answers: Record<string, [number, unknown]>) {
  const calls: Array<{ url: string; method: string; body?: string }> = []
  const fetchFn: FetchFn = async (url, init) => {
    calls.push({ url, method: init?.method ?? 'GET', body: init?.body as string | undefined })
    const answer = answers[url]
    if (!answer) return new Response(JSON.stringify({ error: `no route ${url}` }), { status: 404 })
    const [status, body] = answer
    return new Response(typeof body === 'string' ? body : JSON.stringify(body), { status })
  }
  return { fetchFn, calls }
}

const BASE = '/issues'

describe('readTodoPlacementNames', () => {
  beforeEach(() => forgetTodoPlacementNames())

  it('reads a card on no board, which the store answers as null, as no boards', async () => {
    const { fetchFn } = fakeFetch({ [`${BASE}/cards/t1/placements`]: [200, null] })
    expect(await readTodoPlacementNames(fetchFn, BASE, 't1')).toEqual({ ok: true, value: [] })
  })

  it('names each board and column once, however many rows ask', async () => {
    const placement = (card: string) => [{ card_id: card, board_id: 'b1', column_id: 'c1', position: 0, created_at: '', updated_at: '' }]
    const { fetchFn, calls } = fakeFetch({
      [`${BASE}/cards/t1/placements`]: [200, placement('t1')],
      [`${BASE}/cards/t2/placements`]: [200, placement('t2')],
      [`${BASE}/boards/b1`]: [200, { id: 'b1', name: 'Autoworker' }],
      [`${BASE}/columns/c1`]: [200, { id: 'c1', board_id: 'b1', name: 'Needs approval' }],
    })
    const [first, second] = await Promise.all([
      readTodoPlacementNames(fetchFn, BASE, 't1'),
      readTodoPlacementNames(fetchFn, BASE, 't2'),
    ])
    const named = [{ boardId: 'b1', boardName: 'Autoworker', columnId: 'c1', columnName: 'Needs approval' }]
    expect(first).toEqual({ ok: true, value: named })
    expect(second).toEqual({ ok: true, value: named })
    expect(calls.filter((call) => call.url === `${BASE}/boards/b1`)).toHaveLength(1)
    expect(calls.filter((call) => call.url === `${BASE}/columns/c1`)).toHaveLength(1)
  })

  it('answers the store’s own words when it refuses, and asks again next time', async () => {
    const answers: Record<string, [number, unknown]> = {
      [`${BASE}/cards/t1/placements`]: [200, [{ card_id: 't1', board_id: 'b1', column_id: 'c1', position: 0, created_at: '', updated_at: '' }]],
      [`${BASE}/boards/b1`]: [403, { error: 'principal_000002 may not view board b1' }],
      [`${BASE}/columns/c1`]: [200, { id: 'c1', name: 'Backlog' }],
    }
    const { fetchFn, calls } = fakeFetch(answers)
    expect(await readTodoPlacementNames(fetchFn, BASE, 't1')).toEqual({ ok: false, error: 'principal_000002 may not view board b1' })

    answers[`${BASE}/boards/b1`] = [200, { id: 'b1', name: 'Northwind' }]
    expect(await readTodoPlacementNames(fetchFn, BASE, 't1')).toEqual({
      ok: true,
      value: [{ boardId: 'b1', boardName: 'Northwind', columnId: 'c1', columnName: 'Backlog' }],
    })
    expect(calls.filter((call) => call.url === `${BASE}/boards/b1`)).toHaveLength(2)
  })

  it('answers a placements refusal as it came', async () => {
    const { fetchFn } = fakeFetch({ [`${BASE}/cards/t1/placements`]: [404, { error: 'not found' }] })
    expect(await readTodoPlacementNames(fetchFn, BASE, 't1')).toEqual({ ok: false, error: 'not found' })
  })
})

describe('markCardDone', () => {
  it('patches the card’s status to done and answers the stored item', async () => {
    const stored = { id: 't1', type: 'todo', status: 'done' }
    const { fetchFn, calls } = fakeFetch({ [`${BASE}/cards/t1`]: [200, stored] })
    expect(await markCardDone(fetchFn, BASE, 't1')).toEqual({ ok: true, value: stored })
    expect(calls).toEqual([{ url: `${BASE}/cards/t1`, method: 'PATCH', body: '{"status":"done"}' }])
  })

  it('answers a refusal in the store’s words', async () => {
    const { fetchFn } = fakeFetch({ [`${BASE}/cards/t1`]: [403, { error: 'principal_000002 may not edit this card' }] })
    expect(await markCardDone(fetchFn, BASE, 't1')).toEqual({ ok: false, error: 'principal_000002 may not edit this card' })
  })

  it('answers a fetch that never reached the store', async () => {
    const failing: FetchFn = async () => {
      throw new Error('network down')
    }
    expect(await markCardDone(failing, BASE, 't1')).toEqual({ ok: false, error: 'mark done: network down' })
  })
})

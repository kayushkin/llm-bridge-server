import { describe, expect, it } from 'vitest'
import type { Entry } from '@kayushkin/chat-core'
import {
  ROWS_DRAWN_AT_OPENING,
  firstRowAfterAddingAbove,
  firstRowToDraw,
  holdsOnlyTheReplayedTurn,
  sameKeys,
} from '../src/transcriptWindow'

const rows = (from: number, to: number) => Array.from({ length: to - from }, (_, i) => `row-${from + i}`)

describe('the rows a transcript draws', () => {
  it('opens on the newest rows', () => {
    expect(firstRowToDraw(rows(0, 30), [])).toBe(30 - ROWS_DRAWN_AT_OPENING)
    expect(firstRowToDraw(rows(0, 3), [])).toBe(0)
    expect(firstRowToDraw([], [])).toBe(0)
  })

  it('keeps the same first row when newer rows arrive', () => {
    expect(firstRowToDraw(rows(0, 40), rows(24, 30))).toBe(24)
  })

  it('leaves rows that arrive above for the reader to reach', () => {
    expect(firstRowToDraw(rows(-50, 30), rows(0, 30))).toBe(50)
  })

  it('knows the first reply again when older turns joined it under a new key', () => {
    const before = ['reply-of-turn-9', 'question', 'answer']
    expect(firstRowToDraw(['oldest', 'reply-of-turn-7', 'question', 'answer'], before)).toBe(1)
  })

  it('opens afresh when none of the rows drawn before is left', () => {
    expect(firstRowToDraw(rows(0, 30), ['gone', 'gone-too'])).toBe(30 - ROWS_DRAWN_AT_OPENING)
  })

  it('never starts before the first row', () => {
    expect(firstRowToDraw(['question', 'answer'], ['gone', 'gone-too', 'question'])).toBe(0)
  })

  it('adds the rows that fill the space above, judged by the height of the drawn ones', () => {
    // 20 rows, 100px each: 750px takes 8 more.
    expect(firstRowAfterAddingAbove(100, 120, 750, 2000)).toBe(92)
  })

  it('adds a few rows at least, and at most three for each one drawn', () => {
    expect(firstRowAfterAddingAbove(100, 120, 10, 2000)).toBe(97)
    expect(firstRowAfterAddingAbove(100, 120, 90_000, 2000)).toBe(40)
    expect(firstRowAfterAddingAbove(100, 101, 90_000, 200)).toBe(100 - ROWS_DRAWN_AT_OPENING)
    expect(firstRowAfterAddingAbove(100, 101, 500, 0)).toBe(100 - ROWS_DRAWN_AT_OPENING)
  })

  it('never adds rows above the oldest', () => {
    expect(firstRowAfterAddingAbove(4, 120, 90_000, 2000)).toBe(0)
  })

  it('compares keys by value and order', () => {
    expect(sameKeys(['a', 'b'], ['a', 'b'])).toBe(true)
    expect(sameKeys(['a', 'b'], ['b', 'a'])).toBe(false)
    expect(sameKeys(['a'], ['a', 'b'])).toBe(false)
  })
})

describe('a chat still loading that holds only the replay of its last turn', () => {
  const entry = (id: string, more: Partial<Entry>): Entry => ({
    id, turnId: 't1', role: 'assistant', kind: 'text', source: 'harness', eventId: 1,
    ts: '2026-01-01T00:00:00Z', duplicate: false, primary: true, ...more,
  })
  const holding = (...held: Entry[]) => holdsOnlyTheReplayedTurn(Object.fromEntries(held.map((e) => [e.id, e])))

  it('waits when nothing has arrived, or only stream entries have', () => {
    expect(holding()).toBe(true)
    expect(holding(entry('a', { origin: 'live' }), entry('b', { origin: 'live' }))).toBe(true)
  })

  it('draws a copy kept from an earlier visit while the newer page loads', () => {
    expect(holding(entry('a', { origin: 'page' }), entry('b', { origin: 'live' }))).toBe(false)
  })

  it('draws a message this browser is sending', () => {
    expect(holding(entry('optim_1', { origin: 'live', role: 'user', raw: { optimistic: true, clientId: '1' } }))).toBe(false)
  })
})

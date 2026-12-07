import { describe, expect, it } from 'vitest'
import {
  bodyOpening,
  noteOutline,
  noteStickerState,
  stickerAgeText,
  todoStickerState,
} from '../src/noteAndTodoStickers'

describe('todoStickerState', () => {
  it('says open with the priority', () => {
    expect(todoStickerState({ status: 'open', priority: 2 })).toEqual({ text: 'Open · P2', tone: 'open' })
  })

  it('leaves out priority 0, the store’s "none set"', () => {
    expect(todoStickerState({ status: 'open', priority: 0 })).toEqual({ text: 'Open', tone: 'open' })
  })

  it('says held before open, since a held todo is open and parked', () => {
    expect(todoStickerState({ status: 'open', priority: 3, held_at: '2026-12-01T00:00:00Z' })).toEqual({
      text: 'Held · P3',
      tone: 'held',
    })
  })

  it('says deleted before any status, since a delete is a stamp beside it', () => {
    expect(todoStickerState({ status: 'done', priority: 2, deleted_at: '2026-12-01T00:00:00Z' })).toEqual({
      text: 'Deleted',
      tone: 'muted',
    })
  })

  it('says done and archived without a priority', () => {
    expect(todoStickerState({ status: 'done', priority: 4 })).toEqual({ text: 'Done', tone: 'done' })
    expect(todoStickerState({ status: 'archived', priority: 4 })).toEqual({ text: 'Archived', tone: 'muted' })
  })
})

describe('noteStickerState', () => {
  it('says nothing for an open note', () => {
    expect(noteStickerState({ status: 'open', priority: 0 })).toBeNull()
  })

  it('says archived and deleted', () => {
    expect(noteStickerState({ status: 'archived', priority: 0 })).toEqual({ text: 'Archived', tone: 'muted' })
    expect(noteStickerState({ status: 'open', priority: 0, deleted_at: '2026-12-01T00:00:00Z' })).toEqual({
      text: 'Deleted',
      tone: 'muted',
    })
  })
})

describe('stickerAgeText', () => {
  const now = Date.parse('2026-12-07T12:00:00Z')

  it('gives the largest whole unit', () => {
    expect(stickerAgeText('2026-12-07T11:48:00Z', now)).toBe('12 min')
    expect(stickerAgeText('2026-12-07T07:00:00Z', now)).toBe('5 hours')
    expect(stickerAgeText('2026-12-02T12:00:00Z', now)).toBe('5 days')
  })

  it('is empty for a time it cannot read', () => {
    expect(stickerAgeText('not a time', now)).toBe('')
  })
})

describe('noteOutline', () => {
  it('takes the sections under a single title', () => {
    const body = ['# Design: session host', '', 'Intro.', '', '## Goal', 'x', '## What happens today', 'y', '### A detail', '## The design'].join('\n')
    expect(noteOutline(body)).toEqual(['Goal', 'What happens today', 'The design'])
  })

  it('takes the top level when it has two or more headings', () => {
    expect(noteOutline('# One\n## a\n# Two\n## b\n## c')).toEqual(['One', 'Two'])
  })

  it('is empty when no level has two headings', () => {
    expect(noteOutline('# Only\n\ntext')).toEqual([])
    expect(noteOutline('no headings at all')).toEqual([])
  })

  it('ignores headings inside fenced code', () => {
    const body = ['## Real one', '```bash', '# a shell comment', '# another', '```', '## Real two'].join('\n')
    expect(noteOutline(body)).toEqual(['Real one', 'Real two'])
  })

  it('takes inline marks off a heading and drops closing hashes', () => {
    expect(noteOutline('## **Bold** `code` ##\n## [Link words](https://example.com)')).toEqual(['Bold code', 'Link words'])
  })
})

describe('bodyOpening', () => {
  it('joins the prose and drops headings, list marks and inline marks', () => {
    const body = ['## What fails', '', '**What fails.** `dash.json` is stale.', '- first point', '> a quote'].join('\n')
    expect(bodyOpening(body)).toEqual({ text: 'What fails. dash.json is stale. first point a quote', more: true })
  })

  it('says there is no more when the opening is the whole body', () => {
    expect(bodyOpening('Short body.\n\nSecond line.')).toEqual({ text: 'Short body. Second line.', more: false })
  })

  it('leaves out fenced code and tables, and says there is more', () => {
    const body = ['Run this:', '```', 'make build', '```', '| a | b |', '|---|---|', 'After.'].join('\n')
    expect(bodyOpening(body)).toEqual({ text: 'Run this: After.', more: true })
  })

  it('cuts a long body at a word and says there is more', () => {
    const opening = bodyOpening('word '.repeat(100), 40)
    expect(opening.text.endsWith('…')).toBe(true)
    expect(opening.text.length).toBeLessThanOrEqual(41)
    expect(opening.more).toBe(true)
  })

  it('is empty for an empty body', () => {
    expect(bodyOpening('')).toEqual({ text: '', more: false })
  })
})

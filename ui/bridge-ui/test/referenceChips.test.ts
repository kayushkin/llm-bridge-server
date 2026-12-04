import { describe, expect, it } from 'vitest'
import type { ReferenceType } from '@kayushkin/chat-core'
import {
  byteSizeText,
  isOffSiteHref,
  referenceChipLabel,
  referenceFieldAt,
  referencePageHref,
  referencePeekExcerpt,
  referencePeekLines,
  referenceRecordFields,
  referenceSummaryRows,
  referenceTypeName,
  referenceValueText,
  shownReferenceId,
  splitReferenceLinks,
} from '../src/referenceChips'

const prediction: ReferenceType = {
  type: 'prediction', service: 'prediction-store', description: 'A prediction.', access: 'grant',
  label_field: 'title',
  summary: [
    { field: 'probability', label: 'Odds', format: 'probability' },
    { field: 'status', label: 'Status', format: 'text' },
    { field: 'due_at', label: 'Due', format: 'unix_seconds' },
    { field: 'source', label: 'Source', format: 'url' },
  ],
}

describe('referenceFieldAt', () => {
  it('reads a dotted path through objects and arrays', () => {
    const data = { messages: [{ room_id: '!a:b', count: 3 }], open: false }
    expect(referenceFieldAt(data, 'messages.0.room_id')).toBe('!a:b')
    expect(referenceFieldAt(data, 'messages.0.count')).toBe(3)
    expect(referenceFieldAt(data, 'open')).toBe(false)
    expect(referenceFieldAt(data, 'messages.1.room_id')).toBeNull()
    expect(referenceFieldAt(data, 'messages')).toBeNull()
  })
})

describe('referenceValueText', () => {
  it('shows each format, and nothing for an empty value or a zero time', () => {
    expect(referenceValueText(0.9, 'probability')).toBe('90%')
    expect(referenceValueText(168850, 'cents')).toMatch(/1,688\.50/)
    expect(referenceValueText(0, 'unix_seconds')).toBeNull()
    expect(referenceValueText('', 'text')).toBeNull()
    expect(referenceValueText(true, 'boolean')).toBe('yes')
    expect(referenceValueText('2026-11-03', 'date')).toMatch(/2026/)
    expect(referenceValueText('not a time', 'iso_time')).toBeNull()
  })
})

describe('referenceSummaryRows', () => {
  it('reads the type\'s summary from the record and leaves out what is empty or unsafe', () => {
    const rows = referenceSummaryRows(prediction, { probability: 0.85, status: 'open', due_at: 0, source: 'javascript:alert(1)' })
    expect(rows).toEqual([
      { label: 'Odds', text: '85%', format: 'probability' },
      { label: 'Status', text: 'open', format: 'text' },
    ])
  })
  it('shows nothing for a type it does not know', () => {
    expect(referenceSummaryRows(undefined, { status: 'open' })).toEqual([])
  })
})

describe('the chip label and its link', () => {
  it('names the record by its label, or by its id when it has none', () => {
    expect(referenceChipLabel({ type: 'prediction', service: 'p', label: ' Rain today ' }, 'prediction_000001')).toBe('Rain today')
    expect(referenceChipLabel({ type: 'outfit', service: 'p', label: '' }, 'outfit_000001')).toBe('outfit_000001')
  })
  it('links to the record\'s own page, else the generic record page', () => {
    expect(referencePageHref({ type: 'p', service: 's', page_url: '/predictions?id=prediction_000001' }, 'prediction_000001', '/ref')).toBe('/predictions?id=prediction_000001')
    expect(referencePageHref({ type: 'p', service: 's' }, 'repo:dash', '/ref')).toBe('/ref/repo%3Adash')
    expect(referencePageHref({ type: 'p', service: 's' }, 'x', '')).toBe('')
    expect(isOffSiteHref('https://example.com/music/records/x')).toBe(true)
    expect(isOffSiteHref('/predictions?id=x')).toBe(false)
  })
})

describe('referenceRecordFields', () => {
  it('lists top-level values in order, leaving out empty and nested ones', () => {
    expect(referenceRecordFields({ id: 'x', name: '', count: 2, nested: { a: 1 }, ok: true })).toEqual([
      { field: 'id', text: 'x' },
      { field: 'count', text: '2' },
      { field: 'ok', text: 'true' },
    ])
  })
})

describe('splitReferenceLinks', () => {
  it('cuts text at each [label](ref:<id>) and keeps the id', () => {
    expect(splitReferenceLinks('in [a face group](ref:face_group_000054), twice')).toEqual([
      'in ',
      { refId: 'face_group_000054' },
      ', twice',
    ])
  })

  it('leaves other links and text alone', () => {
    expect(splitReferenceLinks('[site](https://example.com) and photo_000001')).toEqual([
      '[site](https://example.com) and photo_000001',
    ])
    expect(splitReferenceLinks('')).toEqual([])
  })
})

describe('what a chip shows of an id and a type', () => {
  it('shows a uuid by its first eight characters and any other id whole', () => {
    expect(shownReferenceId('5bb7f050-3e10-441b-a866-4ac785f04181')).toBe('5bb7f050')
    expect(shownReferenceId('prediction_000571')).toBe('prediction_000571')
    expect(shownReferenceId('dash@dbb9f7b')).toBe('dash@dbb9f7b')
  })

  it('names a type in words', () => {
    expect(referenceTypeName('scheduler_job')).toBe('Scheduler job')
    expect(referenceTypeName('todo')).toBe('Todo')
    expect(referenceTypeName('')).toBe('')
  })

  it('writes a size in the unit a person reads', () => {
    expect(byteSizeText(512)).toBe('512 bytes')
    expect(byteSizeText(4096)).toBe('4.0 kB')
    expect(byteSizeText(2_041_504)).toBe('1.9 MB')
  })
})

describe('the hover peek', () => {
  it('puts a record’s text on one line and cuts a long one at a word', () => {
    expect(referencePeekExcerpt('first line\n\n  second   line')).toBe('first line second line')
    const long = 'word '.repeat(60).trim()
    const excerpt = referencePeekExcerpt(long, 40)
    expect(excerpt.endsWith('…')).toBe(true)
    expect(excerpt.length).toBeLessThanOrEqual(41)
    expect(excerpt.slice(0, -1).endsWith('word')).toBe(true)
  })

  it('lists the first summary fields as facts, leaving out ids and web addresses', () => {
    const rows = referenceSummaryRows(prediction, {
      probability: 0.9, status: 'open', due_at: 1_788_300_000, source: 'https://example.com/a',
    })
    const lines = referencePeekLines(rows)
    expect(lines[0]).toBe('Odds: 90%')
    expect(lines[1]).toBe('Status: open')
    expect(lines).toHaveLength(3)
    expect(lines.some((line) => line.includes('example.com'))).toBe(false)
    expect(referencePeekLines(rows, 1)).toEqual(['Odds: 90%'])
    expect(referencePeekLines([{ label: '', text: 'no label here', format: 'text' }])).toEqual(['no label here'])
  })
})

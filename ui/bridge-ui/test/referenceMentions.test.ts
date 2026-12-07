import { describe, expect, it } from 'vitest'
import {
  activeReferenceMentionQuery,
  insertReferenceMention,
  rankReferenceMentionCandidates,
  referenceMentionCandidatesOf,
  referenceMentionLinkOf,
  referenceMentionQueryIsSearchable,
  referenceMentionsStillInDraft,
  searchReferenceMentions,
  type ReferenceSearchAnswer,
} from '../src/referenceMentions'

const UUID = '[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}'

const noteAnswer: ReferenceSearchAnswer = {
  type: 'note', service: 'notes', search_results: '', label_field: 'title', id_patterns: [UUID],
  data: [
    { id: '11111111-2222-4333-8444-555555555555', title: '  Saved dash browser login is stale ', type: 'todo' },
    { id: 'not-an-id', title: 'Dropped: its id can never become a chip' },
    null,
    { id: '66666666-7777-4888-9999-000000000000' },
  ],
}

const predictionAnswer: ReferenceSearchAnswer = {
  type: 'prediction', service: 'prediction-store', search_results: 'predictions', label_field: 'title', id_patterns: ['prediction_\\d{6,}'],
  data: { predictions: [{ id: 'prediction_000012', title: 'Scheduler drops unknown PATCH fields' }], total: 1 },
}

describe('referenceMentionCandidatesOf', () => {
  it('reads records where the row says, keeps only ids that can become chips, and trims names', () => {
    expect(referenceMentionCandidatesOf(noteAnswer)).toEqual([
      { type: 'note', id: '11111111-2222-4333-8444-555555555555', label: 'Saved dash browser login is stale' },
      { type: 'note', id: '66666666-7777-4888-9999-000000000000', label: '' },
    ])
    expect(referenceMentionCandidatesOf(predictionAnswer)).toEqual([
      { type: 'prediction', id: 'prediction_000012', label: 'Scheduler drops unknown PATCH fields' },
    ])
  })

  it('throws when a store answers in a shape its row does not describe', () => {
    expect(() => referenceMentionCandidatesOf({ ...predictionAnswer, data: { records: [] } }))
      .toThrow('prediction: prediction-store\'s search answer has no record list at "predictions"')
  })
})

describe('activeReferenceMentionQuery', () => {
  it('finds the query the caret is in, after the trigger', () => {
    expect(activeReferenceMentionQuery('Can you pick up #dash log', 25, '#')).toEqual({ start: 16, query: 'dash log' })
    expect(activeReferenceMentionQuery('#da', 3, '#')).toEqual({ start: 0, query: 'da' })
    expect(activeReferenceMentionQuery('see (@kat', 9, '@')).toEqual({ start: 5, query: 'kat' })
  })

  it('leaves alone a heading, a trigger inside a word, a second line and a long run', () => {
    expect(activeReferenceMentionQuery('# Title', 7, '#')).toBeNull()
    expect(activeReferenceMentionQuery('## Title', 8, '#')).toBeNull()
    expect(activeReferenceMentionQuery('issue#12', 8, '#')).toBeNull()
    expect(activeReferenceMentionQuery('#dash\nmore', 10, '#')).toBeNull()
    expect(activeReferenceMentionQuery('#dash  login', 12, '#')).toBeNull()
    expect(activeReferenceMentionQuery(`#${'a'.repeat(41)}`, 42, '#')).toBeNull()
    expect(activeReferenceMentionQuery('no trigger here', 15, '#')).toBeNull()
  })

  it('asks every store only from two typed characters on', () => {
    expect(referenceMentionQueryIsSearchable('d')).toBe(false)
    expect(referenceMentionQueryIsSearchable('da')).toBe(true)
    expect(referenceMentionQueryIsSearchable(' d ')).toBe(false)
  })
})

describe('insertReferenceMention', () => {
  it('puts the id where the query was, with one space after it, and moves the caret past both', () => {
    expect(insertReferenceMention('Can you pick up #dash log next?', 16, 25, 'prediction_000012'))
      .toEqual({ text: 'Can you pick up prediction_000012 next?', caret: 34 })
    expect(insertReferenceMention('Can you pick up #dash log', 16, 25, 'prediction_000012'))
      .toEqual({ text: 'Can you pick up prediction_000012 ', caret: 34 })
    expect(insertReferenceMention('#dash next', 0, 5, 'prediction_000012'))
      .toEqual({ text: 'prediction_000012 next', caret: 18 })
  })

  it('writes the journal link with brackets escaped, and the id for an unnamed record', () => {
    expect(referenceMentionLinkOf({ type: 'note', id: 'abc', label: 'a [b] \\ c' })).toBe('[a \\[b\\] \\\\ c](ref:abc)')
    expect(referenceMentionLinkOf({ type: 'note', id: 'abc', label: '' })).toBe('[abc](ref:abc)')
  })
})

describe('rankReferenceMentionCandidates', () => {
  it('puts names that start with the query first, then a word that does, keeping store order within each', () => {
    const ranked = rankReferenceMentionCandidates([
      { type: 'note', id: 'n1', label: 'Notes about Kat' },
      { type: 'person', id: 'p1', label: 'Kat' },
      { type: 'note', id: 'n2', label: 'Weekend with kathy' },
      { type: 'note', id: 'n3', label: 'Unrelated' },
      { type: 'person', id: 'p2', label: 'Katherine' },
    ], ' kat ')
    expect(ranked.map(candidate => candidate.id)).toEqual(['p1', 'p2', 'n1', 'n2', 'n3'])
  })
})

describe('searchReferenceMentions', () => {
  it('asks the search route once, caps each type, ranks, and reports every type it could not search', async () => {
    const asked: string[] = []
    const manyNotes = Array.from({ length: 9 }, (_, index) => ({ id: `0000000${index}-2222-4333-8444-555555555555`, title: `dash note ${index}` }))
    const fakeFetch = (async (input: RequestInfo | URL) => {
      asked.push(String(input))
      return new Response(JSON.stringify({
        results: [
          { ...noteAnswer, data: manyNotes },
          { ...predictionAnswer, data: { wrong: [] } },
        ],
        errors: [{ type: 'music_song', error: 'music-practice-store answered 502: bad gateway' }],
      }), { status: 200 })
    }) as typeof fetch
    const outcome = await searchReferenceMentions(fakeFetch, '/api/bridge/reference-store/', ' dash log ')
    expect(asked).toEqual(['/api/bridge/reference-store/search?q=dash%20log'])
    expect(outcome.candidates).toHaveLength(6)
    expect(outcome.problems).toEqual([
      'music_song: music-practice-store answered 502: bad gateway',
      'prediction: prediction-store\'s search answer has no record list at "predictions"',
    ])
  })

  it('throws the server\'s words when the call itself is refused', async () => {
    const refusing = (async () => new Response('q is required', { status: 400 })) as unknown as typeof fetch
    await expect(searchReferenceMentions(refusing, '/x', 'da')).rejects.toThrow('search: 400 q is required')
  })
})

describe('referenceMentionsStillInDraft', () => {
  it('shows each picked record once, in pick order, only while its id is still in the text', () => {
    const picked = [
      { type: 'prediction', id: 'prediction_000012', label: 'A' },
      { type: 'note', id: '11111111-2222-4333-8444-555555555555', label: 'B' },
      { type: 'prediction', id: 'prediction_000012', label: 'A' },
    ]
    expect(referenceMentionsStillInDraft(picked, 'see prediction_000012 and 11111111-2222-4333-8444-555555555555').map(c => c.label)).toEqual(['A', 'B'])
    expect(referenceMentionsStillInDraft(picked, 'see 11111111-2222-4333-8444-555555555555').map(c => c.label)).toEqual(['B'])
  })
})

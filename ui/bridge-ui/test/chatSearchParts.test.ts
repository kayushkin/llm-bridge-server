import { createElement, type ComponentProps } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { describe, expect, it, vi } from 'vitest'
import { EMPTY_FILTER } from '@kayushkin/chat-core'
import { SearchHitLine, SearchNotes, transcriptsReadText } from '../src/components/chat/SidebarSearch'
import { ContinuationsSection, ContinuesChip } from '../src/components/chat/SessionContinuations'
import type { SessionContinuationsLookup } from '../src/sessionContinuations'

// The parts drawn around the sidebar's results and the header's "continues" link.

// A chip looks its session up in the chat's store; here its id is enough.
vi.mock('../src/components/chat/RefChip', () => ({ RefChip: ({ refId }: { refId: string }) => refId }))

const drawn = (element: Parameters<typeof renderToStaticMarkup>[0]) =>
  renderToStaticMarkup(element).replace(/<[^>]+>/g, ' ').replace(/&#x27;/g, "'").replace(/\s+/g, ' ').trim()

function notes(given: Partial<ComponentProps<typeof SearchNotes>>): string {
  return drawn(createElement(SearchNotes, {
    filter: { ...EMPTY_FILTER, search: 'kiln' }, searching: false, searchError: null, reach: null,
    deepSearch: null, searchTranscripts: () => {}, thisServerName: null, ...given,
  }))
}

describe('what the sidebar says its search looked through', () => {
  it('offers the transcripts after an answer to words, and only then', () => {
    expect(notes({})).toContain('Search inside every transcript')
    expect(notes({ thisServerName: 'workshop' })).toContain('Search inside every transcript on workshop')
    expect(notes({ searching: true })).toBe('')
    expect(notes({ filter: { ...EMPTY_FILTER, project: 'project_000004' } })).toBe('')
  })

  it('says how far back a transcript search read', () => {
    expect(transcriptsReadText({ complete: true, readBackTo: null })).toBe('Every transcript was read.')
    expect(transcriptsReadText({ complete: false, readBackTo: null })).toContain('before any transcript was read')
    expect(transcriptsReadText({ complete: false, readBackTo: '2026-06-02T12:00:00Z' })).toMatch(/back to .*2026.*Older ones were not/)
  })

  it('reports a failed search as failed, and hits it cannot show as a count', () => {
    expect(notes({ searchError: 'HTTP 502' })).toContain('Search failed (HTTP 502)')
    expect(notes({ reach: { shownHitCount: 1, hitCount: 2, hiddenHitCount: 1, truncated: true } })).toContain('1 of at least 2 matches shown')
  })
})

describe('the line under a result', () => {
  it('has the message that matched and the project, and is left out with neither', () => {
    const excerpt = { sentAt: '2026-06-02T12:00:00Z', text: 'fire the kiln' }
    expect(drawn(createElement(SearchHitLine, { hit: { sessionId: 'br_1', matchCount: 1, excerpt }, projectName: 'Pottery' }))).toMatch(/^Pottery Jun \d+ fire the kiln$/)
    expect(drawn(createElement(SearchHitLine, { hit: { sessionId: 'br_1', matchCount: 1 }, projectName: undefined }))).toBe('')
  })
})

describe('the chats a chat continues', () => {
  const lookup: SessionContinuationsLookup = {
    state: 'found',
    continuations: {
      continues: [{ session_id: 'br_2', basis: 'started_by_button' }, { session_id: 'br_1', basis: 'named_by_id', event_id: 7 }],
      continued_by: [{ session_id: 'br_9', basis: 'forked' }],
    },
  }

  it('shows the newest beside the name with how many more, and all of them in the menu', () => {
    expect(drawn(createElement(ContinuesChip, { lookup }))).toBe('↖ continues br_2 +1')
    expect(drawn(createElement(ContinuationsSection, { lookup }))).toBe(
      'Continues br_2 started by a button in it br_1 named by its id Continued by br_9 forked from it',
    )
  })

  it('draws nothing for a chat that continues none, and says when it could not ask', () => {
    const none: SessionContinuationsLookup = { state: 'found', continuations: { continues: [], continued_by: [] } }
    expect(drawn(createElement(ContinuesChip, { lookup: none })) + drawn(createElement(ContinuationsSection, { lookup: none }))).toBe('')
    expect(drawn(createElement(ContinuationsSection, { lookup: { state: 'failed', error: 'HTTP 502' } }))).toContain('Could not read what it continues: HTTP 502')
  })
})

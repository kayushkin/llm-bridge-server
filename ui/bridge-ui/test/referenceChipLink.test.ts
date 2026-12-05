import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { MemoryRouter } from 'react-router-dom'
import { describe, expect, it } from 'vitest'
import { ReferenceChip } from '../src/components/chat/ReferenceChip'

// A chip whose record has a page is a link to it, so a middle click, a Ctrl or
// Cmd click and the browser's link menu open the page in a new tab. A plain
// click still pins the panel (asserted in dash's e2e/chat-ref-chips.spec.ts,
// which drives a real browser).

const chip = (open: Parameters<typeof ReferenceChip>[0]['open']) =>
  renderToStaticMarkup(
    createElement(ReferenceChip, {
      refId: 'prediction_000001',
      kind: 'prediction',
      typeName: 'Prediction',
      glyph: '🎲',
      label: 'The build passes on the first run',
      open,
    }),
  )

describe('a chip and its page', () => {
  it('is a link to the record’s page, and still a button to assistive technology', () => {
    const html = chip({ href: '/predictions?id=prediction_000001' })
    expect(html).toMatch(/^<span class="ref-chip-wrap"[^>]*><a href="\/predictions\?id=prediction_000001"/)
    expect(html).toContain('role="button"')
    expect(html).toContain('<span class="ref-chip-label">The build passes on the first run</span>')
  })

  it('is a link when the host also opens the record in place', () => {
    const html = chip({ href: '/?session=br_1', onOpen: () => {}, label: 'Open chat' })
    expect(html).toContain('<a href="/?session=br_1"')
  })

  it('is no link when the record has no page', () => {
    expect(chip({ onOpen: () => {} })).not.toContain('<a ')
    expect(chip(null)).not.toContain('<a ')
    // Still reachable with Tab and announced as a button: the panel is all it opens.
    expect(chip(null)).toMatch(/<span class="ref-chip ref-chip-item" role="button" tabindex="0"/)
  })

  it('carries the base the pages are served under, so a middle click opens the page and not the JSON route', () => {
    // llm-bridge-server serves these pages at /ui/; /notes on its own is a JSON route there.
    const html = renderToStaticMarkup(
      createElement(
        MemoryRouter,
        { basename: '/ui', initialEntries: ['/ui/'] },
        createElement(ReferenceChip, {
          refId: '5bb7f050-3e10-441b-a866-4ac785f04181',
          kind: 'todo',
          typeName: 'Todo',
          glyph: '☐',
          label: 'Write the release notes',
          open: { href: '/notes?id=5bb7f050-3e10-441b-a866-4ac785f04181' },
        }),
      ),
    )
    expect(html).toContain('href="/ui/notes?id=5bb7f050-3e10-441b-a866-4ac785f04181"')
    expect(html).not.toContain('href="/notes?id=')
  })
})

import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { describe, expect, it } from 'vitest'
import { SignalStack, type SignalEntry } from '../src/components/chat/SignalStack'

function entry(id: string): SignalEntry {
  return {
    id, title: 'Same session title', preview: `Question ${id}`, count: 1,
    updatedAt: '2026-10-10T12:00:00Z', content: `Reply form ${id}`,
    address: `/chat?session=${id}`,
  }
}

describe('SignalStack', () => {
  const entries = [entry('one'), entry('two')]
  it('shows the first form and leaves the other question visible without mounting its form', () => {
    const html = renderToStaticMarkup(createElement(SignalStack, { entries, initialOpen: true, label: 'Chats' }))
    expect(html).toContain('Reply form one')
    expect(html).toContain('Question two')
    expect(html).not.toContain('Reply form two')
    expect(html).toContain('Collapse all')
  })

  it('defers every background request until opened', () => {
    const html = renderToStaticMarkup(createElement(SignalStack, { entries, label: 'Background' }))
    expect(html).toContain('Question one')
    expect(html).not.toContain('Reply form')
    expect(html).toContain('Expand all')
  })
})

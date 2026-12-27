import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { act, createElement as h, type ContextType } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { parseHTML } from 'linkedom'
import { ChatContext } from '@kayushkin/chat-core'
import { SpanRow } from '../src/components/chat/TurnList'
import type { RenderItem } from '../src/transcriptRows'

const ts = '2026-01-01T10:00:00Z'
const chat = { api: {} } as ContextType<typeof ChatContext>
const step = (key: string, content: { thinking?: string; narration?: string; prose?: string }): RenderItem => ({
  kind: 'assistant', key, ts, prose: '', narration: '', thinking: '', errors: [], entryIds: [key], ...content,
})

let root: Root
beforeEach(() => {
  const { window } = parseHTML('<html><body><main></main></body></html>')
  vi.stubGlobal('window', window)
  vi.stubGlobal('document', window.document)
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true)
  root = createRoot(document.querySelector('main')!)
})
afterEach(() => {
  act(() => root.unmount())
  vi.unstubAllGlobals()
})

/** Every reasoning and narration box drawn, top to bottom: its text, whether it
 *  stands open, and whether it shows the dots of a box still being written. */
function boxesOf(items: RenderItem[], streaming: boolean) {
  act(() => root.render(h(ChatContext.Provider, { value: chat }, h(SpanRow, {
    rowKey: 'reply', segments: [{ turnId: 'turn', ts, notification: null, items }],
    agentName: 'assistant', streaming, markdown: false, sourceNamesForEntries: () => [], onActivateSessionRef: () => {},
  }))))
  return [...document.querySelectorAll('details.bc-turns-aside')].map(box => ({
    text: box.querySelector('.bc-turns-aside-text')!.textContent,
    open: !!(box as HTMLDetailsElement).open,
    dots: box.querySelector('.bc-turns-aside-dots') !== null,
  }))
}

it('keeps every box since the last answer open while the reply is written, with dots on the newest alone', () => {
  const items = [
    step('a', { thinking: 'Look first.', narration: 'Looking.' }),
    step('b', { thinking: 'Now I know.' }),
  ]
  expect(boxesOf(items.slice(0, 1), true)).toEqual([
    { text: 'Look first.', open: true, dots: false },
    { text: 'Looking.', open: true, dots: true },
  ])
  expect(boxesOf(items, true)).toEqual([
    { text: 'Look first.', open: true, dots: false },
    { text: 'Looking.', open: true, dots: false },
    { text: 'Now I know.', open: true, dots: true },
  ])
  expect(boxesOf([...items, step('c', { prose: 'The answer.' })], false).map(box => box.open)).toEqual([false, false, false])
})

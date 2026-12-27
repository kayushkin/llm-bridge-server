import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { act, createElement as h, type ContextType } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { parseHTML } from 'linkedom'
import { ChatContext } from '@kayushkin/chat-core'
import { SpanRow } from '../src/components/chat/TurnList'
import type { RenderItem, WorkStep } from '../src/transcriptRows'

const ts = '2026-01-01T10:00:00Z'
const chat = { api: {} } as ContextType<typeof ChatContext>
const item = (key: string, steps: WorkStep[], prose = ''): RenderItem => ({
  kind: 'assistant', key, ts, steps, prose, errors: [], entryIds: [key],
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

function draw(items: RenderItem[], streaming: boolean) {
  act(() => root.render(h(ChatContext.Provider, { value: chat }, h(SpanRow, {
    rowKey: 'reply', segments: [{ turnId: 'turn', ts, notification: null, items }],
    agentName: 'assistant', streaming, markdown: false, sourceNamesForEntries: () => [], onActivateSessionRef: () => {},
  }))))
  return [...document.querySelectorAll('details.bc-turns-aside')].map(box => ({
    label: box.querySelector('.bc-turns-aside-label')!.textContent,
    preview: box.querySelector('.bc-turns-aside-preview')!.textContent,
    steps: [...box.querySelectorAll('.bc-turns-step')].map(el => [el.className.replace('bc-turns-step bc-turns-step-', ''), el.textContent]),
    open: !!(box as HTMLDetailsElement).open,
    dots: box.querySelector('.bc-turns-aside-dots') !== null,
  }))
}

it('draws reasoning and narration as one box, each step under its own kind, and shuts it when the reply is done', () => {
  const steps: WorkStep[] = [
    { kind: 'reasoning', text: 'Look first.' },
    { kind: 'narration', text: 'Looking.' },
    { kind: 'reasoning', text: 'Now I know.\nIt was the log.' },
  ]
  const box = {
    label: 'Reasoning + narration · 3 steps', preview: 'It was the log.',
    steps: steps.map(({ kind, text }) => [kind, text]),
  }
  expect(draw([item('a', steps.slice(0, 2)), item('b', steps.slice(2))], true)).toEqual([{ ...box, open: true, dots: true }])
  expect(document.querySelector('.bc-turns-aside-tag')!.textContent).toBe('reasoning…')
  expect(draw([item('a', steps.slice(0, 2)), item('b', steps.slice(2), 'The answer.')], false)).toEqual([{ ...box, open: false, dots: false }])
})

it('names the one kind a box holds, and counts from two steps', () => {
  const steps: WorkStep[] = [{ kind: 'narration', text: 'Looking.' }, { kind: 'narration', text: 'Testing.' }]
  expect(draw([item('a', steps.slice(0, 1), 'Done.')], false)[0]!.label).toBe('Narration')
  expect(draw([item('a', steps, 'Done.')], false)[0]!.label).toBe('Narration · 2 steps')
  expect(draw([item('a', [{ kind: 'reasoning', text: 'Hm.' }], 'Done.')], false)[0]!.label).toBe('Reasoning')
})

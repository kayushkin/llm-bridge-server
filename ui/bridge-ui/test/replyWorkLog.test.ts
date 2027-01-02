import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, createElement as h, type ContextType } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { parseHTML } from 'linkedom'
import { ChatContext } from '@kayushkin/chat-core'
import { SpanRow } from '../src/components/chat/TurnList'
import { SessionActionsContext } from '../src/components/chat/SessionActions'
import { parseSessionNotice } from '../src/sessionNotices'
import type { RenderItem, SpanSegment, WorkStep } from '../src/transcriptRows'

// A chip looks its record up in the chat's store; here it only says which one it names.
vi.mock('../src/components/chat/RefChip', async (actual) => ({
  ...await actual<typeof import('../src/components/chat/RefChip')>(),
  RefChip: ({ kind, refId }: { kind?: string; refId?: string }) => h('a', { 'data-ref-kind': kind, 'data-ref-id': refId }, 'chip'),
}))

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

function drawSegments(segments: SpanSegment[], streaming = false, placedInProse = new Set<string>()) {
  act(() => root.render(h(ChatContext.Provider, { value: chat }, h(SessionActionsContext.Provider, { value: { newest: new Map(), placedInProse } }, h(SpanRow, {
    segments, agentName: 'assistant', streaming, markdown: false, sourceNamesForEntries: () => [], onActivateSessionRef: () => {},
  })))))
}

function draw(items: RenderItem[], streaming: boolean) {
  drawSegments([{ turnId: 'turn', ts, notice: null, items }], streaming)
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

describe('what happened between the steps', () => {
  const taskEnded = (status: string, summary: string, rest = '') =>
    parseSessionNotice(`<task-notification><task-id>b1</task-id><status>${status}</status><summary>${summary}</summary>${rest}</task-notification>`)
  const passed = taskEnded('completed', 'Background command "Run the tests" completed (exit code 0)')
  const failed = taskEnded('failed', 'Background command "Build the page" failed with exit code 3')
  const segment = (turnId: string, notice: SpanSegment['notice'], ...items: RenderItem[]): SpanSegment => ({ turnId, ts, notice, items })
  const compacted = (key: string): RenderItem => ({ kind: 'marker', key, ts })
  const textOf = (selector: string) => [...document.querySelectorAll(selector)].map(el => el.textContent)

  it('counts them on the shut box, and keeps every line inside in order', () => {
    drawSegments([
      segment('one', null, item('a', [{ kind: 'reasoning', text: 'Look first.' }]), compacted('m1'), item('b', [], 'Waiting on the tests.')),
      segment('two', passed, compacted('m2')),
      segment('three', failed, item('c', [{ kind: 'narration', text: 'Fixing.' }], 'All fixed.')),
    ])
    expect(document.querySelectorAll('.bc-turns-aside')).toHaveLength(1)
    expect(textOf('.bc-turns-aside-label')).toEqual(['Reasoning + narration · 3 steps'])
    expect(textOf('.bc-turns-tally')).toEqual(['1 finished', '1 failed', '2 compacted'])
    expect(textOf('.bc-turns-aside-preview')).toEqual(['Fixing.'])
    expect([...document.querySelector('.bc-turns-aside-lines')!.children].map(el => el.className.split(' ').at(-1))).toEqual([
      'bc-turns-step-reasoning', 'bc-turns-marker-compact', 'bc-turns-step-narration', 'bc-turns-notice', 'bc-turns-marker-compact', 'bc-turns-notice', 'bc-turns-step-narration',
    ])
    expect(textOf('.bc-turns-notice-what')).toEqual(['Run the tests', 'Build the page failed with exit code 3'])
    expect(textOf('.bc-turns-aside ~ .bc-turns-text')).toEqual(['All fixed.'])
  })

  it('draws one alone as its own line, with no box around it', () => {
    drawSegments([segment('one', passed, item('a', [], 'It works.'), compacted('m'))])
    expect(document.querySelectorAll('.bc-turns-aside')).toHaveLength(0)
    expect(textOf('.bc-turns-notice-what')).toEqual(['Run the tests'])
    expect(document.querySelectorAll('.bc-turns-marker-compact')).toHaveLength(1)
  })

  it('draws what a notice carries once it is opened', () => {
    drawSegments([segment('one', taskEnded('completed', 'Agent "Look" finished', '<result>Found it.</result>'))])
    expect(document.querySelector('.bc-turns-notice-body')).toBeNull()
    const line = document.querySelector('.bc-turns-notice') as HTMLDetailsElement
    line.open = true
    act(() => { line.dispatchEvent(new window.Event('toggle')) })
    expect(textOf('.bc-turns-notice-body .bc-turns-text')).toEqual(['Found it.'])
    expect(textOf('.bc-turns-notice-facts dt')).toEqual(['Task id'])
  })

  it('leaves a status line that names a button in the reply, where the button can be pressed', () => {
    const offer = item('a', [], 'It is merged. session_action_000012 puts it live.')
    const segments = [segment('one', null, offer), segment('two', passed, item('b', [], 'Done.'))]
    drawSegments(segments, false, new Set(['session_action_000012']))
    expect(textOf('.bc-turns-aside')).toEqual([])
    expect(textOf('.bc-turns-assistant > .bc-turns-text')).toEqual(['It is merged. session_action_000012 puts it live.', 'Done.'])
    drawSegments(segments)
    expect(textOf('.bc-turns-aside .bc-turns-step')).toEqual(['It is merged. session_action_000012 puts it live.'])
  })
})

it('stands each subagent\'s steps under its own name, and previews only the agent\'s own words', () => {
  draw([item('a', [
    { kind: 'narration', text: 'Two are at work.' },
    { kind: 'reasoning', text: 'The sleeve.', writtenBySessionId: 'br_1700000000000000001' },
    { kind: 'narration', text: 'Done.', writtenBySessionId: 'br_1700000000000000001' },
    { kind: 'narration', text: 'The hem.', writtenBySessionId: 'br_1700000000000000002' },
  ])], false)
  const groups = [...document.querySelectorAll('.bc-turns-subagent-steps')].map(group => ({
    session: group.querySelector('.bc-turns-subagent-name [data-ref-id]')!.getAttribute('data-ref-id'),
    steps: [...group.querySelectorAll('.bc-turns-step')].map(step => step.textContent),
  }))
  expect(groups).toEqual([
    { session: 'br_1700000000000000001', steps: ['The sleeve.', 'Done.'] },
    { session: 'br_1700000000000000002', steps: ['The hem.'] },
  ])
  expect(document.querySelector('.bc-turns-aside-lines > .bc-turns-step')!.textContent).toBe('Two are at work.')
  expect(document.querySelector('.bc-turns-aside-preview')!.textContent).toBe('Two are at work.')
})

it('names the chat a notice is from or for with its chip', () => {
  const notice = { ...parseSessionNotice('<cross-session-message from-name="Spring fair">\nBooked.\n</cross-session-message>')!, session: { id: 'br_1700000000000000003', leadIn: 'Message from' } }
  drawSegments([{ turnId: 'turn', ts, notice, items: [] }])
  const what = document.querySelector('.bc-turns-notice-what')!
  expect(what.textContent).toBe('Message from chip')
  expect(what.querySelector('[data-ref-id]')!.getAttribute('data-ref-id')).toBe('br_1700000000000000003')
})

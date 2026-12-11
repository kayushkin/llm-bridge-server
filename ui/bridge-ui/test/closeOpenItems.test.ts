import { describe, expect, it } from 'vitest'
import { groupSignalsByRequest, signalFromWire, type LooseEnd, type Signal, type SignalWire } from '@kayushkin/chat-core'
import type { OrchestratorRemark } from '../src/chatBriefSections'
import {
  closeAllHoverLabel,
  closeAllOffered,
  closeInOrder,
  closeProgressWords,
  closeRunReport,
  closeStepsSummary,
  refusalSaysAlreadyClosed,
  stepsAcknowledgingNotifications,
  stepsClosingChat,
  trayOffersCloseAll,
  type CloseStep,
} from '../src/closeOpenItems'

function signal(overrides: Partial<SignalWire> & { id: string }): Signal {
  return signalFromWire({
    session_id: 'br_a',
    session_type: 'interactive',
    kind: 'question',
    source: 'tool',
    surface: 'chat',
    title: overrides.id,
    state: 'open',
    created_at: '2026-12-08T10:00:00Z',
    ...overrides,
  })
}

const question = (id: string) => signal({ id })
const notice = (id: string) => signal({ id, kind: 'notification' })

function looseEnd(id: string): LooseEnd {
  return {
    id,
    sessionId: 'br_a',
    kind: 'offer',
    text: `text of ${id}`,
    context: '',
    state: 'open',
    resolution: '',
    createdAt: '2026-12-08T10:00:00Z',
    resolvedAt: null,
  }
}

const remark = (id: string): OrchestratorRemark => ({ id, session_id: 'br_a', text: `text of ${id}`, created_at: '' })

function described(step: CloseStep): string {
  switch (step.kind) {
    case 'acknowledge_notification':
    case 'dismiss_question':
      return `${step.kind} ${step.signal.id}`
    case 'close_remark':
      return `${step.kind} ${step.remark.id}`
    case 'dismiss_loose_end':
      return `${step.kind} ${step.looseEnd.id}`
  }
}

describe('what a bulk close closes, and in what order', () => {
  it('closes a chat notices first, then remarks, then loose ends, and its questions last', () => {
    const steps = stepsClosingChat({
      signals: [question('q1'), notice('n1'), question('q2'), notice('n2')],
      looseEnds: [looseEnd('le1'), looseEnd('le2')],
      remarks: [remark('r1')],
    })
    expect(steps.map(described)).toEqual([
      'acknowledge_notification n1',
      'acknowledge_notification n2',
      'close_remark r1',
      'dismiss_loose_end le1',
      'dismiss_loose_end le2',
      'dismiss_question q1',
      'dismiss_question q2',
    ])
  })

  it('acknowledges the notices of a group that also asks, and leaves its question open', () => {
    const requests = groupSignalsByRequest([
      signal({ id: 'q', request_id: 'req-1' }),
      signal({ id: 'n', request_id: 'req-1', kind: 'notification' }),
      notice('alone'),
    ])
    expect(stepsAcknowledgingNotifications(requests).map(described)).toEqual([
      'acknowledge_notification n',
      'acknowledge_notification alone',
    ])
  })

  it('offers a bulk button for two items or more', () => {
    expect(closeAllOffered([])).toBe(false)
    expect(closeAllOffered(stepsClosingChat({ signals: [notice('n')], looseEnds: [], remarks: [] }))).toBe(false)
    expect(closeAllOffered(stepsClosingChat({ signals: [notice('n')], looseEnds: [looseEnd('le')], remarks: [] }))).toBe(true)
  })

  it('offers Close all in the tray only where Skip all or Clear all would not do the same', () => {
    const offered = (signals: Signal[], looseEnds: LooseEnd[], remarks: OrchestratorRemark[]) =>
      trayOffersCloseAll(stepsClosingChat({ signals, looseEnds, remarks }))
    expect(offered([question('q1'), question('q2')], [], [])).toBe(false)
    expect(offered([notice('n1'), notice('n2')], [], [])).toBe(false)
    expect(offered([question('q1'), notice('n1')], [], [])).toBe(true)
    expect(offered([], [looseEnd('le1'), looseEnd('le2')], [])).toBe(true)
    expect(offered([], [], [remark('r1'), remark('r2')])).toBe(true)
    expect(offered([], [looseEnd('le1')], [])).toBe(false)
  })
})

describe('what a bulk button says', () => {
  it('names each kind it closes, in its order', () => {
    const steps = stepsClosingChat({
      signals: [question('q1'), notice('n1'), notice('n2')],
      looseEnds: [looseEnd('le1'), looseEnd('le2'), looseEnd('le3')],
      remarks: [remark('r1')],
    })
    expect(closeStepsSummary(steps)).toBe('2 notices, 1 orchestrator remark, 3 loose ends and 1 question')
    expect(closeStepsSummary(steps.slice(0, 2))).toBe('2 notices')
    expect(closeStepsSummary([])).toBe('nothing')
  })

  it('warns on hover that dismissing a question denies a waiting tool call, only when a question is in it', () => {
    expect(
      closeAllHoverLabel(stepsClosingChat({ signals: [question('q1'), notice('n1')], looseEnds: [], remarks: [] })),
    ).toBe(
      'Closes 1 notice and 1 question, the questions last. Dismissing a question denies its tool call if the call still waits. Stops at the first that fails.',
    )
    expect(closeAllHoverLabel(stepsClosingChat({ signals: [], looseEnds: [looseEnd('le1'), looseEnd('le2')], remarks: [] }))).toBe(
      'Closes 2 loose ends. Stops at the first that fails.',
    )
  })

  it('counts the item being closed now while it runs', () => {
    expect(closeProgressWords('Closing', { closed: 0, total: 7 })).toBe('Closing 1 of 7…')
    expect(closeProgressWords('Acknowledging', { closed: 2, total: 7 })).toBe('Acknowledging 3 of 7…')
    expect(closeProgressWords('Closing', { closed: 7, total: 7 })).toBe('Closing 7 of 7…')
  })
})

describe('closeInOrder', () => {
  const steps = stepsClosingChat({
    signals: [question('q1'), notice('n1')],
    looseEnds: [looseEnd('le1')],
    remarks: [],
  })

  it('closes one at a time, in order, and says nothing when every one closed', async () => {
    const closed: string[] = []
    const counts: number[] = []
    const run = await closeInOrder(
      steps,
      async step => {
        closed.push(described(step))
      },
      count => counts.push(count),
    )
    expect(closed).toEqual(['acknowledge_notification n1', 'dismiss_loose_end le1', 'dismiss_question q1'])
    expect(counts).toEqual([1, 2, 3])
    expect(run).toEqual({ closed: 3, total: 3, stoppedAt: null })
    expect(closeRunReport(run)).toBeNull()
  })

  it('stops at the first refusal, leaves the rest alone, and names the item and the refusal', async () => {
    const tried: string[] = []
    const run = await closeInOrder(steps, async step => {
      tried.push(described(step))
      if (step.kind === 'dismiss_loose_end') throw new Error('POST /sessions/br_a/loose-ends/le1/dismiss answered 500')
    })
    expect(tried).toEqual(['acknowledge_notification n1', 'dismiss_loose_end le1'])
    expect(run.closed).toBe(1)
    expect(closeRunReport(run)).toBe(
      'Closed 1 of 3, then stopped at the loose end “text of le1”: POST /sessions/br_a/loose-ends/le1/dismiss answered 500',
    )
  })
})

describe('refusalSaysAlreadyClosed', () => {
  const looseEndStep: CloseStep = { kind: 'dismiss_loose_end', looseEnd: looseEnd('le1') }
  const remarkStep: CloseStep = { kind: 'close_remark', remark: remark('r1') }
  const questionStep: CloseStep = { kind: 'dismiss_question', signal: question('q1') }

  it("reads llm-bridge-server's not-open refusal for a loose end as closed", () => {
    const body = JSON.stringify({ error: { code: 'loose_end_not_open', message: 'loose end le1 is already dismissed' } })
    expect(refusalSaysAlreadyClosed(looseEndStep, { status: 409, body })).toBe(true)
  })

  it("reads the orchestrator's 409 for a remark as closed", () => {
    expect(refusalSaysAlreadyClosed(remarkStep, { status: 409, body: '{"error":"remark is already closed"}' })).toBe(true)
  })

  it('stops on every other refusal', () => {
    const otherConflict = JSON.stringify({ error: { code: 'session_busy', message: 'later' } })
    expect(refusalSaysAlreadyClosed(looseEndStep, { status: 409, body: otherConflict })).toBe(false)
    expect(refusalSaysAlreadyClosed(looseEndStep, { status: 409, body: 'not json' })).toBe(false)
    expect(refusalSaysAlreadyClosed(looseEndStep, { status: 404, body: 'loose end not found' })).toBe(false)
    expect(refusalSaysAlreadyClosed(remarkStep, { status: 404, body: '{"error":"unknown remark"}' })).toBe(false)
    expect(refusalSaysAlreadyClosed(questionStep, { status: 409, body: '' })).toBe(false)
  })
})

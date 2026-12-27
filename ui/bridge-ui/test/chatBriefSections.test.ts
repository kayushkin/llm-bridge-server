import { describe, expect, it } from 'vitest'
import { groupSignalsByRequest, signalFromWire, type SessionBrief, type Signal, type SignalWire } from '@kayushkin/chat-core'
import { chatBriefSections, type OrchestratorRemark } from '../src/chatBriefSections'

function brief(sessionId: string, openLooseEndIds: string[] = []): SessionBrief {
  return {
    sessionId,
    overallGoal: `goal of ${sessionId}`,
    currentStep: '',
    revisionCount: 1,
    createdAt: '2026-11-02T18:00:00Z',
    updatedAt: '2026-11-02T18:00:00Z',
    revisions: [],
    looseEnds: openLooseEndIds.map(id => ({
      id, sessionId, kind: 'question', text: id, context: '', state: 'open', resolution: '',
      createdAt: '2026-11-02T18:00:00Z', resolvedAt: null,
    })),
  }
}

function signal(overrides: Partial<SignalWire> & { id: string; session_id: string }): Signal {
  return signalFromWire({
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

const question = (id: string, sessionId: string, requestId = '') => signal({ id, session_id: sessionId, request_id: requestId })
const notice = (id: string, sessionId: string, createdAt: string, requestId = '') =>
  signal({ id, session_id: sessionId, kind: 'notification', created_at: createdAt, request_id: requestId })

const remark = (sessionId: string): OrchestratorRemark => ({ id: `remark_${sessionId}`, session_id: sessionId, text: 't', created_at: '' })

const ids = (requests: { signals: Signal[] }[]) => requests.map(request => request.signals.map(s => s.id))

describe('chatBriefSections', () => {
  it('puts a chat with a loose end, a remark or a question in waiting, and draws its questions only in its card', () => {
    const sections = chatBriefSections(
      [brief('br_loose', ['loose_1']), brief('br_quiet'), brief('br_signal'), brief('br_remark')],
      groupSignalsByRequest([
        question('q1', 'br_signal', 'req-signal'),
        question('q2', 'br_signal', 'req-signal'),
        question('q-no-brief', 'br_no_brief'),
      ]),
      [remark('br_remark')],
    )
    expect(sections.waiting.map(card => [card.brief.sessionId, card.waitingCount])).toEqual([
      ['br_loose', 1],
      ['br_signal', 2],
      ['br_remark', 1],
    ])
    expect(sections.quiet.map(card => card.brief.sessionId)).toEqual(['br_quiet'])
    expect(sections.waitingWithoutBrief.map(chat => [chat.sessionId, chat.itemCount])).toEqual([['br_no_brief', 1]])
    expect(sections.notificationsToAcknowledge).toEqual([])
  })

  it('takes every notification off the cards and out of the questions, into one list, newest first', () => {
    const sections = chatBriefSections(
      [brief('br_mixed'), brief('br_notices_only')],
      groupSignalsByRequest([
        // one tool call asking a question and reporting a notice together
        question('q-mixed', 'br_mixed', 'req-mixed'),
        notice('n-mixed', 'br_mixed', '2026-12-08T10:05:00Z', 'req-mixed'),
        notice('n-only-old', 'br_notices_only', '2026-12-08T09:00:00Z'),
        notice('n-no-brief', 'br_no_brief', '2026-12-08T11:00:00Z'),
        notice('n-only-new', 'br_notices_only', '2026-12-08T10:30:00Z'),
      ]),
      [],
    )
    expect(ids(sections.notificationsToAcknowledge)).toEqual([['n-no-brief'], ['n-only-new'], ['n-mixed'], ['n-only-old']])

    const [mixed] = sections.waiting
    expect(mixed?.brief.sessionId).toBe('br_mixed')
    // its question stays on the card, under the request id it was asked with
    expect(mixed?.questionRequests.map(request => [request.requestId, request.signals.map(s => s.id)])).toEqual([
      ['req-mixed', ['q-mixed']],
    ])
    // its notice is counted under To acknowledge, not in the card's waiting count
    expect(mixed?.waitingCount).toBe(1)
    expect(ids(mixed?.notificationRequests ?? [])).toEqual([['n-mixed']])

    // a chat whose only open items are notices has nothing to answer
    expect(sections.quiet.map(card => [card.brief.sessionId, ids(card.notificationRequests)])).toEqual([
      ['br_notices_only', [['n-only-old'], ['n-only-new']]],
    ])
    expect(sections.waitingWithoutBrief).toEqual([])
  })
})

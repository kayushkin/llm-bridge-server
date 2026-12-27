import { describe, expect, it } from 'vitest'
import { groupSignalsByRequest, openLooseEnds, signalFromWire, type LooseEnd, type SessionBrief, type Signal } from '@kayushkin/chat-core'
import { chatBriefSections, type OrchestratorRemark } from '../src/chatBriefSections'
import { chatsNeedingYou, needsYouInWords } from '../src/chatsNeedingYou'

const signal = (id: string, sessionId: string, kind: string, createdAt: string, requestId = ''): Signal =>
  signalFromWire({
    id, session_id: sessionId, session_type: 'interactive', kind, source: 'tool', request_id: requestId, surface: 'chat',
    title: id, state: 'open', created_at: createdAt,
  })
const looseEnd = (id: string, sessionId: string, createdAt: string): LooseEnd => ({
  id, sessionId, kind: 'offer', text: id, context: '', state: 'open', resolution: '', createdAt, resolvedAt: null,
})
const remark = (id: string, sessionId: string, createdAt: string): OrchestratorRemark =>
  ({ id, session_id: sessionId, text: id, created_at: createdAt })
const brief = (sessionId: string, looseEnds: LooseEnd[]): SessionBrief => ({
  sessionId, overallGoal: 'g', currentStep: '', revisionCount: 1, createdAt: '2026-12-01T00:00:00Z',
  updatedAt: '2026-12-01T00:00:00Z', revisions: [], looseEnds,
})

const operatorRequests = groupSignalsByRequest([
  // three questions in one chat, two of them asked together beside a notice
  signal('q1', 'br_asks', 'question', '2026-12-02T10:00:00Z', 'req-1'),
  signal('q2', 'br_asks', 'question', '2026-12-02T10:00:00Z', 'req-1'),
  signal('n1', 'br_asks', 'notification', '2026-12-09T10:00:00Z', 'req-1'),
  signal('q3', 'br_asks', 'question', '2026-12-03T10:00:00Z'),
  signal('q4', 'br_no_brief', 'question', '2026-12-04T10:00:00Z'),
  signal('n2', 'br_only_notices', 'notification', '2026-12-08T10:00:00Z'),
])
const looseEnds = [
  looseEnd('l1', 'br_asks', '2026-12-01T10:00:00Z'),
  looseEnd('l2', 'br_loose', '2026-12-05T10:00:00Z'),
  looseEnd('l3', 'br_loose', '2026-12-06T10:00:00Z'),
]
const remarks = [remark('r1', 'br_remarked', '2026-12-07T10:00:00Z'), remark('r2', 'br_remark_no_brief', '')]

describe('chatsNeedingYou', () => {
  const chats = chatsNeedingYou({ looseEnds, operatorRequests, remarks })

  it('answers each chat once, however much in it waits, and leaves out one with only notices', () => {
    expect(chats.map(chat => [chat.sessionId, chat.itemCount])).toEqual([
      // a question first, the newest first among those
      ['br_no_brief', 1],
      ['br_asks', 4],
      ['br_remarked', 1],
      ['br_loose', 2],
      ['br_remark_no_brief', 1],
    ])
  })

  it('dates a chat by the newest thing that waits in it, not by a notice', () => {
    const newest = new Map(chats.map(chat => [chat.sessionId, chat.newestItemAt]))
    expect(newest.get('br_asks')).toBe('2026-12-03T10:00:00Z')
    expect(newest.get('br_loose')).toBe('2026-12-06T10:00:00Z')
    expect(newest.get('br_remark_no_brief')).toBe('')
  })

  it('counts what the signals page counts, from the loose ends alone or from the whole briefs', () => {
    const briefs = [
      brief('br_asks', [looseEnds[0]!]), brief('br_loose', looseEnds.slice(1)), brief('br_remarked', []),
      brief('br_only_notices', []), brief('br_quiet', []),
    ]
    const page = chatBriefSections(briefs, operatorRequests, remarks)
    expect(briefs.flatMap(openLooseEnds)).toHaveLength(looseEnds.length)
    const onThePage = [...page.waiting.map(card => card.brief.sessionId), ...page.waitingWithoutBrief.map(chat => chat.sessionId)]
    expect([...onThePage].sort()).toEqual(chats.map(chat => chat.sessionId).sort())
    expect(page.waiting).toHaveLength(3)
    expect(page.waitingWithoutBrief).toHaveLength(2)
  })
})

describe('needsYouInWords', () => {
  it('names chats and connected servers’ messages apart', () => {
    expect(needsYouInWords(0, 0)).toBe('Nothing needs you')
    expect(needsYouInWords(1, 0)).toBe('1 chat needs you')
    expect(needsYouInWords(12, 0)).toBe('12 chats need you')
    expect(needsYouInWords(0, 1)).toBe('1 message from connected servers needs you')
    expect(needsYouInWords(3, 2)).toBe('3 chats and 2 messages from connected servers need you')
  })
})

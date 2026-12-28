import { describe, expect, it } from 'vitest'
import type { Entry, TurnModel } from '@kayushkin/chat-core'
import { replyMessagesOf } from '../src/voice/replySnapshot'

function chatOf(...entries: Array<Partial<Entry> & { id: string }>): TurnModel {
  const whole = entries.map((entry) => ({
    turnId: 't1', role: 'assistant', kind: 'text', source: 'harness', eventId: 1, ts: '', origin: 'live', duplicate: false, primary: true, ...entry,
  }) as Entry)
  const turnIds = [...new Set(whole.map((entry) => entry.turnId))]
  return {
    sessionId: 's',
    turns: turnIds.map((id) => ({ id, role: 'assistant', ts: '', entryIds: whole.filter((entry) => entry.turnId === id).map((entry) => entry.id) })),
    entries: Object.fromEntries(whole.map((entry) => [entry.id, entry])),
    validator: { maxEventId: 1, eventCount: 1, updatedAt: '' },
  } as TurnModel
}

describe('replyMessagesOf', () => {
  it('leaves out the person, thinking, tool calls, errors, second copies and subagents', () => {
    const messages = replyMessagesOf(chatOf(
      { id: 'u', role: 'user', text: 'Hi', messageId: 'u' },
      { id: 'th', kind: 'thinking', text: 'Hmm', messageId: 'm1' },
      { id: 'a', text: 'Let me look.', messageId: 'm1' },
      { id: 'tool', kind: 'tool_call', role: 'tool', messageId: 'm1' },
      { id: 'sub', text: 'From a helper', messageId: 'm9', harnessParentId: 'tool' },
      { id: 'copy', text: 'Let me look.', messageId: 'm1', duplicate: true },
      { id: 'err', kind: 'error', text: 'Boom', messageId: 'm2' },
      { id: 'b', text: 'Done', messageId: 'm2' },
    ))
    expect(messages).toEqual([
      { id: 'm1', turnId: 't1', text: 'Let me look.', complete: true, commentary: true },
      { id: 'm2', turnId: 't1', text: 'Done', complete: false, commentary: false },
    ])
  })

  it('keeps a message’s id when the stored copy takes the streamed one’s place', () => {
    const streamed = replyMessagesOf(chatOf({ id: 'm1_text', text: 'All done.', messageId: 'm1' }))
    const stored = replyMessagesOf(chatOf(
      { id: 'e_1', text: 'All done.', messageId: 'm1', origin: 'page', duplicate: true },
      { id: 'e_2', kind: 'result', text: 'All done.', messageId: 'm1', origin: 'page' },
    ))
    expect(stored.map(({ id, text }) => [id, text])).toEqual(streamed.map(({ id, text }) => [id, text]))
  })

  it('does not take a harness’s closing copy of the answer for a new message', () => {
    const messages = replyMessagesOf(chatOf(
      { id: 'a', text: 'All done.', messageId: 'm1' },
      { id: 'r', kind: 'result', text: 'All done.\n', messageId: 'm2' },
    ))
    expect(messages.map(({ id }) => id)).toEqual(['m1'])
  })

  it('knows a finished message by its whole block, by what follows it, and by the end of the turn', () => {
    const open = { id: 'a', text: 'Half a', messageId: 'm1' }
    expect(replyMessagesOf(chatOf(open))[0]!.complete).toBe(false)
    expect(replyMessagesOf(chatOf({ ...open, wholeBlocksText: 'Half a' }))[0]!.complete).toBe(true)
    expect(replyMessagesOf(chatOf(open, { id: 'x', kind: 'meta', role: 'system' }))[0]!.complete).toBe(false)
    expect(replyMessagesOf(chatOf(open, { id: 'c', kind: 'tool_call', role: 'tool', messageId: 'm2' }))[0]!.complete).toBe(true)
  })

  it('takes the harness’s own word for a remark', () => {
    const [remark, answer] = replyMessagesOf(chatOf(
      { id: 'a', text: 'Looking.', messageId: 'm1', messagePhase: 'commentary' },
      { id: 'b', text: 'Here.', messageId: 'm2', messagePhase: 'final_answer' },
      { id: 'c', kind: 'tool_call', role: 'tool', messageId: 'm2' },
    ))
    expect([remark!.commentary, answer!.commentary]).toEqual([true, false])
  })
})

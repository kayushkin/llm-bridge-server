import { describe, expect, it } from 'vitest'
import type { Entry } from '@kayushkin/chat-core'
import { testRuns } from '../src/components/chat/Outputs'
import { sideCommand } from '../src/components/chat/SendOptions'

describe('Outputs', () => {
  it('pairs settled and live tests by tool id and leaves out unfinished calls and unrelated commands', () => {
    const call = { kind: 'tool_call', toolId: 'one', eventId: 1, toolInput: { command: 'go test ./...' } } as Entry
    const result = { kind: 'tool_result', toolId: 'one', eventId: 2, toolResult: 'ok' } as Entry
    const live = { ...call, toolId: 'two', eventId: 3, toolInput: { cmd: 'cd app && npm test' }, toolResult: 'failed' }
    const unfinished = { ...call, toolId: 'three', eventId: 4 }
    const other = { ...live, toolId: 'four', eventId: 5, toolInput: { command: 'git status' } }
    expect(testRuns({ result, live, unfinished, call, other })).toEqual([
      { command: 'cd app && npm test', result: live },
      { command: 'go test ./...', result },
    ])
  })
})

describe('the side question command', () => {
  it('recognizes only a leading command word', () => {
    expect('/btw what changed?'.replace(sideCommand, '')).toBe('what changed?')
    expect(sideCommand.test('/BTW')).toBe(true)
    expect(sideCommand.test('/btwfile')).toBe(false)
    expect(sideCommand.test('Explain /btw')).toBe(false)
  })
})

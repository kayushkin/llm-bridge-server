import { describe, expect, it } from 'vitest'
import type { SessionSummary } from '@kayushkin/chat-core'
import {
  countRunningSessions,
  runningSubagentsText,
  statusDotStateWithSubagents,
} from '../src/components/chat/statusWithSubagents'

function sessionIn(state: string): SessionSummary {
  return { sessionId: `br_${state}`, state } as SessionSummary
}

describe('a session whose subagent sessions still work', () => {
  it('counts only the subagents in the middle of a turn', () => {
    // The parent that prompted this: three delegates working, one idle, one aborted.
    const subagents = ['tool_running', 'model_generating', 'tool_running', 'idle', 'aborted'].map(sessionIn)
    expect(countRunningSessions(subagents)).toBe(3)
    expect(countRunningSessions([])).toBe(0)
  })

  it('draws an idle parent as background work while any subagent runs', () => {
    expect(statusDotStateWithSubagents('idle', 3)).toBe('background_tasks_running')
    expect(statusDotStateWithSubagents('idle', 0)).toBe('idle')
  })

  it('leaves every other state of the parent as it is', () => {
    for (const own of [
      'tool_running',
      'model_generating',
      'background_tasks_running',
      'awaiting_user',
      'awaiting_permission',
      'error',
      'aborted',
      'completed',
    ]) {
      expect(statusDotStateWithSubagents(own, 2)).toBe(own)
    }
  })

  it('says how many subagents work, and nothing when none does', () => {
    expect(runningSubagentsText(1)).toBe('1 subagent working')
    expect(runningSubagentsText(3)).toBe('3 subagents working')
    expect(runningSubagentsText(0)).toBe('')
  })
})

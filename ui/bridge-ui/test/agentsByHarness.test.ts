import { describe, expect, it } from 'vitest'
import { agentsByHarness, harnessGroupIcon } from '../src/agentsByHarness'

describe('agentsByHarness', () => {
  it('groups by the harness field the server sends, with no undefined group', () => {
    const grouped = agentsByHarness([
      { name: 'writer', harness: 'claude_code', harness_emoji: 'C' },
      { name: 'reviewer', harness: 'codex', harness_emoji: 'X' },
      { name: 'helper', harness: 'claude_code', harness_emoji: 'C', is_default: true },
    ])
    expect(Object.keys(grouped).sort()).toEqual(['claude_code', 'codex'])
    expect(grouped.claude_code.map(agent => agent.name)).toEqual(['writer', 'helper'])
    expect(grouped).not.toHaveProperty('undefined')
  })

  it('takes the icon from the default agent, then the first, then its own emoji', () => {
    expect(harnessGroupIcon([{ name: 'a', harness: 'h', harness_emoji: '1' }, { name: 'b', harness: 'h', harness_emoji: '2', is_default: true }])).toBe('2')
    expect(harnessGroupIcon([{ name: 'a', harness: 'h', emoji: 'e' }])).toBe('e')
    expect(harnessGroupIcon([])).toBe('')
  })
})

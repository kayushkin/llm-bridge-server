import { describe, expect, it } from 'vitest'
import { shownSettingValue } from '../src/components/chat/sessionSettingPick'

describe('shownSettingValue — a picker shows a pick only on the session it was made on', () => {
  it('shows the saved value when nothing is waiting', () => {
    expect(shownSettingValue(null, 'br_a', 'claude-fable-5-2')).toBe('claude-fable-5-2')
  })

  it('shows the pick on its own session while the server has not answered', () => {
    const pick = { sessionId: 'br_a', value: 'claude-opus-5-5' }
    expect(shownSettingValue(pick, 'br_a', 'claude-fable-5-2')).toBe('claude-opus-5-5')
  })

  it("shows the other session's saved value after a move, even when both saved the same model", () => {
    // The 2026-12-04 case: Opus picked on br_a, then br_b opened. Both were saved as
    // Fable, and br_b showed Opus while it ran Fable.
    const pick = { sessionId: 'br_a', value: 'claude-opus-5-5' }
    expect(shownSettingValue(pick, 'br_b', 'claude-fable-5-2')).toBe('claude-fable-5-2')
  })

  it('shows the saved value on a page with no session open', () => {
    const pick = { sessionId: 'br_a', value: 'claude-opus-5-5' }
    expect(shownSettingValue(pick, null, '')).toBe('')
  })
})

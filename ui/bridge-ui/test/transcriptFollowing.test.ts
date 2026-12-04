import { describe, expect, it } from 'vitest'
import {
  FOLLOWING_THE_END_WITHIN_PIXELS,
  distanceFromTheEnd,
  followsTheEndAfterScroll,
} from '../src/transcriptFollowing'

describe('followsTheEndAfterScroll', () => {
  it('keeps following when the pane grows and the browser moves scrollTop back to the end', () => {
    // The "Waiting on you" banner collapsing: 286px of pane becomes 620px.
    const metrics = { scrollTop: 2134, scrollHeight: 2754, clientHeight: 620 }
    expect(distanceFromTheEnd(metrics)).toBe(0)
    expect(followsTheEndAfterScroll(true, 2468, metrics)).toBe(true)
  })

  it('stops following when the reader scrolls up past the threshold', () => {
    const metrics = { scrollTop: 2368, scrollHeight: 2754, clientHeight: 286 }
    expect(followsTheEndAfterScroll(true, 2468, metrics)).toBe(false)
  })

  it('keeps following through a scroll up that stays within the threshold', () => {
    const metrics = { scrollTop: 2468 - FOLLOWING_THE_END_WITHIN_PIXELS, scrollHeight: 2754, clientHeight: 286 }
    expect(followsTheEndAfterScroll(true, 2468, metrics)).toBe(true)
  })

  it('keeps following when content grows under a reader who did not move', () => {
    const metrics = { scrollTop: 2468, scrollHeight: 3254, clientHeight: 286 }
    expect(followsTheEndAfterScroll(true, 2468, metrics)).toBe(true)
  })

  it('leaves a reader who is scrolled up alone when content grows', () => {
    const metrics = { scrollTop: 1200, scrollHeight: 3254, clientHeight: 286 }
    expect(followsTheEndAfterScroll(false, 1200, metrics)).toBe(false)
  })

  it('does not start following while the reader scrolls down but has not reached the end', () => {
    const metrics = { scrollTop: 2268, scrollHeight: 2754, clientHeight: 286 }
    expect(followsTheEndAfterScroll(false, 2168, metrics)).toBe(false)
  })

  it('starts following when the reader reaches the end', () => {
    const metrics = { scrollTop: 2440, scrollHeight: 2754, clientHeight: 286 }
    expect(followsTheEndAfterScroll(false, 2340, metrics)).toBe(true)
  })
})

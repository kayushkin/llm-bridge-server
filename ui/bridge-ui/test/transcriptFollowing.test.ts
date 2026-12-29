import { describe, expect, it } from 'vitest'
import {
  FOLLOWING_THE_END_WITHIN_PIXELS,
  distanceFromTheEnd,
  followsTheEndAfterScroll,
} from '../src/transcriptFollowing'

describe('followsTheEndAfterScroll', () => {
  /** The end in view, in a pane 286px high. */
  const atTheEnd = { scrollTop: 2468, scrollHeight: 2754, clientHeight: 286 }
  const scrolledTo = (scrollTop: number) => ({ ...atTheEnd, scrollTop })

  it('keeps following when the pane grows and the browser moves scrollTop back to the end', () => {
    // The "Waiting on you" banner collapsing: 286px of pane becomes 620px.
    const metrics = { scrollTop: 2134, scrollHeight: 2754, clientHeight: 620 }
    expect(distanceFromTheEnd(metrics)).toBe(0)
    expect(followsTheEndAfterScroll(true, atTheEnd, metrics)).toBe(true)
  })

  it('keeps following when the rows grow after the browser moved scrollTop back for a taller pane', () => {
    // A sent draft gives its lines back to the pane, and then its message is drawn.
    const metrics = { scrollTop: 2408, scrollHeight: 2824, clientHeight: 346 }
    expect(distanceFromTheEnd(metrics)).toBe(70)
    expect(followsTheEndAfterScroll(true, atTheEnd, metrics)).toBe(true)
  })

  it('stops following when the reader scrolls up, however little', () => {
    expect(followsTheEndAfterScroll(true, atTheEnd, scrolledTo(2368))).toBe(false)
    expect(followsTheEndAfterScroll(true, atTheEnd, scrolledTo(2465))).toBe(false)
  })

  it('stops following a drag so slow that no frame moves a whole pixel', () => {
    let previous = atTheEnd
    let follows = true
    for (let frame = 1; frame <= 4; frame++) {
      const metrics = scrolledTo(atTheEnd.scrollTop - frame * 0.4)
      follows = followsTheEndAfterScroll(follows, previous, metrics)
      previous = metrics
    }
    expect(follows).toBe(false)
  })

  it('counts a fraction of a pixel of rounding as the end', () => {
    expect(followsTheEndAfterScroll(true, atTheEnd, scrolledTo(2467.4))).toBe(true)
  })

  it('keeps following when content grows under a reader who did not move', () => {
    expect(followsTheEndAfterScroll(true, atTheEnd, { ...atTheEnd, scrollHeight: 3254 })).toBe(true)
  })

  it('leaves a reader who is scrolled up alone when content grows', () => {
    const metrics = { scrollTop: 1200, scrollHeight: 3254, clientHeight: 286 }
    expect(followsTheEndAfterScroll(false, scrolledTo(1200), metrics)).toBe(false)
  })

  it('does not follow again while the reader is still moving up near the end', () => {
    expect(followsTheEndAfterScroll(false, scrolledTo(2465), scrolledTo(2462))).toBe(false)
  })

  it('does not start following while the reader scrolls down but has not reached the end', () => {
    expect(followsTheEndAfterScroll(false, scrolledTo(2168), scrolledTo(2268))).toBe(false)
  })

  it('starts following when the reader comes down to the end', () => {
    const nearTheEnd = scrolledTo(atTheEnd.scrollTop - FOLLOWING_THE_END_WITHIN_PIXELS)
    expect(followsTheEndAfterScroll(false, scrolledTo(2340), nearTheEnd)).toBe(true)
  })
})

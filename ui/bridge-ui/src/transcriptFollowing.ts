/** What the transcript's scrolling element says about itself at one moment. */
export interface TranscriptScrollMetrics {
  scrollTop: number
  scrollHeight: number
  clientHeight: number
}

/** The reader counts as reading the end within this many pixels of it. The same
 *  number as `useStickyBottomScroll`'s default, so every pane agrees. */
export const FOLLOWING_THE_END_WITHIN_PIXELS = 40

export function distanceFromTheEnd(metrics: TranscriptScrollMetrics): number {
  return metrics.scrollHeight - metrics.scrollTop - metrics.clientHeight
}

/**
 * Whether the reader is following the end of the transcript after a scroll event.
 *
 * Reaching the end starts it, and only the reader moving up away from the end
 * stops it. Anything else leaves it as it was, because a scroll event also fires
 * when layout moves: the pane shrinking under a question card, the last answer
 * growing. Layout does not get to decide where the reader is.
 *
 * `metrics` must be read from the element when the event fires. The list
 * library's own record of the pane's height is updated by a ResizeObserver,
 * which runs after the scroll events of the same frame: measured 2026-12-03,
 * collapsing the "Waiting on you" banner (now the answer tray) grew the pane from 286px to 620px, the
 * browser moved `scrollTop` back to keep the end in view, and the library's
 * numbers put the reader 334px from an end they were standing on.
 */
export function followsTheEndAfterScroll(
  wasFollowing: boolean,
  previousScrollTop: number,
  metrics: TranscriptScrollMetrics,
): boolean {
  if (distanceFromTheEnd(metrics) <= FOLLOWING_THE_END_WITHIN_PIXELS) return true
  if (metrics.scrollTop < previousScrollTop) return false
  return wasFollowing
}

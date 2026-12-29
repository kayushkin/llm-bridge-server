/** What the transcript's scrolling element says about itself at one moment. */
export interface TranscriptScrollMetrics {
  scrollTop: number
  scrollHeight: number
  clientHeight: number
}

/** A reader coming down is back at the end within this many pixels of it. */
export const FOLLOWING_THE_END_WITHIN_PIXELS = 40

/** `scrollHeight` and `clientHeight` are whole numbers and `scrollTop` is not, so an end
 *  that is in view can measure this far away. */
const ROUNDING_PIXELS = 1

export function distanceFromTheEnd(metrics: TranscriptScrollMetrics): number {
  return metrics.scrollHeight - metrics.scrollTop - metrics.clientHeight
}

/**
 * Whether the reader is following the end of the transcript, now that `scrollTop` has
 * changed from what it was in `previous`.
 *
 * Coming down to the end starts it. Only the reader moving up stops it, and by any
 * distance: a finger dragged slowly covers a few pixels a frame. While a move had to pass
 * 40px to count, and the end was put back until one did, a slow drag never left the end
 * (reported 2026-12-28).
 *
 * The browser moves `scrollTop` up as well, but only as far as the end: when the pane
 * grows or the rows shrink, the end would otherwise stand above the pane's lower edge.
 * That is not the reader. It leaves the end in view, unless the rows have grown again
 * since, and then it left `scrollTop` where the end of the earlier rows was.
 *
 * `metrics` must be read from the element when the event fires. A height kept from a
 * ResizeObserver is a frame behind the scroll events of the frame the pane changes in:
 * measured 2026-12-03, collapsing the "Waiting on you" banner (now the answer tray)
 * grew the pane from 286px to 620px, the browser moved `scrollTop` back to keep the end
 * in view, and the kept height put the reader 334px from an end they were standing on.
 */
export function followsTheEndAfterScroll(
  wasFollowing: boolean,
  previous: TranscriptScrollMetrics,
  metrics: TranscriptScrollMetrics,
): boolean {
  const distance = distanceFromTheEnd(metrics)
  if (distance <= ROUNDING_PIXELS) return true
  const endOfTheEarlierRows = previous.scrollHeight - metrics.clientHeight
  const readerMovedUp = metrics.scrollTop < Math.min(previous.scrollTop, endOfTheEarlierRows - ROUNDING_PIXELS)
  if (readerMovedUp) return false
  return wasFollowing || (metrics.scrollTop > previous.scrollTop && distance <= FOLLOWING_THE_END_WITHIN_PIXELS)
}

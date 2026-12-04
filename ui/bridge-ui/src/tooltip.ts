// The hover label: which attribute carries one, when it shows, and where it sits.
// Everything here is plain logic with no DOM; components/TooltipLayer.tsx listens
// to the page and draws the one label.
//
// The timing rule: the first label waits, so sweeping the pointer across a row of
// controls shows nothing; once one is up, its neighbors show at once and without a
// fade, so reading down a toolbar costs no wait per item. A short while after the
// last one closes the wait comes back.

/** The attribute an element carries to get a hover label. `tooltip()` writes it and
 *  TooltipLayer reads it, so the name is spelled once. */
export const TOOLTIP_ATTRIBUTE = 'data-tooltip'

/** Props that give an element a hover label. Spread them on the element:
 *  `<button {...tooltip('Archive')} aria-label="Archive">`. An absent or empty text
 *  gives no label. It replaces `title`, never joins it: an element with both shows
 *  two labels. A control with no text of its own still needs its `aria-label`. */
export function tooltip(text: string | null | undefined): { [TOOLTIP_ATTRIBUTE]?: string } {
  return text ? { [TOOLTIP_ATTRIBUTE]: text } : {}
}

/** How long the pointer rests on an element before the first label shows. */
export const TOOLTIP_FIRST_SHOW_DELAY_MILLISECONDS = 400

/** How long after a label closes the next one still shows at once. */
export const TOOLTIP_WARM_MILLISECONDS = 300

/** What put the label up. A pointer leaving does not close a label keyboard focus
 *  opened, and focus moving does not close one the pointer opened. */
export type TooltipCause = 'pointer' | 'keyboard'

export interface TooltipShown<Target> {
  target: Target
  cause: TooltipCause
  /** Shown with no wait, so it is drawn with no entrance animation either. */
  instant: boolean
}

/** The clock, passed in so a test can run it by hand. */
export interface TooltipTimers {
  set(callback: () => void, milliseconds: number): unknown
  clear(handle: unknown): void
}

export interface TooltipTiming<Target> {
  /** The pointer is over this labelled element. Called again for the same element
   *  as the pointer crosses its children; that changes nothing. */
  pointerEntered(target: Target): void
  /** The pointer is over no labelled element, or left the page. */
  pointerLeft(): void
  /** Keyboard focus landed on this labelled element. */
  keyboardFocused(target: Target): void
  /** Focus left the labelled element, or landed without the keyboard. */
  focusLeft(): void
  /** The person pressed a pointer button. The label goes, and the element under
   *  the pointer shows none until the pointer leaves it and comes back. */
  pressed(): void
  /** The label must go now: Escape, or its element moved or left the page. The
   *  element under the pointer shows none until the pointer leaves and comes back. */
  dismissed(): void
  /** Stops every pending timer. */
  dispose(): void
}

/** Decides which label is up. `onShownChange` is called with the label to draw, or
 *  null for none, each time that changes. */
export function createTooltipTiming<Target>(
  timers: TooltipTimers,
  onShownChange: (shown: TooltipShown<Target> | null) => void,
): TooltipTiming<Target> {
  let shown: TooltipShown<Target> | null = null
  let hovered: Target | null = null
  // The element whose label was pressed away or dismissed while the pointer was on it.
  let silenced: Target | null = null
  let waiting: { target: Target; handle: unknown } | null = null
  let warm = false
  let warmHandle: unknown = null

  const stopWaiting = () => {
    if (!waiting) return
    timers.clear(waiting.handle)
    waiting = null
  }
  const show = (target: Target, cause: TooltipCause, instant: boolean) => {
    stopWaiting()
    if (warmHandle !== null) { timers.clear(warmHandle); warmHandle = null }
    warm = true
    shown = { target, cause, instant }
    onShownChange(shown)
  }
  const hide = () => {
    if (!shown) return
    shown = null
    onShownChange(null)
    warmHandle = timers.set(() => { warm = false; warmHandle = null }, TOOLTIP_WARM_MILLISECONDS)
  }

  return {
    pointerEntered(target) {
      if (hovered !== target) silenced = null
      hovered = target
      if (silenced === target) return
      if (shown?.target === target) return
      if (waiting?.target === target) return
      if (shown || warm) { show(target, 'pointer', true); return }
      stopWaiting()
      const handle = timers.set(() => { waiting = null; show(target, 'pointer', false) }, TOOLTIP_FIRST_SHOW_DELAY_MILLISECONDS)
      waiting = { target, handle }
    },
    pointerLeft() {
      hovered = null
      silenced = null
      stopWaiting()
      if (shown?.cause === 'pointer') hide()
    },
    keyboardFocused(target) {
      if (shown?.target === target) return
      // Never a wait or a fade for the keyboard: a person tabbing through controls
      // does it too often to sit through either.
      show(target, 'keyboard', true)
    },
    focusLeft() {
      if (shown?.cause === 'keyboard') hide()
    },
    pressed() {
      silenced = hovered
      stopWaiting()
      hide()
    },
    dismissed() {
      silenced = hovered
      stopWaiting()
      hide()
    },
    dispose() {
      stopWaiting()
      if (warmHandle !== null) { timers.clear(warmHandle); warmHandle = null }
    },
  }
}

/** A box on the screen, in viewport pixels. */
export interface TooltipBox { left: number; top: number; width: number; height: number }

export interface TooltipPlacement {
  left: number
  top: number
  /** Which side of its element the label sits on. */
  side: 'top' | 'bottom'
  /** Where, across the label's own width, its element's anchor point is: the point
   *  the entrance animation grows from. */
  originX: number
}

/** The gap between an element and its label. */
const TOOLTIP_GAP_PIXELS = 6
/** How close to the edge of the window a label may come. */
const TOOLTIP_EDGE_MARGIN_PIXELS = 8
/** An element wider than this gets its label at the pointer, not at its middle,
 *  which on a wide row can be far from where the person is looking. */
const TOOLTIP_WIDE_TRIGGER_PIXELS = 240

/** Where the label goes: above its element and centered on it, below when there is
 *  no room above, and never past the edge of the window. `pointerX` is where the
 *  pointer was, or null when the keyboard opened the label. */
export function tooltipPlacement(
  trigger: TooltipBox,
  label: { width: number; height: number },
  viewport: { width: number; height: number },
  pointerX: number | null,
): TooltipPlacement {
  const fitsAbove = trigger.top - TOOLTIP_GAP_PIXELS - label.height >= TOOLTIP_EDGE_MARGIN_PIXELS
  const fitsBelow = trigger.top + trigger.height + TOOLTIP_GAP_PIXELS + label.height <= viewport.height - TOOLTIP_EDGE_MARGIN_PIXELS
  const side = fitsAbove || !fitsBelow ? 'top' : 'bottom'
  const top = side === 'top'
    ? trigger.top - TOOLTIP_GAP_PIXELS - label.height
    : trigger.top + trigger.height + TOOLTIP_GAP_PIXELS

  const anchorX = pointerX !== null && trigger.width > TOOLTIP_WIDE_TRIGGER_PIXELS
    ? Math.min(Math.max(pointerX, trigger.left), trigger.left + trigger.width)
    : trigger.left + trigger.width / 2
  const furthestLeft = Math.max(TOOLTIP_EDGE_MARGIN_PIXELS, viewport.width - TOOLTIP_EDGE_MARGIN_PIXELS - label.width)
  const left = Math.min(Math.max(anchorX - label.width / 2, TOOLTIP_EDGE_MARGIN_PIXELS), furthestLeft)
  const originX = Math.min(Math.max(anchorX - left, 0), label.width)
  return { left, top, side, originX }
}

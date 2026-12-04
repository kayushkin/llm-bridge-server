import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import type { RefObject } from 'react'
import { popupShiftToStayInside } from '../../sessionHeader'

/** Closes a header pop-up on a mousedown outside `wrapRef` or on Escape, while it is open. */
export function useCloseOnOutsideOrEscape(
  wrapRef: RefObject<HTMLElement | null>,
  open: boolean,
  close: () => void,
): void {
  // The newest `close` without re-subscribing the listeners on every render of an
  // open pop-up.
  const closeRef = useRef(close)
  closeRef.current = close
  useEffect(() => {
    if (!open) return
    const onMouseDown = (event: MouseEvent) => {
      if (wrapRef.current && !wrapRef.current.contains(event.target as Node)) closeRef.current()
    }
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') closeRef.current()
    }
    document.addEventListener('mousedown', onMouseDown)
    document.addEventListener('keydown', onKeyDown)
    return () => {
      document.removeEventListener('mousedown', onMouseDown)
      document.removeEventListener('keydown', onKeyDown)
    }
  }, [open, wrapRef])
}

/** How much room the window leaves under a pop-up's top edge, less this margin. */
const WINDOW_BOTTOM_MARGIN_PIXELS = 12

/** The tallest an open pop-up may be before it would run off the bottom of the window:
 *  the distance from its own top edge to the window's bottom edge, less a margin. The
 *  pop-up scrolls inside that height. Measured when it opens and again when the window
 *  changes size; undefined while it is closed. */
export function useHeightLeftInWindow(panelRef: RefObject<HTMLElement | null>, open: boolean): number | undefined {
  const [height, setHeight] = useState<number | undefined>(undefined)
  useLayoutEffect(() => {
    if (!open) {
      setHeight(undefined)
      return
    }
    const measure = () => {
      const panel = panelRef.current
      if (!panel) return
      setHeight(Math.max(0, window.innerHeight - panel.getBoundingClientRect().top - WINDOW_BOTTOM_MARGIN_PIXELS))
    }
    measure()
    window.addEventListener('resize', measure)
    return () => window.removeEventListener('resize', measure)
  }, [open, panelRef])
  return height
}

/** The gap kept between a pop-up and the header's side edges. */
const HEADER_SIDE_MARGIN_PIXELS = 8

/** How far left an open pop-up must move to stay inside the session header it hangs
 *  from (`.bc-header`); see `popupShiftToStayInside`. Measured when it opens and when
 *  the window changes size, from the place it would take with no shift. */
export function usePopupKeptInsideHeader(panelRef: RefObject<HTMLElement | null>, open: boolean): number {
  const [shift, setShift] = useState(0)
  useLayoutEffect(() => {
    if (!open) {
      setShift(0)
      return
    }
    const measure = () => {
      const panel = panelRef.current
      const header = panel?.closest('.bc-header')
      if (!panel || !header) return
      // The panel's box already includes the shift in force; take it back out.
      const applied = new DOMMatrixReadOnly(getComputedStyle(panel).transform).m41
      const box = panel.getBoundingClientRect()
      setShift(
        popupShiftToStayInside(
          { left: box.left - applied, right: box.right - applied },
          header.getBoundingClientRect(),
          HEADER_SIDE_MARGIN_PIXELS,
        ),
      )
    }
    measure()
    window.addEventListener('resize', measure)
    return () => window.removeEventListener('resize', measure)
  }, [open, panelRef])
  return shift
}

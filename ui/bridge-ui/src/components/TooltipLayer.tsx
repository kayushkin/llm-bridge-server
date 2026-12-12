import { useEffect, useLayoutEffect, useRef, useState, type JSX } from 'react'
import { createPortal } from 'react-dom'
import { TOOLTIP_ATTRIBUTE, createTooltipTiming, tooltipPlacement, type TooltipShown, type TooltipTiming } from '../tooltip'

const LABELLED_ELEMENT_SELECTOR = `[${TOOLTIP_ATTRIBUTE}]:not([${TOOLTIP_ATTRIBUTE}=""])`
const TOOLTIP_ELEMENT_ID = 'bc-tooltip'

function labelledElementAt(node: EventTarget | null): Element | null {
  return node instanceof Element ? node.closest(LABELLED_ELEMENT_SELECTOR) : null
}

/** Draws the hover label for the whole page: one element, for whichever element
 *  carrying `data-tooltip` (written by `tooltip()`) the pointer rests on or keyboard
 *  focus lands on. Mounted once, by `BridgeLayout`. It listens on the document, so a
 *  labelled element needs no handler or wrapper of its own, and when it shows is
 *  decided by `createTooltipTiming`: the first label waits, its neighbors do not.
 *
 *  A touch shows no label, as a touch never showed a `title`. */
export function TooltipLayer(): JSX.Element | null {
  const [shown, setShown] = useState<TooltipShown<Element> | null>(null)
  const [text, setText] = useState('')
  const timingRef = useRef<TooltipTiming<Element> | null>(null)
  const pointerXRef = useRef<number | null>(null)
  const labelRef = useRef<HTMLDivElement | null>(null)

  useEffect(() => {
    const timing = createTooltipTiming<Element>(
      { set: (callback, milliseconds) => window.setTimeout(callback, milliseconds), clear: handle => window.clearTimeout(handle as number) },
      next => {
        if (next) setText(next.target.getAttribute(TOOLTIP_ATTRIBUTE) ?? '')
        setShown(next)
      },
    )
    timingRef.current = timing

    const onPointerOver = (event: PointerEvent) => {
      if (event.pointerType === 'touch') return
      pointerXRef.current = event.clientX
      const element = labelledElementAt(event.target)
      if (element) timing.pointerEntered(element)
      else timing.pointerLeft()
    }
    const onPointerMove = (event: PointerEvent) => {
      if (event.pointerType !== 'touch') pointerXRef.current = event.clientX
    }
    const onPointerLeftPage = () => timing.pointerLeft()
    const onPointerDown = () => timing.pressed()
    const onFocusIn = (event: FocusEvent) => {
      const element = labelledElementAt(event.target)
      // :focus-visible is the browser's own answer to "did the keyboard do this":
      // a click on a button focuses it too, and must not put its label back up.
      if (element && event.target instanceof Element && event.target.matches(':focus-visible')) timing.keyboardFocused(element)
      else timing.focusLeft()
    }
    const onFocusOut = () => timing.focusLeft()
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') timing.dismissed()
    }
    const onWindowBlur = () => { timing.pointerLeft(); timing.focusLeft() }

    document.addEventListener('pointerover', onPointerOver)
    document.addEventListener('pointermove', onPointerMove, { passive: true })
    document.documentElement.addEventListener('pointerleave', onPointerLeftPage)
    document.addEventListener('pointerdown', onPointerDown, true)
    document.addEventListener('focusin', onFocusIn)
    document.addEventListener('focusout', onFocusOut)
    document.addEventListener('keydown', onKeyDown, true)
    window.addEventListener('blur', onWindowBlur)
    return () => {
      document.removeEventListener('pointerover', onPointerOver)
      document.removeEventListener('pointermove', onPointerMove)
      document.documentElement.removeEventListener('pointerleave', onPointerLeftPage)
      document.removeEventListener('pointerdown', onPointerDown, true)
      document.removeEventListener('focusin', onFocusIn)
      document.removeEventListener('focusout', onFocusOut)
      document.removeEventListener('keydown', onKeyDown, true)
      window.removeEventListener('blur', onWindowBlur)
      timing.dispose()
      timingRef.current = null
    }
  }, [])

  // While a label is up, watch its element: the label goes when the element moves
  // (a scroll, a list re-laid) or leaves the page, and follows a change of its text.
  useEffect(() => {
    if (!shown) return
    const element = shown.target
    const placedAt = element.getBoundingClientRect()
    const dismissIfMoved = () => {
      const now = element.getBoundingClientRect()
      if (now.left !== placedAt.left || now.top !== placedAt.top || now.width !== placedAt.width || now.height !== placedAt.height) {
        timingRef.current?.dismissed()
      }
    }
    const observer = new MutationObserver(() => {
      const current = element.isConnected ? element.getAttribute(TOOLTIP_ATTRIBUTE) : null
      if (!current) { timingRef.current?.dismissed(); return }
      setText(current)
      dismissIfMoved()
    })
    observer.observe(document.body, { subtree: true, childList: true, attributes: true, attributeFilter: [TOOLTIP_ATTRIBUTE] })
    // Capture, because a scroll event does not bubble out of the element that scrolled.
    window.addEventListener('scroll', dismissIfMoved, true)
    window.addEventListener('resize', dismissIfMoved)
    return () => {
      observer.disconnect()
      window.removeEventListener('scroll', dismissIfMoved, true)
      window.removeEventListener('resize', dismissIfMoved)
    }
  }, [shown])

  // Place the label before the browser paints it, from its measured size. The
  // position is written straight to the element: it is no part of what React renders.
  useLayoutEffect(() => {
    const label = labelRef.current
    if (!shown || !label) return
    const rect = shown.target.getBoundingClientRect()
    const placement = tooltipPlacement(
      { left: rect.left, top: rect.top, width: rect.width, height: rect.height },
      { width: label.offsetWidth, height: label.offsetHeight },
      { width: document.documentElement.clientWidth, height: document.documentElement.clientHeight },
      shown.cause === 'pointer' ? pointerXRef.current : null,
    )
    label.style.left = `${Math.round(placement.left)}px`
    label.style.top = `${Math.round(placement.top)}px`
    label.style.setProperty('--bc-tooltip-origin-x', `${Math.round(placement.originX)}px`)
    label.dataset.side = placement.side
  }, [shown, text])

  // Tell a screen reader the label describes its element, unless the label only
  // repeats the element's name, which would be read twice.
  useEffect(() => {
    if (!shown || !text) return
    const element = shown.target
    if (element.getAttribute('aria-label') === text) return
    const before = element.getAttribute('aria-describedby')
    element.setAttribute('aria-describedby', before ? `${before} ${TOOLTIP_ELEMENT_ID}` : TOOLTIP_ELEMENT_ID)
    return () => {
      if (before === null) element.removeAttribute('aria-describedby')
      else element.setAttribute('aria-describedby', before)
    }
  }, [shown, text])

  if (!shown || !text) return null
  return createPortal(
    <div ref={labelRef} id={TOOLTIP_ELEMENT_ID} role="tooltip" className="bc-tooltip" data-instant={shown.instant ? '' : undefined}>
      {text}
    </div>,
    // A modal dialog sits above the body, including any tooltip drawn there.
    shown.target.closest('dialog[open]') ?? document.body,
  )
}

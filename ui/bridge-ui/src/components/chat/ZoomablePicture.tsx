import { useEffect, useRef, useState, type PointerEvent as ReactPointerEvent } from 'react'
import { tooltip } from '../../tooltip'
import {
  FITTED, MIN_SCALE, actualSizeView, clamp, constrainView, fitWidthView, geometryOf, maxScaleOf, zoomAbout, zoomedView,
  type PaneGeometry, type Size, type View,
} from '../../galleryGeometry'
import { GalleryIcon } from './GalleryIcon'
import type { GalleryImage } from './ImageGallery'

const SWIPE_PX = 50
/** A picture this many times taller than it is wide is a page to read, not a view to take in. */
export const TALL_RATIO = 2.5

/**
 * One picture in a pane: zoomed at the pointer by wheel, pinch, click or double-tap, and
 * dragged once zoomed. The caller holds the view, so two panes can share one.
 */
export function ZoomablePicture({
  image,
  view,
  setView,
  onSwipe,
  onBackdropClick,
  onLoaded,
  onResized,
}: {
  image: GalleryImage
  view: View
  setView: React.Dispatch<React.SetStateAction<View>>
  /** A sideways flick over a picture that is not zoomed: 1 for the next, -1 for the one before. */
  onSwipe: (delta: number) => void
  onBackdropClick?: () => void
  onLoaded: (geometry: PaneGeometry) => void
  onResized: (geometry: PaneGeometry) => void
}) {
  const paneRef = useRef<HTMLDivElement>(null)
  const [failed, setFailed] = useState(false)
  const [natural, setNatural] = useState<Size | null>(null)
  const [paneSize, setPaneSize] = useState<Size | null>(null)
  useEffect(() => {
    const element = paneRef.current
    if (!element) return
    const observer = new ResizeObserver(() => setPaneSize({ width: element.clientWidth, height: element.clientHeight }))
    observer.observe(element)
    return () => observer.disconnect()
  }, [])
  const geometry = natural && paneSize ? geometryOf(natural, paneSize) : null
  const onResizedRef = useRef(onResized)
  onResizedRef.current = onResized
  useEffect(() => {
    if (geometry) onResizedRef.current(geometry)
  }, [natural, paneSize])

  const onWheel = (event: WheelEvent, paneRect: DOMRect) => {
    event.preventDefault()
    // Long screenshots open at reading width. Keep ordinary scrolling for them.
    if (geometry && !event.ctrlKey && !event.metaKey &&
      geometry.natural.height > TALL_RATIO * geometry.natural.width && view.scale > 1) {
      setView((v) => ({ ...v, y: v.y - event.deltaY, x: v.x - event.deltaX }))
      return
    }
    const x = event.clientX - paneRect.left - paneRect.width / 2
    const y = event.clientY - paneRect.top - paneRect.height / 2
    const delta = event.deltaMode === WheelEvent.DOM_DELTA_LINE ? event.deltaY * 16 : event.deltaY
    const factor = Math.exp(-clamp(delta, -25, 25) * 0.01)
    setView((v) => zoomAbout(v, v.scale * factor, x, y, maxScaleOf(geometry ?? undefined)))
  }
  // React attaches wheel listeners as passive, and a passive listener cannot stop the
  // page zooming on ctrl+wheel; this one is attached by hand so it can.
  const onWheelRef = useRef(onWheel)
  onWheelRef.current = onWheel
  useEffect(() => {
    const element = paneRef.current
    if (!element) return
    const listener = (event: WheelEvent) => onWheelRef.current(event, element.getBoundingClientRect())
    element.addEventListener('wheel', listener, { passive: false })
    return () => element.removeEventListener('wheel', listener)
  }, [])

  // Pointers down on this pane, for dragging with one and pinching with two.
  const pointers = useRef(new Map<number, { x: number; y: number }>())
  const gesture = useRef<{ startX: number; startY: number; moved: boolean; pinchDistance: number | null }>({
    startX: 0,
    startY: 0,
    moved: false,
    pinchDistance: null,
  })

  const centerOf = () => {
    const rect = paneRef.current!.getBoundingClientRect()
    return { cx: rect.left + rect.width / 2, cy: rect.top + rect.height / 2 }
  }

  const pressedImage = useRef(false)
  const lastTap = useRef<{ time: number; x: number; y: number } | null>(null)
  const onPointerDown = (event: ReactPointerEvent<HTMLDivElement>) => {
    if (event.button !== 0 || failed) return
    // Pointer capture sends the release to the pane even when the press hit the image.
    pressedImage.current = event.target instanceof HTMLImageElement
    pointers.current.set(event.pointerId, { x: event.clientX, y: event.clientY })
    event.currentTarget.setPointerCapture(event.pointerId)
    if (pointers.current.size === 1) {
      gesture.current = { startX: event.clientX, startY: event.clientY, moved: false, pinchDistance: null }
    } else if (pointers.current.size === 2) {
      const [a, b] = [...pointers.current.values()]
      gesture.current.pinchDistance = Math.hypot(a!.x - b!.x, a!.y - b!.y)
      gesture.current.moved = true
    }
  }

  const onPointerMove = (event: ReactPointerEvent<HTMLDivElement>) => {
    const previous = pointers.current.get(event.pointerId)
    if (!previous) return
    pointers.current.set(event.pointerId, { x: event.clientX, y: event.clientY })
    if (pointers.current.size === 2 && gesture.current.pinchDistance) {
      const [a, b] = [...pointers.current.values()]
      const distance = Math.hypot(a!.x - b!.x, a!.y - b!.y)
      const factor = distance / gesture.current.pinchDistance
      gesture.current.pinchDistance = distance
      const { cx, cy } = centerOf()
      const limit = maxScaleOf(geometry ?? undefined)
      setView((v) => zoomAbout(v, v.scale * factor, (a!.x + b!.x) / 2 - cx, (a!.y + b!.y) / 2 - cy, limit))
      return
    }
    if (Math.hypot(event.clientX - gesture.current.startX, event.clientY - gesture.current.startY) > 4) {
      gesture.current.moved = true
    }
    if (view.scale > 1 && gesture.current.moved) {
      const dx = event.clientX - previous.x
      const dy = event.clientY - previous.y
      setView((v) => ({ ...v, x: v.x + dx, y: v.y + dy }))
    }
  }

  const onPointerUp = (event: ReactPointerEvent<HTMLDivElement>) => {
    if (!pointers.current.has(event.pointerId)) return
    pointers.current.delete(event.pointerId)
    if (pointers.current.size > 0) return
    const dx = event.clientX - gesture.current.startX
    const dy = event.clientY - gesture.current.startY
    if (view.scale === 1 && gesture.current.pinchDistance === null && Math.abs(dx) > SWIPE_PX && Math.abs(dx) > Math.abs(dy) * 1.5) {
      onSwipe(dx < 0 ? 1 : -1)
      return
    }
    if (gesture.current.moved) {
      lastTap.current = null
      return
    }
    if (!pressedImage.current) {
      onBackdropClick?.()
      return
    }
    const previous = lastTap.current
    lastTap.current = { time: event.timeStamp, x: event.clientX, y: event.clientY }
    if (event.pointerType === 'touch') {
      if (!previous || event.timeStamp - previous.time > 350 ||
        Math.hypot(event.clientX - previous.x, event.clientY - previous.y) > 30) return
      lastTap.current = null
    } else {
      // A double-click should have the same result as its first click.
      if (previous && event.timeStamp - previous.time < 300 &&
        Math.hypot(event.clientX - previous.x, event.clientY - previous.y) < 5) return
    }
    const { cx, cy } = centerOf()
    const limit = maxScaleOf(geometry ?? undefined)
    setView(v => v.scale > 1 ? FITTED : zoomAbout(v, 2.5, event.clientX - cx, event.clientY - cy, limit))
  }

  const displayed = geometry ? constrainView(view, geometry) : view
  return (
    <div
      ref={paneRef}
      className={`bc-gallery-pane${view.scale > 1 ? ' bc-gallery-pane-zoomed' : ''}`}
      onPointerDown={onPointerDown}
      onPointerMove={onPointerMove}
      onPointerUp={onPointerUp}
      onPointerCancel={() => {
        pointers.current.clear()
        lastTap.current = null
      }}
    >
      {failed ? (
        <div className="bc-gallery-failed">
          This browser could not draw {image.name}.{' '}
          {image.downloadHref && (
            <a href={image.downloadHref} download={image.name}>
              Download it
            </a>
          )}
        </div>
      ) : (
        <img
          className={`bc-gallery-image${geometry ? '' : ' bc-gallery-image-loading'}`}
          src={image.src}
          alt={image.name}
          draggable={false}
          onLoad={(event) => {
            const size = { width: event.currentTarget.naturalWidth, height: event.currentTarget.naturalHeight }
            setNatural(size)
            const pane = paneRef.current!
            onLoaded(geometryOf(size, { width: pane.clientWidth, height: pane.clientHeight }))
          }}
          onError={() => setFailed(true)}
          style={
            geometry
              ? {
                  width: geometry.fitted.width * displayed.scale,
                  height: geometry.fitted.height * displayed.scale,
                  transform: `translate(-50%, -50%) translate(${displayed.x}px, ${displayed.y}px)`,
                }
              : undefined
          }
        />
      )}
      {!failed && !geometry && <span className="bc-gallery-loading bc-delayed-loading-message" role="status">Loading image…</span>}
    </div>
  )
}

/** The zoom buttons for the picture with this geometry. */
export function ZoomButtons({ view, geometry, onView }: {
  view: View
  geometry: PaneGeometry | undefined
  onView: (view: View) => void
}) {
  const change = (next: (geometry: PaneGeometry) => View) => () => { if (geometry) onView(next(geometry)) }
  const percent = geometry && geometry.natural.width > 0
    ? Math.round((100 * geometry.fitted.width * view.scale) / geometry.natural.width)
    : null
  return <>
    <button type="button" className="bc-gallery-btn" onClick={change((g) => zoomedView(view, 'out', g))}
      aria-label="Zoom out" {...tooltip('Zoom out (−)')} disabled={view.scale <= MIN_SCALE}>
      <GalleryIcon name="minus" />
    </button>
    <button type="button" className="bc-gallery-btn bc-gallery-zoom" onClick={change(actualSizeView)}
      aria-label="Actual size" {...tooltip('Actual size · 100% (1)')}>
      {percent === null ? '—' : `${percent}%`}
    </button>
    <button type="button" className="bc-gallery-btn" onClick={change((g) => zoomedView(view, 'in', g))}
      aria-label="Zoom in" {...tooltip('Zoom in (+)')} disabled={view.scale >= maxScaleOf(geometry)}>
      <GalleryIcon name="plus" />
    </button>
    <button type="button" className="bc-gallery-btn" onClick={() => onView(FITTED)}
      aria-pressed={view.scale === MIN_SCALE} {...tooltip('Fit whole image (0)')}>Fit</button>
    <button type="button" className="bc-gallery-btn" onClick={change(fitWidthView)} {...tooltip('Fit to width (W)')}>Width</button>
  </>
}

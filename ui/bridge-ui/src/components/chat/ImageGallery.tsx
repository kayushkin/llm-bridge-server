import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  memo,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type PointerEvent as ReactPointerEvent,
  type ReactNode,
} from 'react'
import { createPortal } from 'react-dom'
import type { SessionFile } from '@kayushkin/chat-core'
import { CopySessionFileLink } from './SessionFileLink'
import { tooltip } from '../../tooltip'
import {
  FITTED, MIN_SCALE, clamp, geometryOf, fitWidthView, maxScaleOf, zoomAbout, constrainView,
  type Size, type View, type PaneGeometry,
} from '../../galleryGeometry'
import { formatBytes } from '../../toolPayloadPreview'
import { EMPTY_MARKUP, markupMessage, type Markup } from '../../imageMarkup'
import { useAttachToComposer } from './composerInbox'
import { ImageMarkupEditor } from './ImageMarkupEditor'

/**
 * The full-window image viewer, and the list of a session's images it steps through.
 *
 * TurnList gathers every image in the loaded transcript — files shared into the
 * session and images a tool result carried — in transcript order, and provides them
 * through {@link SessionImagesContext}. A thumbnail, a grid tile or an image chip in
 * prose opens the viewer at its own image, and the viewer then moves through the rest:
 * arrow keys, the side buttons, a swipe or the strip of thumbnails along the
 * bottom. It zooms (wheel or pinch at the pointer, click or double-tap, `+` `-`, `0` to
 * fit, `W` to fit the width — which a very tall image opens with), pans by dragging or
 * the wheel once zoomed, and splits into two panes to compare images side by side,
 * with zoom and pan shared between them so the same spot shows in both.
 *
 * Mark up (`E`) opens the picture editor over it (`ImageMarkupEditor.tsx`), and Attach
 * puts the picture as it is in the chat's message box. Marks are kept with the picture for
 * as long as the viewer is open.
 *
 * Outside a provider — a message in the inbox, say — the viewer shows the one image it
 * was opened on.
 */

/** One image the viewer can show. `key` is stable for the life of the transcript. */
export interface GalleryImage {
  sharedFile?: SessionFile
  key: string
  src: string
  name: string
  /** Where the original downloads from; absent for bytes that have no address. */
  downloadHref?: string
  sizeBytes?: number
  /** file-store's id for a shared file (`file_000305`); absent for a tool's image. */
  fileId?: string
  /** RFC 3339, when it was shared into the session; absent for a tool's image. */
  sharedAt?: string
}

export interface SessionImages {
  images: readonly GalleryImage[]
  /** Open the viewer at the image with this key. */
  open: (key: string) => void
}

export const SessionImagesContext = createContext<SessionImages | null>(null)

export function useSessionImages(): SessionImages | null {
  return useContext(SessionImagesContext)
}

/** The gallery key of a file shared into the session. */
export function sharedFileGalleryKey(fileId: string): string {
  return `file:${fileId}`
}

/** The gallery key of an image a tool result carried. The entry id, not the event id:
 *  an image folded live has no event id yet, and the key must not change when the
 *  settled copy replaces it. */
export function toolImageGalleryKey(entryId: string, index: number): string {
  return `tool:${entryId}:${index}`
}

/** Provides a session's images and draws the viewer when one is opened. */
export function SessionImagesProvider({ images, children }: { images: readonly GalleryImage[]; children: ReactNode }) {
  const [openKey, setOpenKey] = useState<string | null>(null)
  const value = useMemo<SessionImages>(() => ({ images, open: setOpenKey }), [images])
  const startIndex = openKey === null ? -1 : images.findIndex((image) => image.key === openKey)
  return (
    <SessionImagesContext.Provider value={value}>
      {children}
      {startIndex >= 0 && (
        <ImageGalleryViewer images={images} startIndex={startIndex} onClose={() => setOpenKey(null)} />
      )}
    </SessionImagesContext.Provider>
  )
}

/**
 * Opens the viewer for one image: through the session's gallery when the image is in
 * it, otherwise on that image alone. Returns the open function and the element to
 * render (null unless a lone viewer is showing).
 */
export function useOpenImage(image: GalleryImage): { open: () => void; viewer: ReactNode } {
  const session = useSessionImages()
  const [alone, setAlone] = useState(false)
  const inGallery = !!session && session.images.some((candidate) => candidate.key === image.key)
  const open = useCallback(() => {
    if (inGallery) session!.open(image.key)
    else setAlone(true)
  }, [inGallery, session, image.key])
  const viewer = alone ? <ImageGalleryViewer images={[image]} startIndex={0} onClose={() => setAlone(false)} /> : null
  return { open, viewer }
}

/** What a message calls the original: the shared file's id, which the chat draws as its
 *  chip and an agent can look up, or the name of a picture that has none. */
function sourceNameOf(image: GalleryImage): string {
  return image.fileId ?? image.name
}

const ZOOM_STEP = 1.25
const SWIPE_PX = 50
const TALL_RATIO = 2.5
type Pane = 'left' | 'right'

const iconPaths = {
  previous: 'M15 5l-7 7 7 7',
  next: 'M9 5l7 7-7 7',
  close: 'M5 5l14 14M19 5L5 19',
  download: 'M12 3v12m-5-5 5 5 5-5M4 15v5h16v-5',
  original: 'M14 4h6v6M20 4L10 14M10 5H4v15h15v-6',
  compare: 'M3 4h18v16H3zM12 4v16',
  thumbnails: 'M2 6h5v12H2zM10 6h4v12h-4zM17 6h5v12h-5z',
  plus: 'M5 12h14M12 5v14',
  minus: 'M5 12h14',
  markUp: 'M4 20l1-5L16 4l4 4L9 19zM14 6l4 4',
  attach: 'M20 11l-8.5 8.5a5 5 0 01-7-7L13 4a3.3 3.3 0 014.7 4.7l-8.4 8.4a1.7 1.7 0 01-2.4-2.4L14.5 7',
}

function GalleryIcon({ name }: { name: keyof typeof iconPaths }) {
  return (
    <svg aria-hidden="true" width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor"
      strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round">
      <path d={iconPaths[name]} />
    </svg>
  )
}

export function ImageGalleryViewer({
  images,
  startIndex,
  onClose,
}: {
  images: readonly GalleryImage[]
  startIndex: number
  onClose: () => void
}) {
  const count = images.length
  const [index, setIndex] = useState(startIndex)
  // The right pane while comparing; null when showing one image.
  const [compareIndex, setCompareIndex] = useState<number | null>(null)
  const [focusedPane, setFocusedPane] = useState<Pane>('left')
  const [view, setView] = useState<View>(FITTED)
  const [stripVisible, setStripVisible] = useState(true)
  const dialog = useRef<HTMLDialogElement>(null)
  const [geometries, setGeometries] = useState<Partial<Record<Pane, PaneGeometry>>>({})

  const attachToComposer = useAttachToComposer()
  const [markingUp, setMarkingUp] = useState<GalleryImage | null>(null)
  const markups = useRef(new Map<string, Markup>())
  const [attachProblem, setAttachProblem] = useState<string | null>(null)

  const comparing = compareIndex !== null
  const focusedIndex = comparing && focusedPane === 'right' ? compareIndex : index
  const current = images[clamp(focusedIndex, 0, count - 1)]!

  const otherIndex = focusedPane === 'left' ? compareIndex : index
  const show = useCallback(
    (target: number) => {
      const wrapped = ((target % count) + count) % count
      if (wrapped === focusedIndex) return
      if (comparing && wrapped === otherIndex) {
        setFocusedPane(focusedPane === 'left' ? 'right' : 'left')
        return
      }
      setGeometries((previous) => ({ ...previous, [focusedPane]: undefined }))
      if (comparing && focusedPane === 'right') setCompareIndex(wrapped)
      else setIndex(wrapped)
      // Comparing keeps the zoom, so stepping the other pane through a series shows
      // the same spot in each; a single image starts fitted.
      if (!comparing) setView(FITTED)
    },
    [count, comparing, focusedPane, focusedIndex, otherIndex],
  )
  const step = (delta: number) => {
    const next = (focusedIndex + delta + count) % count
    show(comparing && count > 2 && next === otherIndex ? next + delta : next)
  }

  const toggleCompare = () => {
    setGeometries({ left: geometries[focusedPane] })
    if (comparing) {
      setIndex(focusedIndex)
      setCompareIndex(null)
      setFocusedPane('left')
    } else if (count > 1) {
      setCompareIndex((index + 1) % count)
      setFocusedPane('right')
    }
    setView(FITTED)
  }

  const focusedGeometry = geometries[focusedPane]
  const maxScale = () => maxScaleOf(focusedGeometry)
  const updateView = (change: React.SetStateAction<View>) => {
    setView(previous => {
      const next = typeof change === 'function' ? change(previous) : change
      return focusedGeometry ? constrainView(next, focusedGeometry) : next
    })
  }
  const zoomBy = (factor: number) => {
    const limit = maxScale()
    updateView((v) => zoomAbout(v, v.scale * factor, 0, 0, limit))
  }
  const fitWidth = () => {
    if (focusedGeometry) setView(fitWidthView(focusedGeometry))
  }
  // A single tall image opens fitted to the width, so a long page reads from its top.
  const onImageLoaded = (pane: Pane, geometry: PaneGeometry) => {
    onPaneResized(pane, geometry)
    if (!comparing && geometry.natural.height > geometry.natural.width * TALL_RATIO) setView(fitWidthView(geometry))
  }
  const onPaneResized = (pane: Pane, geometry: PaneGeometry) => {
    setGeometries(previous => ({ ...previous, [pane]: geometry }))
    if (pane === focusedPane) setView(previous => constrainView(previous, geometry))
  }
  const actualSize = () => {
    if (focusedGeometry?.fitted.width) {
      updateView({ scale: focusedGeometry.natural.width / focusedGeometry.fitted.width, x: 0, y: 0 })
    }
  }

  const attachAsItIs = async (image: GalleryImage) => {
    setAttachProblem(null)
    try {
      const response = await fetch(image.src)
      if (!response.ok) throw new Error(`${response.status} ${response.statusText}`)
      const bytes = await response.blob()
      attachToComposer!([new File([bytes], image.name, { type: bytes.type })], markupMessage(EMPTY_MARKUP, '', sourceNameOf(image)))
      onClose()
    } catch (error) {
      setAttachProblem(`Could not attach ${image.name}: ${error instanceof Error ? error.message : String(error)}`)
    }
  }

  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      // The editor has the keys while it is open.
      if (markingUp || event.ctrlKey || event.metaKey || event.altKey) return
      if (event.shiftKey && view.scale > 1 && event.key.startsWith('Arrow')) {
        const dx = event.key === 'ArrowLeft' ? 80 : event.key === 'ArrowRight' ? -80 : 0
        const dy = event.key === 'ArrowUp' ? 80 : event.key === 'ArrowDown' ? -80 : 0
        updateView(previous => ({ ...previous, x: previous.x + dx, y: previous.y + dy }))
        event.preventDefault()
        event.stopPropagation()
        return
      }
      let handled = true
      switch (event.key) {
        case 'Escape':
          onClose()
          break
        case 'ArrowLeft':
        case 'ArrowUp':
        case 'PageUp':
          step(-1)
          break
        case 'ArrowRight':
        case 'ArrowDown':
        case 'PageDown':
          step(1)
          break
        case 'Home':
          show(0)
          break
        case 'End':
          show(count - 1)
          break
        case '+':
        case '=':
          zoomBy(ZOOM_STEP)
          break
        case '-':
          zoomBy(1 / ZOOM_STEP)
          break
        case '0':
          setView(FITTED)
          break
        case 'w':
        case 'W':
          fitWidth()
          break
        case 'c':
        case 'C':
          toggleCompare()
          break
        case 'e':
        case 'E':
          setMarkingUp(current)
          break
        case '1':
          actualSize()
          break
        default:
          handled = false
      }
      if (handled) {
        event.preventDefault()
        event.stopPropagation()
      }
    }
    // Capture, so the chat's own shortcuts underneath never see a key meant here.
    window.addEventListener('keydown', onKeyDown, true)
    return () => window.removeEventListener('keydown', onKeyDown, true)
  })

  // The page under the viewer must not scroll while it is open.
  useLayoutEffect(() => {
    const element = dialog.current!
    element.showModal()
    element.querySelector<HTMLButtonElement>('.bc-gallery-close')!.focus()
    const previous = document.body.style.overflow
    document.body.style.overflow = 'hidden'
    return () => {
      element.close()
      document.body.style.overflow = previous
    }
  }, [])

  const onStageWheel = (event: WheelEvent, paneRect: DOMRect) => {
    event.preventDefault()
    // Long screenshots open at reading width. Keep ordinary scrolling for them.
    if (focusedGeometry && !event.ctrlKey && !event.metaKey &&
      focusedGeometry.natural.height > TALL_RATIO * focusedGeometry.natural.width && view.scale > 1) {
      updateView(previous => ({ ...previous, y: previous.y - event.deltaY, x: previous.x - event.deltaX }))
      return
    }
    const x = event.clientX - paneRect.left - paneRect.width / 2
    const y = event.clientY - paneRect.top - paneRect.height / 2
    const delta = event.deltaMode === WheelEvent.DOM_DELTA_LINE ? event.deltaY * 16 : event.deltaY
    const factor = Math.exp(-clamp(delta, -25, 25) * 0.01)
    updateView(previous => zoomAbout(previous, previous.scale * factor, x, y, maxScale()))
  }

  const zoomPercent = focusedGeometry
    ? Math.round((100 * focusedGeometry.fitted.width * view.scale) / focusedGeometry.natural.width)
    : null
  const openable = !current.src.startsWith('data:')
  const panes: { pane: Pane; image: GalleryImage }[] = comparing
    ? [
        { pane: 'left', image: images[index]! },
        { pane: 'right', image: images[compareIndex]! },
      ]
    : [{ pane: 'left', image: images[index]! }]

  return createPortal(
    <dialog className="bc-gallery bc-image-viewer" ref={dialog} aria-label="Image viewer"
      onCancel={event => {
        event.preventDefault()
        // A phone's Back gesture arrives here too, and leaves the editor before the viewer.
        if (markingUp) setMarkingUp(null)
        else onClose()
      }}>
      {markingUp ? (
        <ImageMarkupEditor key={markingUp.key} src={markingUp.src} name={markingUp.name} mediaType={markingUp.sharedFile?.media_type}
          source={sourceNameOf(markingUp)} initialMarkup={markups.current.get(markingUp.key) ?? EMPTY_MARKUP}
          onMarkupChange={markup => markups.current.set(markingUp.key, markup)}
          onClose={() => setMarkingUp(null)} onAttached={onClose} />
      ) : <>
      <header className="bc-gallery-bar">
        <div className="bc-gallery-info" aria-live="polite" aria-atomic="true">
          <span className="bc-gallery-name" {...tooltip(current.name)}>{current.name}</span>
          <span className="bc-gallery-meta">
            {focusedIndex + 1} of {count}
            {focusedGeometry && <span>{focusedGeometry.natural.width} × {focusedGeometry.natural.height}</span>}
            {current.sizeBytes !== undefined && <span>{formatBytes(current.sizeBytes)}</span>}
          </span>
        </div>
        {count > 1 && (
          <button type="button" className="bc-gallery-btn" onClick={toggleCompare}
            aria-pressed={comparing} aria-label="Compare images" {...tooltip('Compare images (C)')}>
            <GalleryIcon name="compare" /><span>{comparing ? 'Done' : 'Compare'}</span>
          </button>
        )}
        <button type="button" className="bc-gallery-btn" onClick={() => setMarkingUp(current)}
          aria-label="Mark up" {...tooltip('Crop, draw and add notes (E)')}>
          <GalleryIcon name="markUp" /><span>Mark up</span>
        </button>
        {attachToComposer && (
          <button type="button" className="bc-gallery-btn" onClick={() => void attachAsItIs(current)}
            aria-label="Attach" {...tooltip('Put this picture in the message box')}>
            <GalleryIcon name="attach" /><span>Attach</span>
          </button>
        )}
        {current.sharedFile && <CopySessionFileLink key={current.key} file={current.sharedFile} className="bc-gallery-btn" />}
        {openable && (
          <a className="bc-gallery-btn bc-gallery-original" href={current.src} target="_blank" rel="noreferrer"
            aria-label="Open original in new tab" {...tooltip('Open original in new tab')}>
            <GalleryIcon name="original" />
          </a>
        )}
        {current.downloadHref && (
          <a className="bc-gallery-btn" href={current.downloadHref} download={current.name}
            aria-label="Download" {...tooltip('Download')}>
            <GalleryIcon name="download" />
          </a>
        )}
        <button type="button" className="bc-gallery-btn bc-gallery-close" onClick={onClose} aria-label="Close" {...tooltip('Close (Esc)')}>
          <GalleryIcon name="close" />
        </button>
      </header>
      {attachProblem && <p className="bc-gallery-problem" role="alert">{attachProblem}</p>}

      <div className={`bc-gallery-stage${comparing ? ' bc-gallery-stage-split' : ''}`}>
        {panes.map(({ pane, image }) => (
          <GalleryPane
            key={pane + image.key}
            image={image}
            view={view}
            setView={updateView}
            focused={comparing && focusedPane === pane}
            onFocus={() => setFocusedPane(pane)}
            onWheel={onStageWheel}
            onSwipe={step}
            onBackdropClick={comparing ? undefined : onClose}
            onLoaded={(geometry) => onImageLoaded(pane, geometry)}
            onResized={(geometry) => onPaneResized(pane, geometry)}
          />
        ))}
      </div>

      <div className="bc-gallery-controls">
        {count > 1 && (
          <>
            <button type="button" className="bc-gallery-nav bc-gallery-nav-prev" onClick={() => step(-1)}
              aria-label="Previous image" {...tooltip('Previous image (←)')}>
              <GalleryIcon name="previous" />
            </button>
            <button type="button" className="bc-gallery-nav bc-gallery-nav-next" onClick={() => step(1)}
              aria-label="Next image" {...tooltip('Next image (→)')}>
              <GalleryIcon name="next" />
            </button>
          </>
        )}
        <div className="bc-gallery-group" role="group" aria-label="Zoom">
          <button type="button" className="bc-gallery-btn" onClick={() => zoomBy(1 / ZOOM_STEP)}
            aria-label="Zoom out" {...tooltip('Zoom out (−)')} disabled={view.scale <= MIN_SCALE}>
            <GalleryIcon name="minus" />
          </button>
          <button type="button" className="bc-gallery-btn bc-gallery-zoom" onClick={actualSize}
            aria-label="Actual size" {...tooltip('Actual size · 100% (1)')}>
            {zoomPercent === null ? '—' : `${zoomPercent}%`}
          </button>
          <button type="button" className="bc-gallery-btn" onClick={() => zoomBy(ZOOM_STEP)}
            aria-label="Zoom in" {...tooltip('Zoom in (+)')} disabled={view.scale >= maxScale()}>
            <GalleryIcon name="plus" />
          </button>
          <button type="button" className="bc-gallery-btn" onClick={() => setView(FITTED)}
            aria-pressed={view.scale === MIN_SCALE} {...tooltip('Fit whole image (0)')}>Fit</button>
          <button type="button" className="bc-gallery-btn" onClick={fitWidth} {...tooltip('Fit to width (W)')}>Width</button>
          {count > 1 && (
            <button type="button" className="bc-gallery-btn" aria-pressed={stripVisible}
              onClick={() => setStripVisible(visible => !visible)} aria-label="Thumbnails"
              {...tooltip(stripVisible ? 'Hide thumbnails' : 'Show thumbnails')}>
              <GalleryIcon name="thumbnails" />
            </button>
          )}
        </div>
      </div>

      {count > 1 && stripVisible && (
        <GalleryStrip
          images={images}
          index={index}
          compareIndex={compareIndex}
          focusedIndex={focusedIndex}
          onPick={show}
        />
      )}
      </>}
    </dialog>,
    document.body,
  )
}

function GalleryPane({
  image,
  view,
  setView,
  focused,
  onFocus,
  onWheel,
  onSwipe,
  onBackdropClick,
  onLoaded,
  onResized,
}: {
  image: GalleryImage
  view: View
  setView: React.Dispatch<React.SetStateAction<View>>
  focused: boolean
  onFocus: () => void
  onWheel: (event: WheelEvent, paneRect: DOMRect) => void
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
  const selectingPane = useRef(false)
  const lastTap = useRef<{ time: number; x: number; y: number } | null>(null)
  const onPointerDown = (event: ReactPointerEvent<HTMLDivElement>) => {
    if (event.button !== 0 || failed) return
    // Pointer capture sends the release to the pane even when the press hit the image.
    pressedImage.current = event.target instanceof HTMLImageElement
    selectingPane.current = !onBackdropClick && !focused
    onFocus()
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
      if (selectingPane.current || (previous && event.timeStamp - previous.time < 300 &&
        Math.hypot(event.clientX - previous.x, event.clientY - previous.y) < 5)) return
    }
    const { cx, cy } = centerOf()
    const limit = maxScaleOf(geometry ?? undefined)
    setView(v => v.scale > 1 ? FITTED : zoomAbout(v, 2.5, event.clientX - cx, event.clientY - cy, limit))
  }

  const displayed = geometry ? constrainView(view, geometry) : view
  return (
    <div
      ref={paneRef}
      className={`bc-gallery-pane${focused ? ' bc-gallery-pane-focused' : ''}${view.scale > 1 ? ' bc-gallery-pane-zoomed' : ''}`}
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
      {!onBackdropClick && (
        <button type="button" className="bc-gallery-pane-label" aria-pressed={focused} onClick={onFocus}
          onPointerDown={event => event.stopPropagation()} {...tooltip('Choose this pane to browse images')}>
          {focused ? 'Selected · ' : ''}{image.name}
        </button>
      )}
    </div>
  )
}

/** The thumbnails along the bottom. The one showing scrolls into view as it changes. */
const GalleryStrip = memo(function GalleryStrip({
  images,
  index,
  compareIndex,
  focusedIndex,
  onPick,
}: {
  images: readonly GalleryImage[]
  index: number
  compareIndex: number | null
  focusedIndex: number
  onPick: (index: number) => void
}) {
  const stripRef = useRef<HTMLDivElement>(null)
  useEffect(() => {
    const tile = stripRef.current?.querySelector<HTMLElement>(`[data-gallery-index="${focusedIndex}"]`)
    if (stripRef.current?.contains(document.activeElement)) tile?.focus({ preventScroll: true })
    const reducedMotion = window.matchMedia('(prefers-reduced-motion: reduce)').matches
    tile?.scrollIntoView({ block: 'nearest', inline: 'center', behavior: reducedMotion ? 'instant' : 'smooth' })
  }, [focusedIndex])
  return (
    <div className="bc-gallery-strip" ref={stripRef}>
      {images.map((image, position) => {
        const marks = [
          position === index ? 'bc-gallery-tile-current' : '',
          position === compareIndex ? 'bc-gallery-tile-compare' : '',
          position === focusedIndex ? 'bc-gallery-tile-focused' : '',
        ]
          .filter(Boolean)
          .join(' ')
        return (
          <button
            key={image.key}
            type="button"
            className={`bc-gallery-tile ${marks}`}
            data-gallery-index={position}
            onClick={() => onPick(position)}
            {...tooltip(image.name)}
            aria-label={`Show ${image.name}`}
            tabIndex={position === focusedIndex ? 0 : -1}
            aria-current={position === focusedIndex}
          >
            <img src={image.src} alt="" loading="lazy" draggable={false} />
          </button>
        )
      })}
    </div>
  )
})

import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  memo,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from 'react'
import type { SessionFile } from '@kayushkin/chat-core'
import { CopySessionFileLink } from './SessionFileLink'
import { tooltip } from '../../tooltip'
import {
  FITTED, clamp, constrainView, fitWidthView, viewAfterZoomKey, type PaneGeometry, type View,
} from '../../galleryGeometry'
import { formatBytes } from '../../toolPayloadPreview'
import { EMPTY_MARKUP, markupMessage, type Markup } from '../../imageMarkup'
import { useToolContext } from '../tools/context'
import { useAttachToComposer } from './composerInbox'
import { GalleryIcon } from './GalleryIcon'
import { ImageMarkupEditor } from './ImageMarkupEditor'
import { SessionComparison } from './SessionComparison'
import { ViewerDialog } from './ViewerDialog'
import { TALL_RATIO, ZoomablePicture, ZoomButtons } from './ZoomablePicture'

/**
 * The full-window image viewer, and the list of a session's images it steps through.
 *
 * TurnList gathers every image in the loaded transcript — files shared into the
 * session and images a tool result carried — in transcript order, and provides them
 * through {@link SessionImagesContext}. A thumbnail, a grid tile or an image chip in
 * prose opens the viewer at its own image, and the viewer then moves through the rest:
 * arrow keys, the side buttons, a swipe or the strip of thumbnails along the
 * bottom. It zooms (wheel or pinch at the pointer, click or double-tap, `+` `-`, `0` to
 * fit, `W` to fit the width — which a very tall image opens with), and pans by dragging or
 * the wheel once zoomed.
 *
 * Compare (`C`) puts the image beside anything else posted in the chat
 * (`SessionComparison.tsx`).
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
  /** RFC 3339, when the tool answered with it; absent for a shared file. */
  toolResultAt?: string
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
export function sourceNameOf(image: GalleryImage): string {
  return image.fileId ?? image.name
}

/** The picture's own bytes, to attach. */
export async function fileOfPicture(image: GalleryImage): Promise<File> {
  const response = await fetch(image.src)
  if (!response.ok) throw new Error(`${response.status} ${response.statusText}`)
  const bytes = await response.blob()
  return new File([bytes], image.name, { type: bytes.type })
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
  const [view, setView] = useState<View>(FITTED)
  const [stripVisible, setStripVisible] = useState(true)
  const [geometry, setGeometry] = useState<PaneGeometry | undefined>()

  const attachToComposer = useAttachToComposer()
  const [markingUp, setMarkingUp] = useState<GalleryImage | null>(null)
  const markups = useRef(new Map<string, Markup>())
  const [attachProblem, setAttachProblem] = useState<string | null>(null)

  const current = images[clamp(index, 0, count - 1)]!
  const { sessionId: transcriptSessionId } = useToolContext()
  // An image with no session, such as one in a message inbox, has nothing to stand beside.
  const sessionId = current.sharedFile?.session_id ?? transcriptSessionId
  const [comparing, setComparing] = useState(false)

  const show = useCallback((target: number) => {
    const wrapped = ((target % count) + count) % count
    if (wrapped === index) return
    setGeometry(undefined)
    setIndex(wrapped)
    setView(FITTED)
  }, [count, index])
  const step = (delta: number) => show(index + delta)

  const updateView = (change: React.SetStateAction<View>) => {
    setView(previous => {
      const next = typeof change === 'function' ? change(previous) : change
      return geometry ? constrainView(next, geometry) : next
    })
  }
  const onResized = (next: PaneGeometry) => {
    setGeometry(next)
    setView(previous => constrainView(previous, next))
  }
  // A single tall image opens fitted to the width, so a long page reads from its top.
  const onLoaded = (next: PaneGeometry) => {
    onResized(next)
    if (next.natural.height > next.natural.width * TALL_RATIO) setView(fitWidthView(next))
  }

  const attachAsItIs = async (image: GalleryImage) => {
    setAttachProblem(null)
    try {
      attachToComposer!([await fileOfPicture(image)], markupMessage(EMPTY_MARKUP, '', sourceNameOf(image)))
      onClose()
    } catch (error) {
      setAttachProblem(`Could not attach ${image.name}: ${error instanceof Error ? error.message : String(error)}`)
    }
  }

  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      // The editor and the side-by-side view have the keys while they are open.
      if (markingUp || comparing || event.ctrlKey || event.metaKey || event.altKey) return
      let handled = true
      const zoomed = geometry && viewAfterZoomKey(event.key, view, geometry)
      if (event.shiftKey && view.scale > 1 && event.key.startsWith('Arrow')) {
        const dx = event.key === 'ArrowLeft' ? 80 : event.key === 'ArrowRight' ? -80 : 0
        const dy = event.key === 'ArrowUp' ? 80 : event.key === 'ArrowDown' ? -80 : 0
        updateView(previous => ({ ...previous, x: previous.x + dx, y: previous.y + dy }))
      } else if (zoomed) {
        setView(zoomed)
      } else switch (event.key) {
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
        case 'c':
        case 'C':
          if (sessionId) setComparing(true)
          break
        case 'e':
        case 'E':
          setMarkingUp(current)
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

  const openable = !current.src.startsWith('data:')

  return <>
    <ViewerDialog label="Image viewer" onBack={() => { if (markingUp) setMarkingUp(null); else onClose() }}>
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
            {index + 1} of {count}
            {geometry && <span>{geometry.natural.width} × {geometry.natural.height}</span>}
            {current.sizeBytes !== undefined && <span>{formatBytes(current.sizeBytes)}</span>}
          </span>
        </div>
        {sessionId && (
          <button type="button" className="bc-gallery-btn" onClick={() => setComparing(true)}
            aria-label="Compare side by side" {...tooltip('Put it beside anything else in this chat (C)')}>
            <GalleryIcon name="compare" /><span>Compare</span>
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
        <button type="button" className="bc-gallery-btn bc-gallery-close" data-first-focus onClick={onClose} aria-label="Close" {...tooltip('Close (Esc)')}>
          <GalleryIcon name="close" />
        </button>
      </header>
      {attachProblem && <p className="bc-gallery-problem" role="alert">{attachProblem}</p>}

      <div className="bc-gallery-stage">
        <ZoomablePicture key={current.key} image={current} view={view} setView={updateView} onSwipe={step}
          onBackdropClick={onClose} onLoaded={onLoaded} onResized={onResized} />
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
          <ZoomButtons view={view} geometry={geometry} onView={setView} />
          {count > 1 && (
            <button type="button" className="bc-gallery-btn" aria-pressed={stripVisible}
              onClick={() => setStripVisible(visible => !visible)} aria-label="Thumbnails"
              {...tooltip(stripVisible ? 'Hide thumbnails' : 'Show thumbnails')}>
              <GalleryIcon name="thumbnails" />
            </button>
          )}
        </div>
      </div>

      {count > 1 && stripVisible && <GalleryStrip images={images} index={index} onPick={show} />}
      </>}
    </ViewerDialog>
    {comparing && <SessionComparison sessionId={sessionId} startKey={current.key} transcriptImages={images}
      onDone={() => setComparing(false)} onAttached={onClose} />}
  </>
}

/** The thumbnails along the bottom. The one showing scrolls into view as it changes. */
const GalleryStrip = memo(function GalleryStrip({
  images,
  index,
  onPick,
}: {
  images: readonly GalleryImage[]
  index: number
  onPick: (index: number) => void
}) {
  const stripRef = useRef<HTMLDivElement>(null)
  useEffect(() => {
    const tile = stripRef.current?.querySelector<HTMLElement>(`[data-gallery-index="${index}"]`)
    if (stripRef.current?.contains(document.activeElement)) tile?.focus({ preventScroll: true })
    const reducedMotion = window.matchMedia('(prefers-reduced-motion: reduce)').matches
    tile?.scrollIntoView({ block: 'nearest', inline: 'center', behavior: reducedMotion ? 'instant' : 'smooth' })
  }, [index])
  return (
    <div className="bc-gallery-strip" ref={stripRef}>
      {images.map((image, position) => (
        <button
          key={image.key}
          type="button"
          className={`bc-gallery-tile${position === index ? ' bc-gallery-tile-focused' : ''}`}
          data-gallery-index={position}
          onClick={() => onPick(position)}
          {...tooltip(image.name)}
          aria-label={`Show ${image.name}`}
          tabIndex={position === index ? 0 : -1}
          aria-current={position === index}
        >
          <img src={image.src} alt="" loading="lazy" draggable={false} />
        </button>
      ))}
    </div>
  )
})

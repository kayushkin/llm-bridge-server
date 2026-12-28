import { useCallback, useEffect, useId, useMemo, useRef, useState } from 'react'
import { useChatContext, type SessionFile } from '@kayushkin/chat-core'
import { FITTED, constrainView, viewAfterZoomKey, type PaneGeometry, type View } from '../../galleryGeometry'
import { EMPTY_MARKUP, markupMessage, type Markup } from '../../imageMarkup'
import {
  COMPARISON_KIND_WORDS, comparisonItems, comparisonMention, kindsIn, matchingItems, openingSides, referenceTo, steppedKey,
  type ComparisonItem, type ComparisonKind, type ComparisonSide,
} from '../../sessionComparison'
import { formatBytes } from '../../toolPayloadPreview'
import { tooltip } from '../../tooltip'
import { useAttachToComposer } from './composerInbox'
import { GalleryIcon } from './GalleryIcon'
import { fileOfPicture, type GalleryImage } from './ImageGallery'
import { ImageMarkupEditor } from './ImageMarkupEditor'
import { timeAgo } from './RefChip'
import { SessionFileContent } from './SessionFileContent'
import { galleryImageOfSharedFile } from './SessionFileChip'
import { useSnapshotToMarkUp } from './useSnapshotToMarkUp'
import { ViewerDialog } from './ViewerDialog'
import { ZoomablePicture, ZoomButtons } from './ZoomablePicture'

/**
 * Any two things posted in a chat, side by side: pictures, 3D models, pages, videos, PDFs
 * and text, in any pairing.
 *
 * Each side has its own list of everything posted in the session, the most recent first,
 * and steps to what was posted before or after. **Swap** trades the sides. **One at a
 * time** puts both in the same place and Swap then flips between them, which shows a small
 * change that two pictures an inch apart hide. Two pictures zoom and pan together unless
 * that is switched off.
 *
 * Both panes stay mounted through a swap and a flip: only their order or their visibility
 * changes, so a page keeps its state and a model its angle. That is why a pane is held by a
 * slot, `a` or `b`, and which slot stands on the left is a fact of its own.
 */

type Slot = 'a' | 'b'
const SLOTS: readonly Slot[] = ['a', 'b']
const otherSlot = (slot: Slot): Slot => (slot === 'a' ? 'b' : 'a')

/** Where a key belongs to what it was pressed in: a text box, a video's own controls, the
 *  3D viewer. */
const OWN_KEYS = 'input, textarea, select, video, .bc-model-viewer'

export function SessionComparison({ sessionId, startKey, transcriptImages, onDone, onAttached }: {
  sessionId: string
  /** What the person came from; null opens on the newest. */
  startKey: string | null
  /** Images in the transcript on screen that are in no shared file. */
  transcriptImages: readonly GalleryImage[]
  onDone: () => void
  /** Something went into the message box, so whatever opened this should close too. */
  onAttached: () => void
}) {
  const { api } = useChatContext()
  const attachToComposer = useAttachToComposer()
  const [files, setFiles] = useState<readonly SessionFile[] | null>(null)
  const [problem, setProblem] = useState<string | null>(null)
  const [keys, setKeys] = useState<Record<Slot, string | null>>({ a: null, b: null })
  const [leftSlot, setLeftSlot] = useState<Slot>('a')
  const [activeSlot, setActiveSlot] = useState<Slot>('b')
  const [oneAtATime, setOneAtATime] = useState(false)
  const [choosing, setChoosing] = useState<Slot | null>(null)

  const listOf = useCallback(
    (rows: readonly SessionFile[]) => comparisonItems(rows, transcriptImages, (file) => galleryImageOfSharedFile(api, file)),
    [api, transcriptImages],
  )
  const items = useMemo(() => (files ? listOf(files) : []), [files, listOf])
  const itemByKey = useMemo(() => new Map(items.map((item) => [item.key, item])), [items])
  const opened = useRef(false)
  const readFiles = useCallback(async () => {
    try {
      const rows = await api.sessionFiles(sessionId)
      setFiles(rows)
      setProblem(null)
      if (opened.current) return
      opened.current = true
      const list = listOf(rows)
      // A file is opened by its id; a picture's key in the gallery says it is a file's.
      const start = list.find((item) => item.key === startKey || item.file?.file_id === startKey)
      const sides = openingSides(list, start?.key ?? null)
      setKeys({ a: sides.left, b: sides.right })
      // The arrow keys move the side the person did not come for.
      setActiveSlot(start && sides.right === start.key && sides.left ? 'a' : 'b')
    } catch (error) {
      setProblem(`Could not list what was posted in this chat: ${error instanceof Error ? error.message : String(error)}`)
    }
  }, [api, sessionId, startKey, listOf])
  useEffect(() => { void readFiles() }, [readFiles])

  // Zoom, for the sides that hold pictures.
  const [views, setViews] = useState<Record<Slot, View>>({ a: FITTED, b: FITTED })
  const [zoomTogether, setZoomTogether] = useState(true)
  const [geometries, setGeometries] = useState<Partial<Record<Slot, PaneGeometry>>>({})
  const changeView = (slot: Slot, change: React.SetStateAction<View>) => {
    setViews((previous) => {
      const next = typeof change === 'function' ? change(previous[slot]) : change
      const geometry = geometries[slot]
      const kept = geometry ? constrainView(next, geometry) : next
      return zoomTogether ? { a: kept, b: kept } : { ...previous, [slot]: kept }
    })
  }
  const measured = (slot: Slot, geometry: PaneGeometry) => setGeometries((previous) => ({ ...previous, [slot]: geometry }))

  const rightSlot = otherSlot(leftSlot)
  const item: Record<Slot, ComparisonItem | null> = {
    a: (keys.a && itemByKey.get(keys.a)) || null,
    b: (keys.b && itemByKey.get(keys.b)) || null,
  }
  const bothPictures = !!item.a?.picture && !!item.b?.picture
  const zoomSlot = item[activeSlot]?.picture ? activeSlot : item[otherSlot(activeSlot)]?.picture ? otherSlot(activeSlot) : null

  const put = (slot: Slot, key: string) => {
    setActiveSlot(slot)
    if (keys[slot] === key) return
    setGeometries((previous) => ({ ...previous, [slot]: undefined }))
    setKeys((previous) => ({ ...previous, [slot]: key }))
  }
  const stepKey = (slot: Slot, direction: 'older' | 'newer') => steppedKey(items, keys[slot], keys[otherSlot(slot)], direction)
  const step = (slot: Slot, direction: 'older' | 'newer') => {
    const key = stepKey(slot, direction)
    if (key) put(slot, key)
  }
  // One at a time, the active side is the one on top, so a swap brings up the other.
  const swap = () => {
    if (oneAtATime) setActiveSlot(otherSlot(activeSlot))
    else setLeftSlot(rightSlot)
  }

  // Marking up a picture, or a picture a page or a model took of itself.
  const { snapshot, markUp, closeSnapshot } = useSnapshotToMarkUp()
  const [snapshotOf, setSnapshotOf] = useState('')
  const [markingUp, setMarkingUp] = useState<GalleryImage | null>(null)
  const markups = useRef(new Map<string, Markup>())
  const editing = markingUp !== null || snapshot !== null

  const attach = async (shown: ComparisonItem) => {
    try {
      attachToComposer!([await fileOfPicture(shown.picture!)], markupMessage(EMPTY_MARKUP, '', referenceTo(shown)))
      onAttached()
    } catch (error) {
      setProblem(`Could not attach ${shown.name}: ${error instanceof Error ? error.message : String(error)}`)
    }
  }
  const left = item[leftSlot]
  const right = item[rightSlot]
  const mentionBoth = attachToComposer && left && right
    ? () => {
        attachToComposer([], comparisonMention(left, right))
        onAttached()
      }
    : null

  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      if (editing || event.ctrlKey || event.metaKey || event.altKey) return
      if (choosing) {
        if (event.key !== 'Escape') return
        setChoosing(null)
        event.preventDefault()
        event.stopPropagation()
        return
      }
      if (event.target instanceof Element && event.target.closest(OWN_KEYS)) return
      const geometry = zoomSlot && geometries[zoomSlot]
      const zoomed = geometry && viewAfterZoomKey(event.key, views[zoomSlot], geometry)
      let handled = true
      if (zoomed) changeView(zoomSlot, zoomed)
      else switch (event.key.length === 1 ? event.key.toLowerCase() : event.key) {
        case 'Escape':
        case 'c':
          onDone()
          break
        case 'ArrowLeft':
        case 'PageUp':
          step(activeSlot, 'older')
          break
        case 'ArrowRight':
        case 'PageDown':
          step(activeSlot, 'newer')
          break
        case 's':
          swap()
          break
        case 'o':
          setOneAtATime(!oneAtATime)
          break
        case 'e': {
          const picture = item[activeSlot]?.picture
          if (picture) setMarkingUp(picture)
          break
        }
        default:
          handled = false
      }
      if (!handled) return
      event.preventDefault()
      event.stopPropagation()
    }
    // Capture, so the chat's own shortcuts underneath never see a key meant here.
    window.addEventListener('keydown', onKeyDown, true)
    return () => window.removeEventListener('keydown', onKeyDown, true)
  })

  const goBack = () => {
    if (markingUp) setMarkingUp(null)
    else if (snapshot) closeSnapshot()
    else if (choosing) setChoosing(null)
    else onDone()
  }

  return (
    <ViewerDialog label="Compare side by side" onBack={goBack}>
      <header className="bc-gallery-bar bc-compare-bar">
        <button type="button" className="bc-gallery-btn bc-compare-swap" data-first-focus onClick={swap}
          aria-label={oneAtATime ? 'Show the other one' : 'Swap sides'}
          {...tooltip(oneAtATime ? 'Show the other one in the same place (S)' : 'Trade the two sides (S)')}>
          <GalleryIcon name="swap" /><span>{oneAtATime ? 'Flip' : 'Swap'}</span>
        </button>
        <button type="button" className="bc-gallery-btn" aria-pressed={oneAtATime} onClick={() => setOneAtATime(!oneAtATime)}
          aria-label="One at a time" {...tooltip('Put both in the same place and flip between them (O)')}>
          <GalleryIcon name="oneAtATime" /><span>One at a time</span>
        </button>
        <span className="bc-gallery-spacer" />
        {zoomSlot && (
          <div className="bc-compare-zoom" role="group" aria-label="Zoom">
            {bothPictures && (
              <button type="button" className="bc-gallery-btn" aria-pressed={zoomTogether} aria-label="Zoom together"
                {...tooltip(zoomTogether ? 'Both pictures zoom and move together' : 'Each picture zooms on its own')}
                onClick={() => {
                  if (!zoomTogether) setViews({ a: views[zoomSlot], b: views[zoomSlot] })
                  setZoomTogether(!zoomTogether)
                }}>
                <GalleryIcon name="together" />
              </button>
            )}
            <ZoomButtons view={views[zoomSlot]} geometry={geometries[zoomSlot]} onView={(view) => changeView(zoomSlot, view)} />
          </div>
        )}
        <span className="bc-gallery-spacer" />
        {mentionBoth && (
          <button type="button" className="bc-gallery-btn" onClick={mentionBoth} aria-label="Write about these two"
            {...tooltip('Name both in the message box, left and right')}>
            <GalleryIcon name="mention" /><span>Write about these</span>
          </button>
        )}
        <button type="button" className="bc-gallery-btn bc-gallery-close" onClick={onDone} aria-label="Done comparing" {...tooltip('Done (Esc)')}>
          <GalleryIcon name="close" />
        </button>
      </header>
      {problem && <p className="bc-gallery-problem" role="alert">{problem}</p>}

      <div className="bc-compare-stage" data-one-at-a-time={oneAtATime || undefined}>
        {SLOTS.map((slot) => {
          const shown = item[slot]
          const side: ComparisonSide = slot === leftSlot ? 'left' : 'right'
          return (
            <section key={slot} className="bc-compare-pane" data-side={side} data-active={slot === activeSlot || undefined}
              aria-label={`${side === 'left' ? 'Left' : 'Right'}: ${shown?.name ?? 'nothing chosen'}`}
              aria-hidden={oneAtATime && slot !== activeSlot ? true : undefined}
              onPointerDownCapture={() => setActiveSlot(slot)} onFocusCapture={() => { if (!oneAtATime) setActiveSlot(slot) }}>
              <PaneHead shown={shown} loading={files === null && problem === null} choosing={choosing === slot}
                onChoose={() => {
                  setChoosing(choosing === slot ? null : slot)
                  // Something may have been posted since this opened.
                  if (choosing !== slot) void readFiles()
                }}
                onOlder={stepKey(slot, 'older') ? () => step(slot, 'older') : null}
                onNewer={stepKey(slot, 'newer') ? () => step(slot, 'newer') : null}
                onMarkUp={shown?.picture ? () => setMarkingUp(shown.picture) : null}
                onAttach={shown?.picture && attachToComposer ? () => void attach(shown) : null}
                downloadHref={shown?.file ? api.sessionFileContentUrl(shown.file.session_id, shown.file.file_id) : shown?.picture?.downloadHref} />
              {choosing === slot && (
                <ItemPicker items={items} chosenKey={keys[slot]} otherKey={keys[otherSlot(slot)]}
                  onPick={(key) => { put(slot, key); setChoosing(null) }} onClose={() => setChoosing(null)} />
              )}
              <div className="bc-compare-body">
                {shown?.picture ? (
                  <ZoomablePicture key={shown.key} image={shown.picture} view={views[slot]}
                    setView={(change) => changeView(slot, change)} onSwipe={(delta) => step(slot, delta > 0 ? 'newer' : 'older')}
                    onLoaded={(geometry) => measured(slot, geometry)} onResized={(geometry) => measured(slot, geometry)} />
                ) : shown?.file ? (
                  <SessionFileContent key={shown.key} file={shown.file} takesFocus={false} host={{
                    markUp: (picture, name, showing) => {
                      setSnapshotOf(shown.file!.file_id)
                      markUp(picture, name, showing)
                    },
                    close: onDone,
                  }} />
                ) : files && (
                  <p className="bc-file-viewer-message">
                    {items.length === 0 ? 'Nothing has been posted in this chat yet.' : 'Nothing else has been posted in this chat.'}
                  </p>
                )}
              </div>
            </section>
          )
        })}
      </div>

      {markingUp && (
        <div className="bc-markup-overlay">
          <ImageMarkupEditor key={markingUp.key} src={markingUp.src} name={markingUp.name} mediaType={markingUp.sharedFile?.media_type}
            source={markingUp.fileId ?? markingUp.name} initialMarkup={markups.current.get(markingUp.key) ?? EMPTY_MARKUP}
            onMarkupChange={(markup) => markups.current.set(markingUp.key, markup)}
            onClose={() => setMarkingUp(null)} onAttached={onAttached} />
        </div>
      )}
      {snapshot && (
        <div className="bc-markup-overlay">
          <ImageMarkupEditor src={snapshot.src} name={snapshot.name} mediaType="image/png" source={snapshotOf}
            showing={snapshot.showing} initialMarkup={EMPTY_MARKUP} onClose={closeSnapshot} onAttached={onAttached} />
        </div>
      )}
    </ViewerDialog>
  )
}

/** "Page · 3 minutes ago · 20 MB" */
function ItemFacts({ item }: { item: ComparisonItem }) {
  const facts = [COMPARISON_KIND_WORDS[item.kind].one]
  if (item.postedAt) facts.push(timeAgo(item.postedAt))
  if (item.file) facts.push(formatBytes(item.file.size_bytes))
  return <span className="bc-compare-facts">{facts.join(' · ')}</span>
}

function ItemThumbnail({ item }: { item: ComparisonItem }) {
  return (
    <span className="bc-compare-thumbnail" aria-hidden="true">
      {item.picture
        ? <img src={item.picture.src} alt="" loading="lazy" decoding="async" draggable={false} />
        : COMPARISON_KIND_WORDS[item.kind].one}
    </span>
  )
}

function PaneHead({ shown, loading, choosing, onChoose, onOlder, onNewer, onMarkUp, onAttach, downloadHref }: {
  shown: ComparisonItem | null
  loading: boolean
  choosing: boolean
  onChoose: () => void
  /** Null at the end of the list. */
  onOlder: (() => void) | null
  onNewer: (() => void) | null
  onMarkUp: (() => void) | null
  onAttach: (() => void) | null
  downloadHref: string | undefined
}) {
  return (
    <div className="bc-compare-head">
      <button type="button" className="bc-gallery-btn" disabled={!onOlder} onClick={onOlder ?? undefined}
        aria-label="Posted before this" {...tooltip('Posted before this (←)')}>
        <GalleryIcon name="previous" />
      </button>
      <button type="button" className="bc-compare-choose" aria-haspopup="dialog" aria-expanded={choosing} onClick={onChoose}
        aria-label={shown ? `${shown.name}. Choose another` : 'Choose something'} {...tooltip(shown?.name ?? '')}>
        {shown && <ItemThumbnail item={shown} />}
        <span className="bc-compare-title">
          {shown ? shown.name : loading ? <span className="bc-delayed-loading-message">Loading…</span> : 'Choose something'}
          {shown && <ItemFacts item={shown} />}
        </span>
        <GalleryIcon name="open" />
      </button>
      <button type="button" className="bc-gallery-btn" disabled={!onNewer} onClick={onNewer ?? undefined}
        aria-label="Posted after this" {...tooltip('Posted after this (→)')}>
        <GalleryIcon name="next" />
      </button>
      {onMarkUp && (
        <button type="button" className="bc-gallery-btn" onClick={onMarkUp} aria-label="Mark up" {...tooltip('Crop, draw and add notes (E)')}>
          <GalleryIcon name="markUp" />
        </button>
      )}
      {onAttach && (
        <button type="button" className="bc-gallery-btn" onClick={onAttach} aria-label="Attach" {...tooltip('Put this picture in the message box')}>
          <GalleryIcon name="attach" />
        </button>
      )}
      {downloadHref && shown && (
        <a className="bc-gallery-btn bc-compare-download" href={downloadHref} download={shown.name} aria-label="Download" {...tooltip('Download')}>
          <GalleryIcon name="download" />
        </a>
      )}
    </div>
  )
}

/** Everything posted in the chat, newest first, over the pane it fills. */
function ItemPicker({ items, chosenKey, otherKey, onPick, onClose }: {
  items: readonly ComparisonItem[]
  chosenKey: string | null
  otherKey: string | null
  onPick: (key: string) => void
  onClose: () => void
}) {
  const [query, setQuery] = useState('')
  const [kind, setKind] = useState<ComparisonKind | null>(null)
  const kinds = kindsIn(items)
  const matching = matchingItems(items, query, kind)
  const picker = useRef<HTMLDivElement>(null)
  const headingId = useId()

  useEffect(() => {
    const chosen = picker.current!.querySelector<HTMLElement>('[aria-current=true]')
    const target = chosen ?? picker.current!.querySelector<HTMLElement>('.bc-compare-item')
    target?.focus({ preventScroll: true })
    chosen?.scrollIntoView({ block: 'center' })
  }, [])

  const moveFocus = (event: React.KeyboardEvent) => {
    const rows = [...picker.current!.querySelectorAll<HTMLElement>('.bc-compare-item')]
    const at = rows.indexOf(document.activeElement as HTMLElement)
    const to = event.key === 'ArrowDown' ? at + 1 : event.key === 'ArrowUp' ? at - 1
      : at >= 0 && event.key === 'Home' ? 0 : at >= 0 && event.key === 'End' ? rows.length - 1 : null
    if (to === null) return
    event.preventDefault()
    if (to < 0) picker.current!.querySelector<HTMLElement>('input')!.focus()
    else rows[Math.min(to, rows.length - 1)]?.focus()
  }

  return <>
    <div className="bc-compare-picker-backdrop" onClick={onClose} />
    <div className="bc-compare-picker" role="dialog" aria-labelledby={headingId} ref={picker} onKeyDown={moveFocus}>
      <div className="bc-compare-picker-head">
        <span id={headingId}>Posted in this chat, newest first</span>
        <input type="search" value={query} onChange={(event) => setQuery(event.target.value)} placeholder="Find by name" aria-label="Find by name" />
        {kinds.length > 1 && (
          <div className="bc-compare-kinds" role="group" aria-label="Kind">
            <button type="button" aria-pressed={kind === null} onClick={() => setKind(null)}>All {items.length}</button>
            {kinds.map((each) => (
              <button key={each} type="button" aria-pressed={kind === each} onClick={() => setKind(kind === each ? null : each)}>
                {COMPARISON_KIND_WORDS[each].many} {items.filter((item) => item.kind === each).length}
              </button>
            ))}
          </div>
        )}
      </div>
      <div className="bc-compare-list">
        {matching.map((item) => (
          <button key={item.key} type="button" className="bc-compare-item" aria-current={item.key === chosenKey} onClick={() => onPick(item.key)}>
            <ItemThumbnail item={item} />
            <span className="bc-compare-title">
              {item.name}
              <ItemFacts item={item} />
            </span>
            {item.key === chosenKey ? <small>Here</small> : item.key === otherKey ? <small>Other side</small> : null}
          </button>
        ))}
        {matching.length === 0 && <p>Nothing matches.</p>}
      </div>
    </div>
  </>
}

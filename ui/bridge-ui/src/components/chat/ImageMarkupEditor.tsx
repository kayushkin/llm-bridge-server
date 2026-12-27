import {
  useCallback, useEffect, useLayoutEffect, useRef, useState,
  type PointerEvent as ReactPointerEvent, type ReactNode,
} from 'react'
import { tooltip } from '../../tooltip'
import { FITTED, clamp, constrainView, geometryOf, maxScaleOf, zoomAbout, type Size, type View } from '../../galleryGeometry'
import {
  constrainedEnd, cropBetween, cropGripAt, dragCrop, historyOf, markAt, markedUpName, markupIsEmpty, markupMessage,
  moveMark, nextMarkId, notesOf, recordChange, redo, removeMark, replaceMark, strokeUnit, textHeight, undo,
  type CropGrip, type Mark, type Markup, type MarkupTool, type Point, type Rectangle, type SpanMark, type TextMark,
} from '../../imageMarkup'
import { drawMarks, exportMarkedUpPicture } from '../../imageMarkupDrawing'
import { useAttachToComposer } from './composerInbox'

/**
 * Crops a picture, draws on it and pins numbered notes to it, then puts the marked-up
 * copy and the notes in the chat's message box. The original is never changed.
 *
 * It fills the viewer it was opened from (`ImageGallery.tsx` for a picture,
 * `SessionFileViewer.tsx` for a snapshot an interactive page sent). Where there is no
 * message box to attach to, the copy can still be downloaded or put on the clipboard.
 *
 * One finger or the left button uses the tool. Two fingers, the middle button, or Space
 * held down move the picture, and the wheel zooms, so a tool never has to be put down to
 * look closer.
 */

const TOOLS: { tool: MarkupTool; label: string; key: string; path: ReactNode }[] = [
  { tool: 'select', label: 'Move a mark', key: 'V', path: <path d="M5 3l14 8-6 2-2 6z" /> },
  { tool: 'crop', label: 'Crop', key: 'C', path: <path d="M7 2v15h15M2 7h15v15" /> },
  { tool: 'pen', label: 'Draw', key: 'P', path: <path d="M4 20l1-5L16 4l4 4L9 19zM14 6l4 4" /> },
  { tool: 'highlight', label: 'Highlight', key: 'H', path: <path d="M6 14l8-9 5 5-9 8zM6 14l4 4-2 2H4zM3 22h18" /> },
  { tool: 'arrow', label: 'Arrow', key: 'A', path: <path d="M5 19L19 5M9 5h10v10" /> },
  { tool: 'box', label: 'Box', key: 'B', path: <path d="M4 5h16v14H4z" /> },
  { tool: 'ellipse', label: 'Circle', key: 'O', path: <ellipse cx="12" cy="12" rx="9" ry="7" /> },
  { tool: 'text', label: 'Text', key: 'T', path: <path d="M5 7V4h14v3M12 4v16M9 20h6" /> },
  { tool: 'note', label: 'Numbered note', key: 'N', path: <><path d="M4 4h16v12h-8l-5 4v-4H4z" /><path d="M11 8l1.5-1v6" /></> },
]

const COLORS = [
  { name: 'Red', value: '#f03e3e' },
  { name: 'Yellow', value: '#ffd43b' },
  { name: 'Green', value: '#2f9e44' },
  { name: 'Blue', value: '#1c7ed6' },
  { name: 'Black', value: '#111111' },
  { name: 'White', value: '#ffffff' },
]

const WEIGHTS = [
  { name: 'Thin', value: 0.6 },
  { name: 'Medium', value: 1.2 },
  { name: 'Thick', value: 2.4 },
]

const CURSORS: Record<CropGrip, string> = {
  n: 'ns-resize', s: 'ns-resize', e: 'ew-resize', w: 'ew-resize',
  ne: 'nesw-resize', sw: 'nesw-resize', nw: 'nwse-resize', se: 'nwse-resize', inside: 'move',
}

function ToolIcon({ children }: { children: ReactNode }) {
  return (
    <svg aria-hidden="true" width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor"
      strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round">{children}</svg>
  )
}

type Drag =
  | { kind: 'pan'; last: Point }
  | { kind: 'draw'; id: number; from: Point; before: Markup }
  | { kind: 'move'; mark: Mark; from: Point; before: Markup }
  | { kind: 'crop-new'; from: Point; before: Markup }
  | { kind: 'crop-grip'; crop: Rectangle; grip: CropGrip; from: Point; before: Markup }

/** A text box being typed. `id` is the mark it changes, or null for a new one. */
interface TextDraft {
  id: number | null
  at: Point
  text: string
  color: string
  weight: number
}

export function ImageMarkupEditor({
  src, name, mediaType, source, showing = '', initialMarkup, onMarkupChange, onClose, onAttached,
}: {
  src: string
  name: string
  mediaType?: string
  /** How the message names the original: a file's id, or its name when it has none. */
  source: string
  /** What a 3D viewer was showing when it took this picture, for the message. */
  showing?: string
  initialMarkup: Markup
  /** Called with every finished change, so leaving the editor keeps the marks. */
  onMarkupChange?: (markup: Markup) => void
  onClose: () => void
  onAttached: () => void
}) {
  const attachToComposer = useAttachToComposer()
  const [picture, setPicture] = useState<HTMLImageElement | null>(null)
  const [problem, setProblem] = useState<string | null>(null)
  const [done, setDone] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const [history, setHistory] = useState(() => historyOf(initialMarkup))
  const [tool, setTool] = useState<MarkupTool>('pen')
  const [color, setColor] = useState(COLORS[0]!.value)
  const [weight, setWeight] = useState(WEIGHTS[1]!.value)
  const [selectedId, setSelectedId] = useState<number | null>(null)
  const [textDraft, setTextDraft] = useState<TextDraft | null>(null)
  const [message, setMessage] = useState('')
  const [view, setView] = useState<View>(FITTED)
  const [paneSize, setPaneSize] = useState<Size | null>(null)
  const [hoverCursor, setHoverCursor] = useState('')
  const rootRef = useRef<HTMLDivElement>(null)
  const stageRef = useRef<HTMLDivElement>(null)
  const canvasRef = useRef<HTMLCanvasElement>(null)
  const notesRef = useRef<HTMLOListElement>(null)
  const markup = history.present

  useEffect(() => {
    let current = true
    const image = new Image()
    image.src = src
    image.decode().then(
      () => { if (current) setPicture(image) },
      () => { if (current) setProblem(`This browser could not draw ${name}.`) },
    )
    return () => { current = false }
  }, [src, name])

  useEffect(() => {
    const element = stageRef.current!
    const measure = () => setPaneSize({ width: element.clientWidth, height: element.clientHeight })
    const observer = new ResizeObserver(measure)
    observer.observe(element)
    return () => observer.disconnect()
  }, [])

  // The keys may still belong to the frame the picture came from.
  useEffect(() => rootRef.current!.focus(), [])

  const onMarkupChangeRef = useRef(onMarkupChange)
  onMarkupChangeRef.current = onMarkupChange
  // In braces: what the callback returns is no cleanup for React to call.
  useEffect(() => { onMarkupChangeRef.current?.(markup) }, [markup])

  const size: Size | null = picture ? { width: picture.naturalWidth, height: picture.naturalHeight } : null
  const geometry = size && paneSize && paneSize.width > 0 ? geometryOf(size, paneSize) : null
  const unit = size ? strokeUnit(size) : 1
  const shownView = geometry ? constrainView(view, geometry) : view
  /** Screen pixels to one pixel of the picture. */
  const zoom = geometry && size ? (geometry.fitted.width * shownView.scale) / size.width : 1
  const toScreen = (point: Point): Point => ({
    x: paneSize!.width / 2 + shownView.x + (point.x - size!.width / 2) * zoom,
    y: paneSize!.height / 2 + shownView.y + (point.y - size!.height / 2) * zoom,
  })
  const toPicture = (event: { clientX: number; clientY: number }): Point => {
    const box = stageRef.current!.getBoundingClientRect()
    return {
      x: (event.clientX - box.left - paneSize!.width / 2 - shownView.x) / zoom + size!.width / 2,
      y: (event.clientY - box.top - paneSize!.height / 2 - shownView.y) / zoom + size!.height / 2,
    }
  }
  const zoomAt = useCallback((factor: number, x: number, y: number) => {
    if (!geometry) return
    setView((v) => constrainView(zoomAbout(constrainView(v, geometry), v.scale * factor, x, y, maxScaleOf(geometry)), geometry))
  }, [geometry])

  useLayoutEffect(() => {
    const canvas = canvasRef.current
    if (!canvas || !picture || !size || !paneSize || !geometry) return
    const density = Math.min(window.devicePixelRatio || 1, 2)
    const width = Math.round(paneSize.width * density)
    const height = Math.round(paneSize.height * density)
    if (canvas.width !== width || canvas.height !== height) {
      canvas.width = width
      canvas.height = height
    }
    const context = canvas.getContext('2d')
    if (!context) return
    context.setTransform(density, 0, 0, density, 0, 0)
    context.clearRect(0, 0, paneSize.width, paneSize.height)
    const origin = toScreen({ x: 0, y: 0 })
    context.save()
    context.translate(origin.x, origin.y)
    context.scale(zoom, zoom)
    context.imageSmoothingQuality = 'high'
    context.drawImage(picture, 0, 0, size.width, size.height)
    const drawn = textDraft?.id == null ? markup : removeMark(markup, textDraft.id)
    drawMarks(context, drawn, size)
    context.restore()

    if (markup.crop) {
      const corner = toScreen(markup.crop)
      const cropWidth = markup.crop.width * zoom
      const cropHeight = markup.crop.height * zoom
      context.save()
      context.fillStyle = 'rgb(10 11 14 / 68%)'
      context.beginPath()
      context.rect(0, 0, paneSize.width, paneSize.height)
      context.rect(corner.x, corner.y, cropWidth, cropHeight)
      context.fill('evenodd')
      context.strokeStyle = 'white'
      context.lineWidth = 1.5
      context.strokeRect(corner.x, corner.y, cropWidth, cropHeight)
      if (tool === 'crop') {
        context.fillStyle = 'white'
        for (const horizontal of [0, 0.5, 1]) {
          for (const vertical of [0, 0.5, 1]) {
            if (horizontal === 0.5 && vertical === 0.5) continue
            context.fillRect(corner.x + cropWidth * horizontal - 5, corner.y + cropHeight * vertical - 5, 10, 10)
          }
        }
      }
      context.restore()
    }
    const selected = markup.marks.find((mark) => mark.id === selectedId)
    if (selected && tool === 'select') {
      const points = 'points' in selected ? selected.points : 'from' in selected ? [selected.from, selected.to] : [selected.at]
      const spread = 'at' in selected ? unit * 6 : unit * 2
      const left = Math.min(...points.map((point) => point.x)) - spread
      const top = Math.min(...points.map((point) => point.y)) - spread
      const right = Math.max(...points.map((point) => point.x)) + spread
      const bottom = Math.max(...points.map((point) => point.y)) + spread
      const corner = toScreen({ x: left, y: top })
      context.save()
      context.setLineDash([5, 4])
      context.strokeStyle = '#acd4ff'
      context.lineWidth = 1.5
      context.strokeRect(corner.x, corner.y, (right - left) * zoom, (bottom - top) * zoom)
      context.restore()
    }
  })

  // React's wheel listeners are passive, and a passive one cannot stop the page zooming.
  const zoomAtRef = useRef(zoomAt)
  zoomAtRef.current = zoomAt
  useEffect(() => {
    const element = stageRef.current!
    const onWheel = (event: WheelEvent) => {
      event.preventDefault()
      const box = element.getBoundingClientRect()
      const delta = event.deltaMode === WheelEvent.DOM_DELTA_LINE ? event.deltaY * 16 : event.deltaY
      zoomAtRef.current(Math.exp(-clamp(delta, -25, 25) * 0.01), event.clientX - box.left - box.width / 2, event.clientY - box.top - box.height / 2)
    }
    element.addEventListener('wheel', onWheel, { passive: false })
    return () => element.removeEventListener('wheel', onWheel)
  }, [])

  const change = (next: Markup) => {
    setDone(null)
    setHistory((h) => recordChange(h, next))
  }
  const showWhileDragging = (next: Markup) => setHistory((h) => ({ ...h, present: next }))

  const pointers = useRef(new Map<number, Point>())
  const drag = useRef<Drag | null>(null)
  const pinchDistance = useRef<number | null>(null)
  const spaceHeld = useRef(false)

  /** Ends the drag in hand. A pinch that starts mid-stroke takes the stroke back. */
  const finishDrag = (keep: boolean) => {
    const finished = drag.current
    drag.current = null
    if (!finished || !('before' in finished)) return
    setHistory((h) => (keep ? recordChange({ ...h, present: finished.before }, h.present) : { ...h, present: finished.before }))
  }

  const commitText = () => {
    if (!textDraft) return
    const words = textDraft.text.trimEnd()
    const { id, at, color: textColor, weight: textWeight } = textDraft
    setTextDraft(null)
    if (id === null) {
      if (!words.trim()) return
      const mark: TextMark = { id: nextMarkId(markup), kind: 'text', at, text: words, color: textColor, weight: textWeight }
      change({ ...markup, marks: [...markup.marks, mark] })
      return
    }
    const existing = markup.marks.find((mark) => mark.id === id)
    if (!existing || existing.kind !== 'text' || existing.text === words) return
    change(words.trim() ? replaceMark(markup, { ...existing, text: words }) : removeMark(markup, id))
  }

  /** The note the press in hand placed or picked. Its box takes the keys when the press
   *  ends: a phone opens its keyboard only for a finished tap. */
  const noteToWriteIn = useRef<number | null>(null)
  const writeInPressedNote = () => {
    const id = noteToWriteIn.current
    noteToWriteIn.current = null
    if (id === null) return
    const box = notesRef.current?.querySelector<HTMLTextAreaElement>(`[data-note-id="${id}"] textarea`)
    box?.focus()
    box?.scrollIntoView({ block: 'nearest' })
  }

  const onPointerDown = (event: ReactPointerEvent<HTMLDivElement>) => {
    if (!size || !geometry || event.target instanceof HTMLTextAreaElement) return
    if (event.button === 2) return
    if (textDraft) {
      // The press that leaves a text box only finishes it.
      event.preventDefault()
      commitText()
      rootRef.current!.focus({ preventScroll: true })
      return
    }
    // Out of a note being written, so the tools' keys work again.
    rootRef.current!.focus({ preventScroll: true })
    noteToWriteIn.current = null
    event.currentTarget.setPointerCapture(event.pointerId)
    pointers.current.set(event.pointerId, { x: event.clientX, y: event.clientY })
    if (pointers.current.size === 2) {
      finishDrag(false)
      const [a, b] = [...pointers.current.values()]
      pinchDistance.current = Math.hypot(a!.x - b!.x, a!.y - b!.y)
      return
    }
    if (pointers.current.size > 2) return
    if (event.button === 1 || spaceHeld.current) {
      event.preventDefault()
      drag.current = { kind: 'pan', last: { x: event.clientX, y: event.clientY } }
      return
    }
    const at = toPicture(event)
    const reach = (event.pointerType === 'touch' ? 16 : 8) / zoom
    const before = markup
    if (tool === 'crop') {
      const grip = markup.crop && cropGripAt(markup.crop, at, reach)
      drag.current = grip ? { kind: 'crop-grip', crop: markup.crop!, grip, from: at, before } : { kind: 'crop-new', from: at, before }
      return
    }
    const under = markAt(markup, at, reach, unit)
    if (tool === 'select') {
      setSelectedId(under?.id ?? null)
      if (under) drag.current = { kind: 'move', mark: under, from: at, before }
      else drag.current = { kind: 'pan', last: { x: event.clientX, y: event.clientY } }
      return
    }
    if (tool === 'note') {
      if (under?.kind === 'note') {
        drag.current = { kind: 'move', mark: under, from: at, before }
        return
      }
      const id = nextMarkId(markup)
      change({ ...markup, marks: [...markup.marks, { id, kind: 'note', at, text: '', color, weight }] })
      noteToWriteIn.current = id
      return
    }
    if (tool === 'text') {
      event.preventDefault()
      setTextDraft(under?.kind === 'text'
        ? { id: under.id, at: under.at, text: under.text, color: under.color, weight: under.weight }
        : { id: null, at: { x: at.x, y: at.y - textHeight(unit, weight) / 2 }, text: '', color, weight })
      return
    }
    const id = nextMarkId(markup)
    const mark: Mark = tool === 'pen' || tool === 'highlight'
      ? { id, kind: tool, color, weight, points: [at] }
      : { id, kind: tool, color, weight, from: at, to: at }
    drag.current = { kind: 'draw', id, from: at, before }
    setDone(null)
    showWhileDragging({ ...markup, marks: [...markup.marks, mark] })
  }

  const onPointerMove = (event: ReactPointerEvent<HTMLDivElement>) => {
    if (!size || !geometry) return
    if (!pointers.current.has(event.pointerId)) {
      if (tool !== 'crop' || !markup.crop) setHoverCursor('')
      else {
        const grip = cropGripAt(markup.crop, toPicture(event), 8 / zoom)
        setHoverCursor(grip ? CURSORS[grip] : '')
      }
      return
    }
    const previous = pointers.current.get(event.pointerId)!
    pointers.current.set(event.pointerId, { x: event.clientX, y: event.clientY })
    if (pinchDistance.current !== null) {
      if (pointers.current.size !== 2) return
      const [a, b] = [...pointers.current.values()]
      const distance = Math.max(1, Math.hypot(a!.x - b!.x, a!.y - b!.y))
      const factor = distance / pinchDistance.current
      pinchDistance.current = distance
      const box = stageRef.current!.getBoundingClientRect()
      zoomAt(factor, (a!.x + b!.x) / 2 - box.left - box.width / 2, (a!.y + b!.y) / 2 - box.top - box.height / 2)
      setView((v) => constrainView({ ...v, x: v.x + (event.clientX - previous.x) / 2, y: v.y + (event.clientY - previous.y) / 2 }, geometry))
      return
    }
    const current = drag.current
    if (!current) return
    if (current.kind === 'pan') {
      const dx = event.clientX - current.last.x
      const dy = event.clientY - current.last.y
      current.last = { x: event.clientX, y: event.clientY }
      setView((v) => constrainView({ ...v, x: v.x + dx, y: v.y + dy }, geometry))
      return
    }
    const at = toPicture(event)
    switch (current.kind) {
      case 'crop-new':
        showWhileDragging({ ...current.before, crop: cropBetween(current.from, at, size) ?? current.before.crop })
        return
      case 'crop-grip':
        showWhileDragging({ ...current.before, crop: dragCrop(current.crop, current.grip, at.x - current.from.x, at.y - current.from.y, size) })
        return
      case 'move':
        showWhileDragging(replaceMark(current.before, moveMark(current.mark, at.x - current.from.x, at.y - current.from.y)))
        return
      case 'draw': {
        // Several positions can arrive between two frames; a stroke uses them all.
        const events = event.nativeEvent.getCoalescedEvents?.() ?? []
        const points = (events.length > 0 ? events : [event.nativeEvent]).map(toPicture)
        const shift = event.shiftKey
        setHistory((h) => {
          const mark = h.present.marks.find((candidate) => candidate.id === current.id)
          if (!mark) return h
          if ('points' in mark) {
            const all = [...mark.points]
            for (const point of points) {
              const last = all.at(-1)!
              if (Math.hypot(point.x - last.x, point.y - last.y) >= 1.5 / zoom) all.push(point)
            }
            return { ...h, present: replaceMark(h.present, { ...mark, points: all }) }
          }
          const span = mark as SpanMark
          return { ...h, present: replaceMark(h.present, { ...span, to: shift ? constrainedEnd(span.kind, span.from, at) : at }) }
        })
      }
    }
  }

  const onPointerUp = (event: ReactPointerEvent<HTMLDivElement>) => {
    if (!pointers.current.delete(event.pointerId)) return
    if (pinchDistance.current !== null) {
      if (pointers.current.size === 0) pinchDistance.current = null
      return
    }
    const finished = drag.current
    if (finished?.kind === 'draw') {
      const mark = markup.marks.find((candidate) => candidate.id === finished.id)
      // A press that never moved draws no line, box or arrow.
      if (mark && 'from' in mark && Math.hypot(mark.to.x - mark.from.x, mark.to.y - mark.from.y) * zoom < 4) {
        finishDrag(false)
        return
      }
    }
    if (finished?.kind === 'move' && finished.mark.kind === 'note' && markup === finished.before) noteToWriteIn.current = finished.mark.id
    finishDrag(true)
  }

  const exportCopy = async (): Promise<File> => {
    if (!picture || !size) throw new Error('The picture has not loaded yet.')
    const jpeg = mediaType === 'image/jpeg'
    const blob = await exportMarkedUpPicture(picture, size, markup, jpeg ? 'image/jpeg' : 'image/png')
    return new File([blob], markedUpName(name, jpeg ? 'jpg' : 'png'), { type: blob.type })
  }
  const run = async (work: () => Promise<void>) => {
    if (busy) return
    setBusy(true)
    setProblem(null)
    try {
      await work()
    } catch (error) {
      setProblem(error instanceof Error ? error.message : String(error))
    } finally {
      setBusy(false)
    }
  }
  const attach = () => run(async () => {
    if (!attachToComposer) return
    attachToComposer([await exportCopy()], markupMessage(markup, message, source, showing))
    onAttached()
  })
  const download = () => run(async () => {
    const file = await exportCopy()
    const address = URL.createObjectURL(file)
    const link = document.createElement('a')
    link.href = address
    link.download = file.name
    link.click()
    setTimeout(() => URL.revokeObjectURL(address), 30_000)
  })
  const copy = () => run(async () => {
    if (!picture || !size) return
    // The clipboard takes PNG only, and Safari wants the promise rather than the bytes.
    const bytes = exportMarkedUpPicture(picture, size, markup, 'image/png')
    await navigator.clipboard.write([new ClipboardItem({ 'image/png': bytes })])
    setDone('Copied')
  })

  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      const typing = event.target instanceof HTMLTextAreaElement
      const command = event.ctrlKey || event.metaKey
      if (event.key === 'Escape') {
        event.preventDefault()
        event.stopPropagation()
        if (!textDraft && !typing) onClose()
        else {
          commitText()
          rootRef.current!.focus({ preventScroll: true })
        }
        return
      }
      if (command && event.key === 'Enter') {
        event.preventDefault()
        event.stopPropagation()
        void attach()
        return
      }
      // The chat's own shortcuts underneath never see a key pressed here, and nor does
      // a React handler inside the editor, so every key it acts on is handled here.
      event.stopPropagation()
      if (textDraft && typing && event.key === 'Enter' && !event.shiftKey && !event.isComposing) {
        event.preventDefault()
        commitText()
        rootRef.current!.focus({ preventScroll: true })
        return
      }
      if (typing) return
      if (command) {
        const key = event.key.toLowerCase()
        if (key !== 'z' && key !== 'y') return
        event.preventDefault()
        setHistory(key === 'y' || event.shiftKey ? redo : undo)
        return
      }
      if (event.altKey) return
      if (event.key === ' ' && !(event.target instanceof HTMLButtonElement)) {
        event.preventDefault()
        spaceHeld.current = true
        return
      }
      if ((event.key === 'Delete' || event.key === 'Backspace') && selectedId !== null) {
        event.preventDefault()
        change(removeMark(markup, selectedId))
        setSelectedId(null)
        return
      }
      if (event.key === '0') setView(FITTED)
      else if (event.key === '+' || event.key === '=') zoomAt(1.25, 0, 0)
      else if (event.key === '-') zoomAt(0.8, 0, 0)
      else {
        const picked = TOOLS.find((candidate) => candidate.key === event.key.toUpperCase())
        if (picked) setTool(picked.tool)
      }
    }
    const onKeyUp = (event: KeyboardEvent) => { if (event.key === ' ') spaceHeld.current = false }
    window.addEventListener('keydown', onKeyDown, true)
    window.addEventListener('keyup', onKeyUp, true)
    return () => {
      window.removeEventListener('keydown', onKeyDown, true)
      window.removeEventListener('keyup', onKeyUp, true)
    }
  })

  const textBeforeEdit = useRef<Markup | null>(null)
  const notes = notesOf(markup)
  const textAt = textDraft && geometry ? toScreen(textDraft.at) : null
  const cursor = hoverCursor || (tool === 'select' ? 'default' : tool === 'text' ? 'text' : 'crosshair')

  return (
    <div ref={rootRef} tabIndex={-1} className="bc-markup" role="group" aria-label={`Mark up ${name}`}>
      <div className="bc-markup-bar">
        <button type="button" className="bc-gallery-btn" onClick={onClose} {...tooltip('Back to the viewer (Esc). Your marks are kept.')}>
          <ToolIcon><path d="M15 5l-7 7 7 7" /></ToolIcon><span>Back</span>
        </button>
        <div className="bc-markup-tools" role="toolbar" aria-label="Drawing tools">
          {TOOLS.map((entry) => (
            <button key={entry.tool} type="button" className="bc-gallery-btn" aria-pressed={tool === entry.tool}
              onClick={() => setTool(entry.tool)} aria-label={entry.label} {...tooltip(`${entry.label} (${entry.key})`)}>
              <ToolIcon>{entry.path}</ToolIcon>
            </button>
          ))}
        </div>
        <div className="bc-markup-inks" role="group" aria-label="Color">
          {COLORS.map((entry) => (
            <button key={entry.value} type="button" className="bc-markup-color" aria-pressed={color === entry.value}
              aria-label={entry.name} {...tooltip(entry.name)}
              onClick={() => {
                setColor(entry.value)
                const selected = tool === 'select' ? markup.marks.find((mark) => mark.id === selectedId) : undefined
                if (selected) change(replaceMark(markup, { ...selected, color: entry.value }))
              }}>
              <span style={{ background: entry.value }} />
            </button>
          ))}
        </div>
        <div className="bc-markup-inks" role="group" aria-label="Line width">
          {WEIGHTS.map((entry) => (
            <button key={entry.name} type="button" className="bc-markup-weight" aria-pressed={weight === entry.value}
              aria-label={entry.name} {...tooltip(entry.name)} onClick={() => setWeight(entry.value)}>
              <span style={{ height: 2 + entry.value * 3 }} />
            </button>
          ))}
        </div>
        <div className="bc-markup-inks">
          <button type="button" className="bc-gallery-btn" disabled={history.past.length === 0} onClick={() => setHistory(undo)}
            aria-label="Undo" {...tooltip('Undo (Ctrl+Z)')}><ToolIcon><path d="M9 14L4 9l5-5M4 9h10a6 6 0 010 12h-3" /></ToolIcon></button>
          <button type="button" className="bc-gallery-btn" disabled={history.future.length === 0} onClick={() => setHistory(redo)}
            aria-label="Redo" {...tooltip('Redo (Ctrl+Shift+Z)')}><ToolIcon><path d="M15 14l5-5-5-5M20 9H10a6 6 0 000 12h3" /></ToolIcon></button>
          {markup.crop && (
            <button type="button" className="bc-gallery-btn" onClick={() => change({ ...markup, crop: null })}>Undo crop</button>
          )}
        </div>
      </div>
      <div className="bc-markup-body">
        <div ref={stageRef} className="bc-markup-stage" style={{ cursor }}
          onPointerDown={onPointerDown} onPointerMove={onPointerMove} onPointerUp={onPointerUp}
          onPointerCancel={(event) => {
            pointers.current.delete(event.pointerId)
            if (pointers.current.size === 0) pinchDistance.current = null
            finishDrag(false)
          }}
          onClick={writeInPressedNote}
          onMouseDown={(event) => {
            // The browser's own answer to a press takes the keys from the text box it opened.
            if (!(event.target instanceof HTMLTextAreaElement)) event.preventDefault()
          }}
          onContextMenu={(event) => event.preventDefault()}>
          <canvas ref={canvasRef} aria-label={name} />
          {!picture && !problem && <span className="bc-gallery-loading bc-delayed-loading-message" role="status">Loading image…</span>}
          {textDraft && textAt && (
            <textarea autoFocus className="bc-markup-text" value={textDraft.text} aria-label="Text on the picture"
              rows={Math.max(1, textDraft.text.split('\n').length)}
              onChange={(event) => setTextDraft({ ...textDraft, text: event.target.value })}
              style={{
                left: textAt.x, top: textAt.y, color: textDraft.color,
                fontSize: textHeight(unit, textDraft.weight) * zoom,
                width: `${Math.max(6, ...textDraft.text.split('\n').map((line) => line.length + 2))}ch`,
              }} />
          )}
        </div>
        <aside className="bc-markup-notes" aria-label="Notes">
          <div className="bc-markup-notes-scroll">
            {notes.length === 0 ? (
              <p className="bc-markup-hint">
                Pick <strong>Numbered note</strong> and press a spot on the picture to say something about it.
              </p>
            ) : (
              <ol ref={notesRef}>
                {notes.map((note, index) => (
                  <li key={note.id} data-note-id={note.id}>
                    <span className="bc-markup-number" style={{ background: note.color }} data-light={note.color === '#ffffff' || note.color === '#ffd43b'}>{index + 1}</span>
                    <textarea rows={2} value={note.text} placeholder="What about this spot?" aria-label={`Note ${index + 1}`}
                      onFocus={() => { textBeforeEdit.current = markup }}
                      onBlur={() => {
                        const before = textBeforeEdit.current
                        textBeforeEdit.current = null
                        if (before) setHistory((h) => recordChange({ ...h, present: before }, h.present))
                      }}
                      onChange={(event) => showWhileDragging(replaceMark(markup, { ...note, text: event.target.value }))} />
                    <button type="button" className="bc-gallery-btn" aria-label={`Remove note ${index + 1}`}
                      onClick={() => change(removeMark(markup, note.id))}>✕</button>
                  </li>
                ))}
              </ol>
            )}
          </div>
          {attachToComposer && (
            <textarea className="bc-markup-message" rows={3} value={message} placeholder="Message to go with it"
              aria-label="Message to go with the picture" onChange={(event) => setMessage(event.target.value)} />
          )}
          {problem && <p className="bc-markup-problem" role="alert">{problem}</p>}
          <div className="bc-markup-actions">
            <button type="button" className="bc-gallery-btn" disabled={!picture || busy} onClick={() => void copy()}>{done ?? 'Copy'}</button>
            <button type="button" className="bc-gallery-btn" disabled={!picture || busy} onClick={() => void download()}>Download</button>
            {attachToComposer && (
              <button type="button" className="bc-gallery-btn bc-markup-attach" disabled={!picture || busy} onClick={() => void attach()}
                {...tooltip('Put the picture and the notes in the message box (Ctrl+Enter)')}>
                {busy ? 'Working…' : markupIsEmpty(markup) ? 'Attach as it is' : 'Attach'}
              </button>
            )}
          </div>
        </aside>
      </div>
    </div>
  )
}

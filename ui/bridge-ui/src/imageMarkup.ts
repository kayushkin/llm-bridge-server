// What a person can do to a picture before sending it back: crop it, draw on it, and
// pin numbered notes to it. Pure rules, tested in test/imageMarkup.test.ts. The drawing
// is imageMarkupDrawing.ts and the editor is components/chat/ImageMarkupEditor.tsx.
//
// Every position is in the picture's own pixels, so a mark stays on the thing it was
// drawn on at any zoom, and the exported copy matches what was on screen.

import type { Size } from './galleryGeometry'

export interface Point {
  x: number
  y: number
}

export interface Rectangle extends Point {
  width: number
  height: number
}

export type MarkupTool = 'select' | 'crop' | 'pen' | 'highlight' | 'arrow' | 'box' | 'ellipse' | 'text' | 'note'

interface MarkBase {
  id: number
  color: string
  /** Multiplies the picture's own stroke unit (`strokeUnit`). */
  weight: number
}

export interface StrokeMark extends MarkBase {
  kind: 'pen' | 'highlight'
  points: Point[]
}

export interface SpanMark extends MarkBase {
  kind: 'arrow' | 'box' | 'ellipse'
  from: Point
  to: Point
}

export interface TextMark extends MarkBase {
  kind: 'text'
  at: Point
  text: string
}

export interface NoteMark extends MarkBase {
  kind: 'note'
  at: Point
  text: string
}

export type Mark = StrokeMark | SpanMark | TextMark | NoteMark

export interface Markup {
  crop: Rectangle | null
  marks: readonly Mark[]
}

export const EMPTY_MARKUP: Markup = { crop: null, marks: [] }

export interface MarkupHistory {
  past: readonly Markup[]
  present: Markup
  future: readonly Markup[]
}

export function historyOf(present: Markup): MarkupHistory {
  return { past: [], present, future: [] }
}

/** Records a finished change. Dragging a mark changes the picture many times and is one
 *  step to undo, so the editor calls this once, with what it was before the drag. */
export function recordChange(history: MarkupHistory, next: Markup, before: Markup = history.present): MarkupHistory {
  if (next === before) return history
  return { past: [...history.past, before], present: next, future: [] }
}

export function undo(history: MarkupHistory): MarkupHistory {
  const previous = history.past.at(-1)
  if (!previous) return history
  return { past: history.past.slice(0, -1), present: previous, future: [history.present, ...history.future] }
}

export function redo(history: MarkupHistory): MarkupHistory {
  const [next, ...future] = history.future
  if (!next) return history
  return { past: [...history.past, history.present], present: next, future }
}

export function nextMarkId(markup: Markup): number {
  return markup.marks.reduce((highest, mark) => Math.max(highest, mark.id), 0) + 1
}

/** The width of an ordinary line on a picture of this size, in its own pixels. A line of
 *  a fixed width would vanish on a photograph and cover a small icon. */
export function strokeUnit(size: Size): number {
  return Math.max(1.5, Math.sqrt(size.width * size.height) / 300)
}

export function noteRadius(unit: number): number {
  return unit * 5
}

export function textHeight(unit: number, weight: number): number {
  return unit * 7 * Math.sqrt(weight)
}

const MINIMUM_CROP = 8

/** A crop dragged from one corner to the other, held inside the picture. Null when the
 *  drag was too short to be meant. */
export function cropBetween(from: Point, to: Point, size: Size): Rectangle | null {
  const left = Math.max(0, Math.min(from.x, to.x))
  const top = Math.max(0, Math.min(from.y, to.y))
  const right = Math.min(size.width, Math.max(from.x, to.x))
  const bottom = Math.min(size.height, Math.max(from.y, to.y))
  if (right - left < MINIMUM_CROP || bottom - top < MINIMUM_CROP) return null
  return { x: left, y: top, width: right - left, height: bottom - top }
}

/** Which part of a crop a press took hold of: an edge or corner by compass letters, the
 *  middle to move it whole, or null outside it. */
export type CropGrip = 'n' | 's' | 'e' | 'w' | 'ne' | 'nw' | 'se' | 'sw' | 'inside'

export function cropGripAt(crop: Rectangle, point: Point, reach: number): CropGrip | null {
  const right = crop.x + crop.width
  const bottom = crop.y + crop.height
  if (point.x < crop.x - reach || point.x > right + reach || point.y < crop.y - reach || point.y > bottom + reach) return null
  const near = (a: number, b: number) => Math.abs(a - b) <= reach
  const vertical = near(point.y, crop.y) ? 'n' : near(point.y, bottom) ? 's' : ''
  const horizontal = near(point.x, crop.x) ? 'w' : near(point.x, right) ? 'e' : ''
  return ((vertical + horizontal) || 'inside') as CropGrip
}

export function dragCrop(crop: Rectangle, grip: CropGrip, dx: number, dy: number, size: Size): Rectangle {
  if (grip === 'inside') {
    return {
      ...crop,
      x: Math.min(size.width - crop.width, Math.max(0, crop.x + dx)),
      y: Math.min(size.height - crop.height, Math.max(0, crop.y + dy)),
    }
  }
  let left = crop.x
  let top = crop.y
  let right = crop.x + crop.width
  let bottom = crop.y + crop.height
  if (grip.includes('w')) left = Math.min(right - MINIMUM_CROP, Math.max(0, left + dx))
  if (grip.includes('e')) right = Math.max(left + MINIMUM_CROP, Math.min(size.width, right + dx))
  if (grip.includes('n')) top = Math.min(bottom - MINIMUM_CROP, Math.max(0, top + dy))
  if (grip.includes('s')) bottom = Math.max(top + MINIMUM_CROP, Math.min(size.height, bottom + dy))
  return { x: left, y: top, width: right - left, height: bottom - top }
}

/** The far end of a line or a box while Shift is held: a line keeps to steps of 45°, a
 *  box or an ellipse to equal sides. */
export function constrainedEnd(kind: SpanMark['kind'], from: Point, to: Point): Point {
  const dx = to.x - from.x
  const dy = to.y - from.y
  if (kind === 'arrow') {
    const length = Math.hypot(dx, dy)
    const angle = Math.round(Math.atan2(dy, dx) / (Math.PI / 4)) * (Math.PI / 4)
    return { x: from.x + Math.cos(angle) * length, y: from.y + Math.sin(angle) * length }
  }
  const side = Math.max(Math.abs(dx), Math.abs(dy))
  return { x: from.x + Math.sign(dx || 1) * side, y: from.y + Math.sign(dy || 1) * side }
}

export function moveMark<M extends Mark>(mark: M, dx: number, dy: number): M {
  const shift = (point: Point): Point => ({ x: point.x + dx, y: point.y + dy })
  if ('points' in mark) return { ...mark, points: mark.points.map(shift) }
  if ('from' in mark) return { ...mark, from: shift(mark.from), to: shift(mark.to) }
  return { ...mark, at: shift(mark.at) }
}

export function replaceMark(markup: Markup, mark: Mark): Markup {
  return { ...markup, marks: markup.marks.map((existing) => (existing.id === mark.id ? mark : existing)) }
}

export function removeMark(markup: Markup, id: number): Markup {
  return { ...markup, marks: markup.marks.filter((mark) => mark.id !== id) }
}

function distanceToSegment(point: Point, a: Point, b: Point): number {
  const dx = b.x - a.x
  const dy = b.y - a.y
  const lengthSquared = dx * dx + dy * dy
  const along = lengthSquared === 0 ? 0 : Math.max(0, Math.min(1, ((point.x - a.x) * dx + (point.y - a.y) * dy) / lengthSquared))
  return Math.hypot(point.x - (a.x + along * dx), point.y - (a.y + along * dy))
}

/** How far a point is from the ink of a mark. A box and an ellipse are hollow, so a press
 *  in the middle of one reaches what is under it. */
function distanceToMark(mark: Mark, point: Point, unit: number): number {
  if (mark.kind === 'note') return Math.max(0, Math.hypot(point.x - mark.at.x, point.y - mark.at.y) - noteRadius(unit))
  if (mark.kind === 'text') {
    const height = textHeight(unit, mark.weight)
    const lines = mark.text.split('\n')
    // The real width needs a canvas. Six tenths of the height is a little wider than most letters.
    const width = Math.max(...lines.map((line) => line.length)) * height * 0.6
    const dx = Math.max(mark.at.x - point.x, 0, point.x - (mark.at.x + width))
    const dy = Math.max(mark.at.y - point.y, 0, point.y - (mark.at.y + height * 1.25 * lines.length))
    return Math.hypot(dx, dy)
  }
  if ('points' in mark) {
    if (mark.points.length === 1) return Math.hypot(point.x - mark.points[0]!.x, point.y - mark.points[0]!.y)
    let nearest = Infinity
    for (let i = 1; i < mark.points.length; i++) nearest = Math.min(nearest, distanceToSegment(point, mark.points[i - 1]!, mark.points[i]!))
    return nearest
  }
  if (mark.kind === 'arrow') return distanceToSegment(point, mark.from, mark.to)
  const center = { x: (mark.from.x + mark.to.x) / 2, y: (mark.from.y + mark.to.y) / 2 }
  const halfWidth = Math.abs(mark.to.x - mark.from.x) / 2
  const halfHeight = Math.abs(mark.to.y - mark.from.y) / 2
  if (mark.kind === 'ellipse') {
    if (halfWidth === 0 || halfHeight === 0) return distanceToSegment(point, mark.from, mark.to)
    const reach = Math.hypot((point.x - center.x) / halfWidth, (point.y - center.y) / halfHeight)
    return Math.abs(reach - 1) * Math.min(halfWidth, halfHeight)
  }
  const corners = [
    mark.from,
    { x: mark.to.x, y: mark.from.y },
    mark.to,
    { x: mark.from.x, y: mark.to.y },
  ]
  return Math.min(...corners.map((corner, i) => distanceToSegment(point, corner, corners[(i + 1) % 4]!)))
}

/** The mark under a press, the one drawn last first. */
export function markAt(markup: Markup, point: Point, reach: number, unit: number): Mark | null {
  for (let i = markup.marks.length - 1; i >= 0; i--) {
    const mark = markup.marks[i]!
    if (distanceToMark(mark, point, unit) <= reach) return mark
  }
  return null
}

export function notesOf(markup: Markup): NoteMark[] {
  return markup.marks.filter((mark) => mark.kind === 'note')
}

/** A pin with no words says nothing to whoever reads the picture, and a text box with none
 *  draws nothing. Both go before the picture is exported, so the numbers on it and the
 *  numbers in the message agree. */
export function withoutBlankWords(markup: Markup): Markup {
  const marks = markup.marks.filter((mark) => !('text' in mark) || mark.text.trim() !== '')
  return marks.length === markup.marks.length ? markup : { ...markup, marks }
}

export function markupIsEmpty(markup: Markup): boolean {
  return markup.crop === null && withoutBlankWords(markup).marks.length === 0
}

/** What the message says about a marked-up picture: what the person wrote, each numbered
 *  note, then what the viewer said it was showing. `source` names the original by the id
 *  or name an agent can look up, since the attached copy is a new file. */
export function markupMessage(markup: Markup, message: string, source: string, showing = ''): string {
  const notes = notesOf(withoutBlankWords(markup))
  const parts: string[] = []
  if (message.trim()) parts.push(message.trim())
  if (notes.length > 0) {
    const lines = notes.map((note, index) => `${index + 1}. ${note.text.trim().replace(/\s*\n\s*/g, ' ')}`)
    parts.push([`Notes on the picture (marked up from ${source}):`, ...lines].join('\n'))
  } else {
    parts.push(markupIsEmpty(markup) ? `Picture from ${source}.` : `Marked up from ${source}.`)
  }
  if (showing.trim()) parts.push(showing.trim())
  return parts.join('\n\n')
}

/** The name of the marked-up copy. A copy of a copy keeps one suffix. */
export function markedUpName(name: string, extension: 'png' | 'jpg'): string {
  const base = name.replace(/\.[A-Za-z0-9]{1,5}$/, '').replace(/ marked up$/, '')
  return `${base || 'picture'} marked up.${extension}`
}

/** Browsers refuse a canvas past a certain area, and Safari on a phone has the lowest
 *  limit. A bigger picture is exported smaller. */
const MAXIMUM_EXPORT_PIXELS = 16_000_000

export function exportScale(area: Size): number {
  return Math.min(1, Math.sqrt(MAXIMUM_EXPORT_PIXELS / (area.width * area.height)))
}

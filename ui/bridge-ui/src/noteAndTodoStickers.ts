// What the stickers of a todo and a note show, as sheets 4 and 5 of the
// reference chip mockups draw them: a todo's state and priority, its age and
// the opening of its body; a note's outline (its section headings) and the
// opening of its body. The chip that draws them is NoteOrTodoReferenceChip.tsx;
// where a todo sits on boards is the rows' rule (todoReferenceRows.ts).

import { durationWords } from './referenceStickers'
import { referencePeekExcerpt } from './referenceChips'

/** The fields of a note or todo a sticker reads for its state. */
export interface ItemForSticker {
  status: string
  priority: number
  held_at?: string | null
  deleted_at?: string | null
}

/** How the state badge reads, and how it is colored. */
export type StickerStateTone = 'open' | 'held' | 'done' | 'muted'

export interface StickerState {
  text: string
  tone: StickerStateTone
}

/**
 * A todo's state badge: "Open · P2", "Held · P2", "Done", "Archived",
 * "Deleted". Deleted and held are stamps beside the status, so each is checked
 * before it. The priority shows only on work still to do, and not at 0, which
 * is the store's "none set".
 */
export function todoStickerState(item: ItemForSticker): StickerState {
  if (item.deleted_at) return { text: 'Deleted', tone: 'muted' }
  if (item.status === 'done') return { text: 'Done', tone: 'done' }
  if (item.status !== 'open') return { text: capitalized(item.status), tone: 'muted' }
  const priority = item.priority > 0 ? ` · P${item.priority}` : ''
  if (item.held_at) return { text: `Held${priority}`, tone: 'held' }
  return { text: `Open${priority}`, tone: 'open' }
}

/**
 * A note's state badge, or null for an open note: a note is not work, so
 * open says nothing. Archived, done and deleted are said.
 */
export function noteStickerState(item: ItemForSticker): StickerState | null {
  if (item.deleted_at) return { text: 'Deleted', tone: 'muted' }
  if (item.status === 'open') return null
  return { text: capitalized(item.status), tone: 'muted' }
}

function capitalized(word: string): string {
  return word === '' ? '' : word.charAt(0).toUpperCase() + word.slice(1)
}

/** How long ago a time was, in the largest whole unit: "12 min", "5 hours",
 *  "4 days". Empty when the time cannot be read, rather than a guess. */
export function stickerAgeText(isoTime: string, nowMilliseconds: number): string {
  const at = Date.parse(isoTime)
  if (Number.isNaN(at)) return ''
  return durationWords((nowMilliseconds - at) / 1000)
}

/** A fenced code block opens or closes on a line starting with ``` or ~~~. */
const FENCE = /^\s{0,3}(```|~~~)/
/** An ATX heading: one to six #, a space, the text, optional closing #s. */
const HEADING = /^\s{0,3}(#{1,6})\s+(.*?)\s*#*\s*$/

interface Heading {
  level: number
  text: string
}

function headingsOf(body: string): Heading[] {
  const headings: Heading[] = []
  let inFence = false
  for (const line of body.split('\n')) {
    if (FENCE.test(line)) {
      inFence = !inFence
      continue
    }
    if (inFence) continue
    const match = HEADING.exec(line)
    if (match) headings.push({ level: match[1].length, text: inlineMarkdownToText(match[2]) })
  }
  return headings
}

/**
 * A note's outline: the headings of the shallowest level that has two or more
 * of them, in order. A note that opens with one `#` title and then `##`
 * sections gives the sections. Empty when no level has two, since one heading
 * is not an outline. Headings inside fenced code are not headings.
 */
export function noteOutline(body: string): string[] {
  const headings = headingsOf(body)
  const countByLevel = new Map<number, number>()
  for (const heading of headings) countByLevel.set(heading.level, (countByLevel.get(heading.level) ?? 0) + 1)
  const levels = [...countByLevel.keys()].sort((a, b) => a - b)
  const level = levels.find((candidate) => (countByLevel.get(candidate) ?? 0) >= 2)
  if (level === undefined) return []
  return headings.filter((heading) => heading.level === level && heading.text !== '').map((heading) => heading.text)
}

/** Markdown's inline marks taken off, so the text reads as words: bold and
 *  italic stars and underscores, code backticks, and a link's address (its
 *  words are kept). */
function inlineMarkdownToText(text: string): string {
  return text
    .replace(/!?\[([^\]]*)\]\([^)]*\)/g, '$1')
    .replace(/(\*\*|__)(.+?)\1/g, '$2')
    .replace(/`([^`]*)`/g, '$1')
}

/** The opening of a body, as the sticker shows it before "show all". */
export interface BodyOpening {
  text: string
  /** Whether the body holds more than the opening shows. */
  more: boolean
}

/**
 * The first words of a note's or todo's body, as one line of prose: headings,
 * fenced code and table rows are left out (a note's headings are its
 * outline), list and quote marks are dropped, and inline marks are taken off.
 * Cut at a word near `maximumLength`. `more` is true when anything was left
 * out or cut, so "show all" is offered only when it shows something more.
 */
export function bodyOpening(body: string, maximumLength = 280): BodyOpening {
  const kept: string[] = []
  let leftOut = false
  let inFence = false
  for (const line of body.split('\n')) {
    if (FENCE.test(line)) {
      inFence = !inFence
      leftOut = true
      continue
    }
    if (inFence || HEADING.test(line) || /^\s*\|/.test(line)) {
      if (line.trim() !== '') leftOut = true
      continue
    }
    kept.push(inlineMarkdownToText(line.replace(/^\s*(?:[-*+]|\d+[.)]|>)\s+/, '')))
  }
  const whole = kept.join(' ').replace(/\s+/g, ' ').trim()
  const text = referencePeekExcerpt(whole, maximumLength)
  return { text, more: leftOut || text !== whole }
}

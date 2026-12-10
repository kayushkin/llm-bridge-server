// The session header's pure rules: how spend is written short, how the context
// reading is worded, where the auto-compact notch sits, how many effort bars
// are filled, and which projects the picker lists for a search. The header
// (`components/chat/SessionHeader.tsx`) draws what these return. Which parts
// of the header show at which width is not decided here: that is container
// queries in `Chat.module.css`, on the header's own width.

import type { Project } from '@kayushkin/project-store-types'
import type { ProjectTreeRow } from './projects'
import { projectPathName } from './projects'

// ---------------------------------------------------------------------------
// Short money
// ---------------------------------------------------------------------------

/** A sum of money in at most five characters. `sign` goes before the digits
 *  and `unit` after them, kept apart from `digits` so the header can draw the
 *  cent sign and the k or M in their own type. */
export interface ShortMoney {
  sign: '' | '$'
  digits: string
  unit: '' | '¢' | 'k' | 'M'
}

/** One decimal below ten, none from ten up: 1.2, 9.9, 10, 340. */
function scaled(value: number): string {
  return value < 9.95 ? value.toFixed(1).replace(/\.0$/, '') : String(Math.round(value))
}

/** Spend as the header shows it: whole cents under a dollar ("<1¢" below one
 *  cent, "0¢" for nothing), whole dollars to 999, then thousands and millions
 *  with one decimal below ten. The exact sum is the caller's to show beside
 *  it, in a tooltip or a pop-up: this form drops up to half a unit.
 *
 *  Each boundary sits where rounding would otherwise print the next form's
 *  number in this form's unit: 99.5 cents is "$1" and never "100¢", $999.50 is
 *  "$1k" and never "$1000", and $999,500 is "$1M". */
export function shortMoney(usd: number): ShortMoney {
  if (!(usd > 0)) return { sign: '', digits: '0', unit: '¢' }
  if (usd < 0.01) return { sign: '', digits: '<1', unit: '¢' }
  if (usd < 0.995) return { sign: '', digits: String(Math.round(usd * 100)), unit: '¢' }
  if (usd < 999.5) return { sign: '$', digits: String(Math.round(usd)), unit: '' }
  if (usd < 999_500) return { sign: '$', digits: scaled(usd / 1_000), unit: 'k' }
  return { sign: '$', digits: scaled(usd / 1_000_000), unit: 'M' }
}

/** The short form as one string, for a title or a screen reader: "5¢", "$12", "$1.2k". */
export function shortMoneyText(usd: number): string {
  const { sign, digits, unit } = shortMoney(usd)
  return `${sign}${digits}${unit}`
}

// ---------------------------------------------------------------------------
// The context reading
// ---------------------------------------------------------------------------

/** A token count as a person reads one: `142k`, `1M`, `1.5M`. Rounded, not cut:
 *  a window at 999,600 tokens reads `1M`, where cutting would show `999k` for
 *  the last four hundred tokens and make a full window look as if it had room. */
export function contextTokenCount(tokens: number): string {
  if (tokens >= 999_500) {
    const millions = tokens / 1_000_000
    return `${(millions >= 10 ? millions.toFixed(0) : millions.toFixed(1)).replace(/\.0$/, '')}M`
  }
  if (tokens >= 1_000) return `${Math.round(tokens / 1_000)}k`
  return String(tokens)
}

/** The context line of the usage pop-up: "250k / 1M · 25%". */
export function contextUsageLine(tokens: number, limit: number, percent: number): string {
  return `${contextTokenCount(tokens)} / ${contextTokenCount(limit)} · ${percent.toFixed(0)}%`
}

/** Where the harness compacts by itself, as a share of the context window. */
export interface AutoCompactNotch {
  tokens: number
  /** 0 to 100, the notch's place around the ring and along the meter. */
  percent: number
}

/** The auto-compact notch, or null when there is none to draw. It is drawn
 *  only from a threshold the session reported: a number made up here would
 *  mark a point on the ring where nothing happens. A threshold of zero, one
 *  past the window, or a window of unknown size gives no notch. */
export function autoCompactNotch(thresholdTokens: number | undefined, limit: number): AutoCompactNotch | null {
  if (thresholdTokens === undefined || !(thresholdTokens > 0) || !(limit > 0) || thresholdTokens > limit) return null
  return { tokens: thresholdTokens, percent: (thresholdTokens / limit) * 100 }
}

// ---------------------------------------------------------------------------
// Effort
// ---------------------------------------------------------------------------

/** The reasoning-effort levels, lowest first. The effort picker lists them in
 *  this order and the model chip fills one bar per level reached. */
export const EFFORT_LEVELS: readonly { value: string; label: string }[] = [
  { value: 'low', label: 'Low' },
  { value: 'medium', label: 'Medium' },
  { value: 'high', label: 'High' },
  { value: 'xhigh', label: 'XHigh' },
  { value: 'max', label: 'Max' },
]

/** A level in the picker's words; a level the list does not know is shown as
 *  the harness sent it. */
export function effortLabel(effort: string): string {
  return EFFORT_LEVELS.find((level) => level.value === effort)?.label ?? effort
}

/** How many of the model chip's bars are filled for a level: 1 for the lowest,
 *  `EFFORT_LEVELS.length` for the highest. Null for no level or one the list
 *  does not know, and the chip then draws no bars: empty bars would say
 *  "lowest" about a session whose level is not known. */
export function effortBarsFilled(effort: string): number | null {
  const index = EFFORT_LEVELS.findIndex((level) => level.value === effort)
  return index < 0 ? null : index + 1
}

/** What the model chip shows, from what was picked and what the harness reports
 *  it runs (`SessionInfo.model` matched to the registry, `SessionInfo.effort`).
 *  What runs wins when the harness reports it: a pick the harness refused, or
 *  has not applied yet, must not look like what the session is doing. The pick
 *  shows only where the harness reports nothing. `modelDiffers` and
 *  `effortDiffers` say the two disagree, for the chip to mark and explain. */
export interface ChipModelSetting {
  name: string
  effort: string
  modelDiffers: boolean
  effortDiffers: boolean
}

export function chipModelSetting(input: {
  pickedModel: string
  pickedShortName: string
  runningModelValue: string
  runningShortName: string
  pickedEffort: string
  reportedEffort: string
}): ChipModelSetting {
  const { pickedModel, pickedShortName, runningModelValue, runningShortName, pickedEffort, reportedEffort } = input
  return {
    name: runningShortName || pickedShortName,
    effort: reportedEffort || pickedEffort,
    modelDiffers: pickedModel !== '' && runningModelValue !== '' && pickedModel !== runningModelValue,
    effortDiffers: pickedEffort !== '' && reportedEffort !== '' && pickedEffort !== reportedEffort,
  }
}

// ---------------------------------------------------------------------------
// The project picker
// ---------------------------------------------------------------------------

/** One row of the project picker's list. */
export interface ProjectPickerRow {
  project: Project
  /** How far the row is indented under its parent; 0 while searching, since a
   *  match is then listed without its parents. */
  depth: number
  /** The name the row shows: the project's own in the tree, its whole path
   *  ("Platform › Access") while searching, so a match says where it sits. */
  name: string
  /** Sessions filed under the project. */
  sessionCount: number
}

/** The picker's rows for what is typed in its search box. With nothing typed
 *  it is the whole tree in tree order. With a search it is every project
 *  whose path name holds each typed word, in tree order, flat. */
export function projectPickerRows(
  tree: readonly ProjectTreeRow[],
  sessionIdsByProject: ReadonlyMap<string, readonly string[]>,
  search: string,
): ProjectPickerRow[] {
  const words = search.toLowerCase().split(/\s+/).filter(Boolean)
  const count = (project: Project) => sessionIdsByProject.get(project.id)?.length ?? 0
  if (words.length === 0) {
    return tree.map(({ project, depth }) => ({ project, depth, name: project.name, sessionCount: count(project) }))
  }
  const projectsById = new Map(tree.map(({ project }) => [project.id, project]))
  return tree.flatMap(({ project }) => {
    const name = projectPathName(project, projectsById)
    const haystack = name.toLowerCase()
    return words.every((word) => haystack.includes(word))
      ? [{ project, depth: 0, name, sessionCount: count(project) }]
      : []
  })
}

// ---------------------------------------------------------------------------
// Pop-ups
// ---------------------------------------------------------------------------

/** How far left, in pixels, a pop-up must move to keep its right edge inside
 *  the header, with `margin` to spare. It opens under its control with their
 *  left edges in line; on a narrow header that would run past the pane's edge,
 *  where the next pane or the window cuts it off. It never moves further left
 *  than the header's own left edge allows, and 0 means it fits where it is. */
export function popupShiftToStayInside(
  popup: { left: number; right: number },
  header: { left: number; right: number },
  margin: number,
): number {
  const overhang = popup.right - (header.right - margin)
  if (overhang <= 0) return 0
  const roomOnTheLeft = Math.max(0, popup.left - (header.left + margin))
  return Math.min(overhang, roomOnTheLeft)
}

// A comma-separated run of ids of one type folds into one chip: the first id,
// then "+N more" and, when something is wrong with the ones it hides, a few
// words saying what ("none live"). chat-core's `remarkRefChips` decides which
// runs fold; this decides what the count says. Each hidden chip reports what
// it drew, and the words come only from those reports, so the count never
// says more than the chips would say themselves.

import type { ReferenceChipAppearance } from './components/chat/ReferenceChip'
import type { ReferenceChipStateWord, ReferenceChipTone } from './referenceChipStates'

/** One member of a run, as chat-core's `references` property lists them. */
export interface ReferenceChipRunMember {
  refId: string
  serverId?: string
}

/** What one chip drew: the id it drew, its state word, how its pill looks,
 *  and the muted words a chip that cannot draw its record carries ("not
 *  found", "no access", "couldn’t load"). */
export interface ReferenceChipReport {
  refId: string
  state: ReferenceChipStateWord | null
  appearance: ReferenceChipAppearance
  note?: string
}

/** What the count says after "+N more", and how it is colored. */
export interface ReferenceChipRunSummary {
  text: string
  tone: ReferenceChipTone
}

/** The members of a run from chat-core's `references` property, a JSON array
 *  of `{ refId, serverId? }`. Null for anything else: a run whose members
 *  cannot be read is drawn as written. */
export function referenceChipRunMembers(references: unknown): ReferenceChipRunMember[] | null {
  if (typeof references !== 'string') return null
  let parsed: unknown
  try {
    parsed = JSON.parse(references)
  } catch {
    return null
  }
  if (!Array.isArray(parsed)) return null
  const members: ReferenceChipRunMember[] = []
  for (const entry of parsed) {
    if (entry === null || typeof entry !== 'object') return null
    const { refId, serverId } = entry as { refId?: unknown; serverId?: unknown }
    if (typeof refId !== 'string' || refId === '') return null
    if (serverId !== undefined && typeof serverId !== 'string') return null
    members.push(serverId === undefined ? { refId } : { refId, serverId })
  }
  return members
}

/** The one thing wrong with a chip's record, or null when nothing is. A chip
 *  that could not draw its record says so in its note; a chip with no note
 *  and no state word (a record on another server, a done todo) is fine. */
function troubleOf(report: ReferenceChipReport): ReferenceChipStateWord | null {
  if (report.state) return report.state
  if (!report.note) return null
  if (report.appearance === 'failed') return { word: report.note, tone: 'error' }
  if (report.appearance === 'unreachable') return { word: report.note, tone: 'warning' }
  return null
}

/** Loudest first: a failure outranks waiting on you, which outranks lateness. */
const TONES_LOUDEST_FIRST: readonly ReferenceChipTone[] = ['error', 'needs-you', 'warning']

/**
 * What "+N more" adds about the chips it hides, from their reports in run
 * order. Null while any of them has not reported (its record is still being
 * looked up), and null when none has anything wrong, the way a single chip
 * says nothing about a record that is fine.
 *
 * Every hidden chip not live reads "none live", as sheet 6 draws it; together
 * with the first chip's own word that is the whole run. Otherwise each word is
 * counted, in the order the chips first say it: "2 failed · 1 overdue".
 */
export function referenceChipRunSummary(
  hiddenReports: ReadonlyArray<ReferenceChipReport | undefined>,
): ReferenceChipRunSummary | null {
  if (hiddenReports.length === 0) return null
  const counts = new Map<string, { count: number; tone: ReferenceChipTone }>()
  for (const report of hiddenReports) {
    if (report === undefined) return null
    const trouble = troubleOf(report)
    if (!trouble) continue
    const counted = counts.get(trouble.word)
    if (counted) counted.count += 1
    else counts.set(trouble.word, { count: 1, tone: trouble.tone })
  }
  if (counts.size === 0) return null
  const tones = [...counts.values()].map((counted) => counted.tone)
  const tone = TONES_LOUDEST_FIRST.find((candidate) => tones.includes(candidate)) ?? 'warning'
  const notLive = counts.get('not live')
  if (counts.size === 1 && notLive && notLive.count === hiddenReports.length) {
    return { text: 'none live', tone }
  }
  const text = [...counts.entries()].map(([word, counted]) => `${counted.count} ${word}`).join(' · ')
  return { text, tone }
}

// What a project's sticker shows, as sheet 4 of the reference chip mockups
// draws it: its stage as a badge, how many chats, repos and services it owns,
// what its filed chats have cost, when the last one moved, and its newest
// chats. The chip that draws it is ProjectReferenceChip.tsx; the reads are
// project-store's rollup and the bridge's session summaries.

import type { Link, Project } from '@kayushkin/project-store-types'
import type { StickerState } from './noteAndTodoStickers'
import { SESSION_ENTITY_TYPE, type FiledSessionSpend } from './projects'
import { formatCost } from './utils'

/** The stage a project is finished at; drawn as done. */
const DONE_STAGE = 'done'
/** The stage a project is set aside at; drawn muted. */
const PARKED_STAGE = 'parked'

/**
 * The stage badge: "Building", "Keeping up", "Parked", "Done", or "Archived"
 * for an archived project whatever its stage. A stage still at work reads in
 * the open tone, parked and archived muted, done as done.
 */
export function projectStageState(project: Pick<Project, 'stage' | 'archived_at'>): StickerState {
  if (project.archived_at > 0) return { text: 'Archived', tone: 'muted' }
  const text = capitalized(project.stage.replace(/_/g, ' '))
  if (project.stage === DONE_STAGE) return { text, tone: 'done' }
  if (project.stage === PARKED_STAGE) return { text, tone: 'muted' }
  return { text, tone: 'open' }
}

function capitalized(words: string): string {
  return words === '' ? '' : words.charAt(0).toUpperCase() + words.slice(1)
}

/** The word for one link of a type: a filed session is a chat to the reader;
 *  any other type is named as project-store names it, underscores as spaces. */
function linkTypeWord(entityType: string): string {
  if (entityType === SESSION_ENTITY_TYPE) return 'chat'
  return entityType.replace(/_/g, ' ')
}

/**
 * What the project owns, counted by link type, most first and ties by type:
 * "16 chats · 3 repos · 3 services". Empty when it owns nothing.
 */
export function projectLinkCountsText(links: readonly Pick<Link, 'entity_type'>[]): string {
  const counts = new Map<string, number>()
  for (const link of links) counts.set(link.entity_type, (counts.get(link.entity_type) ?? 0) + 1)
  return [...counts.entries()]
    .sort(([typeA, countA], [typeB, countB]) => countB - countA || typeA.localeCompare(typeB))
    .map(([type, count]) => `${count} ${linkTypeWord(type)}${count === 1 ? '' : 's'}`)
    .join(' · ')
}

/** The fields of a session summary the sticker reads. */
export interface FiledSessionSummary {
  updatedAt: string
}

/**
 * The project's filed sessions, the one that moved last first. A session the
 * bridge has no summary for (gone, or not read yet) goes after those it has,
 * newest filing first, so the order never rests on a time nobody measured.
 */
export function filedSessionsNewestFirst(
  sessionLinks: readonly Pick<Link, 'entity_ref' | 'created_at'>[],
  summaries: ReadonlyMap<string, FiledSessionSummary>,
): string[] {
  const updatedAt = (sessionId: string): number | null => {
    const summary = summaries.get(sessionId)
    if (!summary) return null
    const milliseconds = Date.parse(summary.updatedAt)
    return Number.isNaN(milliseconds) ? null : milliseconds
  }
  return [...sessionLinks]
    .sort((a, b) => {
      const movedA = updatedAt(a.entity_ref)
      const movedB = updatedAt(b.entity_ref)
      if (movedA !== null && movedB !== null) return movedB - movedA
      if (movedA !== null) return -1
      if (movedB !== null) return 1
      return b.created_at - a.created_at
    })
    .map((link) => link.entity_ref)
}

/**
 * When the newest filed chat last moved, as an ISO time, or null when no
 * filed chat has a summary that says.
 */
export function lastFiledChatAt(
  sessionIds: readonly string[],
  summaries: ReadonlyMap<string, FiledSessionSummary>,
): string | null {
  let newest: { at: number; iso: string } | null = null
  for (const id of sessionIds) {
    const iso = summaries.get(id)?.updatedAt
    if (!iso) continue
    const at = Date.parse(iso)
    if (Number.isNaN(at)) continue
    if (!newest || at > newest.at) newest = { at, iso }
  }
  return newest?.iso ?? null
}

/**
 * What the filed chats cost, in words, in the projects page's money format:
 * "$212.40 in its chats", with "(+2 unknown)" for chats the bridge sends no
 * spend for. Null when the project has no filed chats, since $0 would read
 * as a measurement. Sheet 4 writes "this month"; the summaries carry no month
 * split, so the words say the sum covers every filed chat.
 */
export function filedChatSpendText(spend: FiledSessionSpend): string | null {
  if (spend.count === 0) return null
  if (spend.sessionsWithoutSpend === spend.count) return 'spend of its chats unknown'
  const unknown = spend.sessionsWithoutSpend > 0 ? ` (+${spend.sessionsWithoutSpend} unknown)` : ''
  return `${formatCost(spend.spendUsd)} in its chats${unknown}`
}

/** The sticker's foot: whether a done-when is set, and where the counts come
 *  from, as sheet 4 writes it. */
export function projectStickerFooterText(project: Pick<Project, 'done_when'>): string {
  const parts: string[] = []
  if (project.done_when.trim() === '') parts.push('no "done when" set')
  parts.push("counts are project-store's links")
  return parts.join(' · ')
}

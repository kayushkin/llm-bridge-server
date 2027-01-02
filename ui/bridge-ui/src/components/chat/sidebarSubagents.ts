import { isRunningState, type SessionSummary } from '@kayushkin/chat-core'
import { isArchivedFolder } from './bridgeAdapters'

// How the sidebar lists the sessions a session spawned, under that session's row.
//
// A sub-agent is of use in the list while it works. Once it has ended the server
// files it in the Archive folder, and from then on it is put away here too: left
// out of its parent's list, and reached through one line that says how many there
// are. "hide archived" leaves that line out as well, as it leaves archived sessions
// out of the list proper. A sub-agent that is working is never put away, whatever
// folder its row is in: hiding archived sessions must not hide work in progress.
//
// These are the only things that take a sub-agent out of its parent's list. The
// filter chips and the search box still do not: the children come from a read of
// their own (`useSubagentSessions`), so a parent's list is whole unless the reader
// asked for archived sessions, or sub-agents, to be left out.

/** A parent's sub-agents as the sidebar draws them. Each list keeps the order it
 *  was given: working first, then newest first. */
export interface SubagentListing {
  /** Drawn under the parent when its caret is open. */
  listed: SessionSummary[]
  /** Put away: drawn behind the "N archived" line, and empty when archived
   *  sessions are hidden. */
  archived: SessionSummary[]
  /** Archived sub-agents that "hide archived" left out. The caret's label says so,
   *  so the list never reads as whole when it is not. */
  hiddenArchivedCount: number
}

const NO_SUBAGENTS: SubagentListing = { listed: [], archived: [], hiddenArchivedCount: 0 }

/** Whether a sub-agent is put away: filed in Archive, and not working. */
export function isSubagentPutAway(subagent: SessionSummary): boolean {
  return isArchivedFolder(subagent.folderName) && !isRunningState(subagent.state)
}

export function subagentListing(
  subagents: readonly SessionSummary[],
  options: { hideArchived: boolean; hideSubagents: boolean },
): SubagentListing {
  if (options.hideSubagents || subagents.length === 0) return NO_SUBAGENTS
  const listed: SessionSummary[] = []
  const putAway: SessionSummary[] = []
  for (const subagent of subagents) (isSubagentPutAway(subagent) ? putAway : listed).push(subagent)
  if (options.hideArchived) return { listed, archived: [], hiddenArchivedCount: putAway.length }
  // A parent whose every sub-agent is archived lists them directly: one line
  // saying "6 archived" under a caret that holds nothing else would be a second
  // click for the same six rows.
  if (listed.length === 0) return { listed: [], archived: putAway, hiddenArchivedCount: 0 }
  return { listed, archived: putAway, hiddenArchivedCount: 0 }
}

/** The sub-agents an open parent shows, at every depth, so that the list can ask what
 *  each of them started in turn. `roots` are the sessions already asked about. */
export function subagentsShownUnder(
  roots: readonly string[],
  openParents: ReadonlySet<string>,
  subagentsOf: (sessionId: string) => readonly SessionSummary[],
): string[] {
  const known = new Set(roots)
  const shown: string[] = []
  const look = (sessionId: string): void => {
    if (!openParents.has(sessionId)) return
    for (const { sessionId: subagentId } of subagentsOf(sessionId)) {
      if (known.has(subagentId)) continue
      known.add(subagentId)
      shown.push(subagentId)
      look(subagentId)
    }
  }
  for (const root of roots) look(root)
  return shown
}

/** How many rows the parent's caret stands for, and whether they are all archived
 *  ones, which the caret draws dimmed. Zero draws no caret. */
export function subagentCaret(listing: SubagentListing): { count: number; onlyArchived: boolean } {
  if (listing.listed.length > 0) return { count: listing.listed.length, onlyArchived: false }
  return { count: listing.archived.length, onlyArchived: listing.archived.length > 0 }
}

/** Whether the "N archived" line is drawn under an open parent: only when there
 *  are rows above it to tell the archived ones from. */
export function showsArchivedSubagentsLine(listing: SubagentListing): boolean {
  return listing.listed.length > 0 && listing.archived.length > 0
}

/** The caret's hover label: what is under it, and what was left out. */
export function subagentCaretLabel(listing: SubagentListing): string {
  const { count, onlyArchived } = subagentCaret(listing)
  const parts: string[] = []
  if (onlyArchived) {
    parts.push(`${count} archived ${subAgents(count)}`)
  } else {
    parts.push(`${count} ${subAgents(count)}`)
    if (listing.archived.length > 0) parts.push(`${listing.archived.length} more archived`)
  }
  if (listing.hiddenArchivedCount > 0) parts.push(`${listing.hiddenArchivedCount} archived hidden`)
  return parts.join(', ')
}

function subAgents(count: number): string {
  return count === 1 ? 'sub-agent' : 'sub-agents'
}

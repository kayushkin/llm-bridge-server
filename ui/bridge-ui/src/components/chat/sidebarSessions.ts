import { isSpawnedSession, type FolderGroup, type SessionSummary } from '@kayushkin/chat-core'
import { isArchivedFolder } from './bridgeAdapters'

interface SidebarOptions {
  hideArchived: boolean
  hideSubagents: boolean
}

// Voice intake gives a spare session this title until it sends the first
// words and renames the session. An unused spare can also time out in Archive.
export function isVoicePlaceholder(session: SessionSummary): boolean {
  return session.purpose === 'voice' && session.displayName === 'Voice: ready for speech'
}

export function showSessionInSidebar(session: SessionSummary, options: SidebarOptions): boolean {
  return !isVoicePlaceholder(session)
    && !(options.hideSubagents && isSpawnedSession(session))
    && !(options.hideArchived && isArchivedFolder(session.folderName))
}

/** Keep named folders even when empty. The unfiled group needs at least one row.
 *
 *  `sessionDrawnAsPinnedRow` is the id of the session the sidebar already draws as
 *  its pinned row, the orchestrator's home session: the list leaves it out, so one
 *  chat is one row. Matched by id, since a chat it replaced has the same name. Null
 *  leaves none out. */
export function sidebarSessionGroups(
  groups: readonly FolderGroup[],
  options: SidebarOptions,
  sessionDrawnAsPinnedRow: string | null,
): FolderGroup[] {
  const shown: FolderGroup[] = []
  for (const group of groups) {
    if (options.hideArchived && isArchivedFolder(group.folder)) continue
    const sessions = group.sessions.filter(
      session => session.sessionId !== sessionDrawnAsPinnedRow && showSessionInSidebar(session, options),
    )
    if (!group.folder && !sessions.length) continue
    shown.push(sessions.length === group.sessions.length ? group : { ...group, sessions })
  }
  return shown
}

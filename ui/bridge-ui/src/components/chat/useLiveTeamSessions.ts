import { useCallback } from 'react'
import { isRunningState, isSessionAwaitingOperator, useLoadedSessionsById } from '@kayushkin/chat-core'
import type { LiveTeamSession } from '../../sessionTeams'
import { isArchivedFolder } from './bridgeAdapters'
import { useSessionsWithOpenOperatorQuestion } from './sessionsWithOpenQuestion'

/** What the page knows right now of a session a team holds, from the session list's own
 *  stream. Undefined for one the list has not loaded, which is then as the teams' last
 *  reading says. */
export function useLiveTeamSessions(): (sessionId: string) => LiveTeamSession | undefined {
  const loadedSessionsById = useLoadedSessionsById()
  const { sessionIds: sessionsWithOpenOperatorQuestion } = useSessionsWithOpenOperatorQuestion()
  return useCallback(
    (sessionId) => {
      const session = loadedSessionsById.get(sessionId)
      return session && {
        name: session.displayName,
        state: session.state,
        working: isRunningState(session.state) || session.state === 'background_tasks_running',
        waitsOnThePerson: sessionsWithOpenOperatorQuestion.has(sessionId) || isSessionAwaitingOperator(session),
        putAway: isArchivedFolder(session.folderName),
      }
    },
    [loadedSessionsById, sessionsWithOpenOperatorQuestion],
  )
}

// Which earlier chats a chat continues, and which later ones continue it, read from
// `GET /sessions/{id}/continuations`.

import { useEffect, useState } from 'react'
import { useBridgeConfig } from './context'

/** How one chat continues another: it was forked from it, a button in it started
 *  it, or the person named it, by id or by its title in quotation marks. */
export type ContinuationBasis = 'forked' | 'started_by_button' | 'named_by_id' | 'named_by_title'

/** One chat at the other end (`continuations.Continuation` on the server). */
export interface Continuation {
  session_id: string
  basis: ContinuationBasis
  /** The message that named the earlier chat; absent for a fork or a button. */
  event_id?: number
}

/** Newest first; a chat the caller may not see is not in either list. */
export interface ContinuationsOfSession {
  continues: Continuation[]
  continued_by: Continuation[]
}

export type SessionContinuationsLookup =
  | { state: 'loading' }
  | { state: 'found'; continuations: ContinuationsOfSession }
  | { state: 'failed'; error: string }

/** Reads them for a session, again each time `running` turns: a message that names
 *  an earlier chat is recorded shortly after it is sent. */
export function useSessionContinuations(sessionId: string | null, running: boolean): SessionContinuationsLookup {
  const { fetch: fetchFn, basePath } = useBridgeConfig()
  const [answer, setAnswer] = useState<{ sessionId: string; lookup: SessionContinuationsLookup } | null>(null)

  useEffect(() => {
    if (!sessionId) return
    let canceled = false
    const settle = (lookup: SessionContinuationsLookup) => { if (!canceled) setAnswer({ sessionId, lookup }) }
    fetchFn(`${basePath}/sessions/${encodeURIComponent(sessionId)}/continuations`)
      .then(async (res) => {
        // The session is open, so a 404 is a server from before this route: it has
        // none recorded.
        if (res.status === 404) return settle({ state: 'found', continuations: { continues: [], continued_by: [] } })
        if (!res.ok) throw new Error(`HTTP ${res.status}`)
        settle({ state: 'found', continuations: await res.json() as ContinuationsOfSession })
      })
      .catch((err) => settle({ state: 'failed', error: err instanceof Error ? err.message : String(err) }))
    return () => { canceled = true }
  }, [sessionId, running, fetchFn, basePath])

  // Keyed by session, so a switch reads as loading and never shows the last one's.
  return answer?.sessionId === sessionId ? answer.lookup : { state: 'loading' }
}

/** How a chat came to continue the earlier one, after that one's name. */
export function continuationBasisText(basis: ContinuationBasis): string {
  switch (basis) {
    case 'forked':
      return 'forked from it'
    case 'started_by_button':
      return 'started by a button in it'
    case 'named_by_id':
      return 'named by its id'
    case 'named_by_title':
      return 'named by its title'
  }
}

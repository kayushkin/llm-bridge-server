// Where a session runs and why: its placement record, read from
// `GET /sessions/{id}/placement`.
//
// The server writes the record when it creates the session and changes it once
// at most, for a session placed by its first message, before its harness first
// starts. So the hook reads it again when the session's instance changes, and,
// while the record still waits for the first message, when the session's state
// changes: the move may keep the instance and still rewrite the reason.

import { useEffect, useState } from 'react'
import type { SessionPlacement } from '@kayushkin/llm-bridge-types'
import { useBridgeConfig } from './context'

export type SessionPlacementLookup =
  | { state: 'loading' }
  /** The server recorded none: a fork, a discovered session, a harness
   *  subagent, or a session older than placements. */
  | { state: 'not_recorded' }
  | { state: 'found'; placement: SessionPlacement }
  | { state: 'failed'; error: string }

export function useSessionPlacement(
  sessionId: string | null,
  instanceId: string | null,
  sessionState: string | null,
): SessionPlacementLookup {
  const { fetch: fetchFn, basePath } = useBridgeConfig()
  // Keyed by session, so a switch to another session reads as loading rather
  // than showing the last session's placement until the new one answers.
  const [answer, setAnswer] = useState<{ sessionId: string; lookup: SessionPlacementLookup } | null>(null)
  const lookup: SessionPlacementLookup = !sessionId
    ? { state: 'not_recorded' }
    : answer?.sessionId === sessionId ? answer.lookup : { state: 'loading' }
  const awaitingFirstMessage = lookup.state === 'found' && lookup.placement.awaiting_first_message === true
  const refreshOnState = awaitingFirstMessage ? sessionState : null

  useEffect(() => {
    if (!sessionId) return
    let canceled = false
    fetchFn(`${basePath}/sessions/${encodeURIComponent(sessionId)}/placement`)
      .then(readSessionPlacementAnswer)
      .then(next => { if (!canceled) setAnswer({ sessionId, lookup: next }) })
      .catch(err => { if (!canceled) setAnswer({ sessionId, lookup: { state: 'failed', error: err instanceof Error ? err.message : String(err) } }) })
    return () => { canceled = true }
  }, [sessionId, instanceId, refreshOnState, fetchFn, basePath])

  return lookup
}

/**
 * Reads the answer of `GET /sessions/{id}/placement`. A session the server
 * recorded no placement for is answered one of two ways: by 204 with no body,
 * which a browser does not log as an error, or by the older 404
 * `placement_not_recorded`, which it does. Both read as not recorded, so this
 * client works with a server from either side of that change. Any other 404,
 * such as a session that does not exist, is a failure.
 */
export async function readSessionPlacementAnswer(res: Response): Promise<Exclude<SessionPlacementLookup, { state: 'loading' | 'failed' }>> {
  if (res.status === 204) return { state: 'not_recorded' }
  if (res.status === 404) {
    const body = await res.json().catch(() => null) as { error?: string } | null
    if (body?.error === 'placement_not_recorded') return { state: 'not_recorded' }
    throw new Error(`HTTP 404${body?.error ? ` ${body.error}` : ''}`)
  }
  if (!res.ok) throw new Error(`HTTP ${res.status}`)
  return { state: 'found', placement: await res.json() as SessionPlacement }
}

/** The machine its main repository calls home, when the session runs elsewhere. */
export function placementHomeAway(placement: SessionPlacement): { repository: string; home: string } | null {
  const main = placement.repositories?.[0]
  if (!placement.away_from_home || !main) return null
  return { repository: main.name, home: main.home_machine_name }
}

/** Lines for a tooltip: where the session was placed and why. */
export function placementTooltipLines(placement: SessionPlacement): string[] {
  const lines = [`Placed: ${placement.reason}`]
  const away = placementHomeAway(placement)
  if (away) {
    lines.push(`Away from home: ${away.repository} lives on ${away.home}, so this machine's copy may differ.`)
  }
  return lines
}

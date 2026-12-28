import { useCallback, useEffect, useState } from 'react'
import { useBridgeConfig } from '../../context'
import { orchestratorRefusalText } from '../../orchestratorAnswers'
import type { FetchFn } from '../../types'
import { chatKey } from './storageKeys'

/** The home session's id as last named, so a page load can put its row together, and
 *  leave that session out of the list, before the orchestrator is asked again. */
const HOME_SESSION_KEY = chatKey('home-session-id')

function rememberedHomeSessionId(): string | null {
  try {
    return window.localStorage.getItem(HOME_SESSION_KEY)
  } catch {
    return null
  }
}

function rememberHomeSessionId(id: string): void {
  try {
    window.localStorage.setItem(HOME_SESSION_KEY, id)
  } catch {
    // Storage full or switched off: the next page load asks first.
  }
}

/** Ask the orchestrator for the llm-bridge session id of its one long-lived chat
 *  session. Throws with the orchestrator's own reason when it refuses (a 502 when it
 *  could not create or verify the session), and with the status when it gives none.
 *  Never returns an empty id: a 200 without one is an error too. */
export async function fetchHomeSessionId(apiFetch: FetchFn, orchestratorBasePath: string): Promise<string> {
  const response = await apiFetch(`${orchestratorBasePath}/home-session`)
  const body = (await response.json().catch(() => null)) as { session_id?: string } | null
  if (!response.ok) throw new Error(orchestratorRefusalText(body) ?? `home-session: HTTP ${response.status}`)
  if (!body?.session_id) throw new Error('home-session: the answer names no session_id')
  return body.session_id
}

export interface HomeSession {
  /** The home session's id: what the orchestrator named, or the one it named on an
   *  earlier page load until it answers. */
  sessionId: string | null
  /** Why the last ask failed, verbatim. Cleared by the next ask that succeeds. */
  error: string | null
  /** Ask the orchestrator for the id again and open that session with `openSession`. Does
   *  not open anything when the ask fails; the reason lands in `error`. */
  open: () => Promise<void>
}

/** The orchestrator's home session: its id, asked for once on mount so the sidebar
 *  can mark its row and read its state, and asked for again on every open, so a
 *  session the orchestrator has replaced is never the one opened. `openSession` is the
 *  sidebar's own row-click path. With no `orchestratorBasePath` it asks nothing. */
export function useHomeSession(openSession: (sessionId: string) => void): HomeSession {
  const { fetch: apiFetch, orchestratorBasePath } = useBridgeConfig()
  const [sessionId, setSessionId] = useState<string | null>(() => (orchestratorBasePath ? rememberedHomeSessionId() : null))
  const [error, setError] = useState<string | null>(null)

  const ask = useCallback(async (): Promise<string | null> => {
    try {
      const id = await fetchHomeSessionId(apiFetch, orchestratorBasePath)
      setSessionId(id)
      rememberHomeSessionId(id)
      setError(null)
      return id
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
      return null
    }
  }, [apiFetch, orchestratorBasePath])

  useEffect(() => {
    if (orchestratorBasePath) void ask()
  }, [orchestratorBasePath, ask])

  const open = useCallback(async () => {
    const id = await ask()
    if (id) openSession(id)
  }, [ask, openSession])

  return { sessionId, error, open }
}

import { useMemo } from 'react'
import type { SessionWeeklyShare } from '@kayushkin/usage-types'
import { useBridgeConfig } from './context'
import { SharedPoll, failureOfResponse, useSharedPoll, type LoadResult } from './sharedPoll'
import type { FetchFn } from './types'

export async function loadSessionWeeklyShare(
  fetch: FetchFn, basePath: string, sessionId: string | null, provider?: string,
): Promise<LoadResult<SessionWeeklyShare | null>> {
  if (!basePath || !sessionId || !provider) return { ok: true, value: null }
  let response: Response
  try {
    response = await fetch(`${basePath}/sessions/${encodeURIComponent(sessionId)}/weekly-share`)
  } catch (error) {
    return { ok: false, error: String(error), failure: 'unreachable' }
  }
  if (response.status === 204) return { ok: true, value: null }
  if (!response.ok) return { ok: false, error: `HTTP ${response.status}`, failure: failureOfResponse(response) }
  try {
    const value: SessionWeeklyShare = await response.json()
    if (value.session_id !== sessionId || value.provider !== provider) {
      return { ok: false, error: 'Usage response belongs to a different session or provider', failure: 'refused' }
    }
    return { ok: true, value }
  } catch (error) {
    return { ok: false, error: String(error), failure: 'refused' }
  }
}

// Only the active session needs a poll. A switch replaces its snapshot
// immediately, even if the previous session's request is still in flight.
export function useSessionWeeklyShare(sessionId: string | null, provider?: string) {
  const { fetch, usageBasePath } = useBridgeConfig()
  const poll = useMemo(() => new SharedPoll<SessionWeeklyShare | null>(
    () => loadSessionWeeklyShare(fetch, usageBasePath, sessionId, provider), null,
  ), [fetch, usageBasePath, sessionId, provider])
  const { data, error } = useSharedPoll(poll)
  const now = Date.now() / 1000
  return !error && data && data.stale_after > now && data.resets_at > now ? data : null
}

export function weeklySessionPercent(share: SessionWeeklyShare, totalUsd: number) {
  if (totalUsd < share.previous_usd) return null
  const currentUsd = totalUsd - share.previous_usd
  const current = currentUsd === 0 ? 0
    : share.weekly_usd && share.weekly_usd > 0 ? 100 * currentUsd / share.weekly_usd : null
  const previous = share.previous_usd === 0 ? 0 : share.previous_percent
  return { current, total: current != null && previous != null ? previous + current : null }
}

export function formatWeeklyShare(percent: number): string {
  if (percent === 0) return '0%'
  if (percent < 0.01) return '<0.01%'
  return `≈${percent.toFixed(percent < 1 ? 2 : 1)}%`
}

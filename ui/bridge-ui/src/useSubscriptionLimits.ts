import { useEffect, useMemo } from 'react'
import { useBridgeConfig } from './context'
import { SharedPoll, failureOfResponse, sharedPoll, useSharedPoll, type LoadResult } from './sharedPoll'
import type { LimitsResponse } from './subscriptionLimits'
import type { FetchFn } from './types'

/** The one `GET {usageBasePath}/limits` poll for this (fetch, usageBasePath).
 *  Null until usage-store answers, and on a host with no usage-store. */
export function subscriptionLimitsPoll(fetchFn: FetchFn, usageBasePath: string): SharedPoll<LimitsResponse | null> {
  return sharedPoll(fetchFn, `subscription-limits ${usageBasePath}`, () =>
    new SharedPoll<LimitsResponse | null>(() => loadLimits(fetchFn, usageBasePath), null))
}

async function loadLimits(fetchFn: FetchFn, usageBasePath: string): Promise<LoadResult<LimitsResponse | null>> {
  // A connected server's config, and a host with no usage-store, leave the
  // path empty: there are no limits to read, which is not a failure.
  if (!usageBasePath) return { ok: true, value: null }
  let res: Response
  try {
    res = await fetchFn(`${usageBasePath}/limits`)
  } catch (err) {
    return { ok: false, error: `${err}`, failure: 'unreachable' }
  }
  if (!res.ok) return { ok: false, error: `HTTP ${res.status}`, failure: failureOfResponse(res) }
  try {
    return { ok: true, value: (await res.json()) as LimitsResponse }
  } catch (err) {
    return { ok: false, error: `${err}`, failure: 'refused' }
  }
}

/** usage-store's latest limits for every subscription, read under whichever
 *  server's config this is rendered in. */
export function useSubscriptionLimits() {
  const { fetch: fetchFn, usageBasePath } = useBridgeConfig()
  const poll = useMemo(() => subscriptionLimitsPoll(fetchFn, usageBasePath ?? ''), [fetchFn, usageBasePath])
  const { data: limits, loading, error } = useSharedPoll(poll)
  return { limits, loading, error, refresh: poll.refresh }
}

/** How long after telling usage-store someone is looking to read again: the
 *  mark starts a fresh read there, which takes a few seconds. */
const REREAD_AFTER_WATCH_MS = 5000

/** Tells usage-store, once while mounted, that someone is looking at the
 *  limits, so it reads them from the providers now instead of at its idle
 *  interval, then reads them again. The Usage page does the same once a
 *  minute while it is visible. */
export function useMarkSubscriptionLimitsWatched() {
  const { fetch: fetchFn, usageBasePath } = useBridgeConfig()
  const { refresh } = useSubscriptionLimits()
  useEffect(() => {
    if (!usageBasePath) return
    let cancelled = false
    fetchFn(`${usageBasePath}/limits/watch`, { method: 'POST' })
      .then(res => { if (!res.ok) console.error(`usage-store limits/watch answered ${res.status}`) })
      .catch(err => console.error('usage-store limits/watch failed', err))
    const reread = setTimeout(() => { if (!cancelled) void refresh() }, REREAD_AFTER_WATCH_MS)
    return () => { cancelled = true; clearTimeout(reread) }
  }, [fetchFn, usageBasePath, refresh])
}

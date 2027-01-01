import { useMemo } from 'react'
import type { PeerConnectionView } from '@kayushkin/llm-bridge-types'
import { useBridgeConfig } from './context'
import { PEER_CONNECTIONS_PATH, peerRouteErrorText } from './peers'
import { RememberedRead, askForPoll } from './rememberedAnswers'
import { SharedPoll, sharedPoll, useSharedPoll, type LoadResult, type PollSnapshot } from './sharedPoll'
import type { FetchFn } from './types'

/** How often the connection list is read again: whether a socket is open
 *  changes without this page doing anything. */
export const PEER_CONNECTIONS_POLL_MS = 30_000

/** Only an administrator may list connections, and a server without the routes has none.
 *  Anyone refused so sees this server alone, which is not an error. */
const STATUSES_OF_NO_CONNECTIONS: ReadonlySet<number> = new Set([401, 403, 404])

/** The connections to other servers, one poll for every component that reads them. */
export function peerConnectionsPoll(fetchFn: FetchFn, basePath: string): SharedPoll<PeerConnectionView[]> {
  return sharedPoll(fetchFn, `peer-connections ${basePath}`, () => {
    const verb = `GET ${PEER_CONNECTIONS_PATH}`
    let refusedStatus = 0
    const read = new RememberedRead<PeerConnectionView[]>(fetchFn, `${basePath}${PEER_CONNECTIONS_PATH}`, (response) => {
      refusedStatus = response.status
      return peerRouteErrorText(response, verb)
    })
    const load = async (): Promise<LoadResult<PeerConnectionView[]>> => {
      refusedStatus = 0
      const result = await askForPoll(read, verb)
      return !result.ok && STATUSES_OF_NO_CONNECTIONS.has(refusedStatus) ? { ok: true, value: [] } : result
    }
    return new SharedPoll<PeerConnectionView[]>(load, [], PEER_CONNECTIONS_POLL_MS, undefined, () => read.recall())
  })
}

/** The connections to other servers. While `recalled`, they are what this browser kept
 *  from an earlier page load: enough to draw a tab per server, and not to connect to one. */
export function usePeerConnections(): PollSnapshot<PeerConnectionView[]> {
  const { fetch: fetchFn, basePath } = useBridgeConfig()
  return useSharedPoll(useMemo(() => peerConnectionsPoll(fetchFn, basePath), [fetchFn, basePath]))
}

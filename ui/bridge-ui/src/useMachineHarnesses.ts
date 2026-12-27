import { readableErrorBody } from '@kayushkin/chat-core'
import { useCallback, useMemo } from 'react'
import type { Instance, MachineHarnesses } from '@kayushkin/llm-bridge-types'
import { useBridgeConfig } from './context'
import { instancesPoll } from './useBridgeInstances'
import { SharedPoll, loadJSONList, sharedPoll, useSharedPoll } from './sharedPoll'
import type { FetchFn } from './types'

/** The one `/machines/harnesses` poll for this (fetch, basePath): for every
 *  machine, the harnesses whose wrapper it has. The answer is null until the
 *  server gives one, and stays null on a server that cannot: one built before
 *  the route, or a caller the route is not open to. Null means "not known",
 *  never "no machine has anything". */
export function machineHarnessesPoll(fetchFn: FetchFn, basePath: string): SharedPoll<MachineHarnesses[] | null> {
  return sharedPoll(fetchFn, `machine-harnesses ${basePath}`, () =>
    new SharedPoll<MachineHarnesses[] | null>(() => loadJSONList<MachineHarnesses>(fetchFn, `${basePath}/machines/harnesses`), null))
}

/** Which harnesses each machine of this server has, and the call that gets the
 *  instance a harness starts on there, making it when the machine has none.
 *  Both are llm-bridge-server's (`internal/machines/machineroutes`). */
export function useMachineHarnesses() {
  const { fetch: fetchFn, basePath } = useBridgeConfig()
  const poll = useMemo(() => machineHarnessesPoll(fetchFn, basePath), [fetchFn, basePath])
  const { data: machineHarnesses, loading, error } = useSharedPoll(poll)

  /** The instance to start `harness` on `machineId`, from
   *  `POST /machines/{id}/harnesses/{harness}/instance`. Throws with the
   *  server's own words when it refuses. The instance list is read again
   *  before this resolves, so whoever reads it next finds the new instance. */
  const findOrCreateInstance = useCallback(async (machineId: string, harness: string): Promise<Instance> => {
    const res = await fetchFn(`${basePath}/machines/${encodeURIComponent(machineId)}/harnesses/${encodeURIComponent(harness)}/instance`, { method: 'POST' })
    const body = await res.text()
    if (!res.ok) {
      let message = readableErrorBody(body) || `HTTP ${res.status}`
      try {
        const parsed = JSON.parse(body) as { error?: { message?: string } }
        if (parsed.error?.message) message = parsed.error.message
      } catch { /* not the JSON error envelope: the body is the message */ }
      throw new Error(message)
    }
    const instance = JSON.parse(body) as Instance
    await instancesPoll(fetchFn, basePath).refresh()
    return instance
  }, [fetchFn, basePath])

  return useMemo(
    () => ({ machineHarnesses, loading, error, findOrCreateInstance }),
    [machineHarnesses, loading, error, findOrCreateInstance],
  )
}

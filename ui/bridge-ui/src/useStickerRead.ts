// One read a pinned sticker makes for what its record's answer does not hold:
// how a prediction's author did at its odds, how many cards a principal is on.
// A chip's panel body mounts only when it is pinned, so the read is made then,
// not for every chip in a reply. A failed read says why.

import { readErrorBody } from '@kayushkin/chat-core'
import { useEffect, useState } from 'react'
import { useBridgeConfig } from './context'

export interface StickerRead<T> {
  /** The store's answer; null while it is read, after a failure, or when
   *  `path` is empty. */
  answer: T | null
  error: string | null
}

/** GET `path` with the host's fetch. An empty path, for a host that carries
 *  no such store, reads nothing. */
export function useStickerRead<T>(path: string): StickerRead<T> {
  const { fetch: fetchFn } = useBridgeConfig()
  const [read, setRead] = useState<StickerRead<T>>({ answer: null, error: null })

  useEffect(() => {
    setRead({ answer: null, error: null })
    if (path === '') return
    let live = true
    fetchFn(path)
      .then(async (response) => {
        if (!response.ok) throw new Error(`GET ${path} answered ${response.status}: ${await readErrorBody(response)}`)
        return (await response.json()) as T
      })
      .then(
        (answer) => {
          if (live) setRead({ answer, error: null })
        },
        (failure: unknown) => {
          if (live) setRead({ answer: null, error: failure instanceof Error ? failure.message : String(failure) })
        },
      )
    return () => {
      live = false
    }
  }, [fetchFn, path])

  return read
}

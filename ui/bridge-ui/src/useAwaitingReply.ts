import { readErrorBody } from '@kayushkin/chat-core'
import { useCallback, useMemo } from 'react'
import type { AwaitingReplySettings, Overview, WaitingConversation } from '@kayushkin/multichat-types'
import { useBridgeConfig } from './context'
import { RememberedRead, askForPoll } from './rememberedAnswers'
import { SharedPoll, sharedPoll, useSharedPoll } from './sharedPoll'
import type { FetchFn } from './types'
import {
  AWAITING_REPLY_CLEARS_PATH, AWAITING_REPLY_PATH, AWAITING_REPLY_POLL_MS, AWAITING_REPLY_SETTINGS_PATH,
  clearBodyFor, settingsWriteBody, type AwaitingReplyClearReason,
} from './awaitingReply'
import type { SaveResult } from './components/settings/SettingsSection'

/** The one awaiting-reply poll for this (fetch, multichat base). The chat
 *  sidebar, the Waiting on you page and the alerts read the same answer. */
function awaitingReplyPoll(fetchFn: FetchFn, multichatBasePath: string): SharedPoll<Overview | null> {
  return sharedPoll(fetchFn, `awaiting-reply ${multichatBasePath}`, () => {
    // A host that proxies no multichat gets a poll that never asks anyone.
    if (!multichatBasePath) return new SharedPoll<Overview | null>(async () => ({ ok: true, value: null }), null, AWAITING_REPLY_POLL_MS)
    const read = new RememberedRead<Overview | null>(fetchFn, `${multichatBasePath}${AWAITING_REPLY_PATH}`,
      async (response) => `GET ${AWAITING_REPLY_PATH} → ${response.status}: ${await readErrorBody(response)}`)
    return new SharedPoll<Overview | null>(() => askForPoll<Overview | null>(read, `GET ${AWAITING_REPLY_PATH}`), null, AWAITING_REPLY_POLL_MS, undefined, () => read.recall())
  })
}

/** Who is waiting on a reply, for drawing alone: until multichat answers, the list this
 *  browser kept from an earlier page load. `known` is false until there is either, so the
 *  chat sidebar can put the section in its place before it draws the list under it.
 *  Anything that announces a message or writes reads `useAwaitingReply`. */
export function useAwaitingReplyToDraw(): { overview: Overview | null; known: boolean } {
  const { fetch: fetchFn, multichatBasePath } = useBridgeConfig()
  const poll = useMemo(() => awaitingReplyPoll(fetchFn, multichatBasePath ?? ''), [fetchFn, multichatBasePath])
  const { data, loading, recalled } = useSharedPoll(poll)
  return { overview: data, known: !multichatBasePath || !loading || recalled }
}

/** Who is waiting on a reply, read from multichat every 15 seconds while any
 *  component shows it, and the writes that change it. `overview` is multichat's own
 *  answer, null until it comes. `enabled` is false when the host proxies no multichat;
 *  nothing is read then. */
export function useAwaitingReply() {
  const { fetch: fetchFn, multichatBasePath } = useBridgeConfig()
  const enabled = !!multichatBasePath
  const poll = useMemo(() => awaitingReplyPoll(fetchFn, multichatBasePath ?? ''), [fetchFn, multichatBasePath])
  const { data, loading, error, recalled } = useSharedPoll(poll)
  const overview = recalled ? null : data

  const post = useCallback(async (method: string, path: string, body: unknown): Promise<SaveResult & { value?: unknown }> => {
    try {
      const res = await fetchFn(`${multichatBasePath}${path}`, {
        method,
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(body),
      })
      if (!res.ok) return { ok: false, error: `${method} ${path} → ${res.status}: ${await readErrorBody(res)}` }
      const value: unknown = await res.json()
      await poll.refresh()
      return { ok: true, value }
    } catch (err) {
      return { ok: false, error: `${method} ${path}: ${err instanceof Error ? err.message : String(err)}` }
    }
  }, [fetchFn, multichatBasePath, poll])

  /** Marks a room seen up to its newest unanswered message, then reads the list again. */
  const clear = useCallback(async (entry: WaitingConversation, reason: AwaitingReplyClearReason): Promise<SaveResult> => {
    const result = await post('POST', AWAITING_REPLY_CLEARS_PATH, clearBodyFor(entry, reason))
    return result.ok ? { ok: true } : result
  }, [post])

  const saveSettings = useCallback(async (settings: AwaitingReplySettings): Promise<SaveResult> => {
    const result = await post('PUT', AWAITING_REPLY_SETTINGS_PATH, settingsWriteBody(settings))
    return result.ok ? { ok: true } : result
  }, [post])

  return { enabled, overview, loading: enabled && loading, error: enabled ? error : null, refresh: poll.refresh, clear, saveSettings }
}


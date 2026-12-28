import { useEffect, useState } from 'react'

/** How long a page's FIRST connection may take before the page says "connecting".
 *
 *  Every page load starts unconnected, and the stream usually opens within half a
 *  second. Saying so drew the status slot and took it away again before the session's own
 *  status arrived to fill it — measured 2026-09-28 on 9 of 9 reloads: "connecting"
 *  at ~430ms, gone at ~460ms, the real status back at ~670ms, each one a jump in the
 *  transcript above it. The sidebar's strip did the same to the whole list. On a busy
 *  server it can take a few seconds, and until then the composer already says it is
 *  waiting for the connection. A lost connection (after one was open) is reported at once. */
const FIRST_CONNECTION_GRACE_MS = 4000

/** Whether an unopened connection should be reported: always once this page has had
 *  an open connection, and before that only after `FIRST_CONNECTION_GRACE_MS`. */
export function useConnectionWaitIsWorthReporting(connectionIsOpen: boolean): boolean {
  const [connectionHasBeenOpen, setConnectionHasBeenOpen] = useState(connectionIsOpen)
  // State adjusted during render, React's pattern for state derived from a prop's
  // history: it re-renders once, before anything is painted.
  if (connectionIsOpen && !connectionHasBeenOpen) setConnectionHasBeenOpen(true)
  const [firstConnectionGraceIsOver, setFirstConnectionGraceIsOver] = useState(false)
  useEffect(() => {
    const timer = setTimeout(() => setFirstConnectionGraceIsOver(true), FIRST_CONNECTION_GRACE_MS)
    return () => clearTimeout(timer)
  }, [])
  return connectionHasBeenOpen || firstConnectionGraceIsOver
}

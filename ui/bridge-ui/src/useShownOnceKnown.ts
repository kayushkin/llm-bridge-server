import { useEffect, useState } from 'react'

/** How long a part of the page stays undrawn while what decides its shape is unknown.
 *  Past it the part is drawn from what there is, and may still move. */
export const UNKNOWN_SHAPE_LIMIT_MS = 1500

/** Whether to draw a part of the page whose place or width depends on answers still on
 *  their way: false until `known`, then true for as long as `subject` stays the same.
 *  Drawn early, such a part jumps when the answer comes.
 *
 *  It waits at most `limitMs`, so an answer that never comes costs a jump, not the part. */
export function useShownOnceKnown(known: boolean, subject: string | null, limitMs: number = UNKNOWN_SHAPE_LIMIT_MS): boolean {
  const [shownFor, setShownFor] = useState<{ subject: string | null } | null>(null)
  const shown = known || shownFor?.subject === subject
  // State adjusted during render, React's pattern for state derived from a prop's
  // history: it re-renders once, before anything is painted.
  if (known && shownFor?.subject !== subject) setShownFor({ subject })
  useEffect(() => {
    const timer = setTimeout(() => setShownFor({ subject }), limitMs)
    return () => clearTimeout(timer)
  }, [subject, limitMs])
  return shown
}

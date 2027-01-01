import { useState } from 'react'

/** How many times `value` has changed for this `subject`, from one known value to another.
 *
 *  For an effect that reads something again when a value changes. On a page load the value
 *  is `undefined` until its own answer comes, and learning it is not a change: what was read
 *  a moment earlier is as fresh, and reading it twice is a request for nothing. */
export function useChangesOnceKnown(subject: string | null, value: string | boolean | undefined): number {
  const [seen, setSeen] = useState({ subject, value, changes: 0 })
  if (seen.subject !== subject) {
    setSeen({ subject, value, changes: 0 })
  } else if (seen.value !== value) {
    setSeen({ subject, value, changes: seen.value === undefined ? seen.changes : seen.changes + 1 })
  }
  return seen.changes
}

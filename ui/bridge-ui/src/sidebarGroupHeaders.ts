// Rules for the chat sidebar's group headers: a folder's, or a project's when
// the list is grouped by project. A header opens and closes its group, and its
// `?` shows only the group's sessions that wait on the operator.

/** Marks a control inside a group header that does something other than open
 *  or close the group: the `?`, a project's open button, a settings link. */
export const GROUP_HEADER_OWN_CONTROL_ATTRIBUTE = 'data-group-header-own-control'

/**
 * Whether a click that landed inside a group header opens or closes the group.
 *
 * Every click does, wherever on the header it lands, except one on a control
 * that has its own job. Until 2026-12-14 only the button around the chevron,
 * name and count took the click. That button filled about two thirds of the
 * header: the header's padding, the gaps between its controls and a `?` that
 * was only a label all showed a pointer and did nothing.
 */
export function clickOpensOrClosesGroup(clicked: { closest(selector: string): unknown } | null): boolean {
  if (!clicked) return true
  return !clicked.closest(`[${GROUP_HEADER_OWN_CONTROL_ATTRIBUTE}]`)
}

/** What a group is showing. */
export interface GroupView {
  collapsed: boolean
  /** Only the sessions waiting on the operator, the rest left out. */
  onlyWaiting: boolean
}

/**
 * What a click on a header's `?` leaves the group showing.
 *
 * On a closed group it opens the group on its waiting sessions alone, so the
 * questions a closed group holds stay one click away. On an open group it
 * turns the filter on, and on again turns it off.
 */
export function groupViewAfterQuestionMarkerClick(view: GroupView): GroupView {
  if (view.collapsed) return { collapsed: false, onlyWaiting: true }
  return { collapsed: false, onlyWaiting: !view.onlyWaiting }
}

/**
 * The groups still filtered to their waiting sessions, given how many each
 * holds now.
 *
 * A group with none left loses its filter rather than keeping it for later: a
 * filter kept would hide the group's other rows by itself the next time a
 * question arrived there. Answers the same set when nothing changed, so a
 * state setter given it does not render again.
 */
export function groupsStillShowingOnlyWaiting(
  filteredGroupKeys: ReadonlySet<string>,
  waitingCountOfGroup: (groupKey: string) => number,
): ReadonlySet<string> {
  const kept = [...filteredGroupKeys].filter((key) => waitingCountOfGroup(key) > 0)
  return kept.length === filteredGroupKeys.size ? filteredGroupKeys : new Set(kept)
}

/** The header's count: every session in the group, or how many of them show. */
export function groupCountText(sessionCount: number, waitingCount: number, onlyWaiting: boolean): string {
  return onlyWaiting ? `${waitingCount} of ${sessionCount}` : String(sessionCount)
}

function sessionsWaiting(waitingCount: number): string {
  return `${waitingCount} session${waitingCount === 1 ? '' : 's'}`
}

/** What the `?` says it will do, for its hover label and its accessible name. */
export function questionMarkerHint(group: {
  label: string
  sessionCount: number
  waitingCount: number
  collapsed: boolean
  onlyWaiting: boolean
}): string {
  const waiting = `${sessionsWaiting(group.waitingCount)} in ${group.label}`
  if (group.collapsed) {
    return `${waiting} ${group.waitingCount === 1 ? 'waits' : 'wait'} on you. Click to open the group and show only ${group.waitingCount === 1 ? 'it' : 'them'}.`
  }
  if (group.onlyWaiting) {
    return `Showing only the ${waiting} waiting on you. Click to show all ${group.sessionCount}.`
  }
  return `${waiting} ${group.waitingCount === 1 ? 'waits' : 'wait'} on you. Click to show only ${group.waitingCount === 1 ? 'it' : 'them'}.`
}

/** The line under a filtered group's rows, naming what the filter left out. */
export function hiddenSessionsNote(sessionCount: number, waitingCount: number): string {
  const hidden = sessionCount - waitingCount
  return `${hidden} other session${hidden === 1 ? '' : 's'} hidden. Show all`
}

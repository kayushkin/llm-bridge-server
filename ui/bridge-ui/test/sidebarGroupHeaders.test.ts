import { describe, expect, it } from 'vitest'
import {
  GROUP_HEADER_OWN_CONTROL_ATTRIBUTE,
  clickOpensOrClosesGroup,
  groupCountText,
  groupViewAfterQuestionMarkerClick,
  groupsStillShowingOnlyWaiting,
  hiddenSessionsNote,
  questionMarkerHint,
} from '../src/sidebarGroupHeaders'

/** An element as far as the click rule reads one: which selectors it sits inside. */
function elementInside(...selectors: string[]) {
  return { closest: (selector: string) => (selectors.includes(selector) ? {} : null) }
}

describe('a click on a group header', () => {
  it('opens or closes the group wherever on the header it lands', () => {
    expect(clickOpensOrClosesGroup(elementInside())).toBe(true)
    expect(clickOpensOrClosesGroup(elementInside('.bc-folder-header', 'button'))).toBe(true)
  })

  it('is left to a control of the header that has its own job', () => {
    const ownControl = `[${GROUP_HEADER_OWN_CONTROL_ATTRIBUTE}]`
    expect(clickOpensOrClosesGroup(elementInside(ownControl))).toBe(false)
  })

  it('counts a click with no element as the header’s', () => {
    expect(clickOpensOrClosesGroup(null)).toBe(true)
  })
})

describe('a click on a header’s ?', () => {
  it('opens a closed group on its waiting sessions alone', () => {
    expect(groupViewAfterQuestionMarkerClick({ collapsed: true, onlyWaiting: false })).toEqual({
      collapsed: false,
      onlyWaiting: true,
    })
  })

  it('keeps a closed group’s filter on when it opens it', () => {
    expect(groupViewAfterQuestionMarkerClick({ collapsed: true, onlyWaiting: true })).toEqual({
      collapsed: false,
      onlyWaiting: true,
    })
  })

  it('turns the filter on for an open group, and off again', () => {
    const filtered = groupViewAfterQuestionMarkerClick({ collapsed: false, onlyWaiting: false })
    expect(filtered).toEqual({ collapsed: false, onlyWaiting: true })
    expect(groupViewAfterQuestionMarkerClick(filtered)).toEqual({ collapsed: false, onlyWaiting: false })
  })
})

describe('the groups still filtered', () => {
  const waiting = (counts: Record<string, number>) => (key: string) => counts[key] ?? 0

  it('drops a group once nothing in it waits', () => {
    const still = groupsStillShowingOnlyWaiting(new Set(['f:', 'f:Work']), waiting({ 'f:': 2, 'f:Work': 0 }))
    expect([...still]).toEqual(['f:'])
  })

  it('drops a group the list no longer holds', () => {
    expect([...groupsStillShowingOnlyWaiting(new Set(['p:project_000007']), waiting({}))]).toEqual([])
  })

  it('answers the same set when nothing changed', () => {
    const filtered: ReadonlySet<string> = new Set(['f:', 'f:Work'])
    expect(groupsStillShowingOnlyWaiting(filtered, waiting({ 'f:': 1, 'f:Work': 3 }))).toBe(filtered)
  })
})

describe('what a header says', () => {
  it('counts every session, or how many of them show', () => {
    expect(groupCountText(35, 2, false)).toBe('35')
    expect(groupCountText(35, 2, true)).toBe('2 of 35')
  })

  it('says what the ? will do in each state', () => {
    const group = { label: 'Work', sessionCount: 35, waitingCount: 2 }
    expect(questionMarkerHint({ ...group, collapsed: true, onlyWaiting: false })).toBe(
      '2 sessions in Work wait on you. Click to open the group and show only them.',
    )
    expect(questionMarkerHint({ ...group, collapsed: false, onlyWaiting: false })).toBe(
      '2 sessions in Work wait on you. Click to show only them.',
    )
    expect(questionMarkerHint({ ...group, collapsed: false, onlyWaiting: true })).toBe(
      'Showing only the 2 sessions in Work waiting on you. Click to show all 35.',
    )
  })

  it('writes one waiting session in the singular', () => {
    expect(
      questionMarkerHint({ label: 'Work', sessionCount: 4, waitingCount: 1, collapsed: false, onlyWaiting: false }),
    ).toBe('1 session in Work waits on you. Click to show only it.')
  })

  it('names what a filtered group left out', () => {
    expect(hiddenSessionsNote(35, 2)).toBe('33 other sessions hidden. Show all')
    expect(hiddenSessionsNote(3, 2)).toBe('1 other session hidden. Show all')
  })
})

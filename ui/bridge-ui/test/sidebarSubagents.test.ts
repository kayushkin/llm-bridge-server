import { describe, expect, it } from 'vitest'
import type { SessionSummary } from '@kayushkin/chat-core'
import {
  isSubagentPutAway,
  showsArchivedSubagentsLine,
  subagentCaret,
  subagentCaretLabel,
  subagentListing,
  subagentsShownUnder,
} from '../src/components/chat/sidebarSubagents'
import { sidebarSessionGroups } from '../src/components/chat/sidebarSessions'

function subagent(sessionId: string, state: string, folderName = 'Subagents'): SessionSummary {
  return { sessionId, state, folderName, managerSessionId: 'br_parent' } as SessionSummary
}

const working = subagent('br_working', 'tool_running')
const waiting = subagent('br_waiting', 'idle')
const ended = subagent('br_ended', 'completed', 'Archive')
const failed = subagent('br_failed', 'error', 'Archive')
const everything = { hideArchived: false, hideSubagents: false }

function ids(sessions: readonly SessionSummary[]): string[] {
  return sessions.map((session) => session.sessionId)
}

describe('which sub-agents are put away', () => {
  it('puts away one that is archived and not working', () => {
    expect(isSubagentPutAway(ended)).toBe(true)
    expect(isSubagentPutAway(failed)).toBe(true)
    expect(isSubagentPutAway(waiting)).toBe(false)
  })

  it('never puts away one that is working, whatever folder its row is in', () => {
    // A sub-agent that took a new turn before the server moved its row back out.
    expect(isSubagentPutAway(subagent('br_again', 'model_generating', 'Archive'))).toBe(false)
  })

  it('reads the folder a warm browser cache may still hold in lower case', () => {
    expect(isSubagentPutAway(subagent('br_old', 'completed', 'archive'))).toBe(true)
  })
})

describe("a parent's sub-agents as the sidebar lists them", () => {
  it('lists the ones not archived and keeps the archived ones behind a line', () => {
    const listing = subagentListing([working, waiting, ended, failed], everything)
    expect(ids(listing.listed)).toEqual(['br_working', 'br_waiting'])
    expect(ids(listing.archived)).toEqual(['br_ended', 'br_failed'])
    expect(listing.hiddenArchivedCount).toBe(0)
    expect(subagentCaret(listing)).toEqual({ count: 2, onlyArchived: false })
    expect(showsArchivedSubagentsLine(listing)).toBe(true)
    expect(subagentCaretLabel(listing)).toBe('2 sub-agents, 2 more archived')
  })

  it('keeps the order it was given in both lists', () => {
    const listing = subagentListing([ended, working, failed, waiting], everything)
    expect(ids(listing.listed)).toEqual(['br_working', 'br_waiting'])
    expect(ids(listing.archived)).toEqual(['br_ended', 'br_failed'])
  })

  it('draws no line when none is archived', () => {
    const listing = subagentListing([working, waiting], everything)
    expect(showsArchivedSubagentsLine(listing)).toBe(false)
    expect(subagentCaretLabel(listing)).toBe('2 sub-agents')
  })

  it('lists a parent whose every sub-agent is archived straight under a dimmed caret', () => {
    const listing = subagentListing([ended, failed], everything)
    expect(listing.listed).toEqual([])
    expect(ids(listing.archived)).toEqual(['br_ended', 'br_failed'])
    expect(subagentCaret(listing)).toEqual({ count: 2, onlyArchived: true })
    // No rows above to tell them from, so no line: the caret opens them.
    expect(showsArchivedSubagentsLine(listing)).toBe(false)
    expect(subagentCaretLabel(listing)).toBe('2 archived sub-agents')
  })

  it('says one sub-agent in the singular', () => {
    expect(subagentCaretLabel(subagentListing([working], everything))).toBe('1 sub-agent')
    expect(subagentCaretLabel(subagentListing([ended], everything))).toBe('1 archived sub-agent')
  })
})

describe('the sub-agents an open parent shows, at every depth', () => {
  const startedBy: Record<string, SessionSummary[]> = {
    br_parent: [working, waiting],
    br_working: [subagent('br_second', 'idle')],
    br_second: [subagent('br_third', 'idle')],
  }
  const of = (sessionId: string) => startedBy[sessionId] ?? []

  it('names only what an open caret shows', () => {
    expect(subagentsShownUnder(['br_parent'], new Set(), of)).toEqual([])
    expect(subagentsShownUnder(['br_parent'], new Set(['br_parent']), of)).toEqual(['br_working', 'br_waiting'])
    expect(subagentsShownUnder(['br_parent'], new Set(['br_parent', 'br_working']), of)).toEqual(['br_working', 'br_second', 'br_waiting'])
  })

  it('asks about no session twice, one that is its own ancestor included', () => {
    const ring = (sessionId: string) => (sessionId === 'br_parent' ? [working] : [subagent('br_parent', 'idle')])
    expect(subagentsShownUnder(['br_parent'], new Set(['br_parent', 'br_working']), ring)).toEqual(['br_working'])
  })
})

describe('hide archived', () => {
  const hidingArchived = { hideArchived: true, hideSubagents: false }

  it('leaves the archived ones out, and the caret says how many', () => {
    const listing = subagentListing([working, waiting, ended, failed], hidingArchived)
    expect(ids(listing.listed)).toEqual(['br_working', 'br_waiting'])
    expect(listing.archived).toEqual([])
    expect(listing.hiddenArchivedCount).toBe(2)
    expect(subagentCaret(listing)).toEqual({ count: 2, onlyArchived: false })
    expect(showsArchivedSubagentsLine(listing)).toBe(false)
    expect(subagentCaretLabel(listing)).toBe('2 sub-agents, 2 archived hidden')
  })

  it('draws no caret on a parent whose every sub-agent is archived', () => {
    const listing = subagentListing([ended, failed], hidingArchived)
    expect(subagentCaret(listing).count).toBe(0)
  })

  it('still lists one that is working in the Archive folder', () => {
    const again = subagent('br_again', 'tool_running', 'Archive')
    const listing = subagentListing([again, ended], hidingArchived)
    expect(ids(listing.listed)).toEqual(['br_again'])
    expect(listing.hiddenArchivedCount).toBe(1)
  })
})

describe('hide sub-agents', () => {
  it('lists none under any parent', () => {
    const listing = subagentListing([working, waiting, ended], { hideArchived: false, hideSubagents: true })
    expect(listing).toEqual({ listed: [], archived: [], hiddenArchivedCount: 0 })
    expect(subagentCaret(listing).count).toBe(0)
  })

  it('drops spawned sessions from the list and keeps a folder left empty', () => {
    const chat = { sessionId: 'br_chat', state: 'idle', folderName: '' } as SessionSummary
    const groups = [
      { folder: '', sessions: [chat, working] },
      { folder: 'Subagents', sessions: [waiting] },
      { folder: 'Work', sessions: [chat] },
    ]
    const kept = sidebarSessionGroups(groups, { hideArchived: false, hideSubagents: true })
    expect(kept.map((group) => [group.folder, ids(group.sessions)])).toEqual([
      ['', ['br_chat']],
      ['Subagents', []],
      ['Work', ['br_chat']],
    ])
    // A group that lost nothing is the same object, so nothing under it redraws.
    expect(kept[2]).toBe(groups[2])
  })
})

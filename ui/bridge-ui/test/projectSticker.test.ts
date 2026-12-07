import { describe, expect, it } from 'vitest'
import {
  filedChatSpendText,
  filedSessionsNewestFirst,
  lastFiledChatAt,
  projectLinkCountsText,
  projectStageState,
  projectStickerFooterText,
} from '../src/projectSticker'

describe('projectStageState', () => {
  it('names a stage at work in words, in the open tone', () => {
    expect(projectStageState({ stage: 'building', archived_at: 0 })).toEqual({ text: 'Building', tone: 'open' })
    expect(projectStageState({ stage: 'keeping_up', archived_at: 0 })).toEqual({ text: 'Keeping up', tone: 'open' })
  })

  it('draws done as done and parked muted', () => {
    expect(projectStageState({ stage: 'done', archived_at: 0 })).toEqual({ text: 'Done', tone: 'done' })
    expect(projectStageState({ stage: 'parked', archived_at: 0 })).toEqual({ text: 'Parked', tone: 'muted' })
  })

  it('says archived whatever the stage, since an archived project is off the board', () => {
    expect(projectStageState({ stage: 'building', archived_at: 1796000000 })).toEqual({ text: 'Archived', tone: 'muted' })
  })
})

describe('projectLinkCountsText', () => {
  it('counts each link type, most first, with filed sessions as chats', () => {
    const links = [
      ...Array.from({ length: 16 }, () => ({ entity_type: 'session' })),
      ...Array.from({ length: 3 }, () => ({ entity_type: 'service' })),
      ...Array.from({ length: 3 }, () => ({ entity_type: 'repo' })),
    ]
    expect(projectLinkCountsText(links)).toBe('16 chats · 3 repos · 3 services')
  })

  it('writes one without the s, and an unknown type as project-store names it', () => {
    expect(projectLinkCountsText([{ entity_type: 'session' }, { entity_type: 'session' }, { entity_type: 'scheduler_job' }])).toBe(
      '2 chats · 1 scheduler job',
    )
  })

  it('is empty for a project that owns nothing', () => {
    expect(projectLinkCountsText([])).toBe('')
  })
})

describe('filedSessionsNewestFirst', () => {
  const links = [
    { entity_ref: 'br_old', created_at: 100 },
    { entity_ref: 'br_new', created_at: 50 },
    { entity_ref: 'br_gone_late', created_at: 300 },
    { entity_ref: 'br_gone_early', created_at: 200 },
  ]

  it('puts the chat that moved last first, by the bridge’s time and not the filing time', () => {
    const summaries = new Map([
      ['br_old', { updatedAt: '2026-12-01T00:00:00Z' }],
      ['br_new', { updatedAt: '2026-12-06T00:00:00Z' }],
    ])
    expect(filedSessionsNewestFirst(links, summaries)).toEqual(['br_new', 'br_old', 'br_gone_late', 'br_gone_early'])
  })

  it('orders chats with no summary by filing, newest first, after the ones it has', () => {
    expect(filedSessionsNewestFirst(links, new Map())).toEqual(['br_gone_late', 'br_gone_early', 'br_old', 'br_new'])
  })

  it('treats an unreadable time as no summary rather than guessing one', () => {
    const summaries = new Map([
      ['br_old', { updatedAt: 'not a time' }],
      ['br_new', { updatedAt: '2026-12-06T00:00:00Z' }],
    ])
    expect(filedSessionsNewestFirst(links, summaries)[0]).toBe('br_new')
    expect(filedSessionsNewestFirst(links, summaries).at(-1)).toBe('br_old')
  })
})

describe('lastFiledChatAt', () => {
  it('is the newest summary time among the filed chats', () => {
    const summaries = new Map([
      ['a', { updatedAt: '2026-12-01T00:00:00Z' }],
      ['b', { updatedAt: '2026-12-05T10:00:00Z' }],
      ['c', { updatedAt: '' }],
    ])
    expect(lastFiledChatAt(['a', 'b', 'c', 'missing'], summaries)).toBe('2026-12-05T10:00:00Z')
  })

  it('is null when no filed chat has a time', () => {
    expect(lastFiledChatAt(['a'], new Map())).toBeNull()
  })
})

describe('filedChatSpendText', () => {
  it('sums what the filed chats cost', () => {
    expect(filedChatSpendText({ count: 15, spendUsd: 212.4, sessionsWithoutSpend: 0 })).toBe('$212.40 in its chats')
  })

  it('says how many chats sent no spend', () => {
    expect(filedChatSpendText({ count: 15, spendUsd: 212.4, sessionsWithoutSpend: 2 })).toBe('$212.40 in its chats (+2 unknown)')
  })

  it('does not write $0 for chats whose spend nobody sent', () => {
    expect(filedChatSpendText({ count: 3, spendUsd: 0, sessionsWithoutSpend: 3 })).toBe('spend of its chats unknown')
  })

  it('says nothing for a project with no filed chats', () => {
    expect(filedChatSpendText({ count: 0, spendUsd: 0, sessionsWithoutSpend: 0 })).toBeNull()
  })
})

describe('projectStickerFooterText', () => {
  it('says when no done-when is set, as sheet 4 does', () => {
    expect(projectStickerFooterText({ done_when: '' })).toBe('no "done when" set · counts are project-store\'s links')
  })

  it('leaves that out when one is set', () => {
    expect(projectStickerFooterText({ done_when: 'every worker files its branch' })).toBe("counts are project-store's links")
  })
})

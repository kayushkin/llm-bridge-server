import { describe, expect, it, vi } from 'vitest'
import type { SessionWeeklyShare } from '@kayushkin/usage-types'
import { formatWeeklyShare, loadSessionWeeklyShare, weeklySessionPercent } from '../src/sessionWeeklyShare'

const share: SessionWeeklyShare = {
  session_id: 'one', provider: 'codex', snapshot_at: 100, stale_after: 200, resets_at: 300,
  weekly_usd: 1000, measured_percent: 20, previous_usd: 0, account_percent: 70,
}

describe('session share of a weekly subscription', () => {
  it('updates with the session and keeps the account reading separate', () => {
    expect(weeklySessionPercent(share, 1)).toEqual({ current: 0.1, total: 0.1 })
    expect(weeklySessionPercent(share, 2)).toEqual({ current: 0.2, total: 0.2 })
  })
  it('adds earlier shares without pricing them at the new rate or clamping to one week', () => {
    const resumed = { ...share, previous_usd: 100, previous_percent: 95 }
    expect(weeklySessionPercent(resumed, 200)).toEqual({ current: 10, total: 105 })
    expect(weeklySessionPercent(resumed, 99)).toBeNull()
    expect(weeklySessionPercent({ ...resumed, weekly_usd: undefined }, 100)?.total).toBe(95)
  })
  it('keeps incomplete history unknown and distinguishes tiny estimates from zero', () => {
    expect(weeklySessionPercent({ ...share, weekly_usd: undefined }, 10)?.total).toBeNull()
    expect(weeklySessionPercent({ ...share, previous_usd: 5 }, 10)).toEqual({ current: 0.5, total: null })
    expect(formatWeeklyShare(0)).toBe('0%')
    expect(formatWeeklyShare(0.001)).toBe('<0.01%')
    expect(formatWeeklyShare(0.354)).toBe('≈0.35%')
    expect(formatWeeklyShare(12.36)).toBe('≈12.4%')
  })
  it('never reads an absent store or an unbilled harness', async () => {
    const fetch = vi.fn()
    await loadSessionWeeklyShare(fetch, '', 'one', 'codex')
    await loadSessionWeeklyShare(fetch, '/usage', 'one')
    await loadSessionWeeklyShare(fetch, '/usage', null, 'codex')
    expect(fetch).not.toHaveBeenCalled()
  })
  it('refuses another session or provider and handles a missing weekly window', async () => {
    const fetch = vi.fn(async () => Response.json(share))
    expect(await loadSessionWeeklyShare(fetch, '/usage', 'one', 'codex')).toEqual({ ok: true, value: share })
    expect(fetch).toHaveBeenCalledWith('/usage/sessions/one/weekly-share')
    expect((await loadSessionWeeklyShare(fetch, '/usage', 'two', 'codex')).ok).toBe(false)
    expect((await loadSessionWeeklyShare(fetch, '/usage', 'one', 'anthropic')).ok).toBe(false)
    fetch.mockResolvedValueOnce(new Response(null, { status: 204 }))
    expect(await loadSessionWeeklyShare(fetch, '/usage', 'one', 'codex')).toEqual({ ok: true, value: null })
  })
})

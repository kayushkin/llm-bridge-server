import { describe, expect, it } from 'vitest'
import type { HarnessInfo, Instance, MachineHarnesses } from '@kayushkin/llm-bridge-types'
import { newSessionHarnessRows } from '../src/newSessionMenu'
import {
  formatLocalDateTime,
  harnessSubscriptionUse,
  limitResetText,
  subscriptionUseDescription,
  subscriptionUseLevel,
  subscriptionUseShortText,
  whySubscriptionIsUsedUp,
  type LimitsResponse,
} from '../src/subscriptionLimits'

const NOW = 1_800_000_000
const HOUR = 3600

const harness = (name: string, usageProvider?: string): HarnessInfo =>
  ({ name, label: name === 'claude_code' ? 'Claude Code' : name, emoji: '', available: true, capabilities: [], usage_provider: usageProvider } as HarnessInfo)

const claudeCode = harness('claude_code', 'anthropic')
const codex = harness('codex', 'codex')
const inber = harness('inber')

const limits = (overrides: Partial<LimitsResponse> = {}): LimitsResponse => ({
  anthropic: {
    provider: 'anthropic',
    windows: {
      five_hour: { used_percent: 20, resets_at: NOW + 2 * HOUR },
      seven_day: { used_percent: 60, resets_at: NOW + 38 * HOUR },
    },
    snapshot_at: NOW - 600,
    source: 'api',
    stale_after: NOW + 1800,
  },
  codex: {
    provider: 'codex',
    windows: { weekly: { used_percent: 100, window_minutes: 10080, resets_at: NOW + 50 * HOUR } },
    snapshot_at: NOW - 600,
    source: 'app-server',
    stale_after: NOW + 1800,
  },
  devin: null,
  ...overrides,
})

describe("a harness's subscription use", () => {
  it("never takes a scoped window as the fullest, so one model's limit does not dim the harness", () => {
    const scoped = limits({
      anthropic: {
        ...limits().anthropic!,
        windows: {
          seven_day: { used_percent: 62, resets_at: NOW + 38 * HOUR },
          weekly_scoped_fable: { used_percent: 100, resets_at: NOW + 38 * HOUR, scope: { kind: 'weekly_scoped', model_label: 'Fable' } },
        },
      },
    })
    const use = harnessSubscriptionUse(claudeCode, scoped, NOW)
    expect(use?.fullest?.name).toBe('seven_day')
    expect(use?.usedUp).toBeNull()
    expect(use?.windows.map(window => window.label)).toEqual(['7-Day · Fable', '7-Day'])
    expect(subscriptionUseDescription(use!, NOW)).toContain('7-Day · Fable 100% used')
  })

  it('is the fullest window of the subscription the server says the harness bills', () => {
    const use = harnessSubscriptionUse(claudeCode, limits(), NOW)
    expect(use?.provider).toBe('anthropic')
    expect(use?.fullest).toEqual({ name: 'seven_day', label: '7-Day', usedPercent: 60, resetsAt: NOW + 38 * HOUR, scoped: false })
    expect(use?.usedUp).toBeNull()
    expect(subscriptionUseShortText(use!)).toBe('60%')
  })

  it('is nothing for a harness that bills no subscription, before usage-store answers, or for one it never read', () => {
    expect(harnessSubscriptionUse(inber, limits(), NOW)).toBeNull()
    expect(harnessSubscriptionUse(claudeCode, null, NOW)).toBeNull()
    expect(harnessSubscriptionUse(harness('devin', 'devin'), limits(), NOW)).toBeNull()
    expect(harnessSubscriptionUse(undefined, limits(), NOW)).toBeNull()
  })

  it('is used up at 100% in a fresh snapshot', () => {
    const use = harnessSubscriptionUse(codex, limits(), NOW)
    expect(use?.usedUp?.name).toBe('weekly')
    expect(whySubscriptionIsUsedUp('Codex', use, NOW)).toBe("Codex's Weekly limit is used up (100%); resets in 2d 2h")
  })

  it('is not used up when the snapshot is stale, which says nothing about now', () => {
    const stale = limits({ codex: { ...limits().codex!, stale_after: NOW - 1 } })
    const use = harnessSubscriptionUse(codex, stale, NOW)
    expect(use?.stale).toBe(true)
    expect(use?.usedUp).toBeNull()
    expect(subscriptionUseShortText(use!)).toBe('100%?')
  })

  it('leaves out a window that has reset since the snapshot', () => {
    const reset = limits({ codex: { ...limits().codex!, windows: { weekly: { used_percent: 100, resets_at: NOW - 60 } } } })
    const use = harnessSubscriptionUse(codex, reset, NOW)
    expect(use?.fullest).toBeNull()
    expect(use?.usedUp).toBeNull()
    expect(subscriptionUseShortText(use!)).toBeNull()
  })

  it('colors by the fullest window: used up, then from 80% and 50%, and never a stale one', () => {
    expect(subscriptionUseLevel(harnessSubscriptionUse(claudeCode, limits(), NOW)!)).toBe('medium')
    expect(subscriptionUseLevel(harnessSubscriptionUse(codex, limits(), NOW)!)).toBe('used-up')
    const stale = limits({ codex: { ...limits().codex!, stale_after: NOW - 1 } })
    expect(subscriptionUseLevel(harnessSubscriptionUse(codex, stale, NOW)!)).toBe('stale')
  })

  it('describes every open window, fullest first', () => {
    expect(subscriptionUseDescription(harnessSubscriptionUse(claudeCode, limits(), NOW)!, NOW))
      .toBe('anthropic: 7-Day 60% used, resets in 1d 14h; 5-Hour 20% used, resets in 2h')
  })
})

describe('the New session menu and subscription limits', () => {
  const instances = [
    { id: 'cc', harness_type: 'claude_code', name: 'server/cc', machine_id: 'm_server', enabled: true },
    { id: 'cx', harness_type: 'codex', name: 'server/codex', machine_id: 'm_server', enabled: true },
    { id: 'in', harness_type: 'inber', name: 'server/inber', machine_id: 'm_server', enabled: true },
  ] as Instance[]
  const has = [{ machine_id: 'm_server', harnesses: ['claude_code', 'codex', 'inber'], harnesses_known: true }] as unknown as MachineHarnesses[]
  const rows = (answer: LimitsResponse | null, machineHarnesses: MachineHarnesses[] = has) => newSessionHarnessRows({
    machine: { id: 'm_server', name: 'server' },
    instances,
    harnesses: [claudeCode, codex, inber],
    machineHarnesses,
    limits: answer,
    nowSeconds: NOW,
  })

  it('dims a harness whose subscription is used up, and carries the use of every row', () => {
    const [cc, cx, inb] = rows(limits())
    expect(cc.start).toEqual({ kind: 'instance', instanceId: 'cc' })
    expect(cc.use?.fullest?.usedPercent).toBe(60)
    expect(cx.start).toBeNull()
    expect(cx.whyNot).toBe("codex's Weekly limit is used up (100%); resets in 2d 2h")
    expect(inb.start).toEqual({ kind: 'instance', instanceId: 'in' })
    expect(inb.use).toBeNull()
  })

  it('dims nothing for limits when usage-store has not answered', () => {
    expect(rows(null).every(row => row.start !== null)).toBe(true)
  })

  it('says the machine is off before it says the subscription is used up', () => {
    const off = [{ ...has[0], runner_connected: false }] as unknown as MachineHarnesses[]
    expect(rows(limits(), off)[1].whyNot).toBe('server is not connected')
  })
})

describe("the Usage page's reset line", () => {
  // 2026-12-14T20:00:00Z, a Monday noon in Pacific time.
  const resetsAt = 1_797_278_400
  const pacific = 'America/Los_Angeles'

  it('names the weekday, date and clock time in the given time zone', () => {
    expect(formatLocalDateTime(resetsAt, pacific)).toBe('Mon Dec 14, 12:00 PM')
    expect(formatLocalDateTime(resetsAt, 'UTC')).toBe('Mon Dec 14, 8:00 PM')
  })

  it('says when the window resets and how long until then', () => {
    const nowMs = (resetsAt - (35 * HOUR + 20 * 60)) * 1000
    expect(limitResetText({ resets_at: resetsAt, used_percent: 71 }, nowMs, pacific))
      .toBe('resets Mon Dec 14, 12:00 PM · in 1d 11h')
  })

  it('keeps saying a window that already reset belongs to an old snapshot', () => {
    const nowMs = (resetsAt + 2 * HOUR) * 1000
    expect(limitResetText({ resets_at: resetsAt, used_percent: 120 }, nowMs, pacific))
      .toBe('reset 2h ago (was 100%); no snapshot since')
  })

  it('says nothing for a window with no reset time', () => {
    expect(limitResetText({ used_percent: 40 }, Date.now(), pacific)).toBeNull()
  })
})

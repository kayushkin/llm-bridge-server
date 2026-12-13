// Subscription limits: how much of each subscription's windows is used, as
// usage-store answers GET {usageBasePath}/limits, and what that means for the
// harness that bills it. The Usage page draws every window; the New session
// menu puts the fullest window beside each harness and dims a harness whose
// subscription is used up.
//
// Which subscription a harness bills is the server's answer, HarnessInfo's
// `usage_provider`. Nothing here maps harness names to providers.

import type { HarnessInfo } from './types'

export interface LimitWindow {
  used_percent: number
  window_minutes?: number
  resets_at?: number // unix seconds
  // A window counted in units (Devin's ACUs per billing cycle).
  used?: number
  limit?: number
  unit?: string
  // A window that limits only part of the subscription (Anthropic's weekly
  // limit on one model). It full does not use the subscription up.
  scope?: LimitScope
}

/** The part of a subscription one window limits, as the provider names it.
 *  `model_label` is for display only. */
export interface LimitScope {
  kind: string
  model_id?: string
  model_label?: string
}

export interface ProviderLimits {
  provider: string
  plan_type?: string
  tier?: string
  windows: Record<string, LimitWindow>
  snapshot_at: number
  source: string
  stale_after?: number
  /** What the reading said about resets of the limits a person may use
   *  early (Codex's reset credits); absent when it said nothing. */
  reset_credits?: ResetCredits
}

/** A reading's reset credits. `credits` is null when the provider sent only
 *  the count, and may hold fewer than `available_count`. */
export interface ResetCredits {
  available_count: number
  credits: ResetCredit[] | null
}

/** One reset credit as the provider describes it. `id` is the provider's own
 *  id, the one a use names; `title` and `description` are display text. Times
 *  are unix seconds; no `expires_at` means it does not expire. */
export interface ResetCredit {
  id: string
  reset_type: string
  status: string
  granted_at: number
  expires_at?: number
  title?: string
  description?: string
}

/** usage-store's answer, by provider. A provider it has never read is null. */
export type LimitsResponse = Record<string, ProviderLimits | null>

export const WINDOW_LABELS: Readonly<Record<string, string>> = {
  five_hour: '5-Hour',
  seven_day: '7-Day',
  seven_day_oauth_apps: '7-Day OAuth Apps',
  seven_day_opus: '7-Day Opus',
  seven_day_sonnet: '7-Day Sonnet',
  seven_day_cowork: '7-Day Cowork',
  weekly: 'Weekly',
  weekly_scoped: '7-Day',
  extra_usage: 'Extra Usage',
  cycle: 'Billing cycle',
}

export function windowLabel(windowName: string): string {
  return WINDOW_LABELS[windowName] ?? windowName
}

/** A window's label: a scoped one is its kind's label and what it covers,
 *  `7-Day · Fable`. */
export function limitWindowLabel(windowName: string, window: Pick<LimitWindow, 'scope'>): string {
  const scope = window.scope
  if (!scope) return windowLabel(windowName)
  const covers = scope.model_label || scope.model_id
  return covers ? `${windowLabel(scope.kind)} · ${covers}` : windowLabel(scope.kind)
}

/** A span of time in the largest two units: `45m`, `3h 20m`, `2d 4h`. */
export function formatSpan(diffMs: number): string {
  const mins = Math.floor(diffMs / 60000)
  if (mins < 60) return `${mins}m`
  const hrs = Math.floor(mins / 60)
  const remMins = mins % 60
  if (hrs < 24) return remMins > 0 ? `${hrs}h ${remMins}m` : `${hrs}h`
  const days = Math.floor(hrs / 24)
  const remHrs = hrs % 24
  return remHrs > 0 ? `${days}d ${remHrs}h` : `${days}d`
}

/** A time as its weekday, date and clock time in the reader's own time zone,
 *  `Mon Dec 14, 12:00 PM`: when a window resets, or when a reset credit was
 *  granted or expires. `timeZone` is for tests; the page leaves it to the
 *  browser. */
export function formatLocalDateTime(unixSeconds: number, timeZone?: string): string {
  const parts = new Intl.DateTimeFormat('en-US', {
    weekday: 'short', month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit', timeZone,
  }).formatToParts(new Date(unixSeconds * 1000))
  const part = (type: Intl.DateTimeFormatPartTypes) => parts.find(p => p.type === type)?.value ?? ''
  return `${part('weekday')} ${part('month')} ${part('day')}, ${part('hour')}:${part('minute')} ${part('dayPeriod')}`
}

/** What the Usage page says under a window's bar about its reset: when it
 *  resets and how long until then, or, when the snapshot predates the reset,
 *  that its percentage belongs to a window that is over. */
export function limitResetText(
  window: Pick<LimitWindow, 'resets_at' | 'used_percent'>,
  nowMs: number,
  timeZone?: string,
): string | null {
  if (window.resets_at == null) return null
  const untilResetMs = window.resets_at * 1000 - nowMs
  if (untilResetMs <= 0) {
    const percent = Math.min(window.used_percent, 100).toFixed(0)
    return `reset ${formatSpan(-untilResetMs)} ago (was ${percent}%); no snapshot since`
  }
  return `resets ${formatLocalDateTime(window.resets_at, timeZone)} · in ${formatSpan(untilResetMs)}`
}

/** Whether the snapshot is too old to say anything about now. */
export function limitsAreStale(limits: Pick<ProviderLimits, 'stale_after'>, nowSeconds: number): boolean {
  return limits.stale_after != null && nowSeconds > limits.stale_after
}

/** Whether the window the snapshot measured has reset since. Its percentage
 *  then describes a window that is over, and says nothing about this one. */
export function windowHasEnded(window: Pick<LimitWindow, 'resets_at'>, nowSeconds: number): boolean {
  return window.resets_at != null && window.resets_at <= nowSeconds
}

/** One window of a harness's subscription, as the menu tells it. `scoped` is
 *  a window that limits only part of the subscription. */
export interface HarnessLimitWindow {
  name: string
  label: string
  usedPercent: number
  resetsAt: number | null
  scoped: boolean
}

/** How much of a harness's subscription is used.
 *
 *  `fullest` is the window with the highest use among those that have not
 *  reset since the snapshot and cover the whole subscription: the one that
 *  runs out first. `usedUp` is that window when it is at 100% or more and the
 *  snapshot is fresh, the rule the one-shot router skips a subscription by. A
 *  scoped window (one model's weekly limit) is listed in `windows` but never
 *  `fullest`, as the router never skips for one. A stale snapshot never dims a
 *  harness, since it no longer says what is left. */
export interface HarnessSubscriptionUse {
  provider: string
  fullest: HarnessLimitWindow | null
  windows: HarnessLimitWindow[]
  stale: boolean
  snapshotAt: number
  usedUp: HarnessLimitWindow | null
}

/** The use of the subscription `harness` bills, or null when it bills none,
 *  usage-store has not answered, or it has never read that subscription. */
export function harnessSubscriptionUse(
  harness: Pick<HarnessInfo, 'usage_provider'> | undefined,
  limits: LimitsResponse | null,
  nowSeconds: number,
): HarnessSubscriptionUse | null {
  const provider = harness?.usage_provider
  if (!provider || !limits) return null
  const snapshot = limits[provider]
  if (!snapshot) return null
  const windows: HarnessLimitWindow[] = Object.entries(snapshot.windows)
    .filter(([, window]) => !windowHasEnded(window, nowSeconds))
    .map(([name, window]) => ({
      name,
      label: limitWindowLabel(name, window),
      usedPercent: window.used_percent,
      resetsAt: window.resets_at ?? null,
      scoped: window.scope != null,
    }))
    .sort((a, b) => b.usedPercent - a.usedPercent || a.name.localeCompare(b.name))
  const fullest = windows.find(window => !window.scoped) ?? null
  const stale = limitsAreStale(snapshot, nowSeconds)
  const usedUp = !stale && fullest !== null && fullest.usedPercent >= 100 ? fullest : null
  return { provider, fullest, windows, stale, snapshotAt: snapshot.snapshot_at, usedUp }
}

/** The fullest window's use, for the row: `60%`, or `60%?` when stale. */
export function subscriptionUseShortText(use: HarnessSubscriptionUse): string | null {
  if (!use.fullest) return null
  return `${Math.round(use.fullest.usedPercent)}%${use.stale ? '?' : ''}`
}

/** Every window's use and reset, for the row's tooltip. */
export function subscriptionUseDescription(use: HarnessSubscriptionUse, nowSeconds: number): string {
  if (use.windows.length === 0) return `No ${use.provider} limit window is open now`
  const parts = use.windows.map(window => {
    const reset = window.resetsAt === null ? '' : `, resets in ${formatSpan((window.resetsAt - nowSeconds) * 1000)}`
    return `${window.label} ${Math.round(window.usedPercent)}% used${reset}`
  })
  const age = use.stale ? ` (stale: read ${formatSpan((nowSeconds - use.snapshotAt) * 1000)} ago)` : ''
  return `${use.provider}: ${parts.join('; ')}${age}`
}

/** Why a harness cannot start for its subscription, or null. */
export function whySubscriptionIsUsedUp(label: string, use: HarnessSubscriptionUse | null, nowSeconds: number): string | null {
  if (!use?.usedUp) return null
  const window = use.usedUp
  const reset = window.resetsAt === null ? '' : `; resets in ${formatSpan((window.resetsAt - nowSeconds) * 1000)}`
  return `${label}'s ${window.label} limit is used up (${Math.round(window.usedPercent)}%)${reset}`
}

/** How full the fullest window is, for the row's color: `used-up` at 100% in
 *  a fresh snapshot, `high` from 80%, `medium` from 50%, `low` below, and
 *  `stale` for a snapshot too old to color. The Usage page's bars use the
 *  same 50 and 80. */
export type SubscriptionUseLevel = 'used-up' | 'high' | 'medium' | 'low' | 'stale'

export function subscriptionUseLevel(use: HarnessSubscriptionUse): SubscriptionUseLevel | null {
  if (!use.fullest) return null
  if (use.stale) return 'stale'
  if (use.usedUp) return 'used-up'
  if (use.fullest.usedPercent >= 80) return 'high'
  if (use.fullest.usedPercent >= 50) return 'medium'
  return 'low'
}

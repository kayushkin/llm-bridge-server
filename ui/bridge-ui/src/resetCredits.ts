// Reset credits: resets of a subscription's limits the provider grants, which
// a person may use before the windows reset by themselves (Codex's rate-limit
// reset credits). The Usage page shows them in the provider's card and uses
// one through usage-store's POST {usageBasePath}/reset-credit-uses, which
// records every try before it asks the provider. Using one is for good, so the
// page asks first, and a try that got no answer is only ever retried with its
// own key, never started afresh.

import { readableErrorBody } from '@kayushkin/chat-core'
import { formatLocalDateTime, formatSpan, type ResetCredit, type ResetCredits } from './subscriptionLimits'

/** One try to use a reset credit, as usage-store records it. `outcome` is the
 *  provider's own word; `error` says why no answer came. */
export interface ResetCreditUse {
  id: number
  provider: string
  credit_id: string
  credit_title?: string
  idempotency_key: string
  retry_of_id?: number
  requested_by_principal_id: string
  requested_at: number
  state: 'running' | 'answered' | 'failed' | 'interrupted'
  outcome?: string
  error?: string
  finished_at?: number
}

/** The credit's status that may be used. */
export const RESET_CREDIT_AVAILABLE = 'available'

/** What each outcome Codex answers means, in its own schema's words. An
 *  outcome not here is shown as the word alone. */
export const RESET_CREDIT_OUTCOME_MEANINGS: Readonly<Record<string, string>> = {
  reset: 'The credit was used, and the limit windows it covers were reset.',
  nothingToReset: 'No current limit window could be reset, so no credit was used.',
  noCredit: 'The account has no reset credit available, so nothing was used.',
  alreadyRedeemed: 'This try had already gone through: the credit was used, and the windows were reset then.',
}

export function resetCreditUsesPath(usageBasePath: string, provider: string): string {
  return `${usageBasePath}/reset-credit-uses?provider=${encodeURIComponent(provider)}`
}

export function useResetCreditPath(usageBasePath: string): string {
  return `${usageBasePath}/reset-credit-uses`
}

export function retryResetCreditUsePath(usageBasePath: string, useId: number): string {
  return `${usageBasePath}/reset-credit-uses/${useId}/retry`
}

export function useResetCreditBody(provider: string, credit: Pick<ResetCredit, 'id'>): string {
  return JSON.stringify({ provider, credit_id: credit.id })
}

/** The credits the provider listed as available, in its order. */
export function availableResetCredits(credits: ResetCredits): ResetCredit[] {
  return (credits.credits ?? []).filter(credit => credit.status === RESET_CREDIT_AVAILABLE)
}

/** The heading's count: what the provider counted, and a note when it did not
 *  list them, or listed fewer than it counted. */
export function resetCreditCountText(credits: ResetCredits): string {
  const count = credits.available_count
  const counted = count === 0 ? 'No resets available' : count === 1 ? '1 reset available' : `${count} resets available`
  if (credits.credits === null) return count === 0 ? counted : `${counted}; Codex did not say which`
  const listed = availableResetCredits(credits).length
  if (listed < count) return `${counted}; Codex listed ${listed}`
  return counted
}

/** A credit's name: its title, else its kind. */
export function resetCreditName(credit: Pick<ResetCredit, 'title' | 'reset_type'>): string {
  return credit.title?.trim() || `Reset (${credit.reset_type})`
}

/** When a credit expires, in local time with how long is left. */
export function resetCreditExpiryText(credit: Pick<ResetCredit, 'expires_at'>, nowSeconds: number, timeZone?: string): string {
  if (credit.expires_at == null) return 'does not expire'
  const when = formatLocalDateTime(credit.expires_at, timeZone)
  const left = credit.expires_at - nowSeconds
  return left > 0 ? `expires ${when} · in ${formatSpan(left * 1000)}` : `expired ${when}`
}

/** What a try came to, in a line: the provider's word with its meaning, or why
 *  no answer came. */
export function resetCreditUseResultText(use: ResetCreditUse): string {
  switch (use.state) {
    case 'running':
      return 'Waiting for Codex to answer.'
    case 'answered': {
      const meaning = RESET_CREDIT_OUTCOME_MEANINGS[use.outcome ?? '']
      return meaning ? `Codex answered ${use.outcome}. ${meaning}` : `Codex answered ${use.outcome}.`
    }
    case 'failed':
      return `Codex did not answer, so the credit may or may not have been used: ${use.error}`
    case 'interrupted':
      return `The server stopped before Codex answered, so the credit may or may not have been used: ${use.error}`
  }
}

/** Whether a try can be retried: it got no answer and no later try of the
 *  same attempt was made. */
export function resetCreditUseCanBeRetried(use: ResetCreditUse, uses: readonly ResetCreditUse[]): boolean {
  if (use.state !== 'failed' && use.state !== 'interrupted') return false
  return !uses.some(other => other.retry_of_id === use.id)
}

/** The server's refusal as text: its coded error's message, a plain error
 *  string, or the status and body as they came. */
export function resetCreditRefusalText(status: number, bodyText: string): string {
  try {
    const parsed = JSON.parse(bodyText) as { error?: unknown }
    if (typeof parsed.error === 'string') return parsed.error
    if (parsed.error && typeof parsed.error === 'object') {
      const coded = parsed.error as { code?: unknown; message?: unknown }
      if (typeof coded.message === 'string') {
        return typeof coded.code === 'string' ? `${coded.message} (${coded.code})` : coded.message
      }
    }
  } catch { /* not JSON: show it as it came */ }
  const words = readableErrorBody(bodyText)
  return `The server answered ${status}${words ? `: ${words}` : '.'}`
}

/** The try a 502 carries beside its error, so the page can offer its retry. */
export function useInRefusal(bodyText: string): ResetCreditUse | null {
  try {
    const parsed = JSON.parse(bodyText) as { use?: ResetCreditUse }
    return parsed.use && typeof parsed.use.id === 'number' ? parsed.use : null
  } catch {
    return null
  }
}

import { describe, expect, it } from 'vitest'
import type { ResetCredit, ResetCredits } from '../src/subscriptionLimits'
import {
  availableResetCredits,
  resetCreditCountText,
  resetCreditExpiryText,
  resetCreditName,
  resetCreditRefusalText,
  resetCreditUseCanBeRetried,
  resetCreditUseResultText,
  resetCreditUsesPath,
  retryResetCreditUsePath,
  useInRefusal,
  useResetCreditBody,
  useResetCreditPath,
  type ResetCreditUse,
} from '../src/resetCredits'

// 2026-12-26T05:52:00Z, which is 9:52 PM on Friday, December 25 in Pacific time.
const expiresAt = Date.UTC(2026, 11, 26, 5, 52) / 1000
const grantedAt = Date.UTC(2026, 10, 25, 18, 0) / 1000

const credit: ResetCredit = {
  id: 'credit_made_up_1',
  reset_type: 'codexRateLimits',
  status: 'available',
  granted_at: grantedAt,
  expires_at: expiresAt,
  title: 'Full reset',
  description: 'Resets your usage limits.',
}

function use(overrides: Partial<ResetCreditUse>): ResetCreditUse {
  return {
    id: 1,
    provider: 'codex',
    credit_id: credit.id,
    credit_title: credit.title,
    idempotency_key: 'key-1',
    requested_by_principal_id: 'principal_000001',
    requested_at: grantedAt,
    state: 'answered',
    ...overrides,
  }
}

describe('reset credit paths and body', () => {
  it('builds the routes under the usage base path', () => {
    expect(resetCreditUsesPath('/api/bridge/usage/api/usage', 'codex')).toBe('/api/bridge/usage/api/usage/reset-credit-uses?provider=codex')
    expect(useResetCreditPath('/u')).toBe('/u/reset-credit-uses')
    expect(retryResetCreditUsePath('/u', 7)).toBe('/u/reset-credit-uses/7/retry')
  })

  it('sends only the provider and the credit id', () => {
    expect(JSON.parse(useResetCreditBody('codex', credit))).toEqual({ provider: 'codex', credit_id: 'credit_made_up_1' })
  })
})

describe('resetCreditCountText', () => {
  it('counts what the provider counted', () => {
    const one: ResetCredits = { available_count: 1, credits: [credit] }
    expect(resetCreditCountText(one)).toBe('1 reset available')
    expect(resetCreditCountText({ available_count: 2, credits: [credit, { ...credit, id: 'b' }] })).toBe('2 resets available')
    expect(resetCreditCountText({ available_count: 0, credits: [] })).toBe('No resets available')
  })

  it('says when the provider gave a count and no list', () => {
    expect(resetCreditCountText({ available_count: 1, credits: null })).toBe('1 reset available; Codex did not say which')
    expect(resetCreditCountText({ available_count: 0, credits: null })).toBe('No resets available')
  })

  it('says when the list is shorter than the count', () => {
    expect(resetCreditCountText({ available_count: 3, credits: [credit] })).toBe('3 resets available; Codex listed 1')
  })

  it('counts only available credits as listed', () => {
    const redeemed = { ...credit, id: 'r', status: 'redeemed' }
    expect(availableResetCredits({ available_count: 1, credits: [redeemed, credit] })).toEqual([credit])
    expect(availableResetCredits({ available_count: 1, credits: null })).toEqual([])
  })
})

describe('resetCreditName', () => {
  it('uses the title, else the kind', () => {
    expect(resetCreditName(credit)).toBe('Full reset')
    expect(resetCreditName({ reset_type: 'codexRateLimits' })).toBe('Reset (codexRateLimits)')
    expect(resetCreditName({ reset_type: 'codexRateLimits', title: '  ' })).toBe('Reset (codexRateLimits)')
  })
})

describe('expiry in local time', () => {
  it('says when it expires in local time and how long is left, or that it has passed', () => {
    const tenDaysBefore = expiresAt - 10 * 86400 - 3 * 3600
    expect(resetCreditExpiryText(credit, tenDaysBefore, 'America/Los_Angeles')).toBe('expires Fri Dec 25, 9:52 PM · in 10d 3h')
    expect(resetCreditExpiryText(credit, tenDaysBefore, 'UTC')).toBe('expires Sat Dec 26, 5:52 AM · in 10d 3h')
    expect(resetCreditExpiryText(credit, expiresAt + 60, 'America/Los_Angeles')).toBe('expired Fri Dec 25, 9:52 PM')
  })

  it('says a credit with no expiry does not expire', () => {
    expect(resetCreditExpiryText({}, expiresAt)).toBe('does not expire')
  })
})

describe('resetCreditUseResultText', () => {
  it('shows the provider word as it came, with its meaning', () => {
    expect(resetCreditUseResultText(use({ outcome: 'reset' }))).toBe(
      'Codex answered reset. The credit was used, and the limit windows it covers were reset.')
    expect(resetCreditUseResultText(use({ outcome: 'nothingToReset' }))).toContain('Codex answered nothingToReset.')
  })

  it('shows an outcome it does not know as the word alone', () => {
    expect(resetCreditUseResultText(use({ outcome: 'somethingNew' }))).toBe('Codex answered somethingNew.')
  })

  it('says an unanswered try may or may not have used the credit', () => {
    expect(resetCreditUseResultText(use({ state: 'failed', error: 'codex exited' }))).toBe(
      'Codex did not answer, so the credit may or may not have been used: codex exited')
    expect(resetCreditUseResultText(use({ state: 'interrupted', error: 'the server restarted' }))).toContain('may or may not')
    expect(resetCreditUseResultText(use({ state: 'running' }))).toBe('Waiting for Codex to answer.')
  })
})

describe('resetCreditUseCanBeRetried', () => {
  it('offers a retry only for an unanswered try with no later try', () => {
    const failed = use({ id: 1, state: 'failed', error: 'x' })
    expect(resetCreditUseCanBeRetried(failed, [failed])).toBe(true)
    const retry = use({ id: 2, retry_of_id: 1, state: 'answered', outcome: 'alreadyRedeemed' })
    expect(resetCreditUseCanBeRetried(failed, [retry, failed])).toBe(false)
    expect(resetCreditUseCanBeRetried(use({ state: 'interrupted', error: 'x' }), [])).toBe(true)
    expect(resetCreditUseCanBeRetried(use({ state: 'answered', outcome: 'reset' }), [])).toBe(false)
    expect(resetCreditUseCanBeRetried(use({ state: 'running' }), [])).toBe(false)
  })
})

describe('refusals', () => {
  it('reads the coded error the server writes', () => {
    const body = JSON.stringify({ error: { code: 'reset_credit_not_available', message: 'Codex lists it as redeemed' } })
    expect(resetCreditRefusalText(409, body)).toBe('Codex lists it as redeemed (reset_credit_not_available)')
  })

  it('reads a plain error string', () => {
    expect(resetCreditRefusalText(403, JSON.stringify({ error: 'nope' }))).toBe('nope')
  })

  it('shows a body that is not JSON as it came', () => {
    expect(resetCreditRefusalText(502, 'llm-bridge unavailable\n')).toBe('The server answered 502: llm-bridge unavailable')
    expect(resetCreditRefusalText(500, '')).toBe('The server answered 500.')
  })

  it('takes the try out of an unanswered 502', () => {
    const failed = use({ id: 4, state: 'failed', error: 'timeout' })
    const body = JSON.stringify({ error: { code: 'reset_credit_use_unanswered', message: 'm' }, use: failed })
    expect(useInRefusal(body)).toEqual(failed)
    expect(useInRefusal(JSON.stringify({ error: { code: 'x', message: 'm' } }))).toBeNull()
    expect(useInRefusal('not json')).toBeNull()
  })
})

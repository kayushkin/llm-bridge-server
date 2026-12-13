import { useCallback, useEffect, useState } from 'react'
import { useBridgeConfig } from '../context'
import { tooltip } from '../tooltip'
import { formatLocalDateTime, type ProviderLimits, type ResetCredit, type ResetCredits } from '../subscriptionLimits'
import {
  RESET_CREDIT_AVAILABLE,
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
} from '../resetCredits'

/** What POST …/reset-credit-uses and its retry answer on success. */
interface ResetCreditUseAnswer {
  use: ResetCreditUse
  limits?: ProviderLimits
  limits_read_error?: string
}

/** What the person is about to confirm: a first use of a credit, or asking
 *  again about a try that got no answer. */
type PendingTry = { kind: 'use'; credit: ResetCredit } | { kind: 'retry'; use: ResetCreditUse }

/** What the last press came to, shown under the credits. `outcome` is the
 *  provider's own word, when it gave one. */
interface PressResult {
  text: string
  outcome?: string
  failed: boolean
}

function pendingKey(pending: PendingTry): string {
  return pending.kind === 'use' ? `use:${pending.credit.id}` : `retry:${pending.use.id}`
}

/** A provider's reset credits in its Usage card: how many, each one's name and
 *  expiry in local time, a Use button that asks first, and the tries made. */
export function ResetCreditsPanel({ provider, providerLabel, credits, onLimitsRead }: {
  provider: string
  providerLabel: string
  credits: ResetCredits
  onLimitsRead: (limits: ProviderLimits) => void
}) {
  const { fetch: apiFetch, usageBasePath } = useBridgeConfig()
  const [uses, setUses] = useState<ResetCreditUse[] | null>(null)
  const [usesError, setUsesError] = useState<string | null>(null)
  const [confirming, setConfirming] = useState<PendingTry | null>(null)
  const [asking, setAsking] = useState(false)
  const [result, setResult] = useState<PressResult | null>(null)
  const [limitsNote, setLimitsNote] = useState<string | null>(null)
  const nowSeconds = Date.now() / 1000

  const fetchUses = useCallback(async () => {
    if (!usageBasePath) return
    try {
      const res = await apiFetch(resetCreditUsesPath(usageBasePath, provider))
      const text = await res.text()
      if (!res.ok) { setUsesError(`Reading the tries failed: ${resetCreditRefusalText(res.status, text)}`); return }
      setUses(JSON.parse(text) as ResetCreditUse[])
      setUsesError(null)
    } catch (err) {
      setUsesError(`Reading the tries failed: ${err instanceof Error ? err.message : String(err)}`)
    }
  }, [apiFetch, provider, usageBasePath])

  useEffect(() => { void fetchUses() }, [fetchUses])

  const ask = useCallback(async (pending: PendingTry) => {
    if (!usageBasePath) return
    setAsking(true)
    setResult(null)
    setLimitsNote(null)
    try {
      const res = pending.kind === 'use'
        ? await apiFetch(useResetCreditPath(usageBasePath), {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: useResetCreditBody(provider, pending.credit),
        })
        : await apiFetch(retryResetCreditUsePath(usageBasePath, pending.use.id), { method: 'POST' })
      const text = await res.text()
      if (res.ok) {
        const answer = JSON.parse(text) as ResetCreditUseAnswer
        setResult({ text: resetCreditUseResultText(answer.use), outcome: answer.use.outcome, failed: false })
        if (answer.limits) onLimitsRead(answer.limits)
        if (answer.limits_read_error) setLimitsNote(answer.limits_read_error)
      } else {
        const unanswered = useInRefusal(text)
        setResult({
          text: unanswered ? resetCreditUseResultText(unanswered) : resetCreditRefusalText(res.status, text),
          failed: true,
        })
      }
    } catch (err) {
      setResult({
        text: `No answer came from the server (${err instanceof Error ? err.message : String(err)}), so the credit may or may not have been used. The tries below show what the server recorded.`,
        failed: true,
      })
    } finally {
      setAsking(false)
      setConfirming(null)
      void fetchUses()
    }
  }, [apiFetch, fetchUses, onLimitsRead, provider, usageBasePath])

  const listed = credits.credits ?? []
  const retryable = (uses ?? []).filter(use => resetCreditUseCanBeRetried(use, uses ?? []))

  const confirmBox = (pending: PendingTry) => (
    <div className="bu-reset-credit-confirm" role="alertdialog" aria-label="Confirm using a reset credit">
      {pending.kind === 'use' ? (
        <p>
          Using <strong>{resetCreditName(pending.credit)}</strong> asks {providerLabel} to reset the limit windows now.
          This is permanent: a used credit is gone and cannot be given back, even if your windows were nearly reset already.
        </p>
      ) : (
        <p>
          This asks {providerLabel} again about try {pending.use.id}, with the same key. If that try used the credit,
          {' '}{providerLabel} says so and nothing more is used. If it did not, this uses the credit now, and that is permanent.
        </p>
      )}
      <div className="bu-reset-credit-actions">
        <button type="button" className="bu-reset-credit-danger" disabled={asking} onClick={() => void ask(pending)}>
          {asking ? `Asking ${providerLabel}…` : pending.kind === 'use' ? 'Use it now' : 'Ask again'}
        </button>
        <button type="button" disabled={asking} onClick={() => setConfirming(null)}>Cancel</button>
      </div>
    </div>
  )

  return (
    <div className="bu-reset-credits">
      <div className="bu-reset-credits-header">{resetCreditCountText(credits)}</div>
      {listed.map(credit => {
        const pending: PendingTry = { kind: 'use', credit }
        const isConfirming = confirming !== null && pendingKey(confirming) === pendingKey(pending)
        return (
          <div key={credit.id} className="bu-reset-credit">
            <div className="bu-reset-credit-row">
              <span className="bu-reset-credit-name" {...tooltip(`${providerLabel}'s id for this credit: ${credit.id}`)}>{resetCreditName(credit)}</span>
              <span className="bu-reset-credit-expiry">{resetCreditExpiryText(credit, nowSeconds)}</span>
              {credit.status === RESET_CREDIT_AVAILABLE ? (
                !isConfirming && (
                  <button type="button" className="bu-reset-credit-use" disabled={asking || confirming !== null}
                    onClick={() => { setResult(null); setConfirming(pending) }}>
                    Use…
                  </button>
                )
              ) : (
                <span className="bu-reset-credit-status">{credit.status}</span>
              )}
            </div>
            {credit.description && <div className="bu-reset-credit-detail">{credit.description}</div>}
            <div className="bu-reset-credit-detail">granted {formatLocalDateTime(credit.granted_at)}</div>
            {isConfirming && confirmBox(pending)}
          </div>
        )
      })}
      {result && (
        <div className={result.failed ? 'bu-reset-credit-result bu-reset-credit-result-failed' : 'bu-reset-credit-result'} role="status">
          {result.outcome && <code className="bu-reset-credit-outcome">{result.outcome}</code>}
          <span>{result.text}</span>
        </div>
      )}
      {limitsNote && <div className="bu-usage-error" role="alert">{limitsNote}</div>}
      {retryable.map(use => {
        const pending: PendingTry = { kind: 'retry', use }
        const isConfirming = confirming !== null && pendingKey(confirming) === pendingKey(pending)
        return (
          <div key={use.id} className="bu-reset-credit-unanswered">
            <span>Try {use.id} ({use.credit_title || use.credit_id}): {resetCreditUseResultText(use)}</span>
            {!isConfirming && (
              <button type="button" disabled={asking || confirming !== null} onClick={() => { setResult(null); setConfirming(pending) }}>
                Ask again…
              </button>
            )}
            {isConfirming && confirmBox(pending)}
          </div>
        )
      })}
      {usesError && <div className="bu-usage-error" role="alert">{usesError}</div>}
      {uses && uses.length > 0 && (
        <details className="bu-reset-credit-uses">
          <summary>Tries ({uses.length})</summary>
          <ul>
            {uses.map(use => (
              <li key={use.id}>
                <span className="bu-reset-credit-detail">
                  {formatLocalDateTime(use.requested_at)} · try {use.id}{use.retry_of_id != null ? `, again for try ${use.retry_of_id}` : ''}
                  {' '}· {use.credit_title || use.credit_id} · by {use.requested_by_principal_id}
                </span>
                <span>{resetCreditUseResultText(use)}</span>
              </li>
            ))}
          </ul>
        </details>
      )}
    </div>
  )
}

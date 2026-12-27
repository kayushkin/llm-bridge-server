import { useRef, useState } from 'react'
import type { CSSProperties } from 'react'
import { formatCost } from '../../utils'
import type { SessionWeeklyShare } from '@kayushkin/usage-types'
import { formatWeeklyShare, weeklySessionPercent } from '../../sessionWeeklyShare'
import { formatLocalDateTime } from '../../subscriptionLimits'
import { tooltip } from '../../tooltip'
import { autoCompactNotch, contextTokenCount, contextUsageLine, shortMoney } from '../../sessionHeader'
import { acuText, usageCostNote, usageCostOf, usdText } from '../../usageCost'
import {
  CeilingEditor,
  CeilingPanelRows,
  ceilingTone,
  mapEntriesSortedDesc,
  type CeilingEditorProps,
  type CostAggregate,
  type SpendCeiling,
} from './CostBreakdown'
import { HeaderIcon } from './HeaderIcon'
import { ContextRing } from './SessionSettings'
import { useCloseOnOutsideOrEscape, useHeightLeftInWindow, usePopupKeptInsideHeader } from './useHeaderPopup'
import styles from './Chat.module.css'

/** The context ring and cost open the same breakdown. Subscription sessions
 *  show the API price and estimated share of a weekly allowance. A ceiling
 *  always shows the pair the server uses to stop the session. */
export function SessionUsage({
  tokens,
  limit,
  pct,
  autoCompactThresholdTokens,
  cost,
  subscriptionProvider,
  weeklyShare,
  usdPerAcu = 0,
  showCost,
  ceiling,
  ceilingEditor,
  compact,
}: {
  tokens: number
  limit: number
  pct: number
  /** Where the harness compacts by itself, in tokens, when the session reports it.
   *  Absent, no notch is drawn; see `autoCompactNotch`. */
  autoCompactThresholdTokens?: number
  cost: CostAggregate
  subscriptionProvider?: string
  weeklyShare?: SessionWeeklyShare | null
  /** Price per ACU from `usage.devin.usd_per_acu`; 0 leaves ACUs unconverted. */
  usdPerAcu?: number
  /** False until there is spend, a ceiling or a loaded session to show spend for. */
  showCost: boolean
  ceiling?: SpendCeiling
  ceilingEditor?: CeilingEditorProps
  /** Absent for a session that cannot be compacted. */
  compact?: { run: () => void; running: boolean }
}) {
  const [open, setOpen] = useState(false)
  const wrapRef = useRef<HTMLSpanElement | null>(null)
  const panelRef = useRef<HTMLDivElement | null>(null)
  useCloseOnOutsideOrEscape(wrapRef, open, () => setOpen(false))
  const heightLeft = useHeightLeftInWindow(panelRef, open)
  const shiftLeft = usePopupKeptInsideHeader(panelRef, open)

  const hasContext = tokens > 0 && limit > 0
  const notch = autoCompactNotch(autoCompactThresholdTokens, limit)
  if (!hasContext && !showCost && !compact) return null

  const reportedAcu = cost.totalAcu ?? 0
  const resolved = usageCostOf(cost.totalUsd, reportedAcu, usdPerAcu)
  const showAcuOnly = !ceiling && resolved.usd === 0 && resolved.acu > 0
  const spendSummary = resolved.usdConverted > 0
    ? `≈${formatCost(resolved.usd)} (${acuText(resolved.acu)} at ${usdText(usdPerAcu)} per ACU)`
    : showAcuOnly
      ? `${acuText(resolved.acu)} (no price per ACU is set)`
      : formatCost(resolved.usd)

  const tone = ceiling ? ceilingTone(ceiling.spendUSD, ceiling.maxBudgetUSD) : ''
  const costClass = ceiling ? ` bc-cost-ceiling${tone ? ` bc-cost-ceiling-${tone}` : ''}` : ''
  const showApiPrice = Boolean(subscriptionProvider || weeklyShare) && reportedAcu === 0
  const share = weeklyShare ? weeklySessionPercent(weeklyShare, resolved.usd) : null
  const shareText = share?.total != null ? formatWeeklyShare(share.total) : null
  const apiName = `API equivalent ${spendSummary}${shareText ? `, ${shareText} of a weekly allowance for this session` : ''}`
  const costTitle = ceiling
    ? `${formatCost(ceiling.spendUSD)} spent of this session's ${formatCost(ceiling.maxBudgetUSD)} ceiling — bridge-server stops the session here\nclick for the breakdown`
    : `${spendSummary} spent\nclick for the breakdown`
  const costName = ceiling
    ? `Spend ${formatCost(ceiling.spendUSD)} of a ${formatCost(ceiling.maxBudgetUSD)} ceiling`
    : `Spend ${spendSummary}`
  const label = showApiPrice ? (ceiling ? `${apiName}, ${costName}` : apiName) : costName
  const toggle = () => setOpen((wasOpen) => !wasOpen)

  const byModel = mapEntriesSortedDesc(cost.byModel)
  const bySource = mapEntriesSortedDesc(cost.bySource)

  return (
    <span className={`bc-header-usage ${styles.usageGroup}`} ref={wrapRef}>
      {hasContext && (
        <button
          type="button"
          className={styles.usageRingButton}
          onClick={toggle}
          aria-expanded={open}
          aria-haspopup="dialog"
          aria-label={`Context window ${pct.toFixed(0)}% full; open context and spend`}
        >
          <ContextRing tokens={tokens} limit={limit} pct={pct} autoCompactPercent={notch?.percent} />
        </button>
      )}
      {showCost && (
        <button
          type="button"
          className={`bc-cost bc-cost-clickable${costClass}${open ? ' bc-cost-open' : ''}`}
          onClick={toggle}
          aria-expanded={open}
          aria-haspopup="dialog"
          aria-label={`${label}, open context and spend`}
          {...tooltip(showApiPrice ? `${label}\nOpen the breakdown` : costTitle)}
        >
          {showApiPrice && (
            <span className={styles.weeklyCost}>
              <span className={styles.apiPrice}><span className={styles.apiLabel}>API </span>{formatCost(resolved.usd)}</span>
              {shareText && <span className={styles.weeklyShare}>{shareText}<span className={styles.weekLabel}> wk</span></span>}
            </span>
          )}
          {ceiling ? (
            <>
              <ShortMoneyMark usd={ceiling.spendUSD} />
              <span className={styles.shortMoneySlash} aria-hidden>/</span>
              <ShortMoneyMark usd={ceiling.maxBudgetUSD} />
            </>
          ) : showApiPrice ? null : showAcuOnly ? (
            acuText(resolved.acu)
          ) : (
            <>
              {resolved.usdConverted > 0 && '≈'}
              <ShortMoneyMark usd={resolved.usd} />
            </>
          )}
        </button>
      )}
      {compact && (
        <button
          type="button"
          className={`${styles.iconButton} ${styles.usageCompact}`}
          onClick={compact.run}
          disabled={compact.running}
          aria-label={compact.running ? 'Compacting context' : 'Compact context'}
          title={compact.running ? 'Compacting context…' : 'Compact context'}
        >
          {compact.running ? '⏳' : <HeaderIcon name="compact" small />}
        </button>
      )}
      {open && (
        <div
          ref={panelRef}
          className={`bc-cost-panel bc-header-popup ${styles.usagePanel}`}
          role="dialog"
          aria-label="Context and spend"
          style={{
            ...(heightLeft !== undefined ? { maxHeight: heightLeft } : {}),
            ...(shiftLeft ? { transform: `translateX(${-shiftLeft}px)` } : {}),
          }}
        >
          {hasContext && (
            <div className="bc-cost-panel-group">
              <div
                className={styles.contextMeter}
                style={{ '--context-fill': `${Math.min(100, pct)}%`, ...(notch ? { '--context-notch': `${notch.percent}%` } : {}) } as CSSProperties}
                aria-hidden
              >
                <span className={styles.contextMeterFill} />
                {notch && <span className={styles.contextMeterNotch} />}
              </div>
              <div className="bc-cost-panel-row">
                <span className="bc-cost-panel-label">Context</span>
                <span className="bc-cost-panel-value" title={`${tokens.toLocaleString()} / ${limit.toLocaleString()} tokens`}>
                  {contextUsageLine(tokens, limit, pct)}
                </span>
              </div>
              {notch && (
                <div className="bc-cost-panel-row">
                  <span className="bc-cost-panel-label">Auto-compact at</span>
                  <span className="bc-cost-panel-value" title={`${notch.tokens.toLocaleString()} tokens`}>
                    {contextTokenCount(notch.tokens)} · {notch.percent.toFixed(0)}%
                  </span>
                </div>
              )}
            </div>
          )}
          {showCost && (
            <>
              <CeilingPanelRows ceiling={ceiling} />
              {ceilingEditor && <CeilingEditor {...ceilingEditor} />}
              <div className="bc-cost-panel-row bc-cost-panel-total">
                <span className="bc-cost-panel-label">{showApiPrice ? 'API equivalent' : 'API spend'}</span>
                <span className="bc-cost-panel-value">
                  {resolved.usd > 0
                    ? `${resolved.usdConverted > 0 ? '≈' : ''}${formatCost(resolved.usd)}`
                    : reportedAcu > 0
                      ? acuText(reportedAcu)
                      : formatCost(0)}
                </span>
              </div>
              {cost.includedInSessionId && (
                <div className={styles.weeklyNote}>Part of the cost of the session that started this sub-agent.</div>
              )}
              {weeklyShare && (
                <div className="bc-cost-panel-group">
                  <div className="bc-cost-panel-group-label">Weekly subscription</div>
                  <div className="bc-cost-panel-row">
                    <span className="bc-cost-panel-label">This session</span>
                    <span className="bc-cost-panel-value">{shareText ?? 'No estimate yet'}</span>
                  </div>
                  {weeklyShare.previous_usd > 0 && share?.current != null && (
                    <div className="bc-cost-panel-row bc-cost-panel-sub">
                      <span className="bc-cost-panel-label">Since the last reset</span>
                      <span className="bc-cost-panel-value">{formatWeeklyShare(share.current)}</span>
                    </div>
                  )}
                  <div className="bc-cost-panel-row">
                    <span className="bc-cost-panel-label">Account this week</span>
                    <span className="bc-cost-panel-value">{weeklyShare.account_percent}%</span>
                  </div>
                  {weeklyShare.weekly_usd != null && (
                    <div className="bc-cost-panel-row bc-cost-panel-sub">
                      <span className="bc-cost-panel-label">API price per 1%</span>
                      <span className="bc-cost-panel-value">≈{formatCost(weeklyShare.weekly_usd / 100)}</span>
                    </div>
                  )}
                  <div className={styles.weeklyNote}>
                    Resets {formatLocalDateTime(weeklyShare.resets_at)}.
                    {weeklyShare.weekly_usd == null && ' Waiting for enough usage to estimate a rate.'}
                    {weeklyShare.previous_usd > 0 && (shareText
                      ? ' Session total adds the shares from each window.'
                      : ' Some session costs lack a matching rate.')}
                  </div>
                </div>
              )}
              {showApiPrice && !weeklyShare && (
                <div className={styles.weeklyNote}>Weekly usage unavailable.</div>
              )}
              {reportedAcu > 0 && (
                <div className="bc-cost-panel-row bc-cost-panel-sub">
                  <span className="bc-cost-panel-label">ACUs</span>
                  <span className="bc-cost-panel-value" title={usageCostNote(resolved, usdPerAcu) || undefined}>
                    {usdPerAcu > 0 ? `${acuText(reportedAcu)} · ${usdText(usdPerAcu)}/ACU` : `${acuText(reportedAcu)} · no price set`}
                  </span>
                </div>
              )}
              {byModel.length > 0 && (
                <div className="bc-cost-panel-group">
                  <div className="bc-cost-panel-group-label">By model</div>
                  {byModel.map(([name, usd]) => (
                    <div key={name} className="bc-cost-panel-row">
                      <span className="bc-cost-panel-label">{name}</span>
                      <span className="bc-cost-panel-value">{formatCost(usd)}</span>
                    </div>
                  ))}
                </div>
              )}
              {bySource.length > 0 && (
                <div className="bc-cost-panel-group">
                  <div className="bc-cost-panel-group-label">By source</div>
                  {bySource.map(([name, usd]) => (
                    <div key={name} className="bc-cost-panel-row">
                      <span className="bc-cost-panel-label">{name}</span>
                      <span className="bc-cost-panel-value">{formatCost(usd)}</span>
                    </div>
                  ))}
                </div>
              )}
            </>
          )}
          {compact && (
            <button
              type="button"
              className={`bc-ctrl-btn ${styles.usageCompactNow}`}
              onClick={compact.run}
              disabled={compact.running}
            >
              <HeaderIcon name="compact" small />
              {compact.running ? 'Compacting…' : 'Compact now'}
            </button>
          )}
        </div>
      )}
    </span>
  )
}

/** A sum in its short form, with the cent sign and the k or M in their own spans so a
 *  skin can set them apart. The control it sits in says the exact sum in its own name. */
export function ShortMoneyMark({ usd }: { usd: number }) {
  const { sign, digits, unit } = shortMoney(usd)
  return (
    <span className={`bc-short-money ${styles.shortMoney}`}>
      {sign}{digits}
      {unit && (
        <span className={unit === '¢' ? `bc-short-money-cent ${styles.shortMoneyCent}` : `bc-short-money-unit ${styles.shortMoneyUnit}`}>
          {unit}
        </span>
      )}
    </span>
  )
}

import { useRef, useState } from 'react'
import type { CSSProperties } from 'react'
import { formatCost } from '../../utils'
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

/** What the session has used, as one group on the header row: the context ring, spend
 *  in its short form, and Compact. A click on the ring or on the spend opens one pop-up
 *  with the exact figures: the context window as a meter, the exact spend, the spend
 *  ceiling and its editor, spend by model and by source, and Compact now. The pop-up is
 *  where Compact lives once the header is too narrow to keep its button on the row.
 *
 *  The short form drops up to half a unit ("$12" for $12.06), so the exact sum is also
 *  in the spend's title.
 *
 *  With a ceiling, the spend reads as the pair the server compares ("$3/$10") and takes
 *  its color from that pair; see `SpendCeiling` for why it is that pair and not the
 *  itemised spend. */
export function SessionUsage({
  tokens,
  limit,
  pct,
  autoCompactThresholdTokens,
  cost,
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
  const costTitle = ceiling
    ? `${formatCost(ceiling.spendUSD)} spent of this session's ${formatCost(ceiling.maxBudgetUSD)} ceiling — bridge-server stops the session here\nclick for the breakdown`
    : `${spendSummary} spent\nclick for the breakdown`
  const costName = ceiling
    ? `Spend ${formatCost(ceiling.spendUSD)} of a ${formatCost(ceiling.maxBudgetUSD)} ceiling`
    : `Spend ${spendSummary}`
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
          aria-label={`${costName}; open context and spend`}
          title={costTitle}
        >
          {ceiling ? (
            <>
              <ShortMoneyMark usd={ceiling.spendUSD} />
              <span className={styles.shortMoneySlash} aria-hidden>/</span>
              <ShortMoneyMark usd={ceiling.maxBudgetUSD} />
            </>
          ) : showAcuOnly ? (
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
                <span className="bc-cost-panel-label">API spend</span>
                <span className="bc-cost-panel-value">
                  {resolved.usd > 0
                    ? `${resolved.usdConverted > 0 ? '≈' : ''}${formatCost(resolved.usd)}`
                    : reportedAcu > 0
                      ? acuText(reportedAcu)
                      : formatCost(0)}
                </span>
              </div>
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

// A prediction's sticker (sheet 5 of the reference chip mockups): the odds and
// where they came from, the claim, its line from made to due with every
// estimate on it, how it resolves, how its author's predictions at these odds
// came out, and its tags. The pill is the generic chip's. Resolving and
// updating odds are not here yet: whether a sticker's actions come with its
// rows is open question 4 of the reference chips note. Rules in
// src/referenceStickers.ts.

import type { JSX } from 'react'
import type { ResolvedRefMatch } from '@kayushkin/chat-core'
import type { BaseRateReport, Prediction } from '@kayushkin/prediction-store-types'
import { useBridgeConfig } from '../../context'
import {
  authorRecordText,
  oddsText,
  predictionTimeText,
  predictionTimeline,
} from '../../referenceStickers'
import { tooltip } from '../../tooltip'
import { useStickerRead } from '../../useStickerRead'
import { useReferenceTypeChip } from './GenericReferenceChip'
import { RefRow } from './RefChip'
import { ReferenceChip } from './ReferenceChip'

const dayFormat = new Intl.DateTimeFormat(undefined, { month: 'short', day: 'numeric' })

function dayText(unixSeconds: number): string {
  return dayFormat.format(new Date(unixSeconds * 1000))
}

export function PredictionReferenceChip({
  refId,
  match,
  className,
}: {
  refId: string
  match: ResolvedRefMatch
  className?: string
}): JSX.Element {
  const { chip } = useReferenceTypeChip(refId, match, className)
  const prediction = match.data as Prediction
  return (
    <ReferenceChip {...chip}>
      <PredictionPanel prediction={prediction} />
    </ReferenceChip>
  )
}

function PredictionPanel({ prediction }: { prediction: Prediction }): JSX.Element {
  const { predictionsBasePath } = useBridgeConfig()
  const nowSeconds = Math.floor(Date.now() / 1000)
  const estimates = (prediction.estimates ?? []).filter((estimate) => estimate !== undefined)
  const recordPath =
    predictionsBasePath && prediction.author
      ? `${predictionsBasePath}/base-rates?group_by=probability&author=${encodeURIComponent(prediction.author)}`
      : ''
  const record = useStickerRead<BaseRateReport>(recordPath)
  const odds = oddsText(prediction.probability)
  const tags = prediction.tags ?? []
  return (
    <div className="ref-chip-sticker ref-chip-sticker-prediction">
      <div className="ref-chip-sticker-lead">
        <div className="ref-chip-sticker-figure">
          <span className="ref-chip-sticker-figure-value">{odds}</span>
          {prediction.provenance && <span className="ref-chip-sticker-figure-label">{prediction.provenance}</span>}
        </div>
        <div className="ref-chip-sticker-claim">{prediction.claim || prediction.title}</div>
      </div>
      <PredictionTimelineLine prediction={prediction} nowSeconds={nowSeconds} />
      {prediction.resolution_criteria && <RefRow label="Resolves" value={prediction.resolution_criteria} />}
      {prediction.status === 'resolved' && (
        <RefRow
          label="Outcome"
          value={prediction.resolution_note ? `${prediction.outcome}: ${prediction.resolution_note}` : prediction.outcome}
        />
      )}
      {recordPath && (
        <div className="ref-chip-panel-row">
          <span className="ref-chip-panel-label">At {odds}</span>
          <span className="ref-chip-panel-value">
            {record.answer
              ? authorRecordText(record.answer, prediction.author, prediction.probability)
              : record.error
                ? <span className="ref-chip-panel-error">Couldn’t read the base rates: {record.error}</span>
                : 'reading…'}
          </span>
        </div>
      )}
      {tags.length > 0 && (
        <div className="ref-chip-panel-row">
          <span className="ref-chip-panel-label">Tags</span>
          <span className="ref-chip-panel-value ref-chip-sticker-tags">
            {tags.map((tag) => (
              <span key={tag} className="ref-chip-sticker-tag">
                {tag}
              </span>
            ))}
          </span>
        </div>
      )}
      <div className="ref-chip-sticker-footer">
        {[predictionTimeText(prediction, nowSeconds), estimates.length === 1 ? '1 estimate' : `${estimates.length} estimates`].join(' · ')}
      </div>
    </div>
  )
}

/** The line from made to due: the opening odds at its start, a dot for each
 *  later estimate, today, the resolution, and the due date at its end. */
function PredictionTimelineLine({ prediction, nowSeconds }: { prediction: Prediction; nowSeconds: number }): JSX.Element | null {
  const timeline = predictionTimeline(prediction, nowSeconds)
  if (!timeline) return null
  const percent = (fraction: number): string => `${(fraction * 100).toFixed(2)}%`
  const overdue = prediction.status === 'open' && prediction.due_at < nowSeconds
  return (
    <div
      className="ref-chip-sticker-timeline"
      role="img"
      aria-label={`Made ${dayText(prediction.created_at)}, due ${dayText(prediction.due_at)}`}
    >
      <div className="ref-chip-sticker-timeline-track">
        <div className="ref-chip-sticker-timeline-elapsed" style={{ width: percent(timeline.resolved ?? timeline.now) }} />
        {timeline.estimates.map((estimate, index) => (
          <span
            key={index}
            className="ref-chip-sticker-timeline-estimate"
            style={{ left: percent(estimate.at) }}
            {...tooltip(oddsText(estimate.probability))}
          />
        ))}
        {timeline.resolved === null && (
          <span className="ref-chip-sticker-timeline-now" style={{ left: percent(timeline.now) }} />
        )}
        {timeline.resolved !== null && (
          <span className="ref-chip-sticker-timeline-resolved" style={{ left: percent(timeline.resolved) }} />
        )}
      </div>
      <div className="ref-chip-sticker-timeline-labels">
        <span>
          {dayText(prediction.created_at)} · {oddsText(prediction.initial_probability)}
        </span>
        <span className={overdue ? 'ref-chip-sticker-timeline-due-overdue' : undefined}>due {dayText(prediction.due_at)}</span>
      </div>
    </div>
  )
}

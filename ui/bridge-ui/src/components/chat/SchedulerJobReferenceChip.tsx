// A scheduler job's sticker (sheet 5 of the reference chip mockups): on or
// paused and any hold, its cron line or event trigger, when it next runs, its
// newest runs as a strip, what it does and what it runs. Everything comes from
// the scheduler's reference answer, so pinning it asks for nothing more; a
// server built before 2026-12-07 sends no strip or next run, and the sticker
// then shows the last run alone. Run now, Pause and the rest are not here yet:
// whether a sticker's actions come with its rows is open question 4 of the
// reference chips note. Rules in src/referenceStickers.ts.

import type { JSX } from 'react'
import type { ResolvedRefMatch } from '@kayushkin/chat-core'
import type { JobReference, RunHeader } from '@kayushkin/scheduler-types'
import {
  jobRecentRuns,
  jobRunDurationText,
  jobRunTone,
  jobRunsSummary,
} from '../../referenceStickers'
import { tooltip } from '../../tooltip'
import { useReferenceTypeChip } from './GenericReferenceChip'
import { RefRow } from './RefChip'
import { ReferenceChip } from './ReferenceChip'

const timeFormat = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'short' })

function timeText(iso: string): string {
  const time = Date.parse(iso)
  return Number.isNaN(time) ? iso : timeFormat.format(new Date(time))
}

export function SchedulerJobReferenceChip({
  refId,
  match,
  className,
}: {
  refId: string
  match: ResolvedRefMatch
  className?: string
}): JSX.Element {
  const { chip } = useReferenceTypeChip(refId, match, className)
  const job = match.data as JobReference
  return (
    <ReferenceChip {...chip}>
      <SchedulerJobPanel job={job} />
    </ReferenceChip>
  )
}

function SchedulerJobPanel({ job }: { job: JobReference }): JSX.Element {
  const runs = jobRecentRuns(job)
  const heldUntil = job.hold_until && Date.parse(job.hold_until) > Date.now() ? job.hold_until : ''
  const facts = [
    job.event_trigger ? `on each ${job.event_trigger.message_kind} message` : '',
    job.next_run_at ? `next ${timeText(job.next_run_at)}` : '',
    job.type,
    job.timeout_seconds > 0 ? `${job.timeout_seconds} s limit` : '',
  ].filter(Boolean)
  return (
    <div className="ref-chip-sticker ref-chip-sticker-scheduler-job">
      <div className="ref-chip-panel-title">{job.name}</div>
      <div className="ref-chip-sticker-facts">
        <span className={`ref-chip-sticker-badge ref-chip-sticker-badge-${job.enabled ? 'on' : 'off'}`}>
          {job.enabled ? 'enabled' : 'paused'}
        </span>
        {heldUntil && <span className="ref-chip-sticker-badge ref-chip-sticker-badge-off">held until {timeText(heldUntil)}</span>}
        {!job.event_trigger && job.schedule && <code className="ref-chip-sticker-code">{job.schedule}</code>}
        {facts.map((fact) => (
          <span key={fact}>{fact}</span>
        ))}
      </div>
      <JobRunStrip runs={runs} />
      {job.description && <div className="ref-chip-sticker-prose">{job.description}</div>}
      {job.type === 'agent' ? (
        <>
          {job.agent && <RefRow label="Agent" value={job.agent} />}
          {job.prompt && (
            <div className="ref-chip-panel-row">
              <span className="ref-chip-panel-label">Prompt</span>
              <span className="ref-chip-panel-value ref-chip-sticker-runs">{job.prompt}</span>
            </div>
          )}
        </>
      ) : (
        job.command && (
          <div className="ref-chip-panel-row">
            <span className="ref-chip-panel-label">Runs</span>
            <code className="ref-chip-panel-value ref-chip-sticker-runs">{job.command}</code>
          </div>
        )
      )}
    </div>
  )
}

/** The newest runs, oldest on the left so the strip reads like time, each a
 *  square in its outcome's color with the outcome and time as its label. */
function JobRunStrip({ runs }: { runs: readonly RunHeader[] }): JSX.Element {
  const newest = runs[0]
  const newestDuration = newest ? jobRunDurationText(newest) : null
  const summary = [
    jobRunsSummary(runs),
    newest ? `last ${timeText(newest.started_at)}${newestDuration ? `, took ${newestDuration}` : ''}` : '',
  ]
    .filter(Boolean)
    .join(' · ')
  return (
    <div className="ref-chip-sticker-runs-strip">
      <div className="ref-chip-sticker-section-label">{runs.length > 1 ? `Last ${runs.length} runs` : 'Last run'}</div>
      <div className="ref-chip-sticker-runs-row">
        {runs.length > 0 && (
          <span className="ref-chip-sticker-run-squares" role="list">
            {[...runs].reverse().map((run) => {
              const duration = jobRunDurationText(run)
              const label = `${run.status} · ${timeText(run.started_at)}${duration ? ` · took ${duration}` : ''}`
              return (
                <span
                  key={run.id}
                  role="listitem"
                  aria-label={label}
                  className={`ref-chip-sticker-run ref-chip-sticker-run-${jobRunTone(run.status)}`}
                  {...tooltip(label)}
                />
              )
            })}
          </span>
        )}
        <span className="ref-chip-sticker-runs-summary">{summary}</span>
      </div>
    </div>
  )
}

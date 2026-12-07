// What the stickers of three record types show beyond the generic chip's rows,
// as sheet 5 of the reference chip mockups draws them: a prediction's odds, its
// line from made to due and how its author's predictions at those odds came
// out; a scheduler job's next run and newest runs; a principal's initials. The
// chips that draw them are PredictionReferenceChip.tsx,
// SchedulerJobReferenceChip.tsx and PrincipalReferenceChip.tsx.

import type { BaseRateReport, Prediction } from '@kayushkin/prediction-store-types'
import type { JobReference, RunHeader } from '@kayushkin/scheduler-types'
import { jobRunFailed } from './referenceChipStates'

const SECONDS_PER_HOUR = 3600
const SECONDS_PER_DAY = 86400

/** Odds as a percentage: "85%", and "0.1%" or "99.9%" at the ends of the
 *  ladder, where a whole number would round 0.999 up to certainty. */
export function oddsText(probability: number): string {
  return `${Number((probability * 100).toFixed(1))}%`
}

/** A stretch of time in the largest whole unit that keeps it readable:
 *  "40 min", "5 hours", "27 days". */
export function durationWords(seconds: number): string {
  const whole = Math.max(0, Math.round(seconds))
  if (whole < SECONDS_PER_HOUR) {
    const minutes = Math.max(1, Math.round(whole / 60))
    return `${minutes} min`
  }
  if (whole < 2 * SECONDS_PER_DAY) {
    const hours = Math.round(whole / SECONDS_PER_HOUR)
    return hours === 1 ? '1 hour' : `${hours} hours`
  }
  return `${Math.round(whole / SECONDS_PER_DAY)} days`
}

/** Where a prediction stands in time, in words: "due in 27 days", "overdue by
 *  3 days", "resolved true", "void", "no due date". */
export function predictionTimeText(prediction: Prediction, nowSeconds: number): string {
  if (prediction.status === 'void') return 'void'
  if (prediction.status === 'resolved') return `resolved ${prediction.outcome}`
  if (prediction.due_at === 0) return 'no due date'
  if (prediction.due_at > nowSeconds) return `due in ${durationWords(prediction.due_at - nowSeconds)}`
  return `overdue by ${durationWords(nowSeconds - prediction.due_at)}`
}

/** A prediction's line from made to due, each point a fraction of the line
 *  (0 made, 1 due): every estimate with its odds, now, and when it resolved.
 *  Points past the due time sit at its end. Null for a prediction with no due
 *  time, or one due no later than it was made: there is no line to draw. */
export interface PredictionTimeline {
  estimates: { at: number; probability: number }[]
  now: number
  resolved: number | null
}

export function predictionTimeline(prediction: Prediction, nowSeconds: number): PredictionTimeline | null {
  const span = prediction.due_at - prediction.created_at
  if (prediction.due_at === 0 || span <= 0) return null
  const along = (seconds: number): number => Math.min(1, Math.max(0, (seconds - prediction.created_at) / span))
  return {
    estimates: (prediction.estimates ?? [])
      .filter((estimate) => estimate !== undefined)
      .map((estimate) => ({ at: along(estimate.created_at), probability: estimate.probability })),
    now: along(nowSeconds),
    resolved: prediction.resolved_at > 0 ? along(prediction.resolved_at) : null,
  }
}

/** How the author's predictions at these odds came out, from prediction-store's
 *  base rates: "claude-code's came true 90% of the time (89 resolved)", or
 *  that none of theirs at these odds has resolved. */
export function authorRecordText(answer: BaseRateReport, author: string, probability: number): string {
  // A report with no groups leaves `groups` out (omitempty).
  const group = (answer.groups ?? []).find((candidate) => candidate !== undefined && Number(candidate.group) === probability)
  if (!group || group.n === 0) return `none of ${author}'s has resolved yet`
  return `${author}'s came true ${Math.round(group.rate * 100)}% of the time (${group.n} resolved)`
}

/** How a run ended, for its square in the strip: `failed` for every status
 *  the job's chip calls a failure (referenceChipStates.ts). */
export type JobRunTone = 'succeeded' | 'failed' | 'running' | 'other'

export function jobRunTone(status: string): JobRunTone {
  if (status === 'success') return 'succeeded'
  if (jobRunFailed(status)) return 'failed'
  if (status === 'running') return 'running'
  return 'other'
}

/** The strip's summary: "all 14 succeeded", "3 of 14 failed", "no runs yet". */
export function jobRunsSummary(runs: readonly RunHeader[]): string {
  if (runs.length === 0) return 'no runs yet'
  const failed = runs.filter((run) => jobRunTone(run.status) === 'failed').length
  if (failed > 0) return `${failed} of ${runs.length} failed`
  const succeeded = runs.filter((run) => jobRunTone(run.status) === 'succeeded').length
  if (succeeded === runs.length) return runs.length === 1 ? 'succeeded' : `all ${runs.length} succeeded`
  return `${succeeded} of ${runs.length} succeeded`
}

/** How long a finished run took: "0.5 s", "12 s", "15 min". Null while it runs. */
export function jobRunDurationText(run: RunHeader): string | null {
  if (!run.finished_at) return null
  const milliseconds = Date.parse(run.finished_at) - Date.parse(run.started_at)
  if (Number.isNaN(milliseconds) || milliseconds < 0) return null
  if (milliseconds < 10_000) return `${Number((milliseconds / 1000).toFixed(1))} s`
  if (milliseconds < 60_000) return `${Math.round(milliseconds / 1000)} s`
  return durationWords(milliseconds / 1000)
}

/** A job's newest runs, newest first: the answer's own list, or its one last
 *  run on a server built before 2026-12-07, which sends no `recent_runs`
 *  although the type, read from today's server, always has it. */
export function jobRecentRuns(job: JobReference): RunHeader[] {
  if (Array.isArray(job.recent_runs)) return job.recent_runs
  return job.last_run ? [job.last_run] : []
}

/** The first letter of the first two words of a name: "SK" for "Slava
 *  Kayushkin", "N" for "Naught"; empty for an empty name. */
export function principalInitials(displayName: string): string {
  return displayName
    .trim()
    .split(/\s+/)
    .filter(Boolean)
    .slice(0, 2)
    .map((word) => Array.from(word)[0]?.toUpperCase() ?? '')
    .join('')
}

import { describe, expect, it } from 'vitest'
import type { Prediction } from '@kayushkin/prediction-store-types'
import type { JobReference, RunHeader } from '@kayushkin/scheduler-types'
import {
  authorRecordText,
  durationWords,
  jobRecentRuns,
  jobRunDurationText,
  jobRunTone,
  jobRunsSummary,
  oddsText,
  predictionTimeText,
  predictionTimeline,
  principalInitials,
} from '../src/referenceStickers'
import { referenceChipState } from '../src/referenceChipStates'

const DAY = 86400

function prediction(fields: Partial<Prediction>): Prediction {
  return {
    id: 'prediction_000001',
    seq: 1,
    title: 'Scheduler drops PATCH fields',
    claim: 'the scheduler drops unknown PATCH fields',
    resolution_criteria: 'PATCH a throwaway job with a misspelled key',
    category: 'behavior',
    tags: ['scheduler'],
    provenance: 'inferred',
    author: 'claude-code',
    probability: 0.85,
    initial_probability: 0.85,
    due_at: 0,
    status: 'open',
    outcome: '',
    resolved_at: 0,
    resolution_note: '',
    created_at: 1_000_000,
    updated_at: 1_000_000,
    deleted_at: 0,
    ...fields,
  }
}

function run(id: number, status: string, startedAt: string, finishedAt?: string): RunHeader {
  return { id, job_id: 76, status, started_at: startedAt, ...(finishedAt ? { finished_at: finishedAt } : {}) }
}

describe('a prediction sticker', () => {
  it('writes odds as a percentage, keeping the decimal at the ends of the ladder', () => {
    expect(oddsText(0.85)).toBe('85%')
    expect(oddsText(0.29)).toBe('29%')
    expect(oddsText(0.001)).toBe('0.1%')
    expect(oddsText(0.999)).toBe('99.9%')
  })

  it('says when it is due, how overdue it is, or how it resolved', () => {
    const now = 1_000_000 + 10 * DAY
    expect(predictionTimeText(prediction({ due_at: now + 27 * DAY }), now)).toBe('due in 27 days')
    expect(predictionTimeText(prediction({ due_at: now - 3 * DAY }), now)).toBe('overdue by 3 days')
    expect(predictionTimeText(prediction({ due_at: now + 5 * 3600 }), now)).toBe('due in 5 hours')
    expect(predictionTimeText(prediction({ due_at: 0 }), now)).toBe('no due date')
    expect(predictionTimeText(prediction({ status: 'resolved', outcome: 'false', due_at: now - DAY }), now)).toBe('resolved false')
    expect(predictionTimeText(prediction({ status: 'void', due_at: now - DAY }), now)).toBe('void')
  })

  it('puts estimates, now and the resolution on the line from made to due', () => {
    const made = 1_000_000
    const due = made + 10 * DAY
    const timeline = predictionTimeline(
      prediction({
        created_at: made,
        due_at: due,
        estimates: [
          { id: 1, prediction_id: 'prediction_000001', probability: 0.85, rationale: 'initial estimate', provenance: 'inferred', author: 'claude-code', created_at: made },
          { id: 2, prediction_id: 'prediction_000001', probability: 0.6, rationale: 'a test failed', provenance: 'measured', author: 'claude-code', created_at: made + 5 * DAY },
        ],
      }),
      made + 2 * DAY,
    )
    expect(timeline).toEqual({ estimates: [{ at: 0, probability: 0.85 }, { at: 0.5, probability: 0.6 }], now: 0.2, resolved: null })
  })

  it('keeps an overdue now and a late resolution at the line’s end, and draws no line without a due time', () => {
    const made = 1_000_000
    const due = made + 10 * DAY
    expect(predictionTimeline(prediction({ created_at: made, due_at: due }), due + DAY)?.now).toBe(1)
    expect(predictionTimeline(prediction({ created_at: made, due_at: due, resolved_at: due + DAY }), due + 2 * DAY)?.resolved).toBe(1)
    expect(predictionTimeline(prediction({ created_at: made, due_at: 0 }), made)).toBeNull()
    expect(predictionTimeline(prediction({ created_at: made, due_at: made }), made)).toBeNull()
  })

  it('reads the author’s record at exactly these odds from the base rates', () => {
    const report = {
      group_by: 'probability',
      overall: { n: 3, true: 2, false: 1, rate: 2 / 3 },
      groups: [
        { group: '0.9', n: 115, true: 110, false: 5, rate: 110 / 115 },
        { group: '0.85', n: 89, true: 80, false: 9, rate: 80 / 89 },
      ],
      generated_at: 0,
    }
    expect(authorRecordText(report, 'claude-code', 0.85)).toBe("claude-code's came true 90% of the time (89 resolved)")
    expect(authorRecordText(report, 'claude-code', 0.3)).toBe("none of claude-code's has resolved yet")
    expect(authorRecordText({ overall: { n: 0, true: 0, false: 0, rate: 0 }, generated_at: 0 }, 'claude-code', 0.85)).toBe(
      "none of claude-code's has resolved yet",
    )
  })
})

describe('a scheduler job sticker', () => {
  it('colors a run by how it ended, with the same failures the chip calls failed', () => {
    expect(jobRunTone('success')).toBe('succeeded')
    for (const status of ['error', 'timeout', 'panic']) expect(jobRunTone(status)).toBe('failed')
    expect(jobRunTone('running')).toBe('running')
    expect(jobRunTone('interrupted')).toBe('other')
    const job = { enabled: true, last_run: { status: 'panic' } }
    expect(referenceChipState({ type: 'scheduler_job', service: 'scheduler', data: job } as never, 0)).toEqual({ word: 'failed', tone: 'error' })
  })

  it('sums up the strip', () => {
    const fine = run(2, 'success', '2026-12-06T17:00:00Z', '2026-12-06T17:00:00.5Z')
    const failed = run(1, 'error', '2026-12-05T17:00:00Z', '2026-12-05T17:00:12Z')
    expect(jobRunsSummary([])).toBe('no runs yet')
    expect(jobRunsSummary([fine])).toBe('succeeded')
    expect(jobRunsSummary([fine, fine])).toBe('all 2 succeeded')
    expect(jobRunsSummary([fine, failed])).toBe('1 of 2 failed')
    expect(jobRunsSummary([run(3, 'running', '2026-12-07T17:00:00Z'), fine])).toBe('1 of 2 succeeded')
  })

  it('says how long a finished run took, and nothing for one still going', () => {
    expect(jobRunDurationText(run(1, 'success', '2026-12-06T17:00:00Z', '2026-12-06T17:00:00.5Z'))).toBe('0.5 s')
    expect(jobRunDurationText(run(1, 'success', '2026-12-06T17:00:00Z', '2026-12-06T17:00:12Z'))).toBe('12 s')
    expect(jobRunDurationText(run(1, 'success', '2026-12-06T11:30:00Z', '2026-12-06T11:45:04Z'))).toBe('15 min')
    expect(jobRunDurationText(run(1, 'running', '2026-12-06T17:00:00Z'))).toBeNull()
  })

  it('takes the answer’s newest runs, or its last run from a server that sends none', () => {
    const last = run(9, 'success', '2026-12-06T17:00:00Z', '2026-12-06T17:00:01Z')
    const base = {
      id: 76, name: 'prediction-resolve-sweep', schedule: '0 9 * * *', command: 'sweep', type: 'shell',
      timeout_seconds: 120, enabled: true, created_at: '', updated_at: '', reference_id: 'scheduler_job_000076',
    }
    expect(jobRecentRuns({ ...base, last_run: last, recent_runs: [last, run(8, 'error', '2026-12-05T17:00:00Z')] }).map((r) => r.id)).toEqual([9, 8])
    expect(jobRecentRuns({ ...base, last_run: last } as unknown as JobReference).map((r) => r.id)).toEqual([9])
    expect(jobRecentRuns({ ...base, last_run: null } as unknown as JobReference)).toEqual([])
  })
})

describe('a principal sticker', () => {
  it('draws initials from the first two words of the name', () => {
    expect(principalInitials('Slava Kayushkin')).toBe('SK')
    expect(principalInitials('Naught')).toBe('N')
    expect(principalInitials('  data   team  rota ')).toBe('DT')
    expect(principalInitials('')).toBe('')
  })
})

describe('durations in words', () => {
  it('picks the largest unit that keeps the number readable', () => {
    expect(durationWords(20)).toBe('1 min')
    expect(durationWords(40 * 60)).toBe('40 min')
    expect(durationWords(3600)).toBe('1 hour')
    expect(durationWords(30 * 3600)).toBe('30 hours')
    expect(durationWords(27 * DAY)).toBe('27 days')
  })
})

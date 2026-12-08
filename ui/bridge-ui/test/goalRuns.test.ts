import { describe, expect, it } from 'vitest'
import type { GoalRun, GoalRunView } from '@kayushkin/llm-bridge-types'
import {
  goalRunActions,
  goalRunLimitsLine,
  goalRunsOfProjectGoalsPath,
  goalRunStateWords,
  goalRunPath,
  parseLimit,
  runsByProjectGoal,
  runToShow,
} from '../src/goalRuns'

function run(overrides: Partial<GoalRun> = {}): GoalRun {
  return {
    id: 'goal_run_000001',
    session_id: 'br_1',
    objective: 'Make the export tests pass',
    persistence: 'steady',
    maximum_cost_usd: 5,
    maximum_continuations: 10,
    maximum_duration_minutes: 0,
    state: 'active',
    spend_at_start_usd: 0,
    spent_usd: 1.2,
    continuations_sent: 2,
    needs_person_streak: 0,
    went_beyond: false,
    spend_warning_sent: false,
    created_at: '2026-12-08T00:00:00Z',
    updated_at: '2026-12-08T00:00:00Z',
    ...overrides,
  }
}

function view(overrides: Partial<GoalRun>): GoalRunView {
  return { run: run(overrides), checks: [] }
}

describe('goal run actions', () => {
  it('lets a working run be paused or stopped, not resumed', () => {
    expect(goalRunActions(run({ state: 'active' }))).toEqual({ pause: true, resume: false, stop: true, markUndone: false, edit: true })
  })
  it('lets a waiting run be resumed', () => {
    for (const state of ['paused', 'blocked', 'limit_reached']) {
      expect(goalRunActions(run({ state })).resume).toBe(true)
    }
  })
  it('lets only a done run be marked undone, and a stopped run nothing', () => {
    expect(goalRunActions(run({ state: 'complete' }))).toEqual({ pause: false, resume: false, stop: false, markUndone: true, edit: true })
    expect(goalRunActions(run({ state: 'stopped' }))).toEqual({ pause: false, resume: false, stop: false, markUndone: false, edit: false })
  })
})

describe('goal run words', () => {
  it('names states plainly and passes an unknown one through', () => {
    expect(goalRunStateWords('blocked')).toBe('needs you')
    expect(goalRunStateWords('later_state')).toBe('later_state')
  })
  it('reads the limits in one line', () => {
    expect(goalRunLimitsLine(run())).toBe('$1.20 of $5.00 · 2 of 10 rounds')
    expect(goalRunLimitsLine(run({ maximum_duration_minutes: 30 }))).toBe('$1.20 of $5.00 · 2 of 10 rounds · 30 min limit')
  })
})

describe('which run a session shows', () => {
  it('shows the open run before a newer finished one, else the newest', () => {
    expect(runToShow([view({ id: 'goal_run_000002', state: 'complete' }), view({ id: 'goal_run_000001', state: 'paused' })])?.run.id).toBe('goal_run_000001')
    expect(runToShow([view({ id: 'goal_run_000002', state: 'complete' }), view({ id: 'goal_run_000001', state: 'stopped' })])?.run.id).toBe('goal_run_000002')
    expect(runToShow([])).toBeNull()
  })
})

describe('runs by project goal', () => {
  it('groups by goal id and leaves out runs with none', () => {
    const grouped = runsByProjectGoal([
      run({ id: 'goal_run_000003', project_goal_id: 'goal_000001' }),
      run({ id: 'goal_run_000002' }),
      run({ id: 'goal_run_000001', project_goal_id: 'goal_000001' }),
    ])
    expect([...grouped.keys()]).toEqual(['goal_000001'])
    expect(grouped.get('goal_000001')?.map((r) => r.id)).toEqual(['goal_run_000003', 'goal_run_000001'])
  })
})

describe('limits typed into a box', () => {
  it('takes a positive number', () => {
    expect(parseLimit('2.5', 'The spending limit')).toEqual({ value: 2.5 })
  })
  it('refuses an empty required box, zero and a fraction where a whole number is needed', () => {
    expect(parseLimit(' ', 'The spending limit').error).toBe('The spending limit is required')
    expect(parseLimit('0', 'The spending limit').error).toBe('The spending limit must be a number above zero')
    expect(parseLimit('2.5', 'Rounds', { whole: true }).error).toBe('Rounds must be a whole number')
  })
  it('reads an empty optional box as no value', () => {
    expect(parseLimit('', 'Rounds', { optional: true })).toEqual({})
  })
})

describe('paths', () => {
  it('names the run under its session', () => {
    expect(goalRunPath('/bridge', { id: 'goal_run_000001', session_id: 'br_1' })).toBe('/bridge/sessions/br_1/goal-runs/goal_run_000001')
  })
  it('repeats project_goal_id for each goal', () => {
    expect(goalRunsOfProjectGoalsPath('/bridge', ['goal_000001', 'goal_000002'])).toBe('/bridge/goal-runs?project_goal_id=goal_000001&project_goal_id=goal_000002')
  })
})

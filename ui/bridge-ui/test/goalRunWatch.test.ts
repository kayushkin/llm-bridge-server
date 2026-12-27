import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { GoalRun, GoalRunView } from '@kayushkin/llm-bridge-types'
import { GOAL_RUN_REFRESH_MS, watchGoalRun, type GoalRunWatchState } from '../src/goalRunWatch'
import { listSessionGoalRuns } from '../src/goalRuns'

const GATEWAY_PAGE = '<html>\r\n<head><title>502 Bad Gateway</title></head>\r\n<body>\r\n<center><h1>502 Bad Gateway</h1></center>\r\n</body>\r\n</html>\r\n<!-- a padding to disable MSIE and Chrome friendly error page -->\r\n'

const gatewayPage = () => new Response(GATEWAY_PAGE, { status: 502, headers: { 'Content-Type': 'text/html' } })
const refusal = () => new Response('{"error":{"code":"not_found","message":"no such session"}}', { status: 404 })
const runs = (...states: string[]) => new Response(JSON.stringify(states.map((state, i) => view(state, i))), { status: 200 })

function view(state: string, i = 0): GoalRunView {
  return { run: { id: `goal_run_00000${i + 1}`, session_id: 'br_1', state, created_at: '2026-12-08T00:00:00Z' } as GoalRun, checks: [] }
}

/** A watch over a server that gives these answers in turn, then the last one for ever. */
function watchAnswers(...answers: (() => Response)[]) {
  let asked = 0
  const states: GoalRunWatchState[] = []
  const fetchFn = async () => answers[Math.min(asked++, answers.length - 1)]!()
  const watch = watchGoalRun(() => listSessionGoalRuns(fetchFn as typeof fetch, '/api/bridge', 'br_1'), (state) => states.push(state))
  return { watch, states, asked: () => asked }
}

beforeEach(() => { vi.useFakeTimers() })
afterEach(() => { vi.useRealTimers() })

describe('watchGoalRun', () => {
  it('says nothing about a gateway page that a second try mends', async () => {
    const { states, asked } = watchAnswers(gatewayPage, () => runs())
    await vi.advanceTimersByTimeAsync(1000)
    expect(asked()).toBe(2)
    expect(states).toEqual([{ shown: null, error: null }])
  })

  it('reports a server that stays away in one line, and clears it on the next answer', async () => {
    const { states, asked } = watchAnswers(gatewayPage, gatewayPage, gatewayPage, gatewayPage, () => runs())
    await vi.advanceTimersByTimeAsync(7000)
    expect(asked()).toBe(4)
    expect(states).toHaveLength(1)
    expect(states[0]!.error).toMatch(/^no answer since .+, still trying \(read the goal runs: 502 — Bad Gateway\)$/)
    await vi.advanceTimersByTimeAsync(30_000)
    expect(states.at(-1)).toEqual({ shown: null, error: null })
  })

  it('reports a refusal at once in the server\'s words and does not ask again', async () => {
    const { states, asked } = watchAnswers(refusal)
    await vi.advanceTimersByTimeAsync(120_000)
    expect(asked()).toBe(1)
    expect(states).toEqual([{ shown: null, error: 'read the goal runs: 404 — no such session' }])
  })

  it('reads an open run again every refresh, and a finished one no more', async () => {
    const { states, asked } = watchAnswers(() => runs('active'), () => runs('complete'))
    await vi.advanceTimersByTimeAsync(0)
    expect(asked()).toBe(1)
    await vi.advanceTimersByTimeAsync(GOAL_RUN_REFRESH_MS)
    expect(asked()).toBe(2)
    await vi.advanceTimersByTimeAsync(GOAL_RUN_REFRESH_MS * 4)
    expect(asked()).toBe(2)
    expect(states.map((state) => state.shown?.run.state)).toEqual(['active', 'complete'])
  })

  it('keeps the run on screen while the server is away', async () => {
    const { states } = watchAnswers(() => runs('active'), gatewayPage)
    await vi.advanceTimersByTimeAsync(GOAL_RUN_REFRESH_MS + 7000)
    expect(states.at(-1)!.shown?.run.state).toBe('active')
    expect(states.at(-1)!.error).toContain('no answer since')
  })

  it('starts refreshing a finished run that a change here reopened', async () => {
    const { watch, asked } = watchAnswers(() => runs('complete'))
    await vi.advanceTimersByTimeAsync(0)
    watch.show(view('active'))
    await vi.advanceTimersByTimeAsync(GOAL_RUN_REFRESH_MS)
    expect(asked()).toBe(2)
  })

  it('reports nothing once stopped, an answer in flight included', async () => {
    const { watch, states, asked } = watchAnswers(() => runs('active'))
    watch.stop()
    await vi.advanceTimersByTimeAsync(GOAL_RUN_REFRESH_MS * 2)
    expect(asked()).toBe(1)
    expect(states).toEqual([])
  })
})

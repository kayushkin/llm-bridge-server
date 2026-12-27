import type { GoalRunView } from '@kayushkin/llm-bridge-types'
import { readRetryingUnanswered, UnansweredReadError, UNANSWERED_READ_RECHECK_MS } from '@kayushkin/chat-core'
import { goalRunIsOpen, runToShow } from './goalRuns'

// Keeps one session's goal run up to date for the strip above the composer.
//
// The server has no event for a run's changes, so an open run is read again
// every 15 seconds, the cadence the session's other panes poll at. A finished
// run, or none, is read once. A read the server never answered, as happens for
// a second or two while a deploy restarts it, is tried again within seconds
// without a word, then reported, and asked again every 30 seconds until an
// answer clears it.

export const GOAL_RUN_REFRESH_MS = 15_000

export interface GoalRunWatchState {
  shown: GoalRunView | null
  error: string | null
}

export interface GoalRunWatch {
  /** Show a run the server just answered with, after a change made here. */
  show: (view: GoalRunView) => void
  /** Stop reading. Nothing is reported after this, an answer in flight included. */
  stop: () => void
}

export function watchGoalRun(
  read: () => Promise<GoalRunView[]>,
  report: (state: GoalRunWatchState) => void,
): GoalRunWatch {
  let state: GoalRunWatchState = { shown: null, error: null }
  let stopped = false
  let reading = false
  let timer: ReturnType<typeof setTimeout> | null = null

  const change = (next: GoalRunWatchState) => {
    state = next
    report(next)
  }

  const askAgainIn = (delayMs: number | null) => {
    if (timer !== null) clearTimeout(timer)
    timer = delayMs === null ? null : setTimeout(() => void ask(), delayMs)
  }

  const refreshDelay = () => (state.shown && goalRunIsOpen(state.shown.run) ? GOAL_RUN_REFRESH_MS : null)

  const ask = async () => {
    reading = true
    let delayMs: number | null
    try {
      const shown = runToShow(await readRetryingUnanswered(read))
      if (stopped) return
      change({ shown, error: null })
      delayMs = refreshDelay()
    } catch (e) {
      if (stopped) return
      change({ shown: state.shown, error: e instanceof Error ? e.message : String(e) })
      delayMs = e instanceof UnansweredReadError ? UNANSWERED_READ_RECHECK_MS : refreshDelay()
    } finally {
      reading = false
    }
    askAgainIn(delayMs)
  }

  void ask()
  return {
    show: (view) => {
      if (stopped) return
      change({ shown: view, error: null })
      // A read in flight sets the next one itself when it ends.
      if (!reading) askAgainIn(refreshDelay())
    },
    stop: () => {
      stopped = true
      askAgainIn(null)
    },
  }
}

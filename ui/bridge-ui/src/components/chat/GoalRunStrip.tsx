import { useCallback, useEffect, useRef, useState } from 'react'
import type { JSX } from 'react'
import type { GoalRunView } from '@kayushkin/llm-bridge-types'
import { useBridgeConfig } from '../../context'
import { goalRunIsOpen, goalRunLimitsLine, listSessionGoalRuns, runToShow } from '../../goalRuns'
import { GoalRunCard, GoalRunStateChip } from './GoalRunCard'
import styles from './GoalRuns.module.css'

// The goal run of the open session, above the composer: its open run, or the
// newest one when none is open. It draws nothing for a session that never had
// a run. One line folded; open, the whole card with its actions.
//
// The server has no event for a run's changes, so an open run is read again
// every 15 seconds, the cadence the session's other panes poll at. A finished
// run is read once.

const GOAL_RUN_REFRESH_MS = 15000

export function GoalRunStrip({ sessionId }: { sessionId: string | null }): JSX.Element | null {
  const { fetch: fetchFn, basePath } = useBridgeConfig()
  const [shown, setShown] = useState<GoalRunView | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [open, setOpen] = useState(false)
  const inFlight = useRef(false)

  const refresh = useCallback(async () => {
    if (!sessionId || inFlight.current) return
    inFlight.current = true
    try {
      setShown(runToShow(await listSessionGoalRuns(fetchFn, basePath, sessionId)))
      setError(null)
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
    } finally {
      inFlight.current = false
    }
  }, [fetchFn, basePath, sessionId])

  useEffect(() => {
    setShown(null)
    setError(null)
    setOpen(false)
    void refresh()
  }, [refresh])

  const runIsOpen = shown !== null && goalRunIsOpen(shown.run)
  useEffect(() => {
    if (!runIsOpen) return
    const timer = window.setInterval(() => void refresh(), GOAL_RUN_REFRESH_MS)
    return () => window.clearInterval(timer)
  }, [runIsOpen, refresh])

  if (!sessionId) return null
  if (!shown) {
    return error ? <div className={`${styles.strip} ${styles.error}`} role="alert">Goal runs: {error}</div> : null
  }
  const run = shown.run
  return (
    <section className={styles.strip} aria-label="Goal run" data-goal-run-id={run.id}>
      <button type="button" className={styles.stripHead} aria-expanded={open} onClick={() => setOpen((v) => !v)}
        title={open ? 'Fold the goal run' : 'Show the goal run and its controls'}>
        <span aria-hidden>🎯</span>
        <GoalRunStateChip run={run} />
        <span className={styles.objective}>{run.objective}</span>
        <span className={styles.muted}>{goalRunLimitsLine(run)}</span>
        <span aria-hidden>{open ? '▾' : '▸'}</span>
      </button>
      {open && (
        <div className={styles.stripBody}>
          <GoalRunCard view={shown} onChanged={setShown} />
        </div>
      )}
      {error && <div className={`${styles.stripBody} ${styles.error}`} role="alert">{error}</div>}
    </section>
  )
}

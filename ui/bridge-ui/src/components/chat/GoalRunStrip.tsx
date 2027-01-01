import { useEffect, useRef, useState } from 'react'
import type { JSX } from 'react'
import { useBridgeConfig } from '../../context'
import { goalRunLimitsLine, listSessionGoalRuns } from '../../goalRuns'
import { watchGoalRun, type GoalRunWatch, type GoalRunWatchState } from '../../goalRunWatch'
import { GoalRunCard, GoalRunStateChip } from './GoalRunCard'
import styles from './GoalRuns.module.css'

// The goal run of the open session, above the composer: its open run, or the
// newest one when none is open. It draws nothing for a session that never had
// a run. One line folded; open, the whole card with its actions. When it reads
// the run again is `goalRunWatch.ts`.

const NOTHING_READ: GoalRunWatchState = { shown: null, error: null }

export function GoalRunStrip({ sessionId }: { sessionId: string | null }): JSX.Element | null {
  const { fetch: fetchFn, basePath } = useBridgeConfig()
  const [{ shown, error }, setState] = useState<GoalRunWatchState>(NOTHING_READ)
  const [open, setOpen] = useState(false)
  const watch = useRef<GoalRunWatch | null>(null)

  useEffect(() => {
    setState(NOTHING_READ)
    setOpen(false)
    if (!sessionId) return
    const started = watchGoalRun(() => listSessionGoalRuns(fetchFn, basePath, sessionId), setState)
    watch.current = started
    return () => {
      started.stop()
      watch.current = null
    }
  }, [fetchFn, basePath, sessionId])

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
        <span className={styles.stripLimits}>{goalRunLimitsLine(run)}</span>
        <span aria-hidden>{open ? '▾' : '▸'}</span>
      </button>
      {open && (
        <div className={styles.stripBody}>
          <GoalRunCard view={shown} onChanged={(view) => watch.current?.show(view)} />
        </div>
      )}
      {error && <div className={`${styles.stripBody} ${styles.error}`} role="alert">{error}</div>}
    </section>
  )
}

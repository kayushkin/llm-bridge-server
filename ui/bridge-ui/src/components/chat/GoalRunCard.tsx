import { useState } from 'react'
import type { FormEvent, JSX } from 'react'
import type { GoalRun, GoalRunCheck, GoalRunView, UpdateGoalRunRequest } from '@kayushkin/llm-bridge-types'
import { useBridgeConfig } from '../../context'
import {
  GOAL_RUN_LEVELS,
  changeGoalRun,
  goalRunActions,
  goalRunLevelLabel,
  goalRunLimitsLine,
  goalRunStateWords,
  parseLimit,
  updateGoalRun,
  type GoalRunChange,
} from '../../goalRuns'
import { timeAgo } from '../../utils'
import styles from './GoalRuns.module.css'

// One goal run, with what a person may do to it: pause, resume with a note,
// stop, mark a finished run undone with what is missing, and change its level
// and limits. The session strip and the project page both draw it. Every
// refusal is shown as the server sent it.

type OpenForm = 'resume' | 'mark-undone' | 'edit' | null

export function GoalRunStateChip({ run }: { run: GoalRun }): JSX.Element {
  return (
    <span className={styles.state} data-state={run.state} title={run.state_reason || run.state}>
      {goalRunStateWords(run.state)}
    </span>
  )
}

export function GoalRunCard({
  view,
  onChanged,
}: {
  view: GoalRunView
  /** The run as the server answered a change. */
  onChanged: (view: GoalRunView) => void
}): JSX.Element {
  const { fetch: fetchFn, basePath } = useBridgeConfig()
  const run = view.run
  const actions = goalRunActions(run)
  const [form, setForm] = useState<OpenForm>(null)
  const [note, setNote] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [showChecks, setShowChecks] = useState(false)

  const act = async (call: () => Promise<GoalRunView>) => {
    setBusy(true)
    setError(null)
    try {
      onChanged(await call())
      setForm(null)
      setNote('')
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
    } finally {
      setBusy(false)
    }
  }
  const change = (what: GoalRunChange, withNote?: string) => act(() => changeGoalRun(fetchFn, basePath, run, what, withNote))

  const submitNote = (event: FormEvent) => {
    event.preventDefault()
    if (form === 'resume' || form === 'mark-undone') void change(form, note)
  }

  return (
    <div className={styles.card} data-goal-run-id={run.id}>
      <div className={styles.headLine}>
        <GoalRunStateChip run={run} />
        <span className={styles.muted}>{goalRunLevelLabel(run.persistence)}</span>
        <span className={styles.muted}>{goalRunLimitsLine(run)}</span>
        {run.went_beyond && <span className={styles.muted} title="The push level's extra pass after the objective was met">extra pass made</span>}
      </div>
      <div className={styles.cardObjective}><span className={styles.muted}>Objective: </span>{run.objective}</div>
      {run.state_reason && <div className={styles.reason}>{run.state_reason}</div>}
      {run.last_report && <blockquote className={styles.report} title="The last check's reading of the agent's report">{run.last_report}</blockquote>}

      <div className={styles.actions}>
        {actions.pause && <button type="button" className="bc-ctrl-btn" disabled={busy} onClick={() => void change('pause')}>Pause</button>}
        {actions.resume && <button type="button" className="bc-ctrl-btn" disabled={busy} onClick={() => setForm(form === 'resume' ? null : 'resume')}>Resume…</button>}
        {actions.markUndone && (
          <button type="button" className="bc-ctrl-btn" disabled={busy} onClick={() => setForm(form === 'mark-undone' ? null : 'mark-undone')}
            title="Say what is missing; the agent goes back to work and the project goal opens again">
            Mark undone…
          </button>
        )}
        {actions.edit && <button type="button" className="bc-ctrl-btn" disabled={busy} onClick={() => setForm(form === 'edit' ? null : 'edit')}>Change limits…</button>}
        {actions.stop && (
          <button type="button" className="bc-ctrl-btn" disabled={busy}
            onClick={() => { if (window.confirm(`Stop ${run.id}? A stopped run cannot be resumed.`)) void change('stop') }}>
            Stop
          </button>
        )}
        {view.checks.length > 0 && (
          <button type="button" className={styles.linkButton} onClick={() => setShowChecks((v) => !v)}>
            {showChecks ? 'Hide' : 'Show'} {view.checks.length} checks
          </button>
        )}
      </div>

      {(form === 'resume' || form === 'mark-undone') && (
        <form className={styles.form} onSubmit={submitNote}>
          <label className={styles.field}>
            {form === 'resume' ? 'Note for the agent (optional)' : 'What is missing'}
            <textarea name="goal_run_note" rows={3} value={note} onChange={(e) => setNote(e.target.value)} autoFocus />
          </label>
          <div className={styles.actions}>
            <button type="submit" className="bc-ctrl-btn" disabled={busy || (form === 'mark-undone' && note.trim() === '')}>
              {form === 'resume' ? 'Resume' : 'Mark undone'}
            </button>
            <button type="button" className="bc-ctrl-btn" onClick={() => setForm(null)}>Cancel</button>
          </div>
        </form>
      )}
      {form === 'edit' && (
        <GoalRunLimitsForm run={run} busy={busy} onCancel={() => setForm(null)}
          onSubmit={(request) => void act(() => updateGoalRun(fetchFn, basePath, run, request))} />
      )}
      {error && <div className={styles.error} role="alert">{error}</div>}
      {showChecks && <GoalRunChecks checks={view.checks} />}
    </div>
  )
}

function GoalRunLimitsForm({
  run,
  busy,
  onSubmit,
  onCancel,
}: {
  run: GoalRun
  busy: boolean
  onSubmit: (request: UpdateGoalRunRequest) => void
  onCancel: () => void
}): JSX.Element {
  const [persistence, setPersistence] = useState(run.persistence)
  const [cost, setCost] = useState(String(run.maximum_cost_usd))
  const [rounds, setRounds] = useState(String(run.maximum_continuations))
  const [minutes, setMinutes] = useState(run.maximum_duration_minutes > 0 ? String(run.maximum_duration_minutes) : '')
  const [problem, setProblem] = useState<string | null>(null)

  const submit = (event: FormEvent) => {
    event.preventDefault()
    const costLimit = parseLimit(cost, 'The spending limit')
    const roundsLimit = parseLimit(rounds, 'Rounds', { whole: true })
    const minutesLimit = parseLimit(minutes, 'Minutes', { whole: true, optional: true })
    const first = costLimit.error ?? roundsLimit.error ?? minutesLimit.error
    if (first) {
      setProblem(first)
      return
    }
    setProblem(null)
    const request: UpdateGoalRunRequest = {}
    if (persistence !== run.persistence) request.persistence = persistence
    if (costLimit.value !== run.maximum_cost_usd) request.maximum_cost_usd = costLimit.value
    if (roundsLimit.value !== run.maximum_continuations) request.maximum_continuations = roundsLimit.value
    const minutesValue = minutesLimit.value ?? 0
    if (minutesValue !== run.maximum_duration_minutes) request.maximum_duration_minutes = minutesValue
    onSubmit(request)
  }

  return (
    <form className={styles.form} onSubmit={submit}>
      <div className={styles.formRow}>
        <label className={styles.field}>
          Level
          <select name="goal_run_level" value={persistence} onChange={(e) => setPersistence(e.target.value)}>
            {GOAL_RUN_LEVELS.map((level) => <option key={level.value} value={level.value}>{level.label}</option>)}
          </select>
        </label>
        <label className={styles.field}>
          Spending limit ($)
          <input name="goal_run_cost" className={styles.numberInput} inputMode="decimal" value={cost} onChange={(e) => setCost(e.target.value)} />
        </label>
        <label className={styles.field}>
          Rounds
          <input name="goal_run_rounds" className={styles.numberInput} inputMode="numeric" value={rounds} onChange={(e) => setRounds(e.target.value)} />
        </label>
        <label className={styles.field}>
          Minutes (empty: none)
          <input name="goal_run_minutes" className={styles.numberInput} inputMode="numeric" value={minutes} onChange={(e) => setMinutes(e.target.value)} />
        </label>
      </div>
      <div className={styles.actions}>
        <button type="submit" className="bc-ctrl-btn" disabled={busy}>Save</button>
        <button type="button" className="bc-ctrl-btn" onClick={onCancel}>Cancel</button>
      </div>
      {problem && <div className={styles.error}>{problem}</div>}
    </form>
  )
}

function GoalRunChecks({ checks }: { checks: readonly GoalRunCheck[] }): JSX.Element {
  return (
    <ol className={styles.checks}>
      {checks.map((check) => (
        <li key={check.id}>
          <span className={styles.muted}>{timeAgo(check.created_at)} · {check.decision.replace('_', ' ')} · ${check.spent_usd.toFixed(2)}</span>
          {' '}{check.summary}
        </li>
      ))}
    </ol>
  )
}

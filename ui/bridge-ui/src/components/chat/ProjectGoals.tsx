import { readErrorBody } from '@kayushkin/chat-core'
import { useCallback, useEffect, useMemo, useState } from 'react'
import type { FormEvent, JSX } from 'react'
import type { GoalRun, GoalRunPersistence, GoalRunView } from '@kayushkin/llm-bridge-types'
import type { Goal, Project } from '@kayushkin/project-store-types'
import { useBridgeConfig } from '../../context'
import {
  GOAL_RUN_LEVELS,
  createChatForGoalRun,
  goalRunIsOpen,
  goalRunLimitsLine,
  listGoalRunsOfProjectGoals,
  parseLimit,
  runsByProjectGoal,
  startGoalRun,
} from '../../goalRuns'
import { PROJECTS_PAGE_AUTHOR, projectGoalPath, projectGoalsPath, type GoalListAnswer } from '../../projects'
import { useProjectStore } from '../../useProjectStore'
import { timeAgo } from '../../utils'
import { AddressedButton } from '../AddressedButton'
import { GoalRunCard, GoalRunStateChip } from './GoalRunCard'
import { RefChip } from './RefChip'
import { useNewSessionTarget } from './useNewSessionTarget'
import { useSessionAddress } from './useSessionAddress'
import styles from './GoalRuns.module.css'
import projectStyles from './ProjectsView.module.css'

// The project page's goals: each project goal (project-store), the goal runs
// that serve it (llm-bridge-server), and a way to start one. Starting a run
// opens a new chat where "+ New" would, files it under this project, starts
// the run there and opens the chat, so the run is also seen in the session it
// drives. A proposed goal (an agent's) waits for a person to accept or
// dismiss it before a run can serve it.

async function readJSON<T>(response: Response, what: string): Promise<T> {
  if (!response.ok) {
    const body = await readErrorBody(response)
    throw new Error(`${what}: ${response.status}${body ? ` — ${body}` : ''}`)
  }
  return (await response.json()) as T
}

export function ProjectGoals({
  project,
  onActivateSession,
}: {
  project: Project
  onActivateSession: (sessionId: string) => void
}): JSX.Element | null {
  const { fetch: fetchFn, basePath, projectsBasePath } = useBridgeConfig()
  const [goals, setGoals] = useState<Goal[] | null>(null)
  const [runs, setRuns] = useState<GoalRun[]>([])
  const [error, setError] = useState<string | null>(null)

  const load = useCallback(async () => {
    if (!projectsBasePath) return
    try {
      const answer = await readJSON<GoalListAnswer>(await fetchFn(projectGoalsPath(projectsBasePath, project.id)), 'read the goals')
      setGoals(answer.goals)
      setRuns(await listGoalRunsOfProjectGoals(fetchFn, basePath, answer.goals.map((goal) => goal.id)))
      setError(null)
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
    }
  }, [fetchFn, basePath, projectsBasePath, project.id])

  useEffect(() => {
    setGoals(null)
    setRuns([])
    void load()
  }, [load])

  const runsByGoal = useMemo(() => runsByProjectGoal(runs), [runs])

  if (!projectsBasePath) return null
  const live = (goals ?? []).filter((goal) => goal.state !== 'dismissed')
  return (
    <section className={projectStyles.panel} aria-label="Goals">
      <div className={projectStyles.panelHead}>
        <h3 className={projectStyles.subTitle}>Goals<span className={projectStyles.countBadge}>{live.filter((g) => g.state === 'open').length}</span></h3>
      </div>
      {error && <p className={styles.error} role="alert">{error}</p>}
      {goals === null && !error && <p className={styles.muted}>Loading…</p>}
      {goals !== null && live.length === 0 && <p className={styles.muted}>No goal yet. Add one below; a goal run can then work toward it.</p>}
      <ul className={styles.goalList}>
        {live.map((goal) => (
          <ProjectGoalRow key={goal.id} goal={goal} project={project} runs={runsByGoal.get(goal.id) ?? []}
            onChanged={() => void load()} onActivateSession={onActivateSession} />
        ))}
      </ul>
      <AddGoalForm projectId={project.id} onAdded={() => void load()} />
    </section>
  )
}

function ProjectGoalRow({
  goal,
  project,
  runs,
  onChanged,
  onActivateSession,
}: {
  goal: Goal
  project: Project
  runs: GoalRun[]
  onChanged: () => void
  onActivateSession: (sessionId: string) => void
}): JSX.Element {
  const { fetch: fetchFn, projectsBasePath } = useBridgeConfig()
  const sessionAddress = useSessionAddress()
  const [starting, setStarting] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [opened, setOpened] = useState<string | null>(null)
  const openRun = runs.find(goalRunIsOpen)

  const setState = async (state: string) => {
    setBusy(true)
    setError(null)
    try {
      await readJSON<Goal>(await fetchFn(projectGoalPath(projectsBasePath, goal.id), {
        method: 'PATCH',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ state }),
      }), state === 'open' ? 'accept the goal' : 'dismiss the goal')
      onChanged()
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
    } finally {
      setBusy(false)
    }
  }

  return (
    <li className={styles.goal} data-goal-id={goal.id}>
      <div className={styles.headLine}>
        <span className={styles.goalStatement}>{goal.statement}</span>
        <span className={styles.state} data-state={goal.state === 'reached' ? 'complete' : goal.state === 'open' ? 'active' : goal.state}>{goal.state}</span>
        <RefChip kind="registered" refId={goal.id} />
      </div>
      {goal.done_when && <div className={styles.muted}>Done when: {goal.done_when}</div>}
      {goal.closed_because && <div className={styles.muted}>{goal.closed_because}</div>}
      <div className={styles.actions}>
        {goal.state === 'proposed' && (
          <>
            <button type="button" className="bc-ctrl-btn" disabled={busy} onClick={() => void setState('open')}>Accept</button>
            <button type="button" className="bc-ctrl-btn" disabled={busy} onClick={() => void setState('dismissed')}>Dismiss</button>
          </>
        )}
        {goal.state === 'open' && !openRun && (
          <button type="button" className="bc-ctrl-btn" onClick={() => setStarting((v) => !v)}>
            {starting ? 'Cancel' : 'Work on it…'}
          </button>
        )}
      </div>
      {error && <div className={styles.error} role="alert">{error}</div>}
      {starting && (
        <StartGoalRunForm goal={goal} project={project}
          onStarted={(view) => {
            setStarting(false)
            onChanged()
            onActivateSession(view.run.session_id)
          }} />
      )}
      {runs.length > 0 && (
        <ul className={styles.runList} aria-label="Goal runs">
          {runs.map((run) => (
            <li key={run.id}>
              <div className={styles.runRow}>
                <GoalRunStateChip run={run} />
                <span className={styles.muted}>{goalRunLimitsLine(run)}</span>
                <span className={styles.muted}>{timeAgo(run.updated_at)}</span>
                <AddressedButton href={sessionAddress(run.session_id)} className={styles.linkButton} onPress={() => onActivateSession(run.session_id)}>open the chat</AddressedButton>
                <button type="button" className={styles.linkButton} onClick={() => setOpened(opened === run.id ? null : run.id)}>
                  {opened === run.id ? 'hide' : 'details'}
                </button>
              </div>
              {opened === run.id && <RunDetails run={run} onChanged={onChanged} />}
            </li>
          ))}
        </ul>
      )}
    </li>
  )
}

/** The whole card of one run, read with its checks when opened. */
function RunDetails({ run, onChanged }: { run: GoalRun; onChanged: () => void }): JSX.Element {
  const { fetch: fetchFn, basePath } = useBridgeConfig()
  const [view, setView] = useState<GoalRunView | null>(null)
  const [error, setError] = useState<string | null>(null)
  useEffect(() => {
    let current = true
    fetchFn(`${basePath}/goal-runs/${encodeURIComponent(run.id)}`)
      .then((response) => readJSON<GoalRunView>(response, 'read the goal run'))
      .then((answer) => { if (current) setView(answer) })
      .catch((e: unknown) => { if (current) setError(e instanceof Error ? e.message : String(e)) })
    return () => { current = false }
  }, [fetchFn, basePath, run.id, run.updated_at])
  if (error) return <div className={styles.error} role="alert">{error}</div>
  if (!view) return <div className={styles.muted}>Loading…</div>
  return <GoalRunCard view={view} onChanged={(next) => { setView(next); onChanged() }} />
}

function StartGoalRunForm({
  goal,
  project,
  onStarted,
}: {
  goal: Goal
  project: Project
  onStarted: (view: GoalRunView) => void
}): JSX.Element {
  const { fetch: fetchFn, basePath } = useBridgeConfig()
  const target = useNewSessionTarget()
  const { moveSession } = useProjectStore()
  const [objective, setObjective] = useState(goal.statement)
  const [persistence, setPersistence] = useState<GoalRunPersistence>('steady')
  const [cost, setCost] = useState('')
  const [rounds, setRounds] = useState('')
  const [minutes, setMinutes] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)

  const submit = async (event: FormEvent) => {
    event.preventDefault()
    const costLimit = parseLimit(cost, 'The spending limit')
    const roundsLimit = parseLimit(rounds, 'Rounds', { whole: true, optional: true })
    const minutesLimit = parseLimit(minutes, 'Minutes', { whole: true, optional: true })
    const problem = (objective.trim() === '' ? 'The objective is required' : undefined) ?? costLimit.error ?? roundsLimit.error ?? minutesLimit.error
    if (problem) {
      setError(problem)
      return
    }
    const opts = target.opts
    if (!target.ready || !opts) {
      setError('No new-chat target is recorded yet. Start one chat with "+ New" first, so this knows where to start one.')
      return
    }
    setBusy(true)
    setError(null)
    let sessionId: string | null = null
    try {
      sessionId = await createChatForGoalRun(fetchFn, basePath, opts)
      await moveSession(sessionId, project.id)
      const view = await startGoalRun(fetchFn, basePath, sessionId, {
        objective: objective.trim(),
        persistence,
        maximum_cost_usd: costLimit.value as number,
        ...(roundsLimit.value !== undefined ? { maximum_continuations: roundsLimit.value } : {}),
        ...(minutesLimit.value !== undefined ? { maximum_duration_minutes: minutesLimit.value } : {}),
        project_goal_id: goal.id,
      })
      onStarted(view)
    } catch (e) {
      const message = e instanceof Error ? e.message : String(e)
      setError(sessionId ? `${message} (the chat ${sessionId} was made and is empty)` : message)
    } finally {
      setBusy(false)
    }
  }

  return (
    <form className={styles.form} onSubmit={(e) => void submit(e)}>
      <label className={styles.field}>
        Objective
        <textarea name="goal_run_objective" rows={2} value={objective} onChange={(e) => setObjective(e.target.value)} />
      </label>
      <div className={styles.levels} role="radiogroup" aria-label="How hard to push">
        {GOAL_RUN_LEVELS.map((level) => (
          <label key={level.value} className={styles.level} data-chosen={persistence === level.value}>
            <input type="radio" name="goal_run_level" value={level.value} checked={persistence === level.value} onChange={() => setPersistence(level.value)} />
            <strong>{level.label}</strong>
            <span className={styles.muted}>{level.meaning}</span>
          </label>
        ))}
      </div>
      <div className={styles.formRow}>
        <label className={styles.field}>
          Spending limit ($)
          <input name="goal_run_cost" className={styles.numberInput} inputMode="decimal" value={cost} onChange={(e) => setCost(e.target.value)} required />
        </label>
        <label className={styles.field}>
          Rounds (empty: the level's)
          <input name="goal_run_rounds" className={styles.numberInput} inputMode="numeric" value={rounds} onChange={(e) => setRounds(e.target.value)} />
        </label>
        <label className={styles.field}>
          Minutes (empty: none)
          <input name="goal_run_minutes" className={styles.numberInput} inputMode="numeric" value={minutes} onChange={(e) => setMinutes(e.target.value)} />
        </label>
      </div>
      <div className={styles.actions}>
        <button type="submit" className="bc-ctrl-btn" disabled={busy || !target.ready}>{busy ? 'Starting…' : 'Start in a new chat'}</button>
        <span className={styles.muted}>The spending limit is checked between turns, so one turn can pass it.</span>
      </div>
      {error && <div className={styles.error} role="alert">{error}</div>}
    </form>
  )
}

function AddGoalForm({ projectId, onAdded }: { projectId: string; onAdded: () => void }): JSX.Element {
  const { fetch: fetchFn, projectsBasePath } = useBridgeConfig()
  const [statement, setStatement] = useState('')
  const [doneWhen, setDoneWhen] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)

  const submit = async (event: FormEvent) => {
    event.preventDefault()
    if (statement.trim() === '') return
    setBusy(true)
    setError(null)
    try {
      await readJSON<Goal>(await fetchFn(projectGoalsPath(projectsBasePath, projectId), {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          statement: statement.trim(),
          ...(doneWhen.trim() ? { done_when: doneWhen.trim() } : {}),
          state: 'open',
          created_by: PROJECTS_PAGE_AUTHOR,
        }),
      }), 'add the goal')
      setStatement('')
      setDoneWhen('')
      onAdded()
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
    } finally {
      setBusy(false)
    }
  }

  return (
    <form className={styles.form} onSubmit={(e) => void submit(e)} style={{ marginTop: 8 }}>
      <div className={styles.formRow}>
        <label className={styles.field} style={{ flex: '2 1 16em' }}>
          New goal
          <input name="goal_statement" value={statement} onChange={(e) => setStatement(e.target.value)} placeholder="What should be true…" />
        </label>
        <label className={styles.field} style={{ flex: '2 1 16em' }}>
          Done when (optional)
          <input name="goal_done_when" value={doneWhen} onChange={(e) => setDoneWhen(e.target.value)} placeholder="How to tell it is done" />
        </label>
        <button type="submit" className="bc-ctrl-btn" disabled={busy || statement.trim() === ''}>{busy ? 'Adding…' : 'Add goal'}</button>
      </div>
      {error && <div className={styles.error} role="alert">{error}</div>}
    </form>
  )
}

import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import type { JSX, ReactNode, RefObject } from 'react'
import { useChatContext, useOpenSignalsByAttention, type SessionSummary, type SignalRequest, readErrorBody } from '@kayushkin/chat-core'
import type { Link, Project, RepoRollup, Rollup, RollupsAnswer } from '@kayushkin/project-store-types'
import { useBridgeConfig } from '../../context'
import { formatAgeCompact, formatCost } from '../../utils'
import { useProjectStore } from '../../useProjectStore'
import {
  WAITING_WORK_STATE,
  attentionTotal,
  commitsPerDay,
  filedSessionSpend,
  lastActivitySeconds,
  newestDeploySeconds,
  openCardCounts,
  openNextSteps,
  projectAttention,
  projectPathName,
  projectRollupPath,
  projectRollupsPath,
  projectSections,
  sessionsFiledByProject,
  unmergedBranchCount,
  vocabularyPath,
  type ProjectAttention,
  type ProjectTreeRow,
  type ProjectVocabulary,
} from '../../projects'
import {
  LANDING_VIEWS,
  LANDING_VIEW_LABELS,
  LANDING_VIEW_STORAGE_KEY,
  TABLE_SORT_STORAGE_KEY,
  idsByScore,
  parseLandingView,
  parseTableSort,
  projectSessionIds,
  projectsNeedingAttention,
  questionCount,
  questionRequestsOfSessions,
  type LandingView,
  type TableSort,
} from '../../projectViews'
import { ProjectPage, StageChip, type ProjectQuestions, type RollupSlot } from './ProjectPage'
import { EffortChart, ProjectTimeline, StageBoard } from './ProjectsLandingViews'
import { RefChip } from './RefChip'
import { SessionsToFile } from './SessionsToFile'
import { AddressedButton } from '../AddressedButton'
import { useProjectAddress } from './useProjectAddress'
import styles from './ProjectsView.module.css'

// The projects, opened in the chat's workspace in place of the thread, as the
// work graph is (`?view=projects`, and `&project=` for one project's page).
// The landing page is a table with a row per project: each area with its
// projects under it, then what sits under no area; a row opens the project's page. project-store
// keeps every project's rollup worked out ahead (`GET /rollups`), so the
// landing draws the whole table from one answer at once, then asks for a
// fresh set and changes each cell where it stands, marking what changed. No
// row grows, moves or appears while it loads: rows have one height, and the
// order changes only when the person picks one. The rules for reading a
// rollup are `src/projects.ts` and `src/projectViews.ts`; this file fetches
// and draws.
//
// Ids are written in full everywhere, so the chat's reference detection and a
// copy of the text both carry the whole id.

/** How often the open landing reads project-store's rollups again, to show
 *  what its own refreshes found. The read answers from memory. */
const LANDING_REREAD_MS = 60_000

/** How often the "as of" age in the header is redrawn. */
const AGE_REDRAW_MS = 30_000

async function readJSON<T>(response: Response, what: string): Promise<T> {
  if (!response.ok) {
    const body = await readErrorBody(response)
    throw new Error(`${what}: ${response.status} ${response.statusText}${body ? ` — ${body}` : ''}`)
  }
  return (await response.json()) as T
}

function ageFromSeconds(seconds: number): string | null {
  return seconds > 0 ? formatAgeCompact(new Date(seconds * 1000).toISOString()) : null
}

/** The slot a project's place in a RollupsAnswer fills. */
function slotOf(answer: RollupsAnswer['rollups'][number]): RollupSlot {
  if (answer.rollup) return { rollup: answer.rollup, error: null }
  return { rollup: null, error: answer.error || `project-store sent neither a rollup nor an error for ${answer.project_id}` }
}

/** Redraws the caller every `intervalMs`, for text that says how long ago. */
function useRedrawEvery(intervalMs: number): void {
  const [, setTick] = useState(0)
  useEffect(() => {
    const timer = setInterval(() => setTick((n) => n + 1), intervalMs)
    return () => clearInterval(timer)
  }, [intervalMs])
}

function spendText(spendUsd: number, sessionsWithoutSpend: number): string {
  return sessionsWithoutSpend > 0 ? `${formatCost(spendUsd)} (+${sessionsWithoutSpend} unknown)` : formatCost(spendUsd)
}

export interface ProjectsViewProps {
  /** The project whose page is open, or null for the landing page. */
  projectId: string | null
  onOpenProject: (projectId: string | null) => void
  /** Open a session in the chat, closing this view. */
  onSelectSession: (sessionId: string) => void
  onClose: () => void
}

export function ProjectsView({ projectId, onOpenProject, onSelectSession, onClose }: ProjectsViewProps): JSX.Element {
  const { fetch: fetchFn, projectsBasePath } = useBridgeConfig()
  const { api } = useChatContext()
  const { projects, sessionLinks, error: storeError, loaded, refresh } = useProjectStore()

  const [rollups, setRollups] = useState<ReadonlyMap<string, RollupSlot>>(new Map())
  const [rollupsComputedAt, setRollupsComputedAt] = useState<number | null>(null)
  const [rollupsError, setRollupsError] = useState<string | null>(null)
  const [vocabulary, setVocabulary] = useState<ProjectVocabulary | null>(null)
  const [summaries, setSummaries] = useState<ReadonlyMap<string, SessionSummary>>(new Map())
  const [summariesLoaded, setSummariesLoaded] = useState(false)
  const [summaryError, setSummaryError] = useState<string | null>(null)
  const [reloadSignal, setReloadSignal] = useState(0)
  const [landingLoading, setLandingLoading] = useState(false)
  const [pageLoading, setPageLoading] = useState(false)
  /** Whether the landing has drawn from project-store's kept rollups yet;
   *  after that it asks only for fresh ones. */
  const landingHasRollups = useRef(false)

  const projectsById = useMemo(() => new Map(projects.map((p) => [p.id, p])), [projects])
  const filedByProject = useMemo(() => sessionsFiledByProject(sessionLinks), [sessionLinks])
  const filedSessionIds = useMemo(
    () => [...new Set(sessionLinks.map((l) => l.entity_ref))].sort(),
    [sessionLinks],
  )
  const filedKey = filedSessionIds.join(',')

  useEffect(() => {
    if (!projectsBasePath) return
    let canceled = false
    fetchFn(vocabularyPath(projectsBasePath))
      .then((r) => readJSON<ProjectVocabulary>(r, 'project-store vocabulary'))
      .then((v) => { if (!canceled) setVocabulary(v) })
      .catch((error: Error) => console.error(error))
    return () => { canceled = true }
  }, [fetchFn, projectsBasePath])

  // The landing: every rollup from one answer. The first read takes what
  // project-store kept, which it answers from memory, and the table draws
  // whole; then a fresh set corrects it in place. A refresh asks only for a
  // fresh set, and the open landing reads the kept set again now and then.
  useEffect(() => {
    if (!projectsBasePath || projectId !== null) return
    let canceled = false
    const read = async (fresh: boolean): Promise<void> => {
      const answer = await fetchFn(projectRollupsPath(projectsBasePath, fresh)).then((r) =>
        readJSON<RollupsAnswer>(r, fresh ? 'rollups worked out now' : 'rollups'),
      )
      if (canceled) return
      setRollups((previous) => {
        const next = new Map(previous)
        for (const slot of answer.rollups) next.set(slot.project_id, slotOf(slot))
        return next
      })
      setRollupsComputedAt(answer.computed_at)
      setRollupsError(null)
    }
    const fail = (error: unknown) => {
      if (!canceled) setRollupsError(error instanceof Error ? error.message : String(error))
    }
    setLandingLoading(true)
    void (async () => {
      try {
        if (!landingHasRollups.current) {
          await read(false)
          landingHasRollups.current = true
        }
        await read(true)
      } catch (error) {
        fail(error)
      } finally {
        if (!canceled) setLandingLoading(false)
      }
    })()
    const timer = setInterval(() => {
      if (typeof document !== 'undefined' && document.hidden) return
      read(false).catch(fail)
    }, LANDING_REREAD_MS)
    return () => {
      canceled = true
      clearInterval(timer)
      setLandingLoading(false)
    }
  }, [fetchFn, projectsBasePath, projectId, reloadSignal])

  // A project's page reads its own rollup fresh, as before; the landing's
  // copy shows until it arrives.
  useEffect(() => {
    if (!projectsBasePath || projectId === null) return
    let canceled = false
    setPageLoading(true)
    fetchFn(projectRollupPath(projectsBasePath, projectId))
      .then((r) => readJSON<Rollup>(r, `rollup of ${projectId}`))
      .then((rollup): RollupSlot => ({ rollup, error: null }))
      .catch((error: unknown): RollupSlot => ({ rollup: null, error: error instanceof Error ? error.message : String(error) }))
      .then((slot) => { if (!canceled) setRollups((previous) => new Map(previous).set(projectId, slot)) })
      .finally(() => { if (!canceled) setPageLoading(false) })
    return () => {
      canceled = true
      setPageLoading(false)
    }
  }, [fetchFn, projectsBasePath, projectId, reloadSignal])

  // The filed sessions' rows, for names, states and spend: one lookup by id,
  // because most of them are long past the sidebar's loaded page.
  useEffect(() => {
    if (filedKey === '') return
    let canceled = false
    const ids = filedKey.split(',')
    api
      .getSummary({ sessionIds: ids, limit: ids.length })
      .then((answer) => {
        if (canceled) return
        setSummaries(new Map(answer.sessions.map((s) => [s.sessionId, s])))
        setSummariesLoaded(true)
        setSummaryError(null)
      })
      .catch((error: Error) => { if (!canceled) setSummaryError(error.message) })
    return () => { canceled = true }
  }, [api, filedKey, reloadSignal])

  const reload = useCallback(() => {
    void refresh()
    setReloadSignal((n) => n + 1)
  }, [refresh])

  // Every session's open signals, from the one read the chat shares, split
  // into the operator's and background agents'. Each project takes the
  // question groups of the sessions at work on it.
  const openSignals = useOpenSignalsByAttention()
  const questionsByProject = useMemo(() => {
    const out = new Map<string, ProjectQuestions>()
    for (const [id, slot] of rollups) {
      if (!slot.rollup) continue
      const sessionIds = projectSessionIds(slot.rollup)
      out.set(id, {
        operator: questionRequestsOfSessions<SignalRequest>(openSignals.operator.requests, sessionIds),
        background: questionRequestsOfSessions<SignalRequest>(openSignals.background.requests, sessionIds),
      })
    }
    return out
  }, [rollups, openSignals.operator.requests, openSignals.background.requests])

  if (!projectsBasePath) {
    return (
      <div className="bc-workspace bc-workspace-focused">
        <ProjectsHeader title="Projects" onClose={onClose} />
        <p className={styles.notice}>
          This host does not proxy project-store, so there are no projects to show (the host sets
          <code> projectsBasePath</code>).
        </p>
      </div>
    )
  }

  const open = projectId ? projectsById.get(projectId) ?? null : null
  const errors = [storeError, summaryError, projectId ? null : rollupsError].filter((e): e is string => !!e)

  return (
    <div className={`bc-workspace bc-workspace-focused ${styles.page}`} role="region" aria-label="Projects">
      <ProjectsHeader
        title={open ? projectPathName(open, projectsById) : 'Projects'}
        onBack={projectId ? () => onOpenProject(null) : undefined}
        onRefresh={reload}
        loading={projectId ? pageLoading : landingLoading}
        asOf={projectId ? null : rollupsComputedAt}
        onClose={onClose}
      />
      {errors.map((e) => <p key={e} className={styles.error}>{e}</p>)}
      <div className={styles.scroll}>
        {!loaded ? (
          <p className={`${styles.notice} bc-delayed-loading-message`}>Loading…</p>
        ) : projectId ? (
          open ? (
            <ProjectPage
              project={open}
              slot={rollups.get(open.id) ?? null}
              projectsById={projectsById}
              vocabulary={vocabulary}
              summaries={summaries}
              onOpenProject={onOpenProject}
              onSelectSession={onSelectSession}
              onChanged={reload}
              questions={questionsByProject.get(open.id) ?? null}
              questionsError={openSignals.error}
              onQuestionAnswered={openSignals.reload}
            />
          ) : (
            <p className={styles.notice}>project-store has no live project {projectId}.</p>
          )
        ) : (
          <Landing
            projects={projects}
            sessionLinks={sessionLinks}
            rollups={rollups}
            filedByProject={filedByProject}
            summaries={summaries}
            summariesLoaded={summariesLoaded || filedKey === ''}
            vocabulary={vocabulary}
            questionsByProject={questionsByProject}
            onOpenProject={onOpenProject}
            onSelectSession={onSelectSession}
            onChanged={reload}
            reloadSignal={reloadSignal}
          />
        )}
      </div>
    </div>
  )
}

function ProjectsHeader({
  title,
  onBack,
  onRefresh,
  loading,
  asOf,
  onClose,
}: {
  title: string
  onBack?: () => void
  onRefresh?: () => void
  loading?: boolean
  /** When the rollups shown were worked out, in unix seconds. */
  asOf?: number | null
  onClose: () => void
}): JSX.Element {
  useRedrawEvery(AGE_REDRAW_MS)
  const projectAddress = useProjectAddress()
  const age = asOf ? ageFromSeconds(asOf) : null
  return (
    <div className="bc-header">
      <div className={`bc-header-row ${styles.headerRow}`}>
        {onBack ? (
          <AddressedButton href={projectAddress(null)} className={`bc-ctrl-btn ${styles.headerFixed}`} onPress={onBack} title="All projects" aria-label="All projects">
            ← <span className={styles.headerBackWords}>All projects</span>
          </AddressedButton>
        ) : (
          <span aria-hidden>▦</span>
        )}
        <span className={`bc-session-name ${styles.headerTitle}`} style={{ fontWeight: 600 }} title={title}>{title}</span>
        <span className={styles.headerEnd}>
          {asOf !== undefined && (
            <span className={styles.freshness} title="When project-store worked out the numbers shown">
              {loading ? 'checking…' : age ? `as of ${age} ago` : ''}
            </span>
          )}
          {onRefresh && (
            <button type="button" className="bc-ctrl-btn" onClick={onRefresh} disabled={loading}>Refresh</button>
          )}
          <button type="button" className="bc-ctrl-btn" onClick={onClose} aria-label="Close the projects" title="Close the projects">✕</button>
        </span>
      </div>
    </div>
  )
}

// ---------------------------------------------------------------------------
// Landing
// ---------------------------------------------------------------------------

function Landing({
  projects,
  sessionLinks,
  rollups,
  filedByProject,
  summaries,
  summariesLoaded,
  vocabulary,
  questionsByProject,
  onOpenProject,
  onSelectSession,
  onChanged,
  reloadSignal,
}: {
  projects: Project[]
  sessionLinks: Link[]
  rollups: ReadonlyMap<string, RollupSlot>
  filedByProject: ReadonlyMap<string, string[]>
  summaries: ReadonlyMap<string, SessionSummary>
  /** False until the filed sessions' rows have arrived, so spend shows a
   *  placeholder rather than $0. */
  summariesLoaded: boolean
  vocabulary: ProjectVocabulary | null
  questionsByProject: ReadonlyMap<string, ProjectQuestions>
  onOpenProject: (projectId: string) => void
  onSelectSession: (sessionId: string) => void
  onChanged: () => void
  reloadSignal: number
}): JSX.Element {
  const [view, setView] = useState<LandingView>(() => parseLandingView(localStorage.getItem(LANDING_VIEW_STORAGE_KEY)))
  const chooseView = (next: LandingView) => {
    setView(next)
    localStorage.setItem(LANDING_VIEW_STORAGE_KEY, next)
  }
  const nowSeconds = Math.floor(Date.now() / 1000)
  // Only the operator's questions count as needing you; a background agent's
  // are on the project's page, as they are in the chat.
  const attentionOf = (projectId: string): ProjectAttention | null => {
    const rollup = rollups.get(projectId)?.rollup
    if (!rollup) return null
    return projectAttention(rollup, nowSeconds, questionCount(questionsByProject.get(projectId)?.operator ?? []))
  }
  if (projects.length === 0) return <p className={styles.notice}>project-store holds no live project.</p>
  return (
    <>
      <div className={styles.viewTabs} role="tablist" aria-label="How to show the projects">
        {LANDING_VIEWS.map((choice) => (
          <button key={choice} type="button" role="tab" aria-selected={choice === view}
            className={`bc-ctrl-btn ${choice === view ? 'bc-ctrl-btn-active' : ''}`} onClick={() => chooseView(choice)}>
            {LANDING_VIEW_LABELS[choice]}
          </button>
        ))}
      </div>
      <SessionsToFile projects={projects} sessionLinks={sessionLinks} onSelectSession={onSelectSession} onChanged={onChanged}
        reloadSignal={reloadSignal} />
      {view === 'timeline' && <ProjectTimeline projects={projects} onOpenProject={onOpenProject} />}
      {view === 'stages' && (
        <StageBoard projects={projects} stages={vocabulary?.stages ?? null} rollups={rollups} attentionOf={attentionOf}
          onOpenProject={onOpenProject} onChanged={onChanged} />
      )}
      {view === 'effort' && (
        <EffortChart projects={projects} rollups={rollups} filedByProject={filedByProject} summaries={summaries} onOpenProject={onOpenProject} />
      )}
      {view === 'table' && (
        <ProjectTable projects={projects} rollups={rollups} filedByProject={filedByProject} summaries={summaries}
          summariesLoaded={summariesLoaded} attentionOf={attentionOf} nowSeconds={nowSeconds} onOpenProject={onOpenProject} />
      )}
    </>
  )
}

// ---------------------------------------------------------------------------
// Table
// ---------------------------------------------------------------------------

const TABLE_SORT_LABELS: Record<TableSort, string> = { tree: 'Project', needs: 'Needs you', activity: 'Active' }

interface TableRow {
  project: Project
  /** Indent under the parent; 0 in any order but the tree's. */
  depth: number
  /** The section heading to draw above this row, in the tree's order. */
  sectionStart: 'Projects' | 'Streams' | null
}

/** The rows in the order chosen. The tree is the project tree: the areas, each
 *  heading its own, then the projects and the streams under no area; another order is worked out when it is chosen, or when the first
 *  rollups arrive, and then held, so a number that changes moves no row. */
function useTableRows(
  projects: Project[],
  sort: TableSort,
  sortChosenTimes: number,
  rollups: ReadonlyMap<string, RollupSlot>,
  scoreOf: (project: Project) => number | null,
): TableRow[] {
  const sections = useMemo(() => projectSections(projects), [projects])
  const projectIdsKey = projects.map((p) => p.id).join(',')
  const freezeKey = `${sort}:${sortChosenTimes}:${rollups.size > 0}:${projectIdsKey}`
  const [frozen, setFrozen] = useState<{ key: string; ids: string[] }>({ key: '', ids: [] })
  // Working the order out while rendering, React's way to keep what an
  // earlier render decided: it renders again before anything is drawn.
  if (sort !== 'tree' && frozen.key !== freezeKey) setFrozen({ key: freezeKey, ids: idsByScore(projects, scoreOf) })
  return useMemo(() => {
    if (sort === 'tree') {
      const withSection = (rows: ProjectTreeRow[], heading: TableRow['sectionStart']): TableRow[] =>
        rows.map((row, index) => ({ project: row.project, depth: row.depth, sectionStart: index === 0 ? heading : null }))
      return [
        ...withSection(sections.areas, null),
        ...withSection(sections.projects, 'Projects'),
        ...withSection(sections.streams, 'Streams'),
      ]
    }
    const byId = new Map(projects.map((p) => [p.id, p]))
    return frozen.ids.flatMap((id) => {
      const project = byId.get(id)
      return project ? [{ project, depth: 0, sectionStart: null }] : []
    })
  }, [sort, sections, projects, frozen.ids])
}

/** Slides rows from where they were to where a new order puts them, so a
 *  sort the person asked for reads as motion rather than a jump. */
function useRowsSlide(body: RefObject<HTMLTableSectionElement | null>, orderKey: string): () => void {
  const before = useRef<Map<string, number> | null>(null)
  useLayoutEffect(() => {
    const tops = before.current
    before.current = null
    if (!tops || !body.current) return
    for (const row of body.current.querySelectorAll<HTMLTableRowElement>('tr[data-project-id]')) {
      const top = tops.get(row.dataset.projectId ?? '')
      const delta = top === undefined ? 0 : top - row.getBoundingClientRect().top
      if (delta) row.animate([{ transform: `translateY(${delta}px)` }, { transform: 'translateY(0)' }], { duration: 400, easing: 'cubic-bezier(.2,.8,.2,1)' })
    }
  }, [body, orderKey])
  return () => {
    if (!body.current) return
    const tops = new Map<string, number>()
    for (const row of body.current.querySelectorAll<HTMLTableRowElement>('tr[data-project-id]')) tops.set(row.dataset.projectId ?? '', row.getBoundingClientRect().top)
    before.current = tops
  }
}

function ProjectTable({
  projects,
  rollups,
  filedByProject,
  summaries,
  summariesLoaded,
  attentionOf,
  nowSeconds,
  onOpenProject,
}: {
  projects: Project[]
  rollups: ReadonlyMap<string, RollupSlot>
  filedByProject: ReadonlyMap<string, string[]>
  summaries: ReadonlyMap<string, SessionSummary>
  summariesLoaded: boolean
  attentionOf: (projectId: string) => ProjectAttention | null
  nowSeconds: number
  onOpenProject: (projectId: string) => void
}): JSX.Element {
  const projectsById = useMemo(() => new Map(projects.map((p) => [p.id, p])), [projects])
  const [sort, setSort] = useState<TableSort>(() => parseTableSort(localStorage.getItem(TABLE_SORT_STORAGE_KEY)))
  const [sortChosenTimes, setSortChosenTimes] = useState(0)
  const [onlyNeedingYou, setOnlyNeedingYou] = useState(false)
  const scoreOf = (project: Project): number | null => {
    if (sort === 'needs') {
      const attention = attentionOf(project.id)
      return attention ? attentionTotal(attention) : null
    }
    const rollup = rollups.get(project.id)?.rollup
    return rollup ? lastActivitySeconds(rollup, summaries) : null
  }
  const rows = useTableRows(projects, sort, sortChosenTimes, rollups, scoreOf)
  const body = useRef<HTMLTableSectionElement>(null)
  const noteRowPlaces = useRowsSlide(body, rows.map((r) => r.project.id).join(','))
  const chooseSort = (next: TableSort) => {
    noteRowPlaces()
    setSort(next)
    setSortChosenTimes((n) => n + 1)
    localStorage.setItem(TABLE_SORT_STORAGE_KEY, next)
  }

  const attentions = projects.map((p) => attentionOf(p.id)).filter((a): a is ProjectAttention => a !== null)
  const allArrived = attentions.length === projects.length
  const needing = projectsNeedingAttention(attentions, ATTENTION_LABELS.map(({ key }) => key))
  const visible = onlyNeedingYou ? rows.filter((row) => attentionTotal(attentionOf(row.project.id) ?? ZERO_ATTENTION) > 0) : rows
  const sortHeader = (key: TableSort) => (
    <button type="button" className={styles.sortButton} aria-pressed={sort === key} onClick={() => chooseSort(key)}
      title={`Order the rows by ${TABLE_SORT_LABELS[key].toLowerCase()}`}>
      {TABLE_SORT_LABELS[key]}{sort === key && key !== 'tree' ? ' ▾' : ''}
    </button>
  )
  return (
    <section className={styles.section}>
      <div className={styles.needsStrip} aria-live="polite">
        <span className={styles.needsStripLead}>Needs you</span>
        {allArrived ? (
          <>
            <span className={styles.needsStripCount}>{needing.projects} of {projects.length} projects</span>
            <span className={styles.needsStripItems}>
              {ATTENTION_LABELS.filter(({ key }) => needing.byKey[key] > 0).map(({ key, projectsWith }) => (
                <span key={key} className={styles.needsStripItem} title={`Projects ${projectsWith}`}>
                  <b>{needing.byKey[key]}</b> {projectsWith}
                </span>
              ))}
            </span>
          </>
        ) : (
          <span className={styles.placeholder} style={{ width: 320 }} />
        )}
        <label className={styles.needsStripFilter}>
          <input type="checkbox" checked={onlyNeedingYou} disabled={!allArrived} onChange={(e) => setOnlyNeedingYou(e.target.checked)} />
          only these
        </label>
      </div>
      <table className={styles.projectTable}>
        <colgroup>
          <col style={{ width: '18%' }} /><col style={{ width: '7%' }} /><col style={{ width: '21%' }} /><col style={{ width: '6%' }} />
          <col style={{ width: '11%' }} /><col style={{ width: '6%' }} /><col style={{ width: '8%' }} /><col style={{ width: '7%' }} />
          <col style={{ width: '7%' }} /><col style={{ width: '9%' }} />
        </colgroup>
        <thead>
          <tr>
            <th className={styles.sortableHead}>{sortHeader('tree')}</th>
            <th>Stage</th>
            <th className={styles.sortableHead}>{sortHeader('needs')}</th>
            <th>Open cards</th>
            <th>Next step</th>
            <th title="Branches not merged into the default branch">Branches</th>
            <th className={styles.sortableHead}>{sortHeader('activity')}</th>
            <th title="Commits on the default branches, one bar a day, today on the right">14 days</th>
            <th title="The newest deploy of any of the project's repos">Deployed</th>
            <th title="Sessions filed under the project, and what they cost">Sessions</th>
          </tr>
        </thead>
        <tbody ref={body}>
          {visible.flatMap((row) => {
            const out: JSX.Element[] = []
            if (row.sectionStart) {
              out.push(
                <tr key={`section-${row.sectionStart}`} className={styles.tableSection}>
                  <td colSpan={10}>
                    {row.sectionStart}
                    {row.sectionStart === 'Streams' && <span className={styles.muted}> · work that never finishes and needs a steady trickle of attention</span>}
                  </td>
                </tr>,
              )
            }
            out.push(
              <ProjectTableRow key={row.project.id} project={row.project} depth={row.depth} slot={rollups.get(row.project.id) ?? null}
                attention={attentionOf(row.project.id)} pathName={projectPathName(row.project, projectsById)}
                filedSessionIds={filedByProject.get(row.project.id) ?? []} summaries={summaries} summariesLoaded={summariesLoaded}
                nowSeconds={nowSeconds} onOpen={() => onOpenProject(row.project.id)} />,
            )
            return out
          })}
        </tbody>
      </table>
    </section>
  )
}

const ZERO_ATTENTION: ProjectAttention = {
  openQuestions: 0, waitingCards: 0, openPullRequests: 0, strandedBranches: 0, undeployedCommits: 0, suggestionsToDecide: 0, missingNotes: 0,
}

/** A box the width of what will fill it, shown until it arrives. */
function Placeholder({ width }: { width: number }): JSX.Element {
  return <span className={styles.placeholder} style={{ width }} aria-label="Loading" />
}

/** Its children, marked for a moment when `value` changes from one real value
 *  to another: a number corrected in place should be seen to change. */
function Changing({ value, children }: { value: string | null; children: ReactNode }): JSX.Element {
  const node = useRef<HTMLSpanElement>(null)
  const previous = useRef<string | null>(null)
  useEffect(() => {
    if (value !== null && previous.current !== null && previous.current !== value && node.current) {
      node.current.classList.remove(styles.changed)
      void node.current.offsetWidth
      node.current.classList.add(styles.changed)
    }
    if (value !== null) previous.current = value
  }, [value])
  return <span ref={node} className={styles.changing}>{children}</span>
}

function ProjectTableRow({
  project,
  depth,
  slot,
  attention,
  pathName,
  filedSessionIds,
  summaries,
  summariesLoaded,
  nowSeconds,
  onOpen,
}: {
  project: Project
  depth: number
  slot: RollupSlot | null
  attention: ProjectAttention | null
  pathName: string
  filedSessionIds: string[]
  summaries: ReadonlyMap<string, SessionSummary>
  summariesLoaded: boolean
  nowSeconds: number
  onOpen: () => void
}): JSX.Element {
  const projectAddress = useProjectAddress()
  const rollup = slot?.rollup ?? null
  const nextSteps = rollup ? openNextSteps(rollup) : []
  const cardCounts = rollup ? openCardCounts(rollup) : []
  // A cell is marked changed by what it says about the project, never by
  // the clock: an age is compared by the time it counts from.
  const lastActivityAt = rollup ? lastActivitySeconds(rollup, summaries) : 0
  const newestDeployAt = rollup ? newestDeploySeconds(rollup) : 0
  const lastActivity = ageFromSeconds(lastActivityAt)
  const newestDeploy = ageFromSeconds(newestDeployAt)
  const spend = filedSessionSpend(filedSessionIds, summaries)
  const cell = (value: string | null, content: ReactNode, placeholderWidth: number) =>
    rollup ? <Changing value={value}>{content}</Changing> : slot?.error ? null : <Placeholder width={placeholderWidth} />
  return (
    <tr data-project-id={project.id} data-area={project.takes_chats ? undefined : ''}>
      <td className={styles.cellName} title={[pathName, project.goal].filter(Boolean).join(' — ')}>
        {depth > 0 && <span className={styles.tableIndent} style={{ width: depth * 16 }} aria-hidden>↳</span>}
        <AddressedButton href={projectAddress(project.id)} className={styles.tableProjectName} onPress={onOpen}>{project.name}</AddressedButton>
      </td>
      <td className={styles.cellStage}><StageChip stage={project.stage} /></td>
      <td className={styles.cellNeeds}>
        {slot?.error ? (
          <span className={`${styles.stateChip} ${styles.rowError}`} title={slot.error}>rollup failed: {slot.error}</span>
        ) : (
          cell(attention ? JSON.stringify(attention) : null, attention && attentionTotal(attention) > 0 ? <AttentionChips attention={attention} short /> : <span className={styles.muted}>—</span>, 130)
        )}
      </td>
      <td className={styles.cellCards}>
        {cell(JSON.stringify(cardCounts), cardCounts.length === 0 ? <span className={styles.muted}>0</span> : cardCounts.map(({ workState, count }) => (
          <span key={workState} className={`${styles.stateChip} ${workState === WAITING_WORK_STATE ? styles.stateWaiting : ''}`}
            title={`${count} open ${count === 1 ? 'card' : 'cards'} ${workState || 'in a column with no state'}`}>
            {count} {workState.replace(/_/g, ' ')}
          </span>
        )), 60)}
      </td>
      <td className={styles.cellNextStep}>
        {cell(nextSteps.map((n) => n.note_id).join(','), nextSteps.length === 0 ? <span className={styles.muted}>—</span> : (
          <><b>{nextSteps.length}</b> <RefChip kind="todo" refId={nextSteps[0].note_id} /></>
        ), 140)}
      </td>
      <td className={styles.cellBranches}>{cell(rollup ? String(unmergedBranchCount(rollup)) : null, rollup ? unmergedBranchCount(rollup) : null, 20)}</td>
      <td className={styles.cellActive}>{cell(String(lastActivityAt), lastActivity ? `${lastActivity} ago` : <span className={styles.muted}>—</span>, 44)}</td>
      <td className={styles.cellCommits}>{cell(null, rollup && rollup.repos.length > 0 ? <CommitBars repos={rollup.repos} nowSeconds={nowSeconds} /> : null, 56)}</td>
      <td className={styles.cellDeployed} title={rollup ? rollup.repos.map((r) => `${r.name}: ${r.latest_deploy ? `deployed ${ageFromSeconds(r.latest_deploy.created_at)} ago` : 'never deployed'}`).join('\n') : undefined}>
        {cell(String(newestDeployAt), newestDeploy ? `${newestDeploy} ago` : <span className={styles.muted}>{rollup && rollup.repos.length > 0 ? 'never' : '—'}</span>, 44)}
      </td>
      <td className={styles.cellSessions}>
        {spend.count}
        {spend.count > 0 && (summariesLoaded
          ? <span className={styles.muted}> · {spendText(spend.spendUsd, spend.sessionsWithoutSpend)}</span>
          : <> <Placeholder width={44} /></>)}
      </td>
    </tr>
  )
}

/** Fourteen bars, one per local day, today on the right: commits on the
 *  project's default branches. */
function CommitBars({ repos, nowSeconds }: { repos: RepoRollup[]; nowSeconds: number }): JSX.Element | null {
  const counts = commitsPerDay(repos, 14, nowSeconds)
  const total = counts.reduce((n, c) => n + c, 0)
  if (repos.length === 0) return null
  const tallest = Math.max(1, ...counts)
  return (
    <span className={styles.commitBars} title={`${total} commits on the default branches in 14 days`} aria-label={`${total} commits in 14 days`}>
      {counts.map((count, index) => (
        <span key={index} className={styles.commitBar} style={{ height: `${count === 0 ? 2 : 3 + (count / tallest) * 15}px` }}
          data-empty={count === 0 || undefined} />
      ))}
    </span>
  )
}

/** Each reason a project needs a person: the words for one and for several,
 *  the short ones a table cell uses, and how the strip says which projects
 *  have it. */
interface AttentionLabel {
  key: keyof ProjectAttention
  one: string
  many: string
  shortOne: string
  shortMany: string
  projectsWith: string
}

const ATTENTION_LABELS: AttentionLabel[] = [
  { key: 'openQuestions', one: 'question for you', many: 'questions for you', shortOne: 'question', shortMany: 'questions', projectsWith: 'with questions' },
  { key: 'waitingCards', one: 'waiting card', many: 'waiting cards', shortOne: 'waiting card', shortMany: 'waiting cards', projectsWith: 'with waiting cards' },
  { key: 'suggestionsToDecide', one: 'suggestion to decide', many: 'suggestions to decide', shortOne: 'suggestion', shortMany: 'suggestions', projectsWith: 'with suggestions' },
  { key: 'openPullRequests', one: 'open pull request', many: 'open pull requests', shortOne: 'pull request', shortMany: 'pull requests', projectsWith: 'with pull requests' },
  { key: 'undeployedCommits', one: 'commit not deployed', many: 'commits not deployed', shortOne: 'to deploy', shortMany: 'to deploy', projectsWith: 'with commits to deploy' },
  { key: 'strandedBranches', one: 'stranded branch', many: 'stranded branches', shortOne: 'stranded', shortMany: 'stranded', projectsWith: 'with stranded branches' },
  { key: 'missingNotes', one: 'missing note', many: 'missing notes', shortOne: 'missing note', shortMany: 'missing notes', projectsWith: 'with missing notes' },
]

function AttentionChips({ attention, short = false }: { attention: ProjectAttention; short?: boolean }): JSX.Element | null {
  const shown = ATTENTION_LABELS.filter(({ key }) => attention[key] > 0)
  if (shown.length === 0) return null
  return (
    <span className={styles.attention}>
      {shown.map((label) => {
        const count = attention[label.key]
        return (
          <span key={label.key} className={`${styles.stateChip} ${styles.stateWaiting}`} data-attention={label.key}
            title={`${count} ${count === 1 ? label.one : label.many}`}>
            {count} {short ? (count === 1 ? label.shortOne : label.shortMany) : count === 1 ? label.one : label.many}
          </span>
        )
      })}
    </span>
  )
}

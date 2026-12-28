import { readErrorBody } from '@kayushkin/chat-core'
import { useCallback, useSyncExternalStore } from 'react'
import type { Link, Project, SessionFiling } from '@kayushkin/project-store-types'
import { useBridgeConfig } from './context'
import type { FetchFn } from './types'
import {
  acceptSessionFilingBody,
  dismissSessionFilingBody,
  fileSessionBody,
  projectLinkPath,
  projectLinksPath,
  projectsPath,
  proposedSessionFilingsPath,
  sessionFilingDecisionPath,
  sessionLinksPath,
  sessionMovePlan,
  sessionsWithNothingToFilePath,
  type LinkListAnswer,
  type ProjectListAnswer,
  type SessionFilingListAnswer,
  type SessionsWithNothingToFileAnswer,
} from './projects'

// The projects and every filed session, read once and shared by the sidebar's
// grouping, the session header's filing control and the projects view. Each
// mounts its own reader, and a request per reader would be three of the same
// read; so, like `useDevServerPreviews`, there is one poll per host however
// many components read it. A filing re-reads at once, so the sidebar moves the
// session as soon as project-store has it.
//
// Every filed session's link carries what the session filer last concluded about
// it (`session_judgment`), so a guess needs no read of its own. What the filer
// filed nowhere comes beside it: the chats no project covers (`GET
// /session-filings?status=proposed`), which the sidebar and the header ask the
// person about, and the chats with nothing to file (`GET
// /session-filings/sessions-with-nothing-to-file`). These two fail apart from the
// rest: a store that cannot answer for them still groups the sidebar, which says
// why they are missing.

const POLL_INTERVAL_MS = 60_000

/** Who a filing made here names as its author, in project-store's
 *  `created_by`. The browser's person is dash's login, which this library
 *  cannot see; the surface is what it can say truthfully. */
export const FILED_BY = 'bridge-ui session header'

export interface ProjectStoreState {
  projects: Project[]
  sessionLinks: Link[]
  /** The session filer's filings that wait on a person: chats no project covers. */
  proposedFilings: SessionFiling[]
  /** The chats the filer read and found nothing to file in. */
  sessionIdsWithNothingToFile: ReadonlySet<string>
  /** The store's refusal verbatim, or the network failure. */
  error: string | null
  /** The same for the two reads of what is filed nowhere; each then keeps the
   *  last answer it had. */
  notFiledReadsError: string | null
  /** False until the first answer, so a reader can tell "none" from "not yet". */
  loaded: boolean
}

const NOT_LOADED: ProjectStoreState = {
  projects: [], sessionLinks: [], proposedFilings: [], sessionIdsWithNothingToFile: new Set(),
  error: null, notFiledReadsError: null, loaded: false,
}

function messageOf(error: unknown): string {
  return error instanceof Error ? error.message : String(error)
}

async function readJSON<T>(response: Response, what: string): Promise<T> {
  if (!response.ok) {
    const body = await readErrorBody(response)
    throw new Error(`${what}: ${response.status} ${response.statusText}${body ? ` — ${body}` : ''}`)
  }
  return (await response.json()) as T
}

class ProjectStoreReader {
  private state: ProjectStoreState = NOT_LOADED
  private readonly listeners = new Set<() => void>()
  private timer: ReturnType<typeof setInterval> | null = null
  private inFlight: Promise<void> | null = null

  private readonly fetchFn: FetchFn
  private readonly base: string

  constructor(fetchFn: FetchFn, base: string) {
    this.fetchFn = fetchFn
    this.base = base
  }

  subscribe = (listener: () => void): (() => void) => {
    this.listeners.add(listener)
    if (this.listeners.size === 1) {
      void this.refresh()
      this.timer = setInterval(() => {
        if (typeof document !== 'undefined' && document.hidden) return
        void this.refresh()
      }, POLL_INTERVAL_MS)
    }
    return () => {
      this.listeners.delete(listener)
      if (this.listeners.size === 0 && this.timer) {
        clearInterval(this.timer)
        this.timer = null
      }
    }
  }

  snapshot = (): ProjectStoreState => this.state

  refresh = (): Promise<void> => {
    if (this.inFlight) return this.inFlight
    this.inFlight = (async () => {
      // Started beside the other two and settled by themselves, so their failures
      // are their own.
      const whatIsFiledNowhere = Promise.allSettled([
        this.fetchFn(proposedSessionFilingsPath(this.base)).then((r) =>
          readJSON<SessionFilingListAnswer>(r, 'project-store waiting session filings'),
        ),
        this.fetchFn(sessionsWithNothingToFilePath(this.base)).then((r) =>
          readJSON<SessionsWithNothingToFileAnswer>(r, 'project-store sessions with nothing to file'),
        ),
      ])
      try {
        const [projects, links] = await Promise.all([
          this.fetchFn(projectsPath(this.base)).then((r) => readJSON<ProjectListAnswer>(r, 'project-store projects')),
          this.fetchFn(sessionLinksPath(this.base)).then((r) => readJSON<LinkListAnswer>(r, 'project-store filed sessions')),
        ])
        this.state = { ...this.state, projects: projects.projects, sessionLinks: links.links, error: null, loaded: true }
      } catch (error) {
        this.state = { ...this.state, error: messageOf(error), loaded: true }
      }
      try {
        const [proposed, nothingToFile] = await whatIsFiledNowhere
        const failures = [proposed, nothingToFile].flatMap((read) => (read.status === 'rejected' ? [messageOf(read.reason)] : []))
        this.state = {
          ...this.state,
          ...(proposed.status === 'fulfilled' && { proposedFilings: proposed.value.session_filings }),
          ...(nothingToFile.status === 'fulfilled' && { sessionIdsWithNothingToFile: new Set(nothingToFile.value.session_ids) }),
          notFiledReadsError: failures.length > 0 ? failures.join('; ') : null,
        }
      } finally {
        this.inFlight = null
      }
      for (const listener of this.listeners) listener()
    })()
    return this.inFlight
  }

  /** File `sessionId` under `targetProjectId`, taking it out of every other
   *  project, or out of all of them when the target is null. The new link is
   *  written first; a refusal is thrown verbatim and nothing after it runs. */
  moveSession = async (sessionId: string, targetProjectId: string | null): Promise<void> => {
    const current = this.state.sessionLinks.filter((l) => l.entity_ref === sessionId)
    const plan = sessionMovePlan(current, targetProjectId)
    try {
      if (plan.fileUnder) {
        const response = await this.fetchFn(projectLinksPath(this.base, plan.fileUnder), {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: fileSessionBody(sessionId, FILED_BY),
        })
        await readJSON<Link>(response, 'project-store refused the filing')
      }
      for (const link of plan.unfile) {
        const response = await this.fetchFn(projectLinkPath(this.base, link.project_id, link.id), { method: 'DELETE' })
        if (!response.ok) {
          const body = await readErrorBody(response)
          throw new Error(`project-store refused to unfile from ${link.project_id}: ${response.status}${body ? ` — ${body}` : ''}`)
        }
      }
    } finally {
      await this.refresh()
    }
  }

  /** Decide a filing the filer left open, a proposal or a guess: accept files
   *  the session under `projectId`, or under the project the filing picked when
   *  null, which confirms a guess; dismiss leaves it unfiled, taking a guess
   *  out. project-store records `decidedBy`. A refusal is thrown verbatim,
   *  and the store is read again either way, since a refusal usually means
   *  someone else decided it first. */
  decideSessionFiling = async (
    filingId: string,
    decision: 'accept' | 'dismiss',
    projectId: string | null,
    decidedBy: string,
  ): Promise<void> => {
    try {
      const response = await this.fetchFn(sessionFilingDecisionPath(this.base, filingId, decision), {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: decision === 'accept' ? acceptSessionFilingBody(decidedBy, projectId) : dismissSessionFilingBody(decidedBy),
      })
      await readJSON<unknown>(
        response,
        decision === 'accept' ? 'project-store refused the filing' : 'project-store refused to leave the session unfiled',
      )
    } finally {
      await this.refresh()
    }
  }
}

const readers = new WeakMap<FetchFn, Map<string, ProjectStoreReader>>()

function readerFor(fetchFn: FetchFn, base: string): ProjectStoreReader {
  let byBase = readers.get(fetchFn)
  if (!byBase) {
    byBase = new Map()
    readers.set(fetchFn, byBase)
  }
  let reader = byBase.get(base)
  if (!reader) {
    reader = new ProjectStoreReader(fetchFn, base)
    byBase.set(base, reader)
  }
  return reader
}

const noSubscribe = (): (() => void) => () => {}
const notLoaded = (): ProjectStoreState => NOT_LOADED
const nothingToRefresh = (): Promise<void> => Promise.resolve()
const nothingToMove = (): Promise<void> => Promise.reject(new Error('this host does not proxy project-store'))

export type DecideSessionFiling = (
  filingId: string,
  decision: 'accept' | 'dismiss',
  projectId: string | null,
  decidedBy: string,
) => Promise<void>

/** The projects and filed sessions, shared; `enabled` is false when the host
 *  proxies no project-store, and then nothing is fetched. */
export function useProjectStore(): ProjectStoreState & {
  enabled: boolean
  refresh: () => Promise<void>
  moveSession: (sessionId: string, targetProjectId: string | null) => Promise<void>
  decideSessionFiling: DecideSessionFiling
} {
  const { fetch: fetchFn, projectsBasePath } = useBridgeConfig()
  const reader = projectsBasePath ? readerFor(fetchFn, projectsBasePath) : null
  const state = useSyncExternalStore(reader?.subscribe ?? noSubscribe, reader?.snapshot ?? notLoaded, notLoaded)
  const refresh = useCallback(() => (reader ? reader.refresh() : nothingToRefresh()), [reader])
  const moveSession = useCallback(
    (sessionId: string, targetProjectId: string | null) =>
      reader ? reader.moveSession(sessionId, targetProjectId) : nothingToMove(),
    [reader],
  )
  const decideSessionFiling = useCallback<DecideSessionFiling>(
    (filingId, decision, projectId, decidedBy) =>
      reader ? reader.decideSessionFiling(filingId, decision, projectId, decidedBy) : nothingToMove(),
    [reader],
  )
  return { ...state, enabled: reader !== null, refresh, moveSession, decideSessionFiling }
}

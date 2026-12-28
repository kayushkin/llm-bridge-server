import { readErrorBody } from '@kayushkin/chat-core'
import { useCallback, useSyncExternalStore } from 'react'
import type { Link, Project, SessionFiling, SessionsWithNothingToFileAnswer } from '@kayushkin/project-store-types'
import { useBridgeConfig } from './context'
import { RememberedRead } from './rememberedAnswers'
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
//
// The browser keeps the last answers (`rememberedAnswers.ts`), so a page load groups
// the sidebar by them at once and corrects it when the store answers.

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
  /** False until there is an answer to show, the store's or the one this browser kept
   *  from an earlier page load, so a reader can tell "none" from "not yet". */
  loaded: boolean
}

const NOT_LOADED: ProjectStoreState = {
  projects: [], sessionLinks: [], proposedFilings: [], sessionIdsWithNothingToFile: new Set(),
  error: null, notFiledReadsError: null, loaded: false,
}

function messageOf(error: unknown): string {
  return error instanceof Error ? error.message : String(error)
}

async function refusalText(response: Response, what: string): Promise<string> {
  const body = await readErrorBody(response)
  return `${what}: ${response.status} ${response.statusText}${body ? ` — ${body}` : ''}`
}

async function readJSON<T>(response: Response, what: string): Promise<T> {
  if (!response.ok) throw new Error(await refusalText(response, what))
  return (await response.json()) as T
}

function rememberedRead<T>(fetchFn: FetchFn, url: string, what: string): RememberedRead<T> {
  return new RememberedRead<T>(fetchFn, url, (response) => refusalText(response, what))
}

/** Exported for its tests; components read it through `useProjectStore`. */
export class ProjectStoreReader {
  private state: ProjectStoreState = NOT_LOADED
  private readonly listeners = new Set<() => void>()
  private timer: ReturnType<typeof setInterval> | null = null
  private inFlight: Promise<void> | null = null

  /** True once the store itself has answered. Until then the state may be what this
   *  browser remembered, which is for drawing and never for deciding what to write. */
  private storeHasAnswered = false

  private readonly fetchFn: FetchFn
  private readonly base: string
  private readonly projectsRead: RememberedRead<ProjectListAnswer>
  private readonly sessionLinksRead: RememberedRead<LinkListAnswer>
  private readonly proposedFilingsRead: RememberedRead<SessionFilingListAnswer>
  private readonly nothingToFileRead: RememberedRead<SessionsWithNothingToFileAnswer>

  constructor(fetchFn: FetchFn, base: string) {
    this.fetchFn = fetchFn
    this.base = base
    this.projectsRead = rememberedRead(fetchFn, projectsPath(base), 'project-store projects')
    this.sessionLinksRead = rememberedRead(fetchFn, sessionLinksPath(base), 'project-store filed sessions')
    this.proposedFilingsRead = rememberedRead(fetchFn, proposedSessionFilingsPath(base), 'project-store waiting session filings')
    this.nothingToFileRead = rememberedRead(fetchFn, sessionsWithNothingToFilePath(base), 'project-store sessions with nothing to file')
  }

  subscribe = (listener: () => void): (() => void) => {
    this.listeners.add(listener)
    if (this.listeners.size === 1) {
      if (!this.state.loaded) void this.recall()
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

  /** Publishes the answers kept from an earlier page load, unless the store has
   *  answered by then. */
  private recall = async (): Promise<void> => {
    const [projects, links, proposed, nothingToFile] = await Promise.all([
      this.projectsRead.recall(),
      this.sessionLinksRead.recall(),
      this.proposedFilingsRead.recall(),
      this.nothingToFileRead.recall(),
    ])
    // Without all four a chat could be drawn in one group now and in another a moment
    // later, which is what remembering them is meant to end.
    if (this.state.loaded || !projects || !links || !proposed || !nothingToFile) return
    this.publish({
      projects: projects.projects,
      sessionLinks: links.links,
      proposedFilings: proposed.session_filings,
      sessionIdsWithNothingToFile: this.idSetOf(nothingToFile),
      loaded: true,
    })
  }

  /** The same answer's ids as the same set, so what is drawn from it is not drawn again. */
  private idSetOf(answer: SessionsWithNothingToFileAnswer): ReadonlySet<string> {
    if (this.nothingToFileIds?.answer !== answer) this.nothingToFileIds = { answer, ids: new Set(answer.session_ids) }
    return this.nothingToFileIds.ids
  }
  private nothingToFileIds: { answer: SessionsWithNothingToFileAnswer; ids: ReadonlySet<string> } | null = null

  /** Tells the readers, unless nothing they can see has changed. */
  private publish(changes: Partial<ProjectStoreState>): void {
    const next = { ...this.state, ...changes }
    const changed = (Object.keys(next) as (keyof ProjectStoreState)[]).some((field) => next[field] !== this.state[field])
    if (!changed) return
    this.state = next
    for (const listener of this.listeners) listener()
  }

  refresh = (): Promise<void> => {
    if (this.inFlight) return this.inFlight
    this.inFlight = (async () => {
      // Started beside the other two and settled by themselves, so their failures
      // are their own.
      const whatIsFiledNowhere = Promise.allSettled([this.proposedFilingsRead.ask(), this.nothingToFileRead.ask()])
      let whatIsFiled: Partial<ProjectStoreState>
      try {
        const [projects, links] = await Promise.all([this.projectsRead.ask(), this.sessionLinksRead.ask()])
        this.storeHasAnswered = true
        whatIsFiled = { projects: projects.projects, sessionLinks: links.links, error: null }
      } catch (error) {
        whatIsFiled = { error: messageOf(error) }
      }
      const [proposed, nothingToFile] = await whatIsFiledNowhere
      const failures = [proposed, nothingToFile].flatMap((read) => (read.status === 'rejected' ? [messageOf(read.reason)] : []))
      this.inFlight = null
      // In one step: a reader that drew the filed sessions before the rest came would
      // draw the chats with nothing to file as "Not filed", and move them a moment later.
      this.publish({
        ...whatIsFiled,
        ...(proposed.status === 'fulfilled' && { proposedFilings: proposed.value.session_filings }),
        ...(nothingToFile.status === 'fulfilled' && { sessionIdsWithNothingToFile: this.idSetOf(nothingToFile.value) }),
        notFiledReadsError: failures.length > 0 ? failures.join('; ') : null,
        loaded: true,
      })
    })()
    return this.inFlight
  }

  /** File `sessionId` under `targetProjectId`, taking it out of every other
   *  project, or out of all of them when the target is null. The new link is
   *  written first; a refusal is thrown verbatim and nothing after it runs. */
  moveSession = async (sessionId: string, targetProjectId: string | null): Promise<void> => {
    // What to take the session out of comes from the store, never from a remembered answer.
    if (!this.storeHasAnswered) await this.refresh()
    if (!this.storeHasAnswered) throw new Error(this.state.error ?? 'project-store has not answered')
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

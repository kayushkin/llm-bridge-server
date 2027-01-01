import { readErrorBody } from '@kayushkin/chat-core'
import { useCallback, useMemo, useSyncExternalStore } from 'react'
import type { SessionTeam, SessionTeamQuestion, SessionTeams } from '@kayushkin/project-store-types'
import { useBridgeConfig } from './context'
import { RefusedRead, RememberedRead } from './rememberedAnswers'
import {
  indexTeams,
  sessionTeamDecisionBody,
  sessionTeamDecisionsPath,
  sessionTeamsPath,
  takingBack,
  type SessionTeamAnswer,
  type TeamsIndex,
} from './sessionTeams'
import type { FetchFn } from './types'

// The teams, read once per host and shared by the sidebar, the session header and
// the team page, like `useProjectStore`. The browser keeps the last answer, so a
// page load draws a member inside its team at once rather than in the list and then
// moving it.

const POLL_INTERVAL_MS = 30_000

export interface SessionTeamsState {
  teams: readonly SessionTeam[]
  questions: readonly SessionTeamQuestion[]
  /** Chats in no team whose work is done and that nobody has put away. */
  finishedSessionIds: readonly string[]
  /** The store's refusal or the network failure. A server built before teams, or one
   *  this reader may not ask, has no teams and no error. */
  error: string | null
  /** False until there is an answer to draw, the store's or the remembered one. */
  loaded: boolean
  /** The last thing said of a chat's place in this page, and how to take it back. */
  undoable: UndoableTeamDecision | null
}

export interface UndoableTeamDecision {
  /** What was done, in a sentence. */
  sentence: string
  undo: SessionTeamAnswer
  decidedBy: string
}

const NO_TEAMS = { teams: [], questions: [], finishedSessionIds: [] }
const NOT_LOADED: SessionTeamsState = { ...NO_TEAMS, error: null, loaded: false, undoable: null }

function messageOf(error: unknown): string {
  return error instanceof Error ? error.message : String(error)
}

async function refusalText(response: Response, what: string): Promise<string> {
  const body = await readErrorBody(response)
  return `${what}: ${response.status} ${response.statusText}${body ? ` — ${body}` : ''}`
}

/** Whether a refusal means "this server has no teams for you", rather than that
 *  something failed: an older server has no such route, and the route is the
 *  operator's. */
function meansNoTeams(error: unknown): boolean {
  return error instanceof RefusedRead && (error.status === 404 || error.status === 403)
}

/** Exported for its tests; components read it through `useSessionTeams`. */
export class SessionTeamsReader {
  private state: SessionTeamsState = NOT_LOADED
  private readonly listeners = new Set<() => void>()
  private timer: ReturnType<typeof setInterval> | null = null
  private inFlight: Promise<void> | null = null
  private readonly fetchFn: FetchFn
  private readonly base: string
  private readonly read: RememberedRead<SessionTeams>

  /** With `leadSessionId`, one lead's team however it stands; without it, every team
   *  there is now. */
  constructor(fetchFn: FetchFn, base: string, leadSessionId = '') {
    this.fetchFn = fetchFn
    this.base = base
    this.read = new RememberedRead<SessionTeams>(fetchFn, sessionTeamsPath(base, leadSessionId), (response) => refusalText(response, 'session teams'))
  }

  get isDrawn(): boolean {
    return this.listeners.size > 0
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

  snapshot = (): SessionTeamsState => this.state

  private recall = async (): Promise<void> => {
    const answer = await this.read.recall()
    if (answer && !this.state.loaded) this.publish({ ...fieldsOf(answer), loaded: true })
  }

  private publish(changes: Partial<SessionTeamsState>): void {
    const next = { ...this.state, ...changes }
    if ((Object.keys(next) as (keyof SessionTeamsState)[]).every((field) => next[field] === this.state[field])) return
    this.state = next
    for (const listener of this.listeners) listener()
  }

  refresh = (): Promise<void> => {
    this.inFlight ??= this.read
      .ask()
      .then((answer) => this.publish({ ...fieldsOf(answer), error: null, loaded: true }))
      .catch((error: unknown) => {
        if (meansNoTeams(error)) this.publish({ ...NO_TEAMS, error: null, loaded: true })
        else this.publish({ error: messageOf(error), loaded: true })
      })
      .finally(() => {
        this.inFlight = null
      })
    return this.inFlight
  }

  /** Keeps what a person said about a chat's place, then reads the teams again. A
   *  refusal is thrown in the store's words. `sentence` says what was done, for the
   *  line that offers to take it back. */
  decide = async (answer: SessionTeamAnswer, decidedBy: string, sentence: string): Promise<void> => {
    const response = await this.fetchFn(sessionTeamDecisionsPath(this.base), {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: sessionTeamDecisionBody(answer, decidedBy),
    })
    if (!response.ok) throw new Error(await refusalText(response, 'The team was not changed'))
    const undo = takingBack(answer)
    this.publish({ undoable: undo ? { sentence, undo, decidedBy } : null })
    // A read already on its way may have been answered before the decision was kept.
    await this.inFlight
    await this.refresh()
  }

  forgetUndo = (): void => this.publish({ undoable: null })
}

function fieldsOf(answer: SessionTeams): Pick<SessionTeamsState, 'teams' | 'questions' | 'finishedSessionIds'> {
  return { teams: answer.teams, questions: answer.questions, finishedSessionIds: answer.finished_session_ids }
}

// One reader per host and question: '' for every team, else the lead whose team a
// page shows.
const readers = new WeakMap<FetchFn, Map<string, Map<string, SessionTeamsReader>>>()

function readersOf(fetchFn: FetchFn, base: string): Map<string, SessionTeamsReader> {
  let byBase = readers.get(fetchFn)
  if (!byBase) readers.set(fetchFn, (byBase = new Map()))
  let byLead = byBase.get(base)
  if (!byLead) byBase.set(base, (byLead = new Map()))
  return byLead
}

function readerFor(fetchFn: FetchFn, base: string, leadSessionId: string): SessionTeamsReader {
  const byLead = readersOf(fetchFn, base)
  let reader = byLead.get(leadSessionId)
  if (!reader) byLead.set(leadSessionId, (reader = new SessionTeamsReader(fetchFn, base, leadSessionId)))
  return reader
}

const noSubscribe = (): (() => void) => () => {}
const notLoaded = (): SessionTeamsState => NOT_LOADED
const forgetNothing = (): void => {}

export type DecideSessionTeam = (answer: SessionTeamAnswer, decidedBy: string, sentence: string) => Promise<void>

/** The teams, shared; `enabled` is false when the host proxies no projects module, and
 *  then nothing is fetched. */
export function useSessionTeams(): SessionTeamsState & {
  enabled: boolean
  index: TeamsIndex
  decide: DecideSessionTeam
  forgetUndo: () => void
} {
  const { fetch: fetchFn, projectsBasePath } = useBridgeConfig()
  const reader = projectsBasePath ? readerFor(fetchFn, projectsBasePath, '') : null
  const state = useSyncExternalStore(reader?.subscribe ?? noSubscribe, reader?.snapshot ?? notLoaded, notLoaded)
  const index = useMemo(() => indexTeams(state.teams), [state.teams])
  const decide = useCallback<DecideSessionTeam>(
    async (answer, decidedBy, sentence) => {
      if (!reader || !projectsBasePath) throw new Error('this host does not proxy the projects module')
      await reader.decide(answer, decidedBy, sentence)
      // A team's own page reads its team apart.
      for (const other of readersOf(fetchFn, projectsBasePath).values()) if (other !== reader && other.isDrawn) void other.refresh()
    },
    [reader, fetchFn, projectsBasePath],
  )
  return { ...state, enabled: reader !== null, index, decide, forgetUndo: reader?.forgetUndo ?? forgetNothing }
}

/** One lead's team, however it stands, for the page that shows it. */
export function useTeamOfLead(leadSessionId: string): { team: SessionTeam | null; error: string | null; loaded: boolean; refresh: () => Promise<void> } {
  const { fetch: fetchFn, projectsBasePath } = useBridgeConfig()
  const reader = projectsBasePath ? readerFor(fetchFn, projectsBasePath, leadSessionId) : null
  const state = useSyncExternalStore(reader?.subscribe ?? noSubscribe, reader?.snapshot ?? notLoaded, notLoaded)
  const refresh = useCallback(() => (reader ? reader.refresh() : Promise.resolve()), [reader])
  return {
    team: state.teams[0] ?? null,
    error: reader ? state.error : 'This host does not proxy the projects module, which works the teams out.',
    loaded: reader ? state.loaded : true,
    refresh,
  }
}

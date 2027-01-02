// The projects view's pure rules: project-store's paths, the project tree
// (sub-projects under their parent, streams apart), the sidebar's grouping of
// sessions by project, and what each project card counts. The components in
// `components/chat/ProjectsView.tsx`, `Sidebar.tsx` and `SessionHeader.tsx`
// fetch and draw; every rule they apply is here, so it has a test.
//
// Every record type is project-store's own, generated from its Go structs
// (`@kayushkin/project-store-types`). The list answers are unnamed maps on the
// Go side, so only their envelopes are written here.

import type { SessionSummary } from '@kayushkin/chat-core'
import type {
  ActivityEvent,
  Commit,
  EntityTypeInfo,
  Goal,
  Link,
  LinkedNote,
  Project,
  RepoRollup,
  Rollup,
  SessionFiling,
  Suggestion,
} from '@kayushkin/project-store-types'

/** `GET /projects` */
export interface ProjectListAnswer {
  projects: Project[]
}

/** `GET /links` and `GET /projects/{id}/links` */
export interface LinkListAnswer {
  links: Link[]
}

/** `GET /session-filings` */
export interface SessionFilingListAnswer {
  session_filings: SessionFiling[]
}

/** `POST /session-filings/{id}/accept` */
export interface AcceptedSessionFilingAnswer {
  session_filing: SessionFiling
  link: Link
}

/** `GET /vocabulary` */
export interface ProjectVocabulary {
  kinds: string[]
  stages: string[]
  default_stage: string
  entity_types: EntityTypeInfo[]
  activity_kinds: string[]
  suggestion_statuses: string[]
}

/** `GET /projects/{id}/activity` */
export interface ActivityAnswer {
  /** Unix seconds: the oldest moment the events reach back to. */
  since: number
  events: ActivityEvent[]
}

/** `GET` and `POST /projects/{id}/suggestions` */
export interface SuggestionListAnswer {
  suggestions: Suggestion[]
}

/** `POST /suggestions/{id}/accept` */
export interface AcceptedSuggestionAnswer {
  suggestion: Suggestion
  note: LinkedNote
}

/** The entity type a filed session carries in project-store. */
export const SESSION_ENTITY_TYPE = 'session'

/** project-store's kind for a project that never finishes. */
export const STREAM_KIND = 'stream'

export function projectsPath(base: string): string {
  return `${base}/projects`
}

export function projectRollupPath(base: string, projectId: string): string {
  return `${base}/projects/${encodeURIComponent(projectId)}/rollup`
}

/** Every live project's rollup at once, as project-store last worked them
 *  out; `fresh` waits for project-store to work them out again. */
export function projectRollupsPath(base: string, fresh: boolean): string {
  return fresh ? `${base}/rollups?fresh=true` : `${base}/rollups`
}

export function projectLinksPath(base: string, projectId: string): string {
  return `${base}/projects/${encodeURIComponent(projectId)}/links`
}

export function projectLinkPath(base: string, projectId: string, linkId: number): string {
  return `${projectLinksPath(base, projectId)}/${linkId}`
}

/** Every filed session in one call. */
export function sessionLinksPath(base: string): string {
  return `${base}/links?entity_type=${SESSION_ENTITY_TYPE}`
}

export function vocabularyPath(base: string): string {
  return `${base}/vocabulary`
}

export function projectPath(base: string, projectId: string): string {
  return `${base}/projects/${encodeURIComponent(projectId)}`
}

export function projectActivityPath(base: string, projectId: string, days: number): string {
  return `${projectPath(base, projectId)}/activity?days=${days}`
}

/** `GET` and `POST /projects/{id}/goals` */
export function projectGoalsPath(base: string, projectId: string): string {
  return `${projectPath(base, projectId)}/goals`
}

/** `PATCH /goals/{goal_id}` */
export function projectGoalPath(base: string, goalId: string): string {
  return `${base}/goals/${encodeURIComponent(goalId)}`
}

/** `GET /projects/{id}/goals` */
export interface GoalListAnswer {
  goals: Goal[]
}

export function projectNextStepsPath(base: string, projectId: string): string {
  return `${projectPath(base, projectId)}/next-steps`
}

export function projectSuggestionsPath(base: string, projectId: string): string {
  return `${projectPath(base, projectId)}/suggestions`
}

export function suggestionDecisionPath(base: string, suggestionId: string, decision: 'accept' | 'dismiss'): string {
  return `${base}/suggestions/${encodeURIComponent(suggestionId)}/${decision}`
}

/** project-store's status for a filing that waits on a person. */
export const PROPOSED_SESSION_FILING_STATUS = 'proposed'

/** project-store's evidence kind for a chat judged from its name alone. The
 *  filer stopped judging from names on 2026-12-28; older filings still say it. */
export const NAME_SESSION_FILING_EVIDENCE = 'name'

/** project-store's evidence kind for a chat judged from its first message, as
 *  it was sent. The filer judges it again from the whole chat within minutes. */
export const FIRST_MESSAGE_SESSION_FILING_EVIDENCE = 'first_message'

/** The filings of the session filer that wait for a person: chats no project
 *  covers. */
export function proposedSessionFilingsPath(base: string): string {
  return `${base}/session-filings?status=${PROPOSED_SESSION_FILING_STATUS}`
}

/** The chats the filer found nothing to file in: tests, bare greetings, and
 *  chats nobody wrote in. */
export function sessionsWithNothingToFilePath(base: string): string {
  return `${base}/session-filings/sessions-with-nothing-to-file`
}

/** The body of a dismissal: who decided to leave the chat unfiled. */
export function dismissSessionFilingBody(decidedBy: string): string {
  return JSON.stringify({ decided_by: decidedBy })
}

export function sessionFilingDecisionPath(base: string, filingId: string, decision: 'accept' | 'dismiss'): string {
  return `${base}/session-filings/${encodeURIComponent(filingId)}/${decision}`
}

/** The body of an accept: who decided, and the project when the person picks
 *  one other than the filing proposes (project-store uses the proposed one
 *  when the body names none). */
export function acceptSessionFilingBody(decidedBy: string, projectId: string | null): string {
  return JSON.stringify(projectId ? { decided_by: decidedBy, project_id: projectId } : { decided_by: decidedBy })
}

/** The filer's odds for the project it proposes, as "70%"; null when it
 *  proposes none. */
export function sessionFilingOdds(filing: Pick<SessionFiling, 'project_id' | 'confidence'>): string | null {
  return filing.project_id ? oddsText(filing.confidence) : null
}

/** The waiting filings in the order to decide them: those that propose a
 *  project first, the likeliest first, then those that propose none; within
 *  each, the newest judgment first. */
export function sessionFilingsToDecide(filings: readonly SessionFiling[]): SessionFiling[] {
  return [...filings].sort(
    (a, b) =>
      Number(b.project_id !== '') - Number(a.project_id !== '') ||
      b.confidence - a.confidence ||
      b.created_at - a.created_at ||
      b.id.localeCompare(a.id),
  )
}

/** Session id → the filing that waits on a person for it. project-store keeps
 *  one waiting filing a session; were an answer to hold two, the newest
 *  judgment is the one that stands. */
export function proposedFilingBySession(filings: readonly SessionFiling[]): Map<string, SessionFiling> {
  const out = new Map<string, SessionFiling>()
  for (const filing of filings) {
    if (filing.status !== PROPOSED_SESSION_FILING_STATUS) continue
    const held = out.get(filing.session_id)
    if (!held || filing.created_at > held.created_at || (filing.created_at === held.created_at && filing.id > held.id)) {
      out.set(filing.session_id, filing)
    }
  }
  return out
}

/** A waiting filing as the chat's row and header show it. */
export interface SessionFilingProposal {
  filing: SessionFiling
  /** The project the filer proposes; null when it proposes none, or one the
   *  list of projects does not hold (archived since), which cannot be filed
   *  under with one click. */
  project: Project | null
  /** "Parent › Child"; '' with no project. */
  projectName: string
  /** The filer's odds, "70%"; null with no project. */
  odds: string | null
  /** One sentence for a hover label: what the filer proposes and why. */
  summary: string
}

export function sessionFilingProposal(filing: SessionFiling, projectsById: ReadonlyMap<string, Project>): SessionFilingProposal {
  const project = projectsById.get(filing.project_id) ?? null
  const projectName = project ? projectPathName(project, projectsById) : ''
  const odds = project ? sessionFilingOdds(filing) : null
  const read = filing.evidence === NAME_SESSION_FILING_EVIDENCE ? ' It had only the chat’s name to go on: no brief was written.' : ''
  const why = filing.why ? ` ${filing.why}` : ''
  const summary = project
    ? `The session filer suggests ${projectName}, at ${odds} odds.${why}${read}`
    : filing.project_id
      ? `The session filer suggested ${filing.project_id}, which is no longer among the projects.${why}${read}`
      : `The session filer found no project that fits.${why}${read}`
  return { filing, project, projectName, odds, summary }
}

/** The odds of a judgment as "55%". */
function oddsText(confidence: number): string {
  return `${Math.round(confidence * 100)}%`
}

/** A filing the session filer made at low odds and nobody has decided on: the
 *  chat sits under its best guess, for a person to confirm or move. */
export interface SessionFilingGuess {
  filingId: string
  sessionId: string
  /** The chat's name when it was filed. */
  sessionLabel: string
  /** The project the filer filed the chat under. */
  project: Project
  /** "Parent › Child". */
  projectName: string
  /** The filer's odds, "55%". */
  odds: string
  /** The project the filer would have picked next; null when it named none, or
   *  one that takes no chats or is no longer in the list. */
  runnerUp: Project | null
  runnerUpName: string
  /** The filer's reason. */
  why: string
  /** One sentence for a hover label: the guess, its odds and why. */
  summary: string
}

/**
 * The guess among one session's filings, or null when none is one.
 *
 * project-store marks a filing `unsure` only while it is the filer's own and
 * nobody has decided on it, so confirming or moving a chat ends its guess. A
 * chat judged from its first message alone is left out: the filer judges it
 * again from the whole chat within minutes, and asking a person first would
 * waste the question.
 */
export function sessionFilingGuess(
  filings: readonly Link[],
  projectsById: ReadonlyMap<string, Project>,
): SessionFilingGuess | null {
  for (const link of filings) {
    const judgment = link.session_judgment
    if (!judgment?.unsure || judgment.evidence === FIRST_MESSAGE_SESSION_FILING_EVIDENCE) continue
    const project = projectsById.get(link.project_id)
    if (!project) continue
    const named = projectsById.get(judgment.runner_up_project_id)
    const runnerUp = named && named.takes_chats && named.id !== project.id ? named : null
    const projectName = projectPathName(project, projectsById)
    const runnerUpName = runnerUp ? projectPathName(runnerUp, projectsById) : ''
    const odds = oddsText(judgment.confidence)
    return {
      filingId: judgment.session_filing_id,
      sessionId: link.entity_ref,
      sessionLabel: link.label,
      project,
      projectName,
      odds,
      runnerUp,
      runnerUpName,
      why: link.note,
      summary:
        `The session filer guessed ${projectName}, at ${odds} odds.` +
        (runnerUp ? ` Its next pick was ${runnerUpName}.` : '') +
        (link.note ? ` ${link.note}` : ''),
    }
  }
  return null
}

/** Every guess among the filed sessions, the least sure first and then the
 *  newest filing first, which is the order to decide them in. */
export function sessionFilingGuesses(links: readonly Link[], projectsById: ReadonlyMap<string, Project>): SessionFilingGuess[] {
  return [...links]
    .sort(
      (a, b) =>
        (a.session_judgment?.confidence ?? 0) - (b.session_judgment?.confidence ?? 0) ||
        b.created_at - a.created_at ||
        b.id - a.id,
    )
    .flatMap((link) => {
      const guess = sessionFilingGuess([link], projectsById)
      return guess ? [guess] : []
    })
}

/** What a chat was for, as the filer judged it, in words: "find out" for
 *  `find_out`. '' when no filing names a kind. */
export function chatKindText(filings: readonly Link[]): string {
  const kind = filings.find((link) => link.session_judgment?.chat_kind)?.session_judgment?.chat_kind ?? ''
  return kind.replace(/_/g, ' ')
}

/** The route for one linked note or issue: a todo is an issue, under the
 *  host's issues base path; any other type is a note, under its notes base
 *  path. The item's own `type` decides, never the link. */
export function noteOrIssuePath(notesBase: string, issuesBase: string, itemType: string, itemId: string): string {
  const base = itemType === 'todo' ? issuesBase : notesBase
  return `${base}/items/${encodeURIComponent(itemId)}`
}

/** The body that files a session under a project. */
export function fileSessionBody(sessionId: string, createdBy: string): string {
  return JSON.stringify({ entity_type: SESSION_ENTITY_TYPE, entity_ref: sessionId, created_by: createdBy })
}

// ---------------------------------------------------------------------------
// The tree
// ---------------------------------------------------------------------------

/** A project in tree order, with how deep it sits. */
export interface ProjectTreeRow {
  project: Project
  depth: number
}

/** The landing page's sections, each in tree order. */
export interface ProjectSections {
  /** Each area and everything under it. An area is a project that takes no
   *  chats: it groups others. */
  areas: ProjectTreeRow[]
  /** Projects that sit under no area. */
  projects: ProjectTreeRow[]
  /** Streams that sit under no area. */
  streams: ProjectTreeRow[]
}

function byName(a: Project, b: Project): number {
  return a.name.localeCompare(b.name)
}

/**
 * The projects in tree order: each top-level project by name, and under it its
 * children by name, depth first. A project whose parent is not in the list is
 * drawn at the top level rather than lost. A cycle cannot come from the store
 * (it refuses one); in a bad answer the visited set stops the loop and the
 * projects in it are drawn at the top level.
 */
export function projectTree(projects: readonly Project[]): ProjectTreeRow[] {
  const ids = new Set(projects.map((p) => p.id))
  const childrenOf = new Map<string, Project[]>()
  const roots: Project[] = []
  for (const project of projects) {
    if (project.parent_id && ids.has(project.parent_id) && project.parent_id !== project.id) {
      const list = childrenOf.get(project.parent_id) ?? []
      list.push(project)
      childrenOf.set(project.parent_id, list)
    } else {
      roots.push(project)
    }
  }
  const out: ProjectTreeRow[] = []
  const visited = new Set<string>()
  const walk = (project: Project, depth: number): void => {
    if (visited.has(project.id)) return
    visited.add(project.id)
    out.push({ project, depth })
    for (const child of (childrenOf.get(project.id) ?? []).sort(byName)) walk(child, depth + 1)
  }
  for (const root of roots.sort(byName)) walk(root, 0)
  // Anything the walk never reached sits in a cycle; draw it rather than lose it.
  for (const project of [...projects].sort(byName)) walk(project, 0)
  return out
}

/** Split the tree by each top-level project: an area goes to the areas with
 *  everything under it, a stream to the streams, any other to the projects. */
export function projectSections(projects: readonly Project[]): ProjectSections {
  const sections: ProjectSections = { areas: [], projects: [], streams: [] }
  let section = sections.projects
  for (const row of projectTree(projects)) {
    if (row.depth === 0) {
      section = !row.project.takes_chats ? sections.areas : row.project.kind === STREAM_KIND ? sections.streams : sections.projects
    }
    section.push(row)
  }
  return sections
}

/** The names of what a project sits under, outermost first: "Games › Raid
 *  game" for a part of the raid game. '' for a top-level project. */
export function projectParentPathName(project: Project, projectsById: ReadonlyMap<string, Project>): string {
  const names: string[] = []
  const seen = new Set([project.id])
  let parent = projectsById.get(project.parent_id)
  while (parent && !seen.has(parent.id)) {
    names.unshift(parent.name)
    seen.add(parent.id)
    parent = projectsById.get(parent.parent_id)
  }
  return names.join(' › ')
}

/** A project's name with its ancestors', "LLM bridge platform › Access and gating". */
export function projectPathName(project: Project, projectsById: ReadonlyMap<string, Project>): string {
  const parents = projectParentPathName(project, projectsById)
  return parents ? `${parents} › ${project.name}` : project.name
}

// ---------------------------------------------------------------------------
// Filed sessions
// ---------------------------------------------------------------------------

/** Session id → the links that file it, oldest first. One session may be filed
 *  under several projects. */
export function sessionFilings(links: readonly Link[]): Map<string, Link[]> {
  const out = new Map<string, Link[]>()
  for (const link of links) {
    if (link.entity_type !== SESSION_ENTITY_TYPE) continue
    const list = out.get(link.entity_ref) ?? []
    list.push(link)
    out.set(link.entity_ref, list)
  }
  for (const list of out.values()) list.sort((a, b) => a.created_at - b.created_at || a.id - b.id)
  return out
}

/** Project id → the session ids filed under it. */
export function sessionsFiledByProject(links: readonly Link[]): Map<string, string[]> {
  const out = new Map<string, string[]>()
  for (const link of links) {
    if (link.entity_type !== SESSION_ENTITY_TYPE) continue
    const list = out.get(link.project_id) ?? []
    if (!list.includes(link.entity_ref)) list.push(link.entity_ref)
    out.set(link.project_id, list)
  }
  return out
}

/** One group of the sidebar when it is grouped by project. */
export interface SessionProjectGroup {
  /** The fold key: the project id, `NOT_FILED_GROUP_KEY`,
   *  `BACKGROUND_GROUP_KEY` or `NOTHING_TO_FILE_GROUP_KEY`. */
  key: string
  /** The project, or the area whose header several small projects share; null for
   *  the groups that hold no project. */
  project: Project | null
  /** The projects that share this header (`shareAreaHeaders`), empty for a group of
   *  one project or of none. */
  sharedBy: readonly Project[]
  /** The project's own name, "Not filed", "Background" or "Tests and greetings". */
  name: string
  /** What the project sits under, "Games › Raid game"; '' at the top level and
   *  for a group that holds no project. */
  parentPathName: string
  /** What the header says on hover: which project it is and what belongs there,
   *  or why these sessions are under none. */
  description: string
  sessions: SessionSummary[]
}

/** The most sessions a project can hold in the list and still share its area's header. */
export const MOST_SESSIONS_UNDER_A_SHARED_HEADER = 2

type DatedProjectGroup = SessionProjectGroup & { newestOrderStamp: string }

/** The area a project sits in: the nearest project above it that takes no chats. An
 *  area is its own, for the chats filed straight under it. */
function areaOf(project: Project, projectsById: ReadonlyMap<string, Project>): Project | null {
  if (!project.takes_chats) return project
  const seen = new Set([project.id])
  let above = projectsById.get(project.parent_id)
  while (above && !seen.has(above.id)) {
    if (!above.takes_chats) return above
    seen.add(above.id)
    above = projectsById.get(above.parent_id)
  }
  return null
}

/**
 * Puts the small projects of one area under the area's own header, where each had a
 * header for one or two rows. Two projects at least, or there is nothing to share; a
 * project with more rows than that keeps its header. The shared group holds its
 * sessions in the list's own order, each once.
 */
function shareAreaHeaders(
  groups: readonly DatedProjectGroup[],
  sessions: readonly SessionSummary[],
  projectsById: ReadonlyMap<string, Project>,
): DatedProjectGroup[] {
  const byArea = new Map<string, { area: Project; groups: DatedProjectGroup[] }>()
  for (const group of groups) {
    const area = group.project && areaOf(group.project, projectsById)
    if (!area) continue
    // An area's own group has the shared header's key, so it joins whatever its size.
    if (group.project !== area && group.sessions.length > MOST_SESSIONS_UNDER_A_SHARED_HEADER) continue
    const sharing = byArea.get(area.id) ?? { area, groups: [] }
    sharing.groups.push(group)
    byArea.set(area.id, sharing)
  }
  const out: DatedProjectGroup[] = []
  const shared = new Set<DatedProjectGroup>()
  for (const { area, groups: small } of byArea.values()) {
    if (small.length < 2) continue
    for (const group of small) shared.add(group)
    const sessionIds = new Set(small.flatMap((group) => group.sessions.map((s) => s.sessionId)))
    const sharedBy = small.flatMap((group) => group.project ?? [])
    out.push({
      key: area.id,
      project: area,
      sharedBy,
      name: area.name,
      parentPathName: projectParentPathName(area, projectsById),
      description: `${projectPathName(area, projectsById)} (${area.id}). Holds the chats of ${sharedBy.map((p) => p.name).join(', ')}, which have few each`,
      sessions: sessions.filter((s) => sessionIds.has(s.sessionId)),
      newestOrderStamp: small.reduce((newest, group) => (group.newestOrderStamp > newest ? group.newestOrderStamp : newest), ''),
    })
  }
  return [...groups.filter((group) => !shared.has(group)), ...out]
}

export const NOT_FILED_LABEL = 'Not filed'
export const NOT_FILED_GROUP_KEY = ''
/** What the "Not filed" header says on hover. */
export const NOT_FILED_DESCRIPTION =
  'Chats under no project yet: the filer has still to read them, or it found no project that covers them'

export const BACKGROUND_LABEL = 'Background'
/** No project id is this: project-store's are `project_` and six digits. */
export const BACKGROUND_GROUP_KEY = 'background'
/** What the "Background" header says on hover. */
export const BACKGROUND_DESCRIPTION =
  'Sessions the project filer leaves alone: scheduled jobs, workers, heralds, voice and anything else that is not a chat. File one by hand from its header'

export const NOTHING_TO_FILE_LABEL = 'Tests and greetings'
/** No project id is this either. */
export const NOTHING_TO_FILE_GROUP_KEY = 'nothing_to_file'
/** What the "Tests and greetings" header says on hover. */
export const NOTHING_TO_FILE_DESCRIPTION =
  'Chats with nothing to file: test messages, bare greetings, and chats nobody wrote in'

/** The group at the foot of the list that holds the chats whose work is done
 *  (`finishedChatsToFold` in `sessionTeams.ts`). No project id is this either. */
export const FINISHED_GROUP_KEY = 'finished'

/** Whether a project group is folded. Every group starts open but "Tests and
 *  greetings" and "Finished", which start folded; `keysToggledByHand` holds the
 *  groups a person has turned from how they start. */
export function projectGroupIsFolded(key: string, keysToggledByHand: ReadonlySet<string>): boolean {
  const startsFolded = key === NOTHING_TO_FILE_GROUP_KEY || key === FINISHED_GROUP_KEY
  return keysToggledByHand.has(key) !== startsFolded
}

/** What a session carries that decides its place under the projects. */
export type SessionProjectSubject = Pick<SessionSummary, 'sessionId' | 'managerSessionId' | 'type' | 'purpose'>

/**
 * Whether project-store's session filer files this session by itself: a chat
 * a person has through a frontend or by voice, and nothing a scheduler, a
 * worker, another session or a herald started.
 *
 * This restates `sessionFilerSkipReason` in llm-bridge-server's
 * `internal/tasktracking/projects/session_filer.go`, which is the rule; change
 * the two together. The server takes the purposes llm-bridge's registry marks
 * as carrying a person's own words (`chat`, and `voice` from voice-intake);
 * a summary carries no origin, so a voice session another service started
 * would read here as one the filer files. The filer also leaves out a session
 * found on disk (origin `discovery`): the server gives those a type other than
 * `interactive`, so they fail the first test here.
 */
export function projectFilerFilesSession(session: Pick<SessionSummary, 'managerSessionId' | 'type' | 'purpose'>): boolean {
  return session.type === 'interactive' && PURPOSES_THE_FILER_FILES.has(session.purpose) && !session.managerSessionId
}

/** The purposes of the sessions the session filer files; see `projectFilerFilesSession`. */
const PURPOSES_THE_FILER_FILES: ReadonlySet<string> = new Set(['chat', 'voice'])

/** Where a session sits when the sidebar is grouped by project. */
export type SessionProjectPlace =
  | {
      kind: 'projects'
      projectIds: string[]
      /** The session whose filing decided it: the session itself, or, for a
       *  session with no filing of its own, the nearest session above it (the
       *  one that started it, or started that one) that is filed. */
      filedSessionId: string
    }
  /** A chat the filer files, which it has not filed yet; or a session started
   *  under such a chat, which waits with it. */
  | { kind: 'not_filed' }
  /** A chat the filer read and found nothing to file in, or a session started
   *  under one. */
  | { kind: 'nothing_to_file' }
  /** A session the filer never files, with nothing above it filed. */
  | { kind: 'background' }

/**
 * The projects a session belongs under, read from project-store's links.
 *
 * A session's own filing decides. A session another session started
 * (`managerSessionId`) is never filed by the session filer, so with no filing
 * of its own it takes the projects of the nearest session above it that has
 * one: a chat's delegates and sub-agents sit under the chat's project and move
 * with it when the chat is filed again. Nothing is written for this: the
 * chat's link is the one record, and this reads it through the id of the
 * session that started each one.
 *
 * The step from a session to its starter needs only the starter's id, which
 * the session's own row carries, so a session one step under a filed chat is
 * placed whether or not the chat's row is loaded. A step further up needs the
 * row between (`sessionById`); where that row is not loaded the walk stops.
 * A project the list of projects does not hold, such as an archived one, does
 * not count as a filing.
 *
 * With nothing filed on the way up, the session at the top decides between
 * the groups that hold no project: a chat the filer files is "not filed", or
 * "nothing to file" when the filer read it and found no aim in it
 * (`sessionIdsWithNothingToFile`), and so is everything started under it, since
 * they wait on the same filing; anything else is "background"
 * (`projectFilerFilesSession`). A walk that
 * stopped short of the top is background too: the session is one the filer
 * never files, and what started it cannot be read.
 */
export function sessionProjectPlace(
  session: SessionProjectSubject,
  filings: ReadonlyMap<string, readonly Link[]>,
  projectsById: ReadonlyMap<string, Project>,
  sessionIdsWithNothingToFile: ReadonlySet<string>,
  sessionById: (sessionId: string) => SessionProjectSubject | undefined,
): SessionProjectPlace {
  const projectIdsOf = (sessionId: string): string[] =>
    [...new Set((filings.get(sessionId) ?? []).map((l) => l.project_id))].filter((id) => projectsById.has(id))
  const own = projectIdsOf(session.sessionId)
  if (own.length > 0) return { kind: 'projects', projectIds: own, filedSessionId: session.sessionId }
  // The visited set stops a ring of sessions naming each other, which the
  // server never makes; a bad answer ends the walk rather than hang the page.
  const visited = new Set([session.sessionId])
  let current = session
  while (current.managerSessionId && !visited.has(current.managerSessionId)) {
    const startedById = current.managerSessionId
    visited.add(startedById)
    const inherited = projectIdsOf(startedById)
    if (inherited.length > 0) return { kind: 'projects', projectIds: inherited, filedSessionId: startedById }
    const startedBy = sessionById(startedById)
    if (!startedBy) break
    current = startedBy
  }
  if (!projectFilerFilesSession(current)) return { kind: 'background' }
  return { kind: sessionIdsWithNothingToFile.has(current.sessionId) ? 'nothing_to_file' : 'not_filed' }
}

/**
 * Regroup the sidebar's sessions under the projects they are filed under.
 *
 * `sessions` is the list as the sidebar shows it (filtered, in its own order),
 * and each group keeps that order. A project with no session on screen gets no
 * group. A session filed under two projects appears in both. A session another
 * session started sits under the project of the session that started it
 * (`sessionProjectPlace`; `sessionById` is every loaded session, filtered out
 * of the list or not). Small projects of one area share the area's header
 * (`shareAreaHeaders`). After the projects come the groups that hold no
 * project (`sessionProjectPlace`): "Not filed", the chats the session filer
 * files that are filed nowhere — or only under a project the list of projects
 * does not hold, such as an archived one — then "Background", the sessions the
 * filer never files, and last "Tests and greetings", the chats it read and
 * found nothing to file in, so that "Not filed" holds only what waits on a
 * filing.
 *
 * The project that was worked in most recently comes first: groups are ordered
 * by the newest `orderStampOf` among their sessions on screen, so the order
 * follows what the list shows and a filter that hides a project's newest chat
 * moves the project down with it. `orderStampOf` is the stamp the rows
 * themselves are ordered by (chat-core's `useSessionList().orderStampOf`: a
 * session's last turn start or turn end), so a project does not jump about
 * while one of its sessions is mid-turn. Two projects with the same newest
 * stamp keep the project tree's order, which is by name.
 */
export function groupSessionsByProject(
  sessions: readonly SessionSummary[],
  links: readonly Link[],
  projects: readonly Project[],
  sessionIdsWithNothingToFile: ReadonlySet<string>,
  orderStampOf: (session: SessionSummary) => string,
  sessionById: (sessionId: string) => SessionSummary | undefined,
): SessionProjectGroup[] {
  const projectsById = new Map(projects.map((p) => [p.id, p]))
  const filings = sessionFilings(links)
  const byProject = new Map<string, SessionSummary[]>()
  const underNoProject = { not_filed: [] as SessionSummary[], background: [] as SessionSummary[], nothing_to_file: [] as SessionSummary[] }
  // The flat list can hold a row twice only by mistake; one group row each.
  const listed = [...new Map(sessions.map((session) => [session.sessionId, session])).values()]
  for (const session of listed) {
    const place = sessionProjectPlace(session, filings, projectsById, sessionIdsWithNothingToFile, sessionById)
    if (place.kind !== 'projects') {
      underNoProject[place.kind].push(session)
      continue
    }
    for (const id of place.projectIds) {
      const list = byProject.get(id) ?? []
      list.push(session)
      byProject.set(id, list)
    }
  }
  const ownGroups: DatedProjectGroup[] = []
  for (const { project } of projectTree(projects)) {
    const list = byProject.get(project.id)
    if (!list) continue
    // Computed over the whole group, not read off its first row: the list is
    // folder by folder, and while a search is on it is ranked by the search.
    let newestOrderStamp = ''
    for (const session of list) {
      const stamp = orderStampOf(session)
      if (stamp > newestOrderStamp) newestOrderStamp = stamp
    }
    ownGroups.push({
      key: project.id,
      project,
      sharedBy: [],
      name: project.name,
      parentPathName: projectParentPathName(project, projectsById),
      description: `${projectPathName(project, projectsById)} (${project.id})${project.chat_scope ? `. ${project.chat_scope}` : ''}`,
      sessions: list,
      newestOrderStamp,
    })
  }
  const groups = shareAreaHeaders(ownGroups, listed, projectsById)
  // `sort` is stable, so equal stamps stay in tree order.
  groups.sort((a, b) => (a.newestOrderStamp < b.newestOrderStamp ? 1 : a.newestOrderStamp > b.newestOrderStamp ? -1 : 0))
  const ordered: SessionProjectGroup[] = groups.map(({ newestOrderStamp: _newestOrderStamp, ...group }) => group)
  const withNoProject = (key: string, name: string, description: string, list: SessionSummary[]): void => {
    if (list.length > 0) ordered.push({ key, project: null, sharedBy: [], name, parentPathName: '', description, sessions: list })
  }
  withNoProject(NOT_FILED_GROUP_KEY, NOT_FILED_LABEL, NOT_FILED_DESCRIPTION, underNoProject.not_filed)
  withNoProject(BACKGROUND_GROUP_KEY, BACKGROUND_LABEL, BACKGROUND_DESCRIPTION, underNoProject.background)
  withNoProject(NOTHING_TO_FILE_GROUP_KEY, NOTHING_TO_FILE_LABEL, NOTHING_TO_FILE_DESCRIPTION, underNoProject.nothing_to_file)
  return ordered
}

// ---------------------------------------------------------------------------
// What a project card counts
// ---------------------------------------------------------------------------

/** kanban-store's shared state that means "waiting on someone": the one the
 *  card highlights. */
export const WAITING_WORK_STATE = 'waiting'

/** The rollup's open-card counts, waiting first and the rest by name, leaving
 *  out states with none. The states are whatever the rollup names. */
export function openCardCounts(rollup: Pick<Rollup, 'cards_by_work_state'>): Array<{ workState: string; count: number }> {
  return Object.entries(rollup.cards_by_work_state ?? {})
    .filter(([, count]) => count > 0)
    .map(([workState, count]) => ({ workState, count }))
    .sort((a, b) =>
      a.workState === WAITING_WORK_STATE ? -1 : b.workState === WAITING_WORK_STATE ? 1 : a.workState.localeCompare(b.workState),
    )
}

/** The rollup's cards grouped by work state, in the order `openCardCounts`
 *  uses, with the ones whose column maps to no state under ''. */
export function cardsByWorkState(rollup: Pick<Rollup, 'cards'>): Array<{ workState: string; cards: Rollup['cards'] }> {
  const groups = new Map<string, Rollup['cards']>()
  for (const card of rollup.cards ?? []) {
    const list = groups.get(card.work_state) ?? []
    list.push(card)
    groups.set(card.work_state, list)
  }
  return [...groups.entries()]
    .map(([workState, cards]) => ({ workState, cards }))
    .sort((a, b) =>
      a.workState === WAITING_WORK_STATE ? -1 : b.workState === WAITING_WORK_STATE ? 1 : a.workState.localeCompare(b.workState),
    )
}

export function unmergedBranchCount(rollup: Pick<Rollup, 'repos'>): number {
  return (rollup.repos ?? []).reduce((n, repo) => n + (repo.unmerged_branches ?? []).length, 0)
}

/** What the landing card says about the sessions filed under one project. */
export interface FiledSessionSpend {
  count: number
  /** Summed over the sessions whose spend is known. */
  spendUsd: number
  /** Sessions with no summary in hand, or whose summary carries no spend. */
  sessionsWithoutSpend: number
}

export function filedSessionSpend(
  sessionIds: readonly string[],
  summaries: ReadonlyMap<string, SessionSummary>,
): FiledSessionSpend {
  let spendUsd = 0
  let sessionsWithoutSpend = 0
  for (const id of sessionIds) {
    const spend = summaries.get(id)?.spendUsd
    if (typeof spend === 'number') spendUsd += spend
    else sessionsWithoutSpend += 1
  }
  return { count: sessionIds.length, spendUsd, sessionsWithoutSpend }
}

/**
 * The newest moment anything happened in a project, in unix seconds: the
 * project's own change, a link added, a deploy, a commit on the default
 * branch or an unmerged one, or a filed session moving. 0 when nothing carries a time.
 */
export function lastActivitySeconds(
  rollup: Pick<Rollup, 'project' | 'links' | 'repos'>,
  summaries: ReadonlyMap<string, SessionSummary>,
): number {
  let newest = rollup.project.updated_at || 0
  for (const link of rollup.links ?? []) {
    newest = Math.max(newest, link.created_at)
    if (link.entity_type === SESSION_ENTITY_TYPE) {
      const updatedAt = summaries.get(link.entity_ref)?.updatedAt
      const ms = updatedAt ? Date.parse(updatedAt) : NaN
      if (Number.isFinite(ms)) newest = Math.max(newest, Math.floor(ms / 1000))
    }
  }
  for (const repo of rollup.repos ?? []) {
    if (repo.latest_deploy) newest = Math.max(newest, repo.latest_deploy.created_at)
    for (const branch of repo.unmerged_branches ?? []) newest = Math.max(newest, branch.committed_at)
    for (const commit of repo.recent_commits ?? []) newest = Math.max(newest, commit.committed_at)
  }
  return newest
}

/** A project's links other than filed sessions, grouped by entity type in the
 *  order the store's vocabulary lists the types; a type the vocabulary does
 *  not name comes last, by name. */
export function ownedThingsByType(
  links: readonly Link[],
  entityTypes: readonly EntityTypeInfo[],
): Array<{ entityType: string; info: EntityTypeInfo | null; links: Link[] }> {
  const order = new Map(entityTypes.map((t, i) => [t.type, i]))
  const groups = new Map<string, Link[]>()
  for (const link of links) {
    if (link.entity_type === SESSION_ENTITY_TYPE) continue
    const list = groups.get(link.entity_type) ?? []
    list.push(link)
    groups.set(link.entity_type, list)
  }
  return [...groups.entries()]
    .map(([entityType, list]) => ({
      entityType,
      info: entityTypes.find((t) => t.type === entityType) ?? null,
      links: list,
    }))
    .sort((a, b) => {
      const ai = order.get(a.entityType) ?? Number.MAX_SAFE_INTEGER
      const bi = order.get(b.entityType) ?? Number.MAX_SAFE_INTEGER
      return ai - bi || a.entityType.localeCompare(b.entityType)
    })
}

/** A section heading for an entity type, from the type's own name:
 *  `scheduler_job` → "Scheduler jobs". */
export function entityTypeHeading(entityType: string): string {
  const words = entityType.replace(/_/g, ' ')
  return words.charAt(0).toUpperCase() + words.slice(1) + 's'
}

/** What moving a session to `targetProjectId` does to its filings: which
 *  project to file it under (null when it is already there) and which of its
 *  current links to delete. `targetProjectId` null takes it out of every
 *  project. The new link is written before any old one is deleted, so a
 *  failed write leaves the session where it was. */
export function sessionMovePlan(
  currentLinks: readonly Link[],
  targetProjectId: string | null,
): { fileUnder: string | null; unfile: Link[] } {
  const alreadyThere = targetProjectId !== null && currentLinks.some((l) => l.project_id === targetProjectId)
  return {
    fileUnder: targetProjectId !== null && !alreadyThere ? targetProjectId : null,
    unfile: currentLinks.filter((l) => l.project_id !== targetProjectId),
  }
}

// ---------------------------------------------------------------------------
// Next steps, open issues and activity
// ---------------------------------------------------------------------------

/** Who the projects page names as the author of what it writes, in
 *  project-store's `created_by`, `changed_by` and `decided_by`. */
export const PROJECTS_PAGE_AUTHOR = 'bridge-ui projects page'

/** The spans of activity the page offers, in days. */
export const ACTIVITY_DAY_CHOICES = [7, 14, 30, 90] as const

/** A branch whose last commit is older than this is called stranded: nobody
 *  is at work on it, and its work has not landed. ~/CLAUDE.md counts a tree
 *  untouched for 30 minutes as nobody's; a day leaves room for a session
 *  that paused. */
export const STRANDED_BRANCH_AGE_SECONDS = 24 * 60 * 60

/** How the chat writes a repo so it becomes a chip: `repo:<name>`. */
export function repoMention(repoName: string): string {
  return `repo:${repoName}`
}

/** How the chat writes a commit so it becomes a chip: `<repo>@<sha>`, seven
 *  characters of sha. */
export function commitMention(repoName: string, sha: string): string {
  return `${repoName}@${sha.slice(0, 7)}`
}

function isOpenTodo(note: LinkedNote): boolean {
  return note.type === 'todo' && note.status === 'open'
}

/** The project's next steps: its linked todos still open, in the rollup's
 *  order (most urgent first). */
export function openNextSteps(rollup: Pick<Rollup, 'notes'>): LinkedNote[] {
  return (rollup.notes ?? []).filter(isOpenTodo)
}

/** Linked todos already finished, newest first. */
export function finishedNextSteps(rollup: Pick<Rollup, 'notes'>): LinkedNote[] {
  return (rollup.notes ?? [])
    .filter((n) => n.type === 'todo' && n.status === 'done')
    .sort((a, b) => b.completed_at.localeCompare(a.completed_at))
}

/** Linked notes that are not todos: decisions and designs, and anything of
 *  another noteboard type. */
export function linkedNotesOtherThanTodos(rollup: Pick<Rollup, 'notes'>): LinkedNote[] {
  return (rollup.notes ?? []).filter((n) => n.type !== 'todo')
}

/**
 * How many of the repo's recent default-branch commits are newer than what is
 * deployed. The deployed sha's place in the list says it exactly; a deploy
 * older than the list falls back to comparing times. null when the repo was
 * never deployed, since "undeployed" means nothing for a repo with no deploy.
 */
export function undeployedCommitCount(repo: Pick<RepoRollup, 'recent_commits' | 'latest_deploy'>): number | null {
  const deploy = repo.latest_deploy
  if (!deploy) return null
  const commits = repo.recent_commits ?? []
  const index = commits.findIndex((c) => c.sha === deploy.commit_sha || c.sha.startsWith(deploy.commit_sha))
  if (index >= 0) return index
  return commits.filter((c) => c.committed_at > deploy.created_at).length
}

/** What on one project wants a person, counted. */
export interface ProjectAttention {
  /** Questions the project's sessions ask (`projectSessionIds` in
   *  `projectViews.ts`), counted by the caller from the open signals. */
  openQuestions: number
  waitingCards: number
  openPullRequests: number
  strandedBranches: number
  undeployedCommits: number
  suggestionsToDecide: number
  missingNotes: number
}

export function projectAttention(
  rollup: Pick<Rollup, 'cards_by_work_state' | 'repos' | 'suggestions' | 'missing_note_ids'>,
  nowSeconds: number,
  openQuestions: number,
): ProjectAttention {
  const attention: ProjectAttention = {
    openQuestions,
    waitingCards: rollup.cards_by_work_state?.[WAITING_WORK_STATE] ?? 0,
    openPullRequests: 0,
    strandedBranches: 0,
    undeployedCommits: 0,
    suggestionsToDecide: (rollup.suggestions ?? []).length,
    missingNotes: (rollup.missing_note_ids ?? []).length,
  }
  for (const repo of rollup.repos ?? []) {
    attention.openPullRequests += (repo.open_pull_requests ?? []).length
    attention.strandedBranches += (repo.unmerged_branches ?? []).filter(
      (b) => nowSeconds - b.committed_at > STRANDED_BRANCH_AGE_SECONDS,
    ).length
    attention.undeployedCommits += undeployedCommitCount(repo) ?? 0
  }
  return attention
}

/** The newest deploy of any of the project's repos, in unix seconds; 0 when
 *  none was ever deployed. */
export function newestDeploySeconds(rollup: Pick<Rollup, 'repos'>): number {
  return (rollup.repos ?? []).reduce((newest, repo) => Math.max(newest, repo.latest_deploy?.created_at ?? 0), 0)
}

export function attentionTotal(attention: ProjectAttention): number {
  return Object.values(attention).reduce((n, v) => n + v, 0)
}

/** The start of the local day holding `seconds`, in unix seconds. */
export function localDayStart(seconds: number): number {
  const date = new Date(seconds * 1000)
  date.setHours(0, 0, 0, 0)
  return Math.floor(date.getTime() / 1000)
}

/**
 * Commits on the default branches per local day, the oldest day first and
 * today last, over `days` days. Each commit counts once however many of the
 * project's repos list it.
 */
export function commitsPerDay(repos: ReadonlyArray<Pick<RepoRollup, 'recent_commits'>>, days: number, nowSeconds: number): number[] {
  const counts = new Array<number>(days).fill(0)
  const today = localDayStart(nowSeconds)
  const seen = new Set<string>()
  for (const repo of repos) {
    for (const commit of repo.recent_commits ?? []) {
      if (seen.has(commit.sha)) continue
      seen.add(commit.sha)
      const daysAgo = Math.round((today - localDayStart(commit.committed_at)) / 86_400)
      if (daysAgo >= 0 && daysAgo < days) counts[days - 1 - daysAgo] += 1
    }
  }
  return counts
}

/** One local day of activity. */
export interface ActivityDay {
  /** Unix seconds at the day's local midnight. */
  dayStart: number
  events: ActivityEvent[]
}

/** Events grouped by local day, keeping their order (the store's, newest
 *  first). */
export function activityByDay(events: readonly ActivityEvent[]): ActivityDay[] {
  const days: ActivityDay[] = []
  for (const event of events) {
    const dayStart = localDayStart(event.at)
    const last = days[days.length - 1]
    if (last && last.dayStart === dayStart) last.events.push(event)
    else days.push({ dayStart, events: [event] })
  }
  return days
}

/** The newest commit across the project's repos, or null. */
export function newestCommit(repos: ReadonlyArray<Pick<RepoRollup, 'recent_commits'>>): Commit | null {
  let newest: Commit | null = null
  for (const repo of repos) {
    for (const commit of repo.recent_commits ?? []) {
      if (!newest || commit.committed_at > newest.committed_at) newest = commit
    }
  }
  return newest
}

import type { SessionSummary } from '@kayushkin/chat-core'
import type { Link, Project } from '@kayushkin/project-store-types'
import { STREAM_KIND, projectTree, sessionProjectPlace, type SessionProjectSubject } from './projects'
import { HEADINGS_FROM_THIS_MANY_ROWS, TEAM_STANDINGS, type LiveTeamSession, type TeamCard, type TeamStanding } from './sessionTeams'

// A subject card holds the open chats about one thing, in a list that has no project
// headers. A team (`sessionTeams.ts`) needs a chat that runs the others; these chats
// need only be filed under the same project. Nothing is stored for it: the card is read
// from project-store's filings each time the list is drawn. No React here, so each rule
// has a test.

/** From this many open chats about one subject on, they are one card. */
export const CHATS_THAT_MAKE_A_SUBJECT_CARD = 3

/**
 * What a project's chats are about, said broadly enough to hold its neighbors and no
 * broader. A top-level stream ("Games") holds unlike things, so the subject is the
 * project right under it ("Raid game"), whatever parts that one is split into. A
 * top-level project that ends is a subject as it stands.
 */
export function subjectOf(project: Project, projectsById: ReadonlyMap<string, Project>): Project {
  const pathFromTop = [project]
  const seen = new Set([project.id])
  let above = projectsById.get(project.parent_id)
  while (above && !seen.has(above.id)) {
    pathFromTop.unshift(above)
    seen.add(above.id)
    above = projectsById.get(above.parent_id)
  }
  const [top, underTop] = pathFromTop
  return top.kind === STREAM_KIND && underTop ? underTop : top
}

/** A chat in a subject's card. */
export interface SubjectChat {
  session: SessionSummary
  /** The project the chat is filed under: the subject itself or a part of it. */
  project: Project
  standing: TeamStanding
}

export interface SubjectCard {
  subject: Project
  /** Those that wait on the reader first, then as `TEAM_STANDINGS` goes, and among
   *  equals in the list's own order. */
  chats: SubjectChat[]
}

/** The cards one list draws. */
export interface SubjectCards {
  /** Each card, by the first of its chats in the list, whose place it takes. */
  byFirstSessionId: ReadonlyMap<string, SubjectCard>
  /** Every session a card holds, which the list leaves out as a row of its own. */
  heldSessionIds: ReadonlySet<string>
}

export const NO_SUBJECT_CARDS: SubjectCards = { byFirstSessionId: new Map(), heldSessionIds: new Set() }

/** The project a listed session belongs to, or null when it is filed nowhere. A session
 *  another one started goes with its starter, as in the list by project
 *  (`sessionProjectPlace`). One filed under two projects is one row here, so it goes
 *  with the first. `filings` is `sessionFilings`'s answer. */
export function projectOfSession(
  filings: ReadonlyMap<string, readonly Link[]>,
  projectsById: ReadonlyMap<string, Project>,
  sessionById: (sessionId: string) => SessionProjectSubject | undefined,
): (session: SessionProjectSubject) => Project | null {
  const nothingToFile: ReadonlySet<string> = new Set()
  return (session) => {
    const place = sessionProjectPlace(session, filings, projectsById, nothingToFile, sessionById)
    return (place.kind === 'projects' && projectsById.get(place.projectIds[0])) || null
  }
}

/**
 * The cards for `listed`, one list in the order it is drawn. A subject with fewer than
 * three open chats gets none, and its chats stay rows. A finished chat does not count
 * towards the three, but goes in the card when there is one.
 */
export function subjectCardsOf(
  listed: readonly SessionSummary[],
  projectsById: ReadonlyMap<string, Project>,
  projectOf: (session: SessionSummary) => Project | null,
  standingOf: (session: SessionSummary) => TeamStanding,
): SubjectCards {
  const bySubject = new Map<string, SubjectCard>()
  for (const session of listed) {
    const project = projectOf(session)
    if (!project) continue
    const subject = subjectOf(project, projectsById)
    const card = bySubject.get(subject.id) ?? { subject, chats: [] }
    card.chats.push({ session, project, standing: standingOf(session) })
    bySubject.set(subject.id, card)
  }
  const byFirstSessionId = new Map<string, SubjectCard>()
  const heldSessionIds = new Set<string>()
  for (const { subject, chats } of bySubject.values()) {
    if (chats.filter((chat) => chat.standing !== 'finished').length < CHATS_THAT_MAKE_A_SUBJECT_CARD) continue
    for (const chat of chats) heldSessionIds.add(chat.session.sessionId)
    byFirstSessionId.set(chats[0].session.sessionId, {
      subject,
      // `sort` is stable, so equals keep the list's order.
      chats: [...chats].sort((a, b) => TEAM_STANDINGS.indexOf(a.standing) - TEAM_STANDINGS.indexOf(b.standing)),
    })
  }
  return byFirstSessionId.size > 0 ? { byFirstSessionId, heldSessionIds } : NO_SUBJECT_CARDS
}

/** What is known of a listed chat beside its own live state. */
export interface ListedChatFacts {
  /** A session it started is at work. */
  helpersWorking: boolean
  /** A model read its work as done and nobody has written in it since. */
  judgedFinished: boolean
  /** The team it runs, when it runs one: the chat is then the row its members have. */
  team: TeamCard | undefined
}

/** How a chat in the list stands. */
export function listedChatStanding(live: LiveTeamSession | undefined, { helpersWorking, judgedFinished, team }: ListedChatFacts): TeamStanding {
  const aMember = (standing: TeamStanding): boolean => !!team?.views.some((view) => view.standing === standing)
  if (live?.putAway) return 'finished'
  if (live?.waitsOnThePerson || aMember('waiting')) return 'waiting'
  if (live?.working || helpersWorking || aMember('working')) return 'working'
  if (live?.state === 'error') return 'failed'
  return judgedFinished ? 'finished' : 'standing_by'
}

export interface SubjectSection {
  /** '' draws no heading. */
  heading: string
  chats: SubjectChat[]
}

/** An open card's chats: by the part of the subject each is filed under, in the order of
 *  the project tree, so a part keeps its place; those that only stand by last; and the
 *  finished ones apart. */
export function subjectSections(card: SubjectCard, projects: readonly Project[]): { sections: SubjectSection[]; finished: SubjectChat[] } {
  const finished = card.chats.filter((chat) => chat.standing === 'finished')
  const open = card.chats.filter((chat) => chat.standing !== 'finished')
  if (open.length < HEADINGS_FROM_THIS_MANY_ROWS) return { sections: [{ heading: '', chats: open }], finished }
  const active = open.filter((chat) => chat.standing !== 'standing_by')
  const parts = projectTree(projects).filter(({ project }) => active.some((chat) => chat.project.id === project.id))
  const sections = parts.map(({ project }): SubjectSection => ({
    // The card already says the subject's own name, unless other parts stand beside it.
    heading: project.id === card.subject.id && parts.length === 1 ? '' : project.name,
    chats: active.filter((chat) => chat.project.id === project.id),
  }))
  const standingBy = open.filter((chat) => chat.standing === 'standing_by')
  if (standingBy.length > 0) sections.push({ heading: 'Standing by', chats: standingBy })
  return { sections, finished }
}

/** The chat on screen, which a closed card still shows: itself, or the lead whose team
 *  holds it. */
export function chatOnScreenIn(card: SubjectCard, openSessionId: string | null, teamOf: (sessionId: string) => TeamCard | undefined): SubjectChat[] {
  return card.chats.filter(
    ({ session }) =>
      session.sessionId === openSessionId || teamOf(session.sessionId)?.views.some((view) => view.member.session_id === openSessionId),
  )
}

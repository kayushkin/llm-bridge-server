import {
  SessionTeamAnswerNotFinished,
  SessionTeamAnswerNotPartOf,
  SessionTeamAnswerPartOf,
  SessionTeamAnswerWithdrawn,
  SessionTeamLinkByAPerson,
  SessionTeamLinkForkedFrom,
  SessionTeamLinkJudged,
  SessionTeamLinkOpenedBy,
  SessionTeamLinkRecruited,
  SessionTeamLinkRunBy,
  SessionTeamLinkStartedByButton,
  SessionTeamRoleLead,
  SessionTeamRolePipeline,
  SessionTeamRoleReview,
  SessionTeamRoleWatcher,
  SessionTeamRoleWorker,
  type SessionTeam,
  type SessionTeamLink,
  type SessionTeamMember,
  type SessionTeamQuestion,
} from '@kayushkin/project-store-types'

// A team is a lead chat and the sessions under it: one chat a person set to run
// others. The projects module works out who works for whom
// (`GET {projectsBasePath}/session-teams`, its CONTRACT.md says from what); the
// rules here say how a team is drawn, in the sidebar, on its own page and in the
// header of each chat in it. No React here, so each rule has a test.

// ── The routes ──────────────────────────────────────────────────────────────

/** Every team there is now, or one lead's alone however it stands. */
export function sessionTeamsPath(base: string, leadSessionId?: string): string {
  return leadSessionId ? `${base}/session-teams?lead_session_id=${encodeURIComponent(leadSessionId)}` : `${base}/session-teams`
}

export function sessionTeamDecisionsPath(base: string): string {
  return `${base}/session-teams/decisions`
}

/** What a person can say about a chat's place: it works for that lead, it does
 *  not, it is not finished after all, or the last of these is taken back. */
export type SessionTeamAnswer =
  | { answer: typeof SessionTeamAnswerPartOf | typeof SessionTeamAnswerNotPartOf; sessionId: string; leadSessionId: string }
  | { answer: typeof SessionTeamAnswerNotFinished; sessionId: string }
  | { answer: typeof SessionTeamAnswerWithdrawn; sessionId: string; leadSessionId: string }

export function sessionTeamDecisionBody(answer: SessionTeamAnswer, decidedBy: string): string {
  return JSON.stringify({
    session_id: answer.sessionId,
    lead_session_id: 'leadSessionId' in answer ? answer.leadSessionId : '',
    answer: answer.answer,
    decided_by: decidedBy,
  })
}

/** What takes an answer back, or null for one that is itself a taking back. */
export function takingBack(answer: SessionTeamAnswer): SessionTeamAnswer | null {
  if (answer.answer === SessionTeamAnswerWithdrawn) return null
  return { answer: SessionTeamAnswerWithdrawn, sessionId: answer.sessionId, leadSessionId: 'leadSessionId' in answer ? answer.leadSessionId : '' }
}

/** What an answer did, in a sentence, for the line that offers to take it back. */
export function teamAnswerSentence(answer: SessionTeamAnswer, chatName: string, leadName: string): string {
  switch (answer.answer) {
    case SessionTeamAnswerPartOf:
      return `“${chatName}” is now in the team of “${leadName}”.`
    case SessionTeamAnswerNotPartOf:
      return `“${chatName}” is not in the team of “${leadName}”.`
    case SessionTeamAnswerNotFinished:
      return `“${chatName}” is not finished.`
    default:
      return ''
  }
}

// ── How a member stands ─────────────────────────────────────────────────────

/** What the page knows of a session right now, from the session list's own live
 *  stream. The teams are read every half minute; a dot must not wait for that. */
export interface LiveTeamSession {
  name: string
  state: string
  working: boolean
  /** An open question or permission of this session waits on the reader. */
  waitsOnThePerson: boolean
  putAway: boolean
}

/** How a member stands, in the order a team lists them. */
export type TeamStanding = 'waiting' | 'working' | 'failed' | 'standing_by' | 'finished'

export const TEAM_STANDINGS: readonly TeamStanding[] = ['waiting', 'working', 'failed', 'standing_by', 'finished']

/** A member as it stands now. */
export interface TeamMemberView {
  member: SessionTeamMember
  name: string
  standing: TeamStanding
  /** In the Archive folder now. */
  putAway: boolean
}

/** A member's standing. What the page sees live wins over the last reading of the
 *  teams, and a chat with an open question is never finished. */
export function memberStanding(member: SessionTeamMember, live: LiveTeamSession | undefined): TeamStanding {
  const working = live ? live.working : member.working
  const putAway = live ? live.putAway : member.put_away
  const waits = live ? live.waitsOnThePerson : member.waits_on_a_person
  const failed = (live ? live.state : member.state) === 'error'
  // A session an agent runs never asks the reader: its lead does.
  if (waits && member.is_chat && !putAway) return 'waiting'
  if (working || member.helpers_working > 0) return 'working'
  if (putAway) return 'finished'
  if (failed) return 'failed'
  return member.finished && !(live && member.finished_because === 'put_away') ? 'finished' : 'standing_by'
}

/** What the sidebar's filters leave out of a team, as they leave it out of the list. */
export interface TeamFilters {
  /** Leaves out the sessions an agent started. */
  hideSubagents: boolean
  /** Leaves out what is in the Archive folder. */
  hideArchived: boolean
}

const EVERY_MEMBER: TeamFilters = { hideSubagents: false, hideArchived: false }

export function memberViews(
  team: SessionTeam,
  liveOf: (sessionId: string) => LiveTeamSession | undefined,
  filters: TeamFilters = EVERY_MEMBER,
): TeamMemberView[] {
  const views = team.members
    .filter((member) => member.is_chat || !filters.hideSubagents)
    .map((member): TeamMemberView => {
      const live = liveOf(member.session_id)
      // A session an agent runs is called by its work, which the model read; its
      // own name is the command that started it.
      const name = member.is_chat && live?.name ? live.name : member.name || member.session_id
      return { member, name, standing: memberStanding(member, live), putAway: live ? live.putAway : member.put_away }
    })
    // One that works shows whatever folder it is in, as a sub-agent does.
    .filter((view) => !(filters.hideArchived && view.putAway && view.standing === 'finished'))
  return views.sort(
    (a, b) => TEAM_STANDINGS.indexOf(a.standing) - TEAM_STANDINGS.indexOf(b.standing) || a.member.created_at - b.member.created_at,
  )
}

// ── A team's one line ───────────────────────────────────────────────────────

/** A row that stands somehow: a team's member or a subject's chat. */
export type Standing = Pick<TeamMemberView, 'standing'>

export function standingCounts(views: readonly Standing[]): Record<TeamStanding, number> {
  const counts: Record<TeamStanding, number> = { waiting: 0, working: 0, failed: 0, standing_by: 0, finished: 0 }
  for (const view of views) counts[view.standing]++
  return counts
}

const STANDING_WORDS: Record<TeamStanding, (count: number) => string> = {
  waiting: (count) => `${count} ${count === 1 ? 'waits' : 'wait'} on you`,
  working: (count) => `${count} working`,
  failed: (count) => `${count} failed`,
  standing_by: (count) => `${count} standing by`,
  finished: (count) => `${count} finished`,
}

/** "9 working · 3 standing by". The finished ones are left to the hover label and
 *  the line that holds them, unless there is nobody else. */
export function standingCountsText(views: readonly Standing[]): string {
  const counts = standingCounts(views)
  const shown = TEAM_STANDINGS.filter((standing) => standing !== 'finished' && counts[standing] > 0)
  return (shown.length > 0 ? shown : (['finished'] as const)).map((standing) => STANDING_WORDS[standing](counts[standing])).join(' · ')
}

/** Every count, the finished ones too, for the hover label. */
export function standingCountsInFull(views: readonly Standing[]): string {
  const counts = standingCounts(views)
  return TEAM_STANDINGS.filter((standing) => counts[standing] > 0)
    .map((standing) => STANDING_WORDS[standing](counts[standing]))
    .join(', ')
}

/** The most marks a card draws. Past it the marks are too thin to tell apart. */
export const PIPS_SHOWN = 24

/** One mark per member, and how many more there are than marks. */
export function standingPips(views: readonly Standing[]): { standings: TeamStanding[]; more: number } {
  const standings = views.slice(0, PIPS_SHOWN).map((view) => view.standing)
  return { standings, more: views.length - standings.length }
}

// ── An open team's list ─────────────────────────────────────────────────────

export interface TeamSection {
  /** '' draws no heading. */
  heading: string
  views: TeamMemberView[]
}

/** From this many rows on, a card's list has headings: a team's by what each member
 *  does, a subject's (`subjectCards.ts`) by what each chat is about. */
export const HEADINGS_FROM_THIS_MANY_ROWS = 5

const ROLE_HEADINGS: readonly { role: string; heading: string }[] = [
  { role: SessionTeamRoleLead, heading: 'Leading' },
  { role: SessionTeamRolePipeline, heading: 'Build and release' },
  { role: SessionTeamRoleWorker, heading: 'Making' },
  { role: SessionTeamRoleReview, heading: 'Checking' },
  { role: SessionTeamRoleWatcher, heading: 'Watching' },
]

/** The members that are not finished, by what each does, those that only stand by
 *  last, and the finished ones apart. */
export function teamSections(views: readonly TeamMemberView[]): { sections: TeamSection[]; finished: TeamMemberView[] } {
  const finished = views.filter((view) => view.standing === 'finished')
  const open = views.filter((view) => view.standing !== 'finished')
  if (open.length < HEADINGS_FROM_THIS_MANY_ROWS) {
    return { sections: open.length > 0 ? [{ heading: '', views: open }] : [], finished }
  }
  const active = open.filter((view) => view.standing !== 'standing_by')
  const sections = ROLE_HEADINGS.map(({ role, heading }) => ({
    heading,
    views: active.filter((view) => headingRole(view.member.role) === role),
  }))
  sections.push({ heading: 'Standing by', views: open.filter((view) => view.standing === 'standing_by') })
  return { sections: sections.filter((section) => section.views.length > 0), finished }
}

/** The role a member is listed under: one this library does not know is a worker's. */
function headingRole(role: string): string {
  return ROLE_HEADINGS.some((known) => known.role === role) ? role : SessionTeamRoleWorker
}

/** What a closed card still shows: the members that wait on the reader, and the
 *  one on screen. */
export function rowsOfAClosedTeam(views: readonly TeamMemberView[], openSessionId: string | null): TeamMemberView[] {
  return views.filter((view) => view.standing === 'waiting' || view.member.session_id === openSessionId)
}

// ── Where each session is drawn ─────────────────────────────────────────────

/** The teams by what each is asked for: a lead's own, and the one a member is in. */
export interface TeamsIndex {
  byLead: ReadonlyMap<string, SessionTeam>
  byMember: ReadonlyMap<string, { team: SessionTeam; member: SessionTeamMember }>
}

export function indexTeams(teams: readonly SessionTeam[]): TeamsIndex {
  const byLead = new Map<string, SessionTeam>()
  const byMember = new Map<string, { team: SessionTeam; member: SessionTeamMember }>()
  for (const team of teams) {
    byLead.set(team.lead.session_id, team)
    for (const member of team.members) byMember.set(member.session_id, { team, member })
  }
  return { byLead, byMember }
}

/** The cards the list draws, each in the place of its lead's row. */
export interface TeamCards {
  byLead: ReadonlyMap<string, TeamCard>
  /** Every session a card holds. The list leaves these out, since each is one row. */
  heldSessionIds: ReadonlySet<string>
}

export interface TeamCard {
  team: SessionTeam
  views: TeamMemberView[]
}

export const NO_TEAM_CARDS: TeamCards = { byLead: new Map(), heldSessionIds: new Set() }

/** A team is a card only while its lead's own row is in the list, or its members
 *  would be nowhere; and only while the filters leave it a member to hold. */
export function teamCards(
  teams: readonly SessionTeam[],
  listedSessionIds: ReadonlySet<string>,
  liveOf: (sessionId: string) => LiveTeamSession | undefined,
  filters: TeamFilters,
): TeamCards {
  const byLead = new Map<string, TeamCard>()
  const heldSessionIds = new Set<string>()
  for (const team of teams) {
    if (!listedSessionIds.has(team.lead.session_id)) continue
    const views = memberViews(team, liveOf, filters)
    if (views.length === 0) continue
    byLead.set(team.lead.session_id, { team, views })
    for (const member of team.members) heldSessionIds.add(member.session_id)
  }
  return byLead.size > 0 ? { byLead, heldSessionIds } : NO_TEAM_CARDS
}

/** The finished chats no team holds, which the list keeps under one folded header
 *  at its end: never the one on screen, one at work, one that waits on the reader,
 *  a lead's, or one already in Archive. */
export function finishedChatsToFold<Session extends { sessionId: string }>(
  listed: readonly Session[],
  finishedSessionIds: readonly string[],
  cards: TeamCards,
  openSessionId: string | null,
  liveOf: (sessionId: string) => LiveTeamSession | undefined,
): Session[] {
  const finished = new Set(finishedSessionIds)
  return listed.filter(({ sessionId }) => {
    if (!finished.has(sessionId) || sessionId === openSessionId) return false
    if (cards.byLead.has(sessionId) || cards.heldSessionIds.has(sessionId)) return false
    const live = liveOf(sessionId)
    return !live || !(live.working || live.waitsOnThePerson || live.putAway)
  })
}

// ── What the header says ────────────────────────────────────────────────────

const ROLE_WORDS: Record<string, string> = {
  [SessionTeamRoleLead]: 'lead',
  [SessionTeamRolePipeline]: 'build and release',
  [SessionTeamRoleReview]: 'checking',
  [SessionTeamRoleWatcher]: 'watching',
}

/** A member's part in a word or three. */
export function memberRoleWords(role: string): string {
  return ROLE_WORDS[role] ?? 'member'
}

const WORDS_QUOTED = 140

function quoted(words: string): string {
  const oneLine = words.replace(/\s+/g, ' ').trim()
  return oneLine.length > WORDS_QUOTED ? `“${oneLine.slice(0, WORDS_QUOTED).trimEnd()}…”` : `“${oneLine}”`
}

/** Ends a sentence that closes with somebody's words, which may have ended it already. */
function endedAfterQuote(sentence: string): string {
  return /[.!?…]”$/.test(sentence) ? sentence : `${sentence}.`
}

/** When something happened, to the minute: the time alone when it was today. */
export function momentWords(unixSeconds: number, now: Date = new Date()): string {
  const at = new Date(unixSeconds * 1000)
  const time = at.toLocaleTimeString([], { hour: 'numeric', minute: '2-digit' })
  if (at.toDateString() === now.toDateString()) return time
  return `${at.toLocaleDateString([], { month: 'short', day: 'numeric' })}, ${time}`
}

/** Why a session stands under its lead, in a sentence. */
export function teamLinkSentence(link: SessionTeamLink, leadName: string, now: Date = new Date()): string {
  const when = momentWords(link.at, now)
  switch (link.basis) {
    case SessionTeamLinkByAPerson:
      return `Put in this team by hand, ${when}.`
    case SessionTeamLinkRunBy:
      return `${leadName} started it, ${when}, and runs it.`
    case SessionTeamLinkRecruited:
      return endedAfterQuote(`Joined ${when}, when ${leadName} wrote ${quoted(link.words)}`)
    case SessionTeamLinkOpenedBy:
      return endedAfterQuote(`${leadName} wrote its first message, ${when}: ${quoted(link.words)}`)
    case SessionTeamLinkStartedByButton:
      return `Started from a button in ${leadName}, ${when}.`
    case SessionTeamLinkForkedFrom:
      return `Forked from ${leadName}, ${when}.`
    case SessionTeamLinkJudged:
      return `A model placed it here, ${when} (${oddsText(link.confidence)}): ${link.words}`
    default:
      return `Under ${leadName} since ${when}.`
  }
}

export function oddsText(confidence: number): string {
  return `${Math.round(confidence * 100)}%`
}

// ── The team page ───────────────────────────────────────────────────────────

/** "$3.5k", "$217", "$0.40": a cost short enough for a column. */
export function costText(usd: number): string {
  if (usd <= 0) return ''
  if (usd < 10) return `$${usd.toFixed(2)}`
  if (usd < 1000) return `$${Math.round(usd)}`
  return `$${(usd / 1000).toFixed(usd < 10_000 ? 1 : 0)}k`
}

/** What a team has cost at list price, its lead and every helper included. */
export function teamSpendUSD(team: SessionTeam): number {
  return team.members.reduce((sum, member) => sum + member.spend_usd, team.lead.spend_usd)
}

/** How many machines a team has run on, finished members included, as its cost and its page's rows are. */
export function teamMachineCount(team: SessionTeam): number {
  return new Set([team.lead, ...team.members].map((member) => member.machine_name).filter(Boolean)).size
}

/** Who "Message all" writes to: every member still open. */
export function messageAllRecipients(views: readonly TeamMemberView[]): TeamMemberView[] {
  return views.filter((view) => view.standing !== 'finished')
}

/** The members "Put away finished" files in Archive: those finished and not there
 *  yet. */
export function finishedToPutAway(views: readonly TeamMemberView[]): TeamMemberView[] {
  return views.filter((view) => view.standing === 'finished' && !view.putAway)
}

/** What "End the team" says it will do, before it does it. */
export function endTeamSentence(views: readonly TeamMemberView[], leadName: string): string {
  const working = views.filter((view) => view.standing === 'working').length
  const toPutAway = views.filter((view) => !view.putAway).length
  const stops = working > 0 ? `This stops ${working === 1 ? 'the 1 chat' : `the ${working} chats`} at work and puts` : 'This puts'
  return `${stops} ${toPutAway === 1 ? 'the 1 open member' : `all ${toPutAway} open members`} in Archive. ${leadName} stays open, and nothing is deleted.`
}

/** Does one thing to each of several chats, one after the other, so a refusal by one
 *  stops none of the rest and each is named. */
export async function doToEach(
  views: readonly TeamMemberView[],
  act: (view: TeamMemberView) => Promise<unknown>,
  onProgress: (tried: number) => void = () => {},
): Promise<{ done: number; refusals: { name: string; error: string }[] }> {
  const refusals: { name: string; error: string }[] = []
  for (const [place, view] of views.entries()) {
    onProgress(place)
    try {
      await act(view)
    } catch (error) {
      refusals.push({ name: view.name, error: error instanceof Error ? error.message : String(error) })
    }
  }
  return { done: views.length - refusals.length, refusals }
}

/** "2 of 9 refused it: Chat a: 409 …", for a button that acts on several chats. */
export function refusalsText(done: number, refusals: readonly { name: string; error: string }[]): string {
  if (refusals.length === 0) return ''
  return `${refusals.length} of ${done + refusals.length} refused it. ${refusals.map((refusal) => `${refusal.name}: ${refusal.error}`).join(' · ')}`
}

// ── Questions ───────────────────────────────────────────────────────────────

/** The one question to ask about each chat: the likeliest lead. */
export function questionBySession(questions: readonly SessionTeamQuestion[]): ReadonlyMap<string, SessionTeamQuestion> {
  const bySession = new Map<string, SessionTeamQuestion>()
  for (const question of questions) {
    const asked = bySession.get(question.session_id)
    if (!asked || question.confidence > asked.confidence) bySession.set(question.session_id, question)
  }
  return bySession
}

/** Who a decision made here names in the store's `decided_by`. The browser's person
 *  is the host's login, which this library cannot see; the surface is what it can
 *  say truthfully. */
export const TEAM_DECIDED_IN_SIDEBAR = 'bridge-ui chat sidebar'
export const TEAM_DECIDED_IN_HEADER = 'bridge-ui session header'

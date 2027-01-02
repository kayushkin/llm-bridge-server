import type { SessionSummary } from '@kayushkin/chat-core'
import type { Link, Project } from '@kayushkin/project-store-types'
import { describe, expect, it } from 'vitest'
import { sessionFilings } from '../src/projects'
import { memberViews, type LiveTeamSession, type TeamCard, type TeamStanding } from '../src/sessionTeams'
import {
  NO_SUBJECT_CARDS,
  chatOnScreenIn,
  listedChatStanding,
  projectOfSession,
  subjectCardsOf,
  subjectOf,
  subjectSections,
} from '../src/subjectCards'
import { sessionTeam, teamMember } from './fixtures/sessionTeamsFixture'

function project(id: string, name: string, extra: Partial<Project> = {}): Project {
  return {
    id, name, kind: 'project', parent_id: '', goal: '', done_when: '', stage: 'building',
    takes_chats: true, chat_scope: '', created_by: 'test', created_at: 100, updated_at: 100, archived_at: 0, ...extra,
  }
}

// An area that holds unlike things, a big project split into parts, and a small one.
const PROJECTS = [
  project('p_games', 'Games', { kind: 'stream', takes_chats: false }),
  project('p_board', 'Board game', { parent_id: 'p_games', takes_chats: false }),
  project('p_rules', 'Rules', { parent_id: 'p_board' }),
  project('p_art', 'Art', { parent_id: 'p_board' }),
  project('p_dice', 'Dice tower', { parent_id: 'p_games' }),
  project('p_boat', 'Boat'),
  project('p_sails', 'Sails', { parent_id: 'p_boat' }),
]
const projectsById = new Map(PROJECTS.map((p) => [p.id, p]))

function chat(sessionId: string, extra: Partial<SessionSummary> = {}): SessionSummary {
  return {
    sessionId, state: 'idle', harness: 'claude_code', instanceId: 'i', type: 'interactive',
    purpose: 'chat', mode: '', folderName: '', displayName: sessionId, agentId: '', principalId: '',
    updatedAt: '2026-09-28T10:00:00Z', createdAt: '2026-09-28T09:00:00Z', harnessSessionId: '',
    managerSessionId: '', ...extra,
  }
}

let nextLinkId = 1
const filed = (sessionId: string, projectId: string): Link => ({
  id: nextLinkId++, project_id: projectId, entity_type: 'session', entity_ref: sessionId,
  label: '', note: '', created_by: 'test', created_at: nextLinkId,
})

/** The cards of a list written as chat id → project id and standing. */
function cardsOf(rows: Array<[id: string, projectId: string | null, standing?: TeamStanding]>) {
  const byId = new Map(rows.map(([id, projectId, standing = 'standing_by']) => [id, { projectId, standing }]))
  return subjectCardsOf(
    rows.map(([id]) => chat(id)),
    projectsById,
    (session) => projectsById.get(byId.get(session.sessionId)?.projectId ?? '') ?? null,
    (session) => byId.get(session.sessionId)?.standing ?? 'standing_by',
  )
}

describe('what a chat is about', () => {
  it('is the project under a top-level stream, whatever part of it the chat is filed under', () => {
    expect(subjectOf(projectsById.get('p_art')!, projectsById).id).toBe('p_board')
    expect(subjectOf(projectsById.get('p_board')!, projectsById).id).toBe('p_board')
    expect(subjectOf(projectsById.get('p_dice')!, projectsById).id).toBe('p_dice')
  })

  it('is a top-level project itself, and a stream only for what is filed straight under it', () => {
    expect(subjectOf(projectsById.get('p_sails')!, projectsById).id).toBe('p_boat')
    expect(subjectOf(projectsById.get('p_games')!, projectsById).id).toBe('p_games')
  })

  it('ends on projects that name each other', () => {
    const ring = new Map([project('a', 'A', { parent_id: 'b' }), project('b', 'B', { parent_id: 'a' })].map((p) => [p.id, p]))
    expect(subjectOf(ring.get('a')!, ring).id).toBe('b')
  })

  it('is read from the filing, the first of two, and from its starter for a session another one started', () => {
    const sessions = new Map([chat('c1'), chat('helper', { managerSessionId: 'c1' }), chat('c2')].map((s) => [s.sessionId, s]))
    const projectOf = projectOfSession(sessionFilings([filed('c1', 'p_art'), filed('c1', 'p_dice')]), projectsById, (id) => sessions.get(id))
    expect(projectOf(sessions.get('c1')!)?.id).toBe('p_art')
    expect(projectOf(sessions.get('helper')!)?.id).toBe('p_art')
    expect(projectOf(sessions.get('c2')!)).toBeNull()
  })
})

describe('which chats are one card', () => {
  it('three open chats about one subject are, in the place of the first', () => {
    const { byFirstSessionId, heldSessionIds } = cardsOf([['x', null], ['a', 'p_art'], ['y', 'p_dice'], ['b', 'p_rules'], ['c', 'p_art']])
    expect([...byFirstSessionId.keys()]).toEqual(['a'])
    expect(byFirstSessionId.get('a')?.subject.id).toBe('p_board')
    expect([...heldSessionIds].sort()).toEqual(['a', 'b', 'c'])
  })

  it('two are not, and a finished one makes no third', () => {
    expect(cardsOf([['a', 'p_art'], ['b', 'p_rules']])).toBe(NO_SUBJECT_CARDS)
    expect(cardsOf([['a', 'p_art'], ['b', 'p_rules'], ['c', 'p_art', 'finished']])).toBe(NO_SUBJECT_CARDS)
  })

  it('a card takes the finished ones in, and keeps the place of the first chat even when that one is finished', () => {
    const { byFirstSessionId } = cardsOf([['done', 'p_art', 'finished'], ['a', 'p_art'], ['b', 'p_art'], ['c', 'p_art']])
    expect(byFirstSessionId.get('done')?.chats.map((c) => c.session.sessionId)).toEqual(['a', 'b', 'c', 'done'])
  })

  it('lists those that wait first, and keeps the order of the list among equals', () => {
    const { byFirstSessionId } = cardsOf([['idle', 'p_art'], ['busy', 'p_art', 'working'], ['asks2', 'p_rules', 'waiting'], ['asks1', 'p_art', 'waiting']])
    expect(byFirstSessionId.get('idle')?.chats.map((c) => c.session.sessionId)).toEqual(['asks2', 'asks1', 'busy', 'idle'])
  })
})

describe('an open card', () => {
  const sectionsOf = (rows: Parameters<typeof cardsOf>[0]) => {
    const card = [...cardsOf(rows).byFirstSessionId.values()][0]
    const { sections, finished } = subjectSections(card, PROJECTS)
    return { sections: sections.map(({ heading, chats }) => [heading, chats.map((c) => c.session.sessionId).join()]), finished: finished.map((c) => c.session.sessionId) }
  }

  it('has headings by part in the order of the tree, those standing by last, and the finished apart', () => {
    expect(
      sectionsOf([['r1', 'p_rules', 'working'], ['idle', 'p_rules'], ['a1', 'p_art', 'waiting'], ['done', 'p_art', 'finished'], ['r2', 'p_rules', 'waiting'], ['a2', 'p_art', 'failed']]),
    ).toEqual({ sections: [['Art', 'a1,a2'], ['Rules', 'r2,r1'], ['Standing by', 'idle']], finished: ['done'] })
  })

  it('has none while it is short', () => {
    expect(sectionsOf([['a', 'p_art', 'waiting'], ['b', 'p_rules'], ['c', 'p_rules']]).sections).toEqual([['', 'a,b,c']])
  })

  it('does not repeat its own name over the chats of a project with no parts', () => {
    expect(sectionsOf([['a', 'p_dice', 'waiting'], ['b', 'p_dice', 'working'], ['c', 'p_dice'], ['d', 'p_dice'], ['e', 'p_dice']]).sections).toEqual([['', 'a,b'], ['Standing by', 'c,d,e']])
  })
})

describe('how a listed chat stands', () => {
  const live = (fields: Partial<LiveTeamSession> = {}): LiveTeamSession => ({ name: '', state: 'idle', working: false, waitsOnThePerson: false, putAway: false, ...fields })
  const nothing = { helpersWorking: false, judgedFinished: false, team: undefined }
  const teamOf = (...members: Parameters<typeof teamMember>[]): TeamCard => {
    const team = sessionTeam(members.map((member) => teamMember(...member)))
    return { team, views: memberViews(team, () => undefined) }
  }

  it('reads the chat first', () => {
    expect(listedChatStanding(live(), nothing)).toBe('standing_by')
    expect(listedChatStanding(live({ working: true, waitsOnThePerson: true }), nothing)).toBe('waiting')
    expect(listedChatStanding(live({ working: true }), nothing)).toBe('working')
    expect(listedChatStanding(live({ state: 'error' }), nothing)).toBe('failed')
    expect(listedChatStanding(live({ putAway: true, waitsOnThePerson: true }), nothing)).toBe('finished')
    expect(listedChatStanding(undefined, nothing)).toBe('standing_by')
  })

  it('counts its helpers, and calls no chat finished that still waits or works', () => {
    expect(listedChatStanding(live(), { ...nothing, helpersWorking: true })).toBe('working')
    expect(listedChatStanding(live(), { ...nothing, judgedFinished: true })).toBe('finished')
    expect(listedChatStanding(live({ waitsOnThePerson: true }), { ...nothing, judgedFinished: true })).toBe('waiting')
  })

  it('stands for its whole team when it leads one', () => {
    expect(listedChatStanding(live(), { ...nothing, team: teamOf(['m1', { working: true }], ['m2', { waits_on_a_person: true }]) })).toBe('waiting')
    expect(listedChatStanding(live(), { ...nothing, team: teamOf(['m1', { working: true }]) })).toBe('working')
    expect(listedChatStanding(live(), { ...nothing, team: teamOf(['m1']) })).toBe('standing_by')
  })

  it('a closed card still finds the chat on screen, in a team too', () => {
    const card = [...cardsOf([['a', 'p_art'], ['b', 'p_art'], ['c', 'p_art']]).byFirstSessionId.values()][0]
    const team = teamOf(['member'])
    const teams = (id: string) => (id === 'b' ? team : undefined)
    const shown = (openId: string | null) => chatOnScreenIn(card, openId, teams).map((c) => c.session.sessionId)
    expect([shown('c'), shown('member'), shown('other'), shown(null)]).toEqual([['c'], ['b'], [], []])
  })
})

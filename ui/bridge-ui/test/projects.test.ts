import { describe, expect, it } from 'vitest'
import type { SessionSummary } from '@kayushkin/chat-core'
import type { Link, LinkedSessionJudgment, Project, Rollup, SessionFiling } from '@kayushkin/project-store-types'
import {
  acceptSessionFilingBody,
  proposedSessionFilingsPath,
  sessionFilingDecisionPath,
  sessionFilingOdds,
  sessionFilingsToDecide,
  NOT_FILED_LABEL,
  NOTHING_TO_FILE_GROUP_KEY,
  cardsByWorkState,
  chatKindText,
  projectGroupIsFolded,
  FINISHED_GROUP_KEY,
  sessionFilingGuess,
  sessionFilingGuesses,
  sessionsWithNothingToFilePath,
  entityTypeHeading,
  filedSessionSpend,
  groupSessionsByProject,
  projectFilerFilesSession,
  sessionFilings,
  sessionProjectPlace,
  proposedFilingBySession,
  sessionFilingProposal,
  dismissSessionFilingBody,
  lastActivitySeconds,
  openCardCounts,
  ownedThingsByType,
  projectPathName,
  projectSections,
  projectTree,
  sessionLinksPath,
  sessionMovePlan,
  sessionsFiledByProject,
  unmergedBranchCount,
  activityByDay,
  attentionTotal,
  commitMention,
  commitsPerDay,
  finishedNextSteps,
  linkedNotesOtherThanTodos,
  localDayStart,
  openNextSteps,
  projectAttention,
  repoMention,
  undeployedCommitCount,
  newestDeploySeconds,
  projectRollupsPath,
  STRANDED_BRANCH_AGE_SECONDS,
  noteOrIssuePath,
} from '../src/projects'
import type { ActivityEvent, Commit, LinkedNote } from '@kayushkin/project-store-types'

function project(id: string, name: string, extra: Partial<Project> = {}): Project {
  return {
    id, name, kind: 'project', parent_id: '', goal: '', done_when: '', stage: 'building',
    takes_chats: true, chat_scope: '', created_by: 'test', created_at: 100, updated_at: 100, archived_at: 0, ...extra,
  }
}

let nextLinkId = 1
function link(projectId: string, entityType: string, entityRef: string, createdAt = 200): Link {
  return {
    id: nextLinkId++, project_id: projectId, entity_type: entityType, entity_ref: entityRef,
    label: entityRef, note: '', created_by: 'test', created_at: createdAt,
  }
}

function session(sessionId: string, extra: Partial<SessionSummary> = {}): SessionSummary {
  return {
    sessionId, state: 'completed', harness: 'claude_code', instanceId: 'i', type: 'interactive',
    purpose: 'chat', mode: '', folderName: '', displayName: sessionId, agentId: '', principalId: '',
    updatedAt: '2026-09-28T10:00:00Z', createdAt: '2026-09-28T09:00:00Z', harnessSessionId: '',
    managerSessionId: '', ...extra,
  }
}

const PLATFORM = project('project_000003', 'LLM bridge platform', { stage: 'keeping_up' })
const ACCESS = project('project_000004', 'Access and gating', { parent_id: 'project_000003' })
const SESSIONS = project('project_000005', 'Sessions and status', { parent_id: 'project_000003' })
const DISCORD = project('project_000002', 'Discord signups')
const PERSONAL = project('project_000015', 'Personal', { kind: 'stream', stage: 'keeping_up' })
const ALL = [SESSIONS, PERSONAL, DISCORD, ACCESS, PLATFORM]

describe('projectTree — nesting', () => {
  it('puts children under their parent, each level by name', () => {
    expect(projectTree(ALL).map((r) => [r.project.id, r.depth])).toEqual([
      ['project_000002', 0],
      ['project_000003', 0],
      ['project_000004', 1],
      ['project_000005', 1],
      ['project_000015', 0],
    ])
  })

  it('keeps a project whose parent is not in the list, at the top level', () => {
    const orphan = project('project_000099', 'Orphan', { parent_id: 'project_000098' })
    expect(projectTree([orphan]).map((r) => [r.project.id, r.depth])).toEqual([['project_000099', 0]])
  })

  it('does not loop on a cycle in a bad answer, and still draws the projects in it', () => {
    const a = project('project_000010', 'A', { parent_id: 'project_000011' })
    const b = project('project_000011', 'B', { parent_id: 'project_000010' })
    expect(projectTree([a, b]).map((r) => [r.project.id, r.depth])).toEqual([
      ['project_000010', 0],
      ['project_000011', 1],
    ])
  })

  it('puts an area apart with everything under it, whatever kind the area is', () => {
    const games = project('project_000030', 'Games', { kind: 'stream', takes_chats: false })
    const raid = project('project_000018', 'Raid game', { parent_id: 'project_000030', takes_chats: false })
    const combat = project('project_000031', 'Combat', { parent_id: 'project_000018' })
    const sections = projectSections([...ALL, combat, raid, games])
    expect(sections.areas.map((r) => [r.project.id, r.depth])).toEqual([
      ['project_000030', 0], ['project_000018', 1], ['project_000031', 2],
    ])
    expect(sections.streams.map((r) => r.project.id)).toEqual(['project_000015'])
    expect(sections.projects.map((r) => r.project.id)).not.toContain('project_000030')
  })

  it('splits streams from projects by the top-level project kind', () => {
    const sections = projectSections(ALL)
    expect(sections.projects.map((r) => r.project.id)).toEqual([
      'project_000002', 'project_000003', 'project_000004', 'project_000005',
    ])
    expect(sections.streams.map((r) => r.project.id)).toEqual(['project_000015'])
  })

  it('names a sub-project with its parent', () => {
    const byId = new Map(ALL.map((p) => [p.id, p]))
    expect(projectPathName(ACCESS, byId)).toBe('LLM bridge platform › Access and gating')
    expect(projectPathName(DISCORD, byId)).toBe('Discord signups')
  })
})

describe('groupSessionsByProject — the sidebar', () => {
  const links = [
    link('project_000004', 'session', 'br_1'),
    link('project_000002', 'session', 'br_2'),
    link('project_000003', 'session', 'br_3'),
    link('project_000002', 'session', 'br_3'),
    link('project_000099', 'session', 'br_5'), // a project not in the list (archived)
    link('project_000002', 'repo', '15'), // not a session
  ]

  /** The chats with nothing to file, when there are none. */
  const NONE: ReadonlySet<string> = new Set()

  /** The stamp the sidebar orders a row by, as chat-core hands it over. */
  const stampFrom = (stamps: Record<string, string>) => (s: SessionSummary) => stamps[s.sessionId] ?? s.updatedAt

  /** The loaded sessions by id, as chat-core's `useLoadedSessionsById` hands them over. */
  const among = (loaded: SessionSummary[]) => (sessionId: string) => loaded.find((s) => s.sessionId === sessionId)

  it('puts the project worked in most recently first, keeps list order inside a group, and puts Not filed last', () => {
    const sessions = [
      session('br_4'),
      session('br_3'),
      session('br_1'),
      session('br_2'),
      session('br_5'),
    ]
    const groups = groupSessionsByProject(sessions, links, ALL, NONE, stampFrom({
      br_1: '2026-09-28T12:00:00Z', // Access and gating: the newest
      br_2: '2026-09-28T11:00:00Z', // Discord signups
      br_3: '2026-09-28T09:00:00Z', // LLM bridge platform, and Discord signups
      br_4: '2026-09-28T13:00:00Z', // not filed, and newer than every project
      br_5: '2026-09-28T08:00:00Z',
    }), among(sessions))
    expect(groups.map((g) => [g.key, g.name, g.sessions.map((s) => s.sessionId)])).toEqual([
      ['project_000004', 'Access and gating', ['br_1']],
      ['project_000002', 'Discord signups', ['br_3', 'br_2']],
      ['project_000003', 'LLM bridge platform', ['br_3']],
      ['', NOT_FILED_LABEL, ['br_4', 'br_5']],
    ])
  })

  it('ranks a project by its newest session wherever that session sits in the group', () => {
    // The list comes folder by folder, so a project's newest session can be its last row.
    const sessions = [session('br_2'), session('br_1'), session('br_3')]
    const groups = groupSessionsByProject(sessions, links, ALL, NONE, stampFrom({
      br_1: '2026-09-28T10:00:00Z', // Access and gating
      br_2: '2026-09-28T09:00:00Z', // Discord signups
      br_3: '2026-09-28T11:00:00Z', // Discord signups and LLM bridge platform
    }), among(sessions))
    expect(groups.map((g) => g.key)).toEqual(['project_000002', 'project_000003', 'project_000004'])
    expect(groups[0].sessions.map((s) => s.sessionId)).toEqual(['br_2', 'br_3'])
  })

  it('orders by the stamp it is handed and not by updatedAt, so a running session does not move its project', () => {
    // br_1 runs a long turn: the server moves its updatedAt on every event, and its stamp stays.
    const sessions = [session('br_2'), session('br_1', { updatedAt: '2026-09-28T15:00:00Z' })]
    const groups = groupSessionsByProject(sessions, links, ALL, NONE, stampFrom({
      br_1: '2026-09-28T10:00:00Z',
      br_2: '2026-09-28T11:00:00Z',
    }), among(sessions))
    expect(groups.map((g) => g.key)).toEqual(['project_000002', 'project_000004'])
  })

  it('keeps the project tree order between projects whose newest stamps are equal', () => {
    const sessions = [session('br_1'), session('br_2'), session('br_3')]
    const groups = groupSessionsByProject(sessions, links, ALL, NONE, (s) => s.updatedAt, among(sessions))
    expect(groups.map((g) => g.key)).toEqual(['project_000002', 'project_000003', 'project_000004'])
  })

  it('draws no group for a project with no session on screen, and no Not filed when all are filed', () => {
    const groups = groupSessionsByProject([session('br_1')], links, ALL, NONE, (s) => s.updatedAt, among([session('br_1')]))
    expect(groups.map((g) => g.key)).toEqual(['project_000004'])
  })

  it('puts a session another session started under the project of the session that started it', () => {
    const chat = session('br_1') // filed under Access and gating
    const delegate = session('br_1_delegate', { type: 'autonomous', purpose: 'delegate', managerSessionId: 'br_1' })
    const subagent = session('br_1_subagent', { type: 'system', purpose: 'subagent', managerSessionId: 'br_1_delegate' })
    const sessions = [delegate, subagent, chat]
    const groups = groupSessionsByProject(sessions, links, ALL, NONE, (s) => s.updatedAt, among(sessions))
    expect(groups.map((g) => [g.key, g.sessions.map((s) => s.sessionId)])).toEqual([
      ['project_000004', ['br_1_delegate', 'br_1_subagent', 'br_1']],
    ])
  })

  it('places a spawned session by its starter\'s id alone, with the starter filtered out of the list and not loaded', () => {
    const delegate = session('br_2_delegate', { type: 'autonomous', purpose: 'delegate', managerSessionId: 'br_2' })
    const groups = groupSessionsByProject([delegate], links, ALL, NONE, (s) => s.updatedAt, () => undefined)
    expect(groups.map((g) => g.key)).toEqual(['project_000002'])
  })

  it('lets a spawned session\'s own filing outrank its starter\'s, and follows the starter into every project it is filed under', () => {
    const own = session('br_2', { managerSessionId: 'br_1' }) // filed under Discord itself
    const under = session('br_3_delegate', { managerSessionId: 'br_3' }) // br_3 is filed under two projects
    const sessions = [own, under]
    const groups = groupSessionsByProject(sessions, links, ALL, NONE, (s) => s.updatedAt, among(sessions))
    expect(groups.map((g) => [g.key, g.sessions.map((s) => s.sessionId)])).toEqual([
      ['project_000002', ['br_2', 'br_3_delegate']],
      ['project_000003', ['br_3_delegate']],
    ])
  })

  it('keeps a session started under an unfiled chat with that chat, and puts one whose starter cannot be read in Background', () => {
    const unfiledChat = session('br_4')
    const delegate = session('br_4_delegate', { type: 'autonomous', purpose: 'delegate', managerSessionId: 'br_4' })
    // Two steps under the filed br_1, but the session between them is not loaded.
    const deep = session('br_deep', { type: 'system', purpose: 'subagent', managerSessionId: 'br_not_loaded' })
    // A ring the server never makes: the walk ends rather than hang.
    const ringA = session('br_ring_a', { managerSessionId: 'br_ring_b' })
    const ringB = session('br_ring_b', { managerSessionId: 'br_ring_a' })
    const sessions = [unfiledChat, delegate, deep, ringA, ringB]
    const groups = groupSessionsByProject(sessions, links, ALL, NONE, (s) => s.updatedAt, among(sessions))
    expect(groups.map((g) => [g.key, g.name, g.sessions.map((s) => s.sessionId)])).toEqual([
      ['', 'Not filed', ['br_4', 'br_4_delegate']],
      ['background', 'Background', ['br_deep', 'br_ring_a', 'br_ring_b']],
    ])
  })

  it('puts what the session filer never files in Background, after Not filed, however new it is', () => {
    const sessions = [
      session('br_job', { type: 'autonomous', purpose: 'scheduled-task', updatedAt: '2026-09-28T23:00:00Z' }),
      session('br_herald', { type: 'herald', purpose: 'herald' }),
      session('br_voice', { purpose: 'voice' }), // a spoken chat nobody has filed
      session('br_job_subagent', { type: 'system', purpose: 'subagent', managerSessionId: 'br_job' }),
      session('br_4'), // a chat nobody has filed
      session('br_1'), // filed under Access and gating
      session('br_5'), // a chat filed only under a project the list does not hold
    ]
    const groups = groupSessionsByProject(sessions, links, ALL, NONE, (s) => s.updatedAt, among(sessions))
    expect(groups.map((g) => [g.name, g.sessions.map((s) => s.sessionId)])).toEqual([
      ['Access and gating', ['br_1']],
      ['Not filed', ['br_voice', 'br_4', 'br_5']],
      ['Background', ['br_job', 'br_herald', 'br_job_subagent']],
    ])
  })

  it('names a group by its project, with what it sits under and what belongs there apart', () => {
    const scoped = [PLATFORM, { ...ACCESS, chat_scope: 'Who may use what.' }]
    const [group] = groupSessionsByProject([session('br_1')], links, scoped, NONE, (s) => s.updatedAt, () => undefined)
    expect([group.name, group.parentPathName, group.description]).toEqual([
      'Access and gating', 'LLM bridge platform', 'LLM bridge platform › Access and gating (project_000004). Who may use what.',
    ])
  })

  describe('the small projects of an area share its header', () => {
    const AREA = { ...PLATFORM, id: 'project_000050', name: 'Made-up area', takes_chats: false }
    const inArea = (id: string, name: string, parentId = AREA.id) => ({ ...ACCESS, id, name, parent_id: parentId })
    const ONE = inArea('project_000051', 'One')
    const TWO = inArea('project_000052', 'Two')
    const BUSY = inArea('project_000053', 'Busy')
    const UNDER_ONE = inArea('project_000054', 'Under one', ONE.id)
    const PROJECTS = [AREA, ONE, TWO, BUSY, UNDER_ONE]
    const filed: [string, string][] = [
      [ONE.id, 'br_a'],
      [TWO.id, 'br_b'],
      [TWO.id, 'br_c'],
      [BUSY.id, 'br_d'],
      [BUSY.id, 'br_e'],
      [BUSY.id, 'br_f'],
    ]
    const groupsOf = (sessionIds: string[], filings = filed, projects = PROJECTS) => {
      const sessions = sessionIds.map((id) => session(id))
      const areaLinks = filings.map(([projectId, sessionId]) => link(projectId, 'session', sessionId))
      // The first listed is the newest.
      const stampOf = (s: SessionSummary) => String(99 - sessionIds.indexOf(s.sessionId))
      return groupSessionsByProject(sessions, areaLinks, projects, NONE, stampOf, among(sessions))
    }
    const shape = (groups: ReturnType<typeof groupsOf>) =>
      groups.map((g) => [g.key, g.sharedBy.map((p) => p.name), g.sessions.map((s) => s.sessionId)])

    it('two projects with one or two rows each, in the order of the list, and not one with three', () => {
      const groups = groupsOf(['br_c', 'br_d', 'br_a', 'br_e', 'br_b', 'br_f'])
      expect(shape(groups)).toEqual([
        [AREA.id, ['One', 'Two'], ['br_c', 'br_a', 'br_b']],
        [BUSY.id, [], ['br_d', 'br_e', 'br_f']],
      ])
      expect([groups[0].name, groups[0].project?.id]).toEqual(['Made-up area', AREA.id])
      expect(groups[0].description).toContain('Holds the chats of One, Two')
    })

    it('a project alone in its area keeps its own header', () => {
      expect(shape(groupsOf(['br_b', 'br_d', 'br_e', 'br_f']))).toEqual([
        [TWO.id, [], ['br_b']],
        [BUSY.id, [], ['br_d', 'br_e', 'br_f']],
      ])
    })

    it('lists a chat filed under two of them once, and reaches the area through a project between', () => {
      const filings: [string, string][] = [[ONE.id, 'br_a'], [TWO.id, 'br_a'], [UNDER_ONE.id, 'br_b']]
      expect(shape(groupsOf(['br_a', 'br_b'], filings))).toEqual([[AREA.id, ['One', 'Under one', 'Two'], ['br_a', 'br_b']]])
    })

    it('chats filed straight under the area join that header, however many they are', () => {
      const filings: [string, string][] = [[AREA.id, 'br_a'], [AREA.id, 'br_b'], [AREA.id, 'br_c'], [ONE.id, 'br_d']]
      const groups = groupsOf(['br_a', 'br_b', 'br_c', 'br_d'], filings)
      expect(shape(groups)).toEqual([[AREA.id, ['Made-up area', 'One'], ['br_a', 'br_b', 'br_c', 'br_d']]])
    })
  })

  it('puts a chat with nothing to file, and what it started, in a last group of its own', () => {
    const sessions = [
      session('br_test'),
      session('br_test_delegate', { type: 'autonomous', purpose: 'delegate', managerSessionId: 'br_test' }),
      session('br_4'),
      session('br_1'),
      session('br_job', { type: 'autonomous', purpose: 'autoworker' }),
    ]
    // A filing outranks it: a person filed br_1 after the filer found nothing in it.
    const nothing = new Set(['br_test', 'br_1', 'br_job'])
    const groups = groupSessionsByProject(sessions, links, ALL, nothing, (s) => s.updatedAt, among(sessions))
    expect(groups.map((g) => [g.key, g.name, g.sessions.map((s) => s.sessionId)])).toEqual([
      ['project_000004', 'Access and gating', ['br_1']],
      ['', 'Not filed', ['br_4']],
      ['background', 'Background', ['br_job']],
      [NOTHING_TO_FILE_GROUP_KEY, 'Tests and greetings', ['br_test', 'br_test_delegate']],
    ])
  })

  it('starts every group open but the tests and the finished chats, and a click turns either', () => {
    expect(projectGroupIsFolded(FINISHED_GROUP_KEY, new Set())).toBe(true)
    expect(projectGroupIsFolded('project_000004', new Set())).toBe(false)
    expect(projectGroupIsFolded('project_000004', new Set(['project_000004']))).toBe(true)
    expect(projectGroupIsFolded(NOTHING_TO_FILE_GROUP_KEY, new Set())).toBe(true)
    expect(projectGroupIsFolded(NOTHING_TO_FILE_GROUP_KEY, new Set([NOTHING_TO_FILE_GROUP_KEY]))).toBe(false)
  })

  it('files a background session under a project when a person filed it by hand', () => {
    const job = session('br_2', { type: 'autonomous', purpose: 'scheduled-task' }) // br_2 is filed under Discord
    const groups = groupSessionsByProject([job], links, ALL, NONE, (s) => s.updatedAt, among([job]))
    expect(groups.map((g) => g.key)).toEqual(['project_000002'])
  })

  it('says the filer files a chat, typed or spoken, and nothing else', () => {
    expect(projectFilerFilesSession(session('br_1'))).toBe(true)
    expect(projectFilerFilesSession(session('br_1', { purpose: 'voice' }))).toBe(true)
    expect(projectFilerFilesSession(session('br_1', { managerSessionId: 'br_0' }))).toBe(false)
    expect(projectFilerFilesSession(session('br_1', { purpose: 'session-action' }))).toBe(false)
    expect(projectFilerFilesSession(session('br_1', { type: 'autonomous' }))).toBe(false)
    expect(projectFilerFilesSession(session('br_1', { type: 'external', purpose: 'discovered' }))).toBe(false)
  })

  it('says which session\'s filing placed a session', () => {
    const filings = sessionFilings(links)
    const byId = new Map(ALL.map((p) => [p.id, p]))
    expect(sessionProjectPlace(session('br_1'), filings, byId, NONE, () => undefined)).toEqual({
      kind: 'projects', projectIds: ['project_000004'], filedSessionId: 'br_1',
    })
    expect(sessionProjectPlace(session('br_x', { managerSessionId: 'br_1' }), filings, byId, NONE, () => undefined)).toEqual({
      kind: 'projects', projectIds: ['project_000004'], filedSessionId: 'br_1',
    })
    // Filed only under a project the list does not hold: no filing.
    expect(sessionProjectPlace(session('br_5'), filings, byId, NONE, () => undefined)).toEqual({ kind: 'not_filed' })
    expect(sessionProjectPlace(session('br_job', { type: 'autonomous', purpose: 'autoworker' }), filings, byId, NONE, () => undefined)).toEqual({ kind: 'background' })
  })

  it('reads the session links once for every project', () => {
    expect(sessionLinksPath('/api/projects')).toBe('/api/projects/links?entity_type=session')
    expect(Object.fromEntries(sessionsFiledByProject(links))).toEqual({
      project_000004: ['br_1'],
      project_000002: ['br_2', 'br_3'],
      project_000003: ['br_3'],
      project_000099: ['br_5'],
    })
  })
})

describe('sessionMovePlan — filing and moving', () => {
  const current = [link('project_000002', 'session', 'br_1'), link('project_000003', 'session', 'br_1')]

  it('files an unfiled session and deletes nothing', () => {
    expect(sessionMovePlan([], 'project_000004')).toEqual({ fileUnder: 'project_000004', unfile: [] })
  })

  it('moves: writes the new link and deletes every other', () => {
    const plan = sessionMovePlan(current, 'project_000004')
    expect(plan.fileUnder).toBe('project_000004')
    expect(plan.unfile.map((l) => l.project_id)).toEqual(['project_000002', 'project_000003'])
  })

  it('picking a project it is already under writes nothing and takes it out of the others', () => {
    const plan = sessionMovePlan(current, 'project_000003')
    expect(plan.fileUnder).toBeNull()
    expect(plan.unfile.map((l) => l.project_id)).toEqual(['project_000002'])
  })

  it('null takes it out of every project', () => {
    expect(sessionMovePlan(current, null).unfile).toHaveLength(2)
  })
})

describe('what a project card counts', () => {
  const rollup: Rollup = {
    project: PLATFORM,
    children: [ACCESS],
    links: [link('project_000003', 'session', 'br_3', 300), link('project_000003', 'repo', '52', 150)],
    cards: [
      { card_id: 'c1', title: 'one', status: 'open', work_state: 'working' },
      { card_id: 'c2', title: 'two', status: 'open', work_state: 'waiting' },
      { card_id: 'c3', title: 'three', status: 'open', work_state: '' },
    ],
    cards_by_work_state: { working: 1, waiting: 1, not_started: 0, unmapped: 1 },
    repos: [
      {
        repo_store_id: 52, name: 'llm-bridge-server',
        unmerged_branches: [
          { name: 'a', head_sha: 'x', committed_at: 400, worktree_path: '', session_ids: [] },
          { name: 'b', head_sha: 'y', committed_at: 50, worktree_path: '', session_ids: [] },
        ],
        latest_deploy: { commit_sha: 'z', deployed_by: 'me', created_at: 350 },
        recent_commits: [], open_pull_requests: [],
      },
      { repo_store_id: 27, name: 'llm-bridge', unmerged_branches: [], latest_deploy: null, recent_commits: [], open_pull_requests: [] },
    ],
    notes: [], missing_note_ids: [], suggestions: [],
  }

  it('puts waiting first and drops states with no cards', () => {
    expect(openCardCounts(rollup)).toEqual([
      { workState: 'waiting', count: 1 },
      { workState: 'unmapped', count: 1 },
      { workState: 'working', count: 1 },
    ])
    expect(cardsByWorkState(rollup).map((g) => g.workState)).toEqual(['waiting', '', 'working'])
  })

  it('counts unmerged branches across repos', () => {
    expect(unmergedBranchCount(rollup)).toBe(2)
  })

  it('sums known spend and counts the sessions it does not know', () => {
    const summaries = new Map([['br_3', session('br_3', { spendUsd: 2.5 })]])
    expect(filedSessionSpend(['br_3', 'br_9'], summaries)).toEqual({ count: 2, spendUsd: 2.5, sessionsWithoutSpend: 1 })
  })

  it('takes the newest of every dated thing as the last activity', () => {
    expect(lastActivitySeconds(rollup, new Map())).toBe(400)
    const later = new Map([['br_3', session('br_3', { updatedAt: '1970-01-01T00:10:00Z' })]])
    expect(lastActivitySeconds(rollup, later)).toBe(600)
  })

  it('groups owned things in the vocabulary order, leaving sessions out', () => {
    const types = [
      { type: 'repo', service: 'repo-store', meaning: '' },
      { type: 'scheduler_job', service: 'scheduler', meaning: '' },
    ]
    const owned = ownedThingsByType(
      [link('p', 'scheduler_job', '7'), link('p', 'session', 'br_1'), link('p', 'widget', 'w'), link('p', 'repo', '15')],
      types,
    )
    expect(owned.map((g) => g.entityType)).toEqual(['repo', 'scheduler_job', 'widget'])
    expect(owned[2]?.info).toBeNull()
    expect(entityTypeHeading('scheduler_job')).toBe('Scheduler jobs')
  })
})

function commit(sha: string, committedAt: number): Commit {
  return { sha, subject: sha, author_name: 'a', committed_at: committedAt, session_id: '', on_origin_branch: true }
}

function note(noteId: string, extra: Partial<LinkedNote> = {}): LinkedNote {
  return {
    link_id: 1, note_id: noteId, type: 'todo', title: noteId, status: 'open', priority: 0, tags: [],
    due_at: '', created_at: '', updated_at: '', completed_at: '', ...extra,
  }
}

describe('chip mentions', () => {
  it('writes repos and commits the way the chat turns them into chips', () => {
    expect(repoMention('dash')).toBe('repo:dash')
    expect(commitMention('dash', 'c41ed053fbb978450e54791c8b9d39f848937808')).toBe('dash@c41ed05')
  })
})

describe('next steps', () => {
  const notes = [
    note('open-urgent', { priority: 3 }),
    note('design', { type: 'note' }),
    note('done-old', { status: 'done', completed_at: '2026-10-01T00:00:00Z' }),
    note('done-new', { status: 'done', completed_at: '2026-10-10T00:00:00Z' }),
    note('open-later'),
  ]
  it('keeps open todos in the store order and finished ones newest first', () => {
    expect(openNextSteps({ notes }).map((n) => n.note_id)).toEqual(['open-urgent', 'open-later'])
    expect(finishedNextSteps({ notes }).map((n) => n.note_id)).toEqual(['done-new', 'done-old'])
    expect(linkedNotesOtherThanTodos({ notes }).map((n) => n.note_id)).toEqual(['design'])
  })
})

describe('undeployedCommitCount', () => {
  const commits = [commit('ccc', 300), commit('bbb', 200), commit('aaa', 100)]
  it('counts the commits above the deployed one', () => {
    expect(undeployedCommitCount({ recent_commits: commits, latest_deploy: { commit_sha: 'bbb', deployed_by: '', created_at: 250 } })).toBe(1)
    expect(undeployedCommitCount({ recent_commits: commits, latest_deploy: { commit_sha: 'ccc', deployed_by: '', created_at: 350 } })).toBe(0)
  })
  it('compares times when the deploy is older than the list', () => {
    expect(undeployedCommitCount({ recent_commits: commits, latest_deploy: { commit_sha: 'old', deployed_by: '', created_at: 150 } })).toBe(2)
  })
  it('says nothing for a repo never deployed', () => {
    expect(undeployedCommitCount({ recent_commits: commits, latest_deploy: null })).toBeNull()
  })
})

describe('newestDeploySeconds and projectRollupsPath', () => {
  it('takes the newest deploy of any repo, and 0 when none was deployed', () => {
    const deploy = (createdAt: number) => ({ commit_sha: 'a', deployed_by: '', created_at: createdAt })
    expect(newestDeploySeconds({ repos: [{ latest_deploy: deploy(50) }, { latest_deploy: null }, { latest_deploy: deploy(90) }] as never })).toBe(90)
    expect(newestDeploySeconds({ repos: [{ latest_deploy: null }] as never })).toBe(0)
    expect(newestDeploySeconds({ repos: [] })).toBe(0)
  })
  it('asks for a fresh set only when told to', () => {
    expect(projectRollupsPath('/api/projects', false)).toBe('/api/projects/rollups')
    expect(projectRollupsPath('/api/projects', true)).toBe('/api/projects/rollups?fresh=true')
  })
})

describe('projectAttention', () => {
  it('counts what wants a person', () => {
    const now = 10_000_000
    const attention = projectAttention({
      cards_by_work_state: { waiting: 2, working: 5 },
      missing_note_ids: ['gone'],
      suggestions: [],
      repos: [{
        repo_store_id: 1, name: 'dash', latest_deploy: { commit_sha: 'b', deployed_by: '', created_at: now - 10 },
        recent_commits: [commit('c', now - 5), commit('b', now - 100)],
        open_pull_requests: [],
        unmerged_branches: [
          { name: 'fresh', head_sha: '', committed_at: now - 60, worktree_path: '', session_ids: [] },
          { name: 'stranded', head_sha: '', committed_at: now - STRANDED_BRANCH_AGE_SECONDS - 1, worktree_path: '', session_ids: [] },
        ],
      }],
    }, now, 3)
    expect(attention).toEqual({ openQuestions: 3, waitingCards: 2, openPullRequests: 0, strandedBranches: 1, undeployedCommits: 1, suggestionsToDecide: 0, missingNotes: 1 })
    expect(attentionTotal(attention)).toBe(8)
  })
})

describe('commits and activity by local day', () => {
  const now = localDayStart(Math.floor(Date.parse('2026-10-20T12:00:00') / 1000)) + 12 * 3600
  it('counts each commit once on its local day, today last', () => {
    const repos = [
      { recent_commits: [commit('t1', now - 60), commit('y1', now - 86_400)] },
      { recent_commits: [commit('t1', now - 60), commit('old', now - 20 * 86_400)] },
    ]
    expect(commitsPerDay(repos, 3, now)).toEqual([0, 1, 1])
  })
  it('groups events by day keeping their order', () => {
    const event = (at: number) => ({ kind: 'deployed', at }) as ActivityEvent
    const days = activityByDay([event(now), event(now - 60), event(now - 86_400)])
    expect(days.map((d) => d.events.length)).toEqual([2, 1])
    expect(days[0].dayStart).toBe(localDayStart(now))
  })
})

describe('session filings — what the filer left for a person', () => {
  const filing = (id: string, projectId: string, confidence: number, createdAt: number): SessionFiling => ({
    id,
    session_id: `br_${id}`,
    session_label: id,
    evidence: 'brief',
    goal: '',
    person_message_count: 2,
    repo_store_ids: [],
    project_id: projectId,
    confidence,
    unsure: false,
    runner_up_project_id: '',
    chat_kind: '',
    why: '',
    model: 'model-test',
    status: 'proposed',
    link_id: 0,
    filed_project_id: '',
    created_by: 'project-store session filer',
    created_at: createdAt,
    decided_by: '',
    decided_at: 0,
  })

  it('asks project-store for the proposed filings and names the decision routes', () => {
    expect(proposedSessionFilingsPath('/api/projects')).toBe('/api/projects/session-filings?status=proposed')
    expect(sessionsWithNothingToFilePath('/api/projects')).toBe('/api/projects/session-filings/sessions-with-nothing-to-file')
    expect(sessionFilingDecisionPath('/api/projects', 'session_filing_000007', 'accept')).toBe(
      '/api/projects/session-filings/session_filing_000007/accept',
    )
    expect(sessionFilingDecisionPath('/api/projects', 'session_filing_000007', 'dismiss')).toBe(
      '/api/projects/session-filings/session_filing_000007/dismiss',
    )
  })

  it('names a project in an accept only when the person picked one', () => {
    expect(JSON.parse(acceptSessionFilingBody('bridge-ui projects page', null))).toEqual({ decided_by: 'bridge-ui projects page' })
    expect(JSON.parse(acceptSessionFilingBody('bridge-ui projects page', 'project_000002'))).toEqual({
      decided_by: 'bridge-ui projects page',
      project_id: 'project_000002',
    })
  })

  it('names who left a chat unfiled in a dismissal', () => {
    expect(JSON.parse(dismissSessionFilingBody('bridge-ui chat sidebar'))).toEqual({ decided_by: 'bridge-ui chat sidebar' })
  })

  it('finds the filing that waits for each chat, the newest judgment when an answer holds two', () => {
    const older = { ...filing('older', 'project_000002', 0.6, 10), session_id: 'br_1' }
    const newer = { ...filing('newer', 'project_000003', 0.7, 20), session_id: 'br_1' }
    const other = { ...filing('other', '', 0, 5), session_id: 'br_2' }
    const decided = { ...filing('decided', 'project_000002', 0.9, 30), session_id: 'br_3', status: 'accepted' }
    const waiting = proposedFilingBySession([older, newer, other, decided])
    expect([...waiting].map(([sessionId, f]) => [sessionId, f.id])).toEqual([['br_1', 'newer'], ['br_2', 'other']])
  })

  it('says what the filer proposes for a chat, and why, in one sentence', () => {
    const byId = new Map(ALL.map((p) => [p.id, p]))
    const named = sessionFilingProposal({ ...filing('a', 'project_000004', 0.78, 1), why: 'It changes the grant gate.' }, byId)
    expect(named.project?.id).toBe('project_000004')
    expect(named.projectName).toBe('LLM bridge platform › Access and gating')
    expect(named.odds).toBe('78%')
    expect(named.summary).toBe(
      'The session filer suggests LLM bridge platform › Access and gating, at 78% odds. It changes the grant gate.',
    )

    const fromName = sessionFilingProposal({ ...filing('b', '', 0, 1), evidence: 'name', why: 'The name says nothing.' }, byId)
    expect(fromName.project).toBeNull()
    expect(fromName.odds).toBeNull()
    expect(fromName.summary).toBe(
      'The session filer found no project that fits. The name says nothing. It had only the chat’s name to go on: no brief was written.',
    )

    // A project archived since the filer judged cannot be filed under with one click.
    const archived = sessionFilingProposal(filing('c', 'project_000099', 0.8, 1), byId)
    expect(archived.project).toBeNull()
    expect(archived.odds).toBeNull()
    expect(archived.summary).toBe('The session filer suggested project_000099, which is no longer among the projects.')
  })

  const guessLink = (sessionId: string, projectId: string, judgment: Partial<LinkedSessionJudgment> = {}): Link => ({
    ...link(projectId, 'session', sessionId),
    note: 'It changes the grant gate.',
    session_judgment: {
      session_filing_id: `filing_of_${sessionId}`, evidence: 'messages', confidence: 0.55, unsure: true,
      runner_up_project_id: 'project_000005', chat_kind: 'find_out', ...judgment,
    },
  })

  it('reads a guess from the link that files the chat, with the next pick to move it to', () => {
    const byId = new Map(ALL.map((p) => [p.id, p]))
    const guess = sessionFilingGuess([guessLink('br_1', 'project_000004')], byId)
    expect(guess).toMatchObject({
      filingId: 'filing_of_br_1', sessionId: 'br_1', project: ACCESS, odds: '55%', runnerUp: SESSIONS,
      projectName: 'LLM bridge platform › Access and gating', runnerUpName: 'LLM bridge platform › Sessions and status',
    })
    expect(guess?.summary).toBe(
      'The session filer guessed LLM bridge platform › Access and gating, at 55% odds. ' +
        'Its next pick was LLM bridge platform › Sessions and status. It changes the grant gate.',
    )
  })

  it('asks about nothing the filer was sure of, somebody else filed, or will judge again in minutes', () => {
    const byId = new Map(ALL.map((p) => [p.id, p]))
    expect(sessionFilingGuess([guessLink('br_1', 'project_000004', { unsure: false })], byId)).toBeNull()
    expect(sessionFilingGuess([link('project_000004', 'session', 'br_1')], byId)).toBeNull()
    expect(sessionFilingGuess([guessLink('br_1', 'project_000004', { evidence: 'first_message' })], byId)).toBeNull()
  })

  it('offers no next pick that names an area, the same project or none', () => {
    const area = { ...SESSIONS, takes_chats: false }
    const byId = new Map([PLATFORM, ACCESS, area].map((p) => [p.id, p]))
    for (const runnerUp of ['', 'project_000004', 'project_000005', 'project_000099']) {
      const guess = sessionFilingGuess([guessLink('br_1', 'project_000004', { runner_up_project_id: runnerUp })], byId)
      expect([runnerUp, guess?.runnerUp, guess?.runnerUpName]).toEqual([runnerUp, null, ''])
    }
  })

  it('lists the guesses least sure first', () => {
    const byId = new Map(ALL.map((p) => [p.id, p]))
    const guesses = sessionFilingGuesses(
      [
        guessLink('br_1', 'project_000004', { confidence: 0.6 }),
        guessLink('br_2', 'project_000002', { confidence: 0.35 }),
        guessLink('br_3', 'project_000002', { confidence: 0.95, unsure: false }),
        link('project_000002', 'session', 'br_4'),
      ],
      byId,
    )
    expect(guesses.map((g) => [g.sessionId, g.odds])).toEqual([['br_2', '35%'], ['br_1', '60%']])
  })

  it('says what kind of chat it was in words, and nothing when no filing names one', () => {
    expect(chatKindText([guessLink('br_1', 'project_000004')])).toBe('find out')
    expect(chatKindText([link('project_000004', 'session', 'br_1')])).toBe('')
  })

  it('shows odds only for a filing that proposes a project', () => {
    expect(sessionFilingOdds(filing('a', 'project_000001', 0.7, 1))).toBe('70%')
    expect(sessionFilingOdds(filing('b', 'project_000001', 0.825, 1))).toBe('83%')
    expect(sessionFilingOdds(filing('c', '', 0, 1))).toBeNull()
  })

  it('puts the likeliest proposals first and the ones with no project last', () => {
    const order = sessionFilingsToDecide([
      filing('none-old', '', 0, 10),
      filing('weak', 'project_000001', 0.3, 30),
      filing('none-new', '', 0, 40),
      filing('strong', 'project_000002', 0.8, 20),
      filing('strong-newer', 'project_000002', 0.8, 25),
    ]).map((f) => f.id)
    expect(order).toEqual(['strong-newer', 'strong', 'weak', 'none-new', 'none-old'])
  })
})

describe('noteOrIssuePath', () => {
  it('sends a todo to issues and anything else to notes', () => {
    expect(noteOrIssuePath('/notes', '/issues', 'todo', 'a/b')).toBe('/issues/items/a%2Fb')
    expect(noteOrIssuePath('/notes', '/issues', 'note', 'n1')).toBe('/notes/items/n1')
    expect(noteOrIssuePath('/notes', '/issues', 'rank', 'r1')).toBe('/notes/items/r1')
  })
})

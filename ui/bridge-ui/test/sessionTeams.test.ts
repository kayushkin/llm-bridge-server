import { describe, expect, it } from 'vitest'
import {
  costText,
  doToEach,
  endTeamSentence,
  finishedChatsToFold,
  finishedToPutAway,
  indexTeams,
  memberStanding,
  memberViews,
  messageAllRecipients,
  momentWords,
  questionBySession,
  rowsOfAClosedTeam,
  sessionTeamDecisionBody,
  sessionTeamsPath,
  refusalsText,
  teamCards,
  standingCountsInFull,
  teamLinkSentence,
  teamMachineCount,
  standingMarks,
  teamSections,
  teamSpendUSD,
  type LiveTeamSession,
} from '../src/sessionTeams'
import { sessionTeam, teamMember } from './fixtures/sessionTeamsFixture'

const nothingLive = (): undefined => undefined
const live = (fields: Partial<LiveTeamSession>): LiveTeamSession => ({ name: '', state: 'idle', working: false, waitsOnThePerson: false, putAway: false, ...fields })

describe('how a member stands', () => {
  it('reads the teams when the page knows nothing newer', () => {
    expect(memberStanding(teamMember('a', { working: true }), undefined)).toBe('working')
    expect(memberStanding(teamMember('a', { helpers_working: 1 }), undefined)).toBe('working')
    expect(memberStanding(teamMember('a'), undefined)).toBe('standing_by')
    expect(memberStanding(teamMember('a', { state: 'error' }), undefined)).toBe('failed')
    expect(memberStanding(teamMember('a', { finished: true, finished_because: 'judged' }), undefined)).toBe('finished')
    expect(memberStanding(teamMember('a', { waits_on_a_person: true, working: true }), undefined)).toBe('waiting')
  })

  it('takes what the page sees live over the last reading', () => {
    expect(memberStanding(teamMember('a', { working: true }), live({}))).toBe('standing_by')
    expect(memberStanding(teamMember('a', { finished: true, finished_because: 'judged' }), live({ working: true }))).toBe('working')
    expect(memberStanding(teamMember('a'), live({ putAway: true }))).toBe('finished')
    // Taken out of Archive since the teams were read.
    expect(memberStanding(teamMember('a', { finished: true, finished_because: 'put_away', put_away: true }), live({}))).toBe('standing_by')
  })

  it('never calls a chat with an open question finished, and never waits on the reader for a session an agent runs', () => {
    expect(memberStanding(teamMember('a', { finished: true, finished_because: 'judged' }), live({ waitsOnThePerson: true }))).toBe('waiting')
    expect(memberStanding(teamMember('a', { is_chat: false, waits_on_a_person: true }), undefined)).toBe('standing_by')
  })
})

describe('a team in one line', () => {
  const team = sessionTeam([
    teamMember('done', { finished: true, finished_because: 'judged', created_at: 1 }),
    teamMember('idle', { created_at: 2 }),
    teamMember('busy_later', { working: true, created_at: 4 }),
    teamMember('busy', { working: true, created_at: 3 }),
    teamMember('asks', { waits_on_a_person: true, created_at: 5 }),
    teamMember('agent', { is_chat: false, working: true, created_at: 6, name: 'Reads the logs' }),
  ])

  it('lists the ones that wait first, then those at work, oldest first', () => {
    expect(memberViews(team, nothingLive).map((view) => view.member.session_id)).toEqual(['asks', 'busy', 'busy_later', 'agent', 'idle', 'done'])
    expect(memberViews(team, nothingLive, { hideSubagents: true, hideArchived: false }).map((view) => view.member.session_id)).not.toContain('agent')
  })

  it('counts them in words', () => {
    const views = memberViews(team, nothingLive)
    expect(standingCountsInFull(views)).toBe('1 waits on you, 3 working, 1 standing by, 1 finished')
  })

  it('marks how many wait, work and failed, and those with nothing to do only when there is nobody else', () => {
    const marksOf = (...members: Parameters<typeof teamMember>[]) =>
      standingMarks(memberViews(sessionTeam(members.map((member) => teamMember(...member))), nothingLive)).map(({ standing, count }) => `${count} ${standing}`)
    const done = { finished: true, finished_because: 'judged' } as const
    expect(standingMarks(memberViews(team, nothingLive))).toEqual([{ standing: 'waiting', count: 1 }, { standing: 'working', count: 3 }])
    expect(marksOf(['a', { state: 'error' }], ['b'])).toEqual(['1 failed'])
    expect(marksOf(['a'], ['b'], ['c', done])).toEqual(['2 standing_by'])
    expect(marksOf(['a', done])).toEqual(['1 finished'])
  })

  it('names a chat by its live name and a session an agent runs by its work', () => {
    const names = memberViews(team, (id) => (id === 'busy' || id === 'agent' ? live({ name: 'Renamed just now', working: true }) : undefined))
    expect(names.find((view) => view.member.session_id === 'busy')?.name).toBe('Renamed just now')
    expect(names.find((view) => view.member.session_id === 'agent')?.name).toBe('Reads the logs')
  })

  it('keeps the ones that wait, and the one on screen, in sight when closed', () => {
    expect(rowsOfAClosedTeam(memberViews(team, nothingLive), 'idle').map((view) => view.member.session_id)).toEqual(['asks', 'idle'])
  })
})

describe('an open team', () => {
  it('has headings by role once there are enough members to need them', () => {
    const members = [
      teamMember('build', { role: 'pipeline', working: true }),
      teamMember('make', { working: true }),
      teamMember('odd', { role: 'a role from a newer server', working: true }),
      teamMember('watch', { role: 'watcher', working: true }),
      teamMember('idle', { role: 'pipeline' }),
      teamMember('done', { finished: true, finished_because: 'judged' }),
    ]
    const { sections, finished } = teamSections(memberViews(sessionTeam(members), nothingLive))
    expect(sections.map((section) => [section.heading, section.views.map((view) => view.member.session_id)])).toEqual([
      ['Build and release', ['build']],
      ['Making', ['make', 'odd']],
      ['Watching', ['watch']],
      ['Standing by', ['idle']],
    ])
    expect(finished.map((view) => view.member.session_id)).toEqual(['done'])
  })

  it('has none for a few', () => {
    const { sections } = teamSections(memberViews(sessionTeam([teamMember('a'), teamMember('b', { role: 'pipeline' })]), nothingLive))
    expect(sections).toHaveLength(1)
    expect(sections[0]?.heading).toBe('')
  })
})

describe('where a session is drawn', () => {
  const team = sessionTeam([teamMember('a'), teamMember('b'), teamMember('filed', { put_away: true, finished: true, finished_because: 'put_away' })])
  const every = { hideSubagents: false, hideArchived: false }

  it('puts members in a card only while their lead is in the list', () => {
    const cards = teamCards([team], new Set(['br_lead', 'a']), nothingLive, every)
    expect([...cards.heldSessionIds].sort()).toEqual(['a', 'b', 'filed'])
    expect(cards.byLead.get('br_lead')?.views).toHaveLength(3)
    expect(teamCards([team], new Set(['a', 'b']), nothingLive, every).heldSessionIds.size).toBe(0)
  })

  it('leaves out what the filters hide, and the card with its last member', () => {
    const hidingArchived = { hideSubagents: false, hideArchived: true }
    expect(teamCards([team], new Set(['br_lead']), nothingLive, hidingArchived).byLead.get('br_lead')?.views.map((view) => view.member.session_id)).toEqual(['a', 'b'])
    const allFiled = sessionTeam([teamMember('filed', { put_away: true, finished: true, finished_because: 'put_away' })])
    expect(teamCards([allFiled], new Set(['br_lead']), nothingLive, hidingArchived).byLead.size).toBe(0)
    // One filed in Archive that works again is shown.
    expect(teamCards([allFiled], new Set(['br_lead']), () => live({ putAway: true, working: true }), hidingArchived).byLead.size).toBe(1)
  })

  it('finds a team by its lead and by a member', () => {
    const index = indexTeams([team])
    expect(index.byLead.get('br_lead')?.members).toHaveLength(3)
    expect(index.byMember.get('a')?.team.lead.session_id).toBe('br_lead')
    expect(index.byMember.has('br_lead')).toBe(false)
  })

  it('folds the finished chats, but never the one on screen, a team, or one somebody took up again', () => {
    const cards = teamCards([team], new Set(['br_lead']), nothingLive, every)
    const listed = ['br_lead', 'a', 'done', 'on_screen', 'at_work', 'asks', 'not_judged'].map((sessionId) => ({ sessionId }))
    const states: Record<string, LiveTeamSession> = { at_work: live({ working: true }), asks: live({ waitsOnThePerson: true }) }
    const folded = finishedChatsToFold(listed, ['br_lead', 'a', 'done', 'on_screen', 'at_work', 'asks', 'not_loaded'], cards, 'on_screen', (id) => states[id])
    expect(folded.map((session) => session.sessionId)).toEqual(['done'])
  })
})

describe('what the header says', () => {
  const now = new Date(1_790_000_000_000)
  const link = (fields: object): Parameters<typeof teamLinkSentence>[0] => ({ ...teamMember('a').link, ...fields })

  it('says what put a chat under its lead', () => {
    const when = momentWords(1_790_000_000, now)
    expect(when).not.toContain(',')
    expect(teamLinkSentence(link({}), 'The lead', now)).toBe(`Joined ${when}, when The lead wrote “This is the managing session”.`)
    expect(teamLinkSentence(link({ words: 'You are in.' }), 'The lead', now)).toBe(`Joined ${when}, when The lead wrote “You are in.”`)
    expect(teamLinkSentence(link({ basis: 'judged', confidence: 0.92, words: 'It builds one part.' }), 'The lead', now)).toBe(`A model placed it here, ${when} (92%): It builds one part.`)
    expect(teamLinkSentence(link({ basis: 'run_by' }), 'The lead', now)).toBe(`The lead started it, ${when}, and runs it.`)
    expect(teamLinkSentence(link({ basis: 'forked_from' }), 'The lead', now)).toBe(`Forked from The lead, ${when}.`)
    expect(teamLinkSentence(link({ basis: 'person' }), 'The lead', now)).toBe(`Put in this team by hand, ${when}.`)
  })

  it('cuts a long message, and names the day when it was not today', () => {
    expect(teamLinkSentence(link({ words: 'word '.repeat(80) }), 'The lead', now).length).toBeLessThan(260)
    expect(momentWords(1_790_000_000 - 3 * 86_400, now)).toContain(',')
  })
})

describe('the team page', () => {
  const team = sessionTeam(
    [
      teamMember('a', { working: true, spend_usd: 240, machine_name: 'desktop' }),
      teamMember('b', { finished: true, finished_because: 'judged', spend_usd: 10, machine_name: 'attic' }),
      teamMember('c', { is_chat: false, working: true }),
    ],
    { spend_usd: 3250 },
  )
  const views = memberViews(team, nothingLive)

  it('adds up what the team costs and where it runs', () => {
    expect(teamSpendUSD(team)).toBe(3501)
    expect(teamMachineCount(team)).toBe(3)
    expect([costText(3501), costText(217.4), costText(0.4), costText(0), costText(12_400)]).toEqual(['$3.5k', '$217', '$0.40', '', '$12k'])
  })

  it('writes to everyone still open and files only the finished ones not yet put away', () => {
    expect(messageAllRecipients(views).map((view) => view.member.session_id)).toEqual(['a', 'c'])
    expect(finishedToPutAway(views).map((view) => view.member.session_id)).toEqual(['b'])
    expect(finishedToPutAway(memberViews(team, () => live({ putAway: true })))).toEqual([])
  })

  it('says what ending a team does before it does it', () => {
    expect(endTeamSentence(views, 'The lead')).toBe('This stops the 2 chats at work and puts all 3 open members in Archive. The lead stays open, and nothing is deleted.')
    expect(endTeamSentence(memberViews(sessionTeam([teamMember('a')]), nothingLive), 'The lead')).toBe('This puts the 1 open member in Archive. The lead stays open, and nothing is deleted.')
  })

  it('goes on past a refusal, and keeps who refused and why', async () => {
    const tried: number[] = []
    const result = await doToEach(
      views,
      async (view) => {
        if (view.member.session_id === 'c') throw new Error('409 Conflict')
      },
      (count) => tried.push(count),
    )
    expect(result).toEqual({ done: 2, refusals: [{ name: 'Chat c', error: '409 Conflict' }] })
    expect(tried).toEqual([0, 1, 2])
  })

  it('names who refused', () => {
    expect(refusalsText(3, [])).toBe('')
    expect(refusalsText(3, [{ name: 'Chat a', error: '409 Conflict' }])).toBe('1 of 4 refused it. Chat a: 409 Conflict')
  })
})

describe('what goes to the store', () => {
  it('names the routes and the decision', () => {
    expect(sessionTeamsPath('/p')).toBe('/p/session-teams')
    expect(sessionTeamsPath('/p', 'br_lead')).toBe('/p/session-teams?lead_session_id=br_lead')
    expect(JSON.parse(sessionTeamDecisionBody({ answer: 'not_part_of', sessionId: 'a', leadSessionId: 'br_lead' }, 'the sidebar'))).toEqual({
      session_id: 'a', lead_session_id: 'br_lead', answer: 'not_part_of', decided_by: 'the sidebar',
    })
    expect(JSON.parse(sessionTeamDecisionBody({ answer: 'not_finished', sessionId: 'a' }, 'the sidebar')).lead_session_id).toBe('')
  })

  it('asks one question of a chat, about its likeliest lead', () => {
    const question = (lead: string, confidence: number) => ({ session_id: 'a', lead_session_id: lead, lead_name: lead, confidence, why: '' })
    expect(questionBySession([question('x', 0.6), question('y', 0.8), question('z', 0.7)]).get('a')?.lead_session_id).toBe('y')
  })
})

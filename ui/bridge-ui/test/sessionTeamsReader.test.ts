import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { SessionTeamsReader } from '../src/useSessionTeams'
import { sessionTeam, teamMember } from './fixtures/sessionTeamsFixture'

const BASE = '/api/projects'

/** The projects module, answering one team, or refusing with `status`. */
function projectsModule(leadName = 'The lead') {
  const held = { leadName, status: 200, calls: [] as { request: string; body?: unknown }[] }
  const fetch = async (url: string, init?: RequestInit) => {
    held.calls.push({ request: `${init?.method ?? 'GET'} ${url.slice(BASE.length)}`, ...(init?.body ? { body: JSON.parse(String(init.body)) } : {}) })
    if (held.status !== 200) return new Response('refused', { status: held.status })
    if (init?.method) return new Response('{}', { status: 201 })
    return new Response(
      JSON.stringify({ teams: [sessionTeam([teamMember('br_a')], { name: held.leadName })], questions: [], finished_session_ids: ['br_done'] }),
      { status: 200 },
    )
  }
  return { held, fetch }
}

beforeEach(() => {
  const kept = new Map<string, string>()
  vi.stubGlobal('caches', {
    open: async () => ({
      match: async (url: string) => (kept.has(url) ? new Response(kept.get(url)) : undefined),
      put: async (url: string, response: Response) => void kept.set(url, await response.text()),
      delete: async (url: string) => kept.delete(url),
    }),
  })
})
afterEach(() => vi.unstubAllGlobals())

const settle = () => new Promise((resolve) => setTimeout(resolve, 5))

describe('the teams on a page load', () => {
  it('are what the browser remembers until the store answers', async () => {
    const earlier = new SessionTeamsReader(projectsModule('Earlier').fetch, BASE)
    await earlier.refresh()
    await settle()
    const reader = new SessionTeamsReader(projectsModule('Now').fetch, BASE)
    const drawn: string[] = []
    const stop = reader.subscribe(() => drawn.push(reader.snapshot().teams[0]!.lead.name))
    await settle()
    expect(drawn.at(-1)).toBe('Now')
    expect(reader.snapshot().finishedSessionIds).toEqual(['br_done'])
    stop()
  })

  it('are none, and no error, on a server that has no teams for this reader', async () => {
    for (const status of [403, 404]) {
      const { held, fetch } = projectsModule()
      held.status = status
      const reader = new SessionTeamsReader(fetch, BASE)
      await reader.refresh()
      expect(reader.snapshot()).toMatchObject({ teams: [], error: null, loaded: true })
    }
  })

  it('stay as they were when a read fails, with the reason', async () => {
    const { held, fetch } = projectsModule()
    const reader = new SessionTeamsReader(fetch, BASE)
    await reader.refresh()
    held.status = 500
    await reader.refresh()
    expect(reader.snapshot().teams).toHaveLength(1)
    expect(reader.snapshot().error).toContain('500')
  })

  it('are one lead’s, when the reader is for one', async () => {
    const { held, fetch } = projectsModule()
    await new SessionTeamsReader(fetch, BASE, 'br_lead').refresh()
    expect(held.calls.map((call) => call.request)).toEqual(['GET /session-teams?lead_session_id=br_lead'])
  })
})

describe('what a person says of a chat’s place', () => {
  const notPartOf = { answer: 'not_part_of', sessionId: 'br_a', leadSessionId: 'br_lead' } as const

  it('is kept, read back, and can be taken back', async () => {
    const { held, fetch } = projectsModule()
    const reader = new SessionTeamsReader(fetch, BASE)
    await reader.decide(notPartOf, 'the sidebar', 'Done.')
    expect(held.calls.map((call) => call.request)).toEqual(['POST /session-teams/decisions', 'GET /session-teams'])
    expect(held.calls[0]!.body).toEqual({ session_id: 'br_a', lead_session_id: 'br_lead', answer: 'not_part_of', decided_by: 'the sidebar' })
    const { undoable } = reader.snapshot()
    expect(undoable).toMatchObject({ sentence: 'Done.', undo: { answer: 'withdrawn', sessionId: 'br_a', leadSessionId: 'br_lead' } })
    await reader.decide(undoable!.undo, undoable!.decidedBy, '')
    expect(held.calls[2]!.body).toMatchObject({ answer: 'withdrawn', lead_session_id: 'br_lead' })
    expect(reader.snapshot().undoable).toBeNull()
  })

  it('throws the store’s own words when it is refused, and offers nothing to take back', async () => {
    const { held, fetch } = projectsModule()
    held.status = 409
    const reader = new SessionTeamsReader(fetch, BASE)
    await expect(reader.decide(notPartOf, 'the sidebar', 'Done.')).rejects.toThrow('refused')
    expect(reader.snapshot().undoable).toBeNull()
  })
})

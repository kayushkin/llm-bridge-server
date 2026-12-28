import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ProjectStoreReader } from '../src/useProjectStore'

const BASE = '/api/projects'
const link = (id: string, projectId: string) => ({ id, project_id: projectId, entity_type: 'session', entity_ref: 'br_1' })

/** project-store, holding one chat filed under `projectId`. */
function projectStore(projectId: string) {
  const held = { projectId, status: 200, calls: [] as string[] }
  /** Resolves the reads that wait, while `waits` is on. */
  let letAnswer = () => {}
  const gate = { waits: false, open: () => letAnswer() }
  const fetch = async (url: string, init?: RequestInit) => {
    held.calls.push(`${init?.method ?? 'GET'} ${url.slice(BASE.length)}`)
    if (init?.method) return new Response(JSON.stringify(link('link_new', held.projectId)), { status: 200 })
    if (gate.waits) await new Promise<void>((resolve) => { const before = letAnswer; letAnswer = () => { before(); resolve() } })
    if (held.status !== 200) return new Response('down', { status: held.status })
    const body = url.includes('nothing-to-file') ? { session_ids: ['br_2'] }
      : url.includes('session-filings') ? { session_filings: [] }
        : url.includes('/links') ? { links: [link('link_1', held.projectId)] }
          : { projects: [{ id: held.projectId, name: held.projectId }] }
    return new Response(JSON.stringify(body), { status: 200 })
  }
  return { held, gate, fetch }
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

/** Settles every promise that waits on nothing outside this file. */
const settle = () => new Promise((resolve) => setTimeout(resolve, 5))

async function anEarlierPageLoad(projectId: string) {
  const reader = new ProjectStoreReader(projectStore(projectId).fetch, BASE)
  await reader.refresh()
  await settle()
}

describe('the projects and filed sessions on a page load', () => {
  it('are what the browser remembers until the store answers, and then the store’s', async () => {
    await anEarlierPageLoad('project_old')
    const { gate, fetch } = projectStore('project_new')
    gate.waits = true
    const reader = new ProjectStoreReader(fetch, BASE)
    const drawn: string[] = []
    const stop = reader.subscribe(() => drawn.push(reader.snapshot().sessionLinks[0]!.project_id))
    expect(reader.snapshot().loaded).toBe(false)
    await settle()
    expect(reader.snapshot().loaded).toBe(true)
    expect([...reader.snapshot().sessionIdsWithNothingToFile]).toEqual(['br_2'])
    gate.open()
    await settle()
    expect(drawn).toEqual(['project_old', 'project_new'])
    stop()
  })

  it('are drawn once when the store answers what the browser remembers', async () => {
    await anEarlierPageLoad('project_same')
    const { gate, fetch } = projectStore('project_same')
    gate.waits = true
    const reader = new ProjectStoreReader(fetch, BASE)
    let draws = 0
    const stop = reader.subscribe(() => draws++)
    await settle()
    gate.waits = false
    gate.open()
    await settle()
    await reader.refresh()
    expect(draws).toBe(1)
    stop()
  })

  it('wait for the store when the browser remembers nothing, and come all at once', async () => {
    const reader = new ProjectStoreReader(projectStore('project_1').fetch, BASE)
    const drawn: number[] = []
    const stop = reader.subscribe(() => drawn.push(reader.snapshot().sessionIdsWithNothingToFile.size))
    await settle()
    expect(drawn).toEqual([1])
    stop()
  })

  it('never decide a move from what the browser remembers', async () => {
    await anEarlierPageLoad('project_old')
    const { held, gate, fetch } = projectStore('project_now')
    gate.waits = true
    const reader = new ProjectStoreReader(fetch, BASE)
    const stop = reader.subscribe(() => {})
    await settle()
    expect(reader.snapshot().sessionLinks[0]!.project_id).toBe('project_old')
    const moved = reader.moveSession('br_1', 'project_next')
    await settle()
    expect(held.calls.filter((call) => !call.startsWith('GET'))).toEqual([])
    gate.waits = false
    gate.open()
    await moved
    // Out of the project the store says it is in, not the one the browser remembered.
    expect(held.calls.filter((call) => !call.startsWith('GET'))).toEqual([
      'POST /projects/project_next/links',
      'DELETE /projects/project_now/links/link_1',
    ])
    stop()
  })

  it('refuses a move while the store has not answered', async () => {
    await anEarlierPageLoad('project_old')
    const { held, fetch } = projectStore('project_now')
    held.status = 503
    const reader = new ProjectStoreReader(fetch, BASE)
    const stop = reader.subscribe(() => {})
    await expect(reader.moveSession('br_1', 'project_next')).rejects.toThrow('503')
    expect(held.calls.filter((call) => !call.startsWith('GET'))).toEqual([])
    stop()
  })
})

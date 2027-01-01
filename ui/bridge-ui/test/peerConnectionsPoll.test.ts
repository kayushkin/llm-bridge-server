import { describe, expect, it } from 'vitest'
import { peerConnectionsPoll } from '../src/usePeerConnections'

const answering = (status: number, body: unknown) => async () =>
  new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })

async function snapshotAfter(fetch: () => Promise<Response>) {
  const poll = peerConnectionsPoll(fetch, '/api')
  await poll.refresh()
  return poll.getSnapshot()
}

describe('the connections to other servers', () => {
  it('are one poll for every component of a page', () => {
    const fetch = answering(200, [])
    expect(peerConnectionsPoll(fetch, '/api')).toBe(peerConnectionsPoll(fetch, '/api'))
    expect(peerConnectionsPoll(fetch, '/api')).not.toBe(peerConnectionsPoll(fetch, '/other'))
  })

  it.each([401, 403, 404])('are none, and no error, for a caller the server answers %i', async (status) => {
    expect(await snapshotAfter(answering(status, { error: 'no' }))).toMatchObject({ data: [], loading: false, error: null })
  })

  it('say why in the server’s words when they cannot be read', async () => {
    const { data, error } = await snapshotAfter(answering(500, { error: 'database is locked' }))
    expect(data).toEqual([])
    expect(error).toBe('GET /peer-connections: database is locked')
  })
})

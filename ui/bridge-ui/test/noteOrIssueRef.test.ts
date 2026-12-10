import { describe, expect, it } from 'vitest'
import { fetchNoteOrIssueRef } from '../src/components/noteOrIssueRef'
import type { FetchFn } from '../src/types'

function response(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })
}

function recordingFetch(...answers: Response[]) {
  const calls: string[] = []
  const fetchFn = (async (url: string) => {
    calls.push(url)
    const answer = answers.shift()
    if (!answer) throw new Error(`unexpected request: ${url}`)
    return answer
  }) as unknown as FetchFn
  return { calls, fetchFn }
}

describe('fetchNoteOrIssueRef', () => {
  it('reads a note from notes without asking issues', async () => {
    const { calls, fetchFn } = recordingFetch(response({ type: 'note', title: 'Keep this', status: 'open' }))

    await expect(fetchNoteOrIssueRef(fetchFn, '/api/noteboard', '/api/kanban', 'note/one')).resolves.toMatchObject({
      type: 'note', title: 'Keep this', status: 'open', priority: 0, tags: [],
    })
    expect(calls).toEqual(['/api/noteboard/api/items/note%2Fone'])
  })

  it('retries a missing note through issues, so a linked todo has a title', async () => {
    const { calls, fetchFn } = recordingFetch(
      response({ error: 'item not found' }, 404),
      response({ type: 'todo', title: 'Ship the preview', status: 'open', priority: 2, tags: ['kanban'] }),
    )

    await expect(fetchNoteOrIssueRef(fetchFn, '/api/noteboard', '/api/kanban', 'todo/two')).resolves.toMatchObject({
      type: 'todo', title: 'Ship the preview', status: 'open', priority: 2, tags: ['kanban'],
    })
    expect(calls).toEqual([
      '/api/noteboard/api/items/todo%2Ftwo',
      '/api/kanban/api/items/todo%2Ftwo',
    ])
  })

  it('does not hide a notes failure by asking issues', async () => {
    const { calls, fetchFn } = recordingFetch(new Response('unavailable', { status: 503, statusText: 'Service Unavailable' }))

    await expect(fetchNoteOrIssueRef(fetchFn, '/api/noteboard', '/api/kanban', 'note/three')).rejects.toThrow('notes: 503 Service Unavailable')
    expect(calls).toEqual(['/api/noteboard/api/items/note%2Fthree'])
  })
})

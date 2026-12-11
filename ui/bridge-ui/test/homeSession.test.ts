import { describe, expect, it } from 'vitest'
import { fetchHomeSessionId } from '../src/components/chat/useHomeSession'

function answering(status: number, body: unknown) {
  const asked: string[] = []
  const fetch = async (url: string) => {
    asked.push(url)
    return new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })
  }
  return { fetch, asked }
}

describe('fetchHomeSessionId', () => {
  it('asks the orchestrator for the home session and returns its id', async () => {
    const { fetch, asked } = answering(200, { session_id: 'br_home' })
    expect(await fetchHomeSessionId(fetch, '/api/orchestrator')).toBe('br_home')
    expect(asked).toEqual(['/api/orchestrator/home-session'])
  })
  it('throws the orchestrator’s own reason on a 502, in the server’s envelope', async () => {
    const { fetch } = answering(502, { error: { code: 'home_session_unavailable', message: 'llm-bridge refused the session' } })
    await expect(fetchHomeSessionId(fetch, '/orchestrator')).rejects.toThrow('llm-bridge refused the session')
  })
  it('throws the standalone orchestratord’s reason, which a host proxying to it still shows', async () => {
    const { fetch } = answering(502, { error: 'llm-bridge refused the session' })
    await expect(fetchHomeSessionId(fetch, '/api/orchestrator')).rejects.toThrow('llm-bridge refused the session')
  })
  it('throws the status when the refusal gives no reason', async () => {
    const { fetch } = answering(503, {})
    await expect(fetchHomeSessionId(fetch, '/orchestrator')).rejects.toThrow('home-session: HTTP 503')
  })
  it('throws on a 200 that names no session', async () => {
    const { fetch } = answering(200, {})
    await expect(fetchHomeSessionId(fetch, '/api/orchestrator')).rejects.toThrow('names no session_id')
  })
})

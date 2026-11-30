import { describe, expect, it } from 'vitest'
import { fetchEverySkill } from '../src/components/BridgeSkills'

function storeOf(count: number) {
  const requested: string[] = []
  const fetchFn = async (url: string) => {
    requested.push(url)
    const query = new URL(url, 'http://store').searchParams
    const limit = Number(query.get('limit'))
    const offset = Number(query.get('offset'))
    const rows = Array.from({ length: Math.max(0, Math.min(limit, count - offset)) }, (_, i) => ({ id: offset + i + 1 }))
    return new Response(JSON.stringify(rows))
  }
  return { fetchFn, requested }
}

describe('fetchEverySkill', () => {
  it('reads pages until a short page and keeps every row once', async () => {
    const { fetchFn, requested } = storeOf(2500)
    const skills = await fetchEverySkill(fetchFn, '/skill-store')
    expect(skills.map(s => s.id)).toEqual(Array.from({ length: 2500 }, (_, i) => i + 1))
    expect(requested).toEqual([
      '/skill-store/skills?limit=1000&offset=0',
      '/skill-store/skills?limit=1000&offset=1000',
      '/skill-store/skills?limit=1000&offset=2000',
    ])
  })

  it('asks once more after an exactly full last page', async () => {
    const { fetchFn, requested } = storeOf(1000)
    expect(await fetchEverySkill(fetchFn, '')).toHaveLength(1000)
    expect(requested).toHaveLength(2)
  })

  it('throws the store\'s answer when a page fails', async () => {
    const fetchFn = async () => new Response('{"error":"limit must be"}', { status: 400 })
    await expect(fetchEverySkill(fetchFn, '')).rejects.toThrow('skill-store /skills: 400 {"error":"limit must be"}')
  })
})

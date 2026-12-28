import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { RefusedRead, RememberedRead, forgetRememberedAnswers } from '../src/rememberedAnswers'

/** The browser's Cache storage, as far as `rememberedAnswers.ts` uses it. */
function cacheStorage() {
  const stores = new Map<string, Map<string, Response>>()
  return {
    open: async (name: string) => {
      const store = stores.get(name) ?? new Map<string, Response>()
      stores.set(name, store)
      return {
        match: async (url: string) => store.get(url)?.clone(),
        put: async (url: string, response: Response) => void store.set(url, response),
        delete: async (url: string) => store.delete(url),
      }
    },
    delete: async (name: string) => stores.delete(name),
  }
}

/** A server that answers one URL with whatever it holds now. */
function server(answer: unknown, status = 200) {
  const held = { answer, status, asked: 0 }
  const fetch = async () => {
    held.asked++
    return new Response(JSON.stringify(held.answer), { status: held.status })
  }
  return { held, fetch }
}

const refusalText = async (response: Response) => `refused: ${response.status}`
const readOf = <T,>(fetch: () => Promise<Response>) => new RememberedRead<T>(fetch, '/projects', refusalText)

beforeEach(() => vi.stubGlobal('caches', cacheStorage()))
afterEach(() => vi.unstubAllGlobals())

describe('an answer the browser remembers', () => {
  it('is there on the next page load, and not on the first', async () => {
    const { fetch } = server({ projects: ['one'] })
    const firstLoad = readOf(fetch)
    expect(await firstLoad.recall()).toBeNull()
    await firstLoad.ask()
    expect(await readOf(fetch).recall()).toEqual({ projects: ['one'] })
  })

  it('gives way to what the server answers now', async () => {
    const { held, fetch } = server(['old'])
    await readOf(fetch).ask()
    held.answer = ['new']
    const nextLoad = readOf(fetch)
    expect(await nextLoad.recall()).toEqual(['old'])
    expect(await nextLoad.ask()).toEqual(['new'])
    expect(await readOf(fetch).recall()).toEqual(['new'])
  })

  it('is the same value while the server answers the same, so nothing is drawn again', async () => {
    const { held, fetch } = server({ projects: ['one'] })
    await readOf(fetch).ask()
    const read = readOf<unknown>(fetch)
    const recalled = await read.recall()
    expect(await read.ask()).toBe(recalled)
    expect(await read.ask()).toBe(recalled)
    held.answer = { projects: ['two'] }
    expect(await read.ask()).not.toBe(recalled)
  })

  it('is dropped when the server refuses this caller, and kept while the server is down', async () => {
    const { held, fetch } = server(['mine'])
    await readOf(fetch).ask()
    held.status = 503
    await expect(readOf(fetch).ask()).rejects.toThrow('refused: 503')
    expect(await readOf(fetch).recall()).toEqual(['mine'])
    held.status = 403
    await expect(readOf(fetch).ask()).rejects.toBeInstanceOf(RefusedRead)
    expect(await readOf(fetch).recall()).toBeNull()
  })

  it('is forgotten when the person signs out', async () => {
    const { fetch } = server(['mine'])
    await readOf(fetch).ask()
    await forgetRememberedAnswers()
    expect(await readOf(fetch).recall()).toBeNull()
  })

  it('is simply not there on a page without Cache storage', async () => {
    vi.stubGlobal('caches', undefined)
    const { fetch } = server(['mine'])
    const read = readOf(fetch)
    expect(await read.recall()).toBeNull()
    expect(await read.ask()).toEqual(['mine'])
    await forgetRememberedAnswers()
  })
})

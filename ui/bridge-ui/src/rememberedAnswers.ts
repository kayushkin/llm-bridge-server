import type { FetchFn } from './types'

// GETs whose last answer this browser keeps, so the next page load can draw what they
// decide at once, in the place it will have, and correct it when the server answers.
//
// Only for reads that decide where other things are drawn: which project a chat is
// grouped under, and which servers get a tab. A remembered answer is for drawing alone.
// Anything that writes, or connects to a server, waits for the server's own answer.
//
// The answers sit in the browser's Cache storage, not localStorage: the filed sessions
// alone are most of a megabyte. Cache storage exists only on a secure page; without it
// nothing is remembered, and the page waits for the server as it would the first time.

const CACHE_NAME = 'bridge-ui-last-answers'

async function lastAnswers(): Promise<Cache | null> {
  return typeof caches === 'undefined' ? null : caches.open(CACHE_NAME)
}

/** Drops every remembered answer. A host calls it when a person signs out, so the next
 *  one to sign in on this browser is not shown theirs. */
export async function forgetRememberedAnswers(): Promise<void> {
  if (typeof caches !== 'undefined') await caches.delete(CACHE_NAME)
}

/** One GET of a JSON answer. */
export class RememberedRead<T> {
  private readonly fetchFn: FetchFn
  private readonly url: string
  private readonly refusalText: (response: Response) => Promise<string>
  /** The last answer this page has, the server's or the remembered one: its text, and
   *  that text read. */
  private last: { text: string; value: T } | null = null

  /** `refusalText` words a refusal, for the error `ask` throws. */
  constructor(fetchFn: FetchFn, url: string, refusalText: (response: Response) => Promise<string>) {
    this.fetchFn = fetchFn
    this.url = url
    this.refusalText = refusalText
  }

  /** What the server answered on an earlier page load, or null when nothing is kept. */
  async recall(): Promise<T | null> {
    try {
      const text = await (await (await lastAnswers())?.match(this.url))?.text()
      if (text === undefined) return null
      const value = JSON.parse(text) as T
      this.last ??= { text, value }
      return value
    } catch (error) {
      console.error(`bridge-ui: the remembered answer of ${this.url} could not be read`, error)
      return null
    }
  }

  /** Asks the server, and remembers the answer. Throws a `RefusedRead` when the server
   *  refuses, and whatever `fetch` threw when it could not be reached. The same
   *  answer as last time, on this page load or remembered from an earlier one, is the
   *  same value, so nothing drawn from it is drawn again. */
  async ask(): Promise<T> {
    const response = await this.fetchFn(this.url)
    if (!response.ok) {
      // Below 500 the server says this caller has no such answer (signed out, not allowed,
      // no such route), so the one an earlier caller got goes. At 500 and above it says
      // nothing about the answer, which stays.
      if (response.status < 500) void this.keep(null)
      throw new RefusedRead(response.status, await this.refusalText(response))
    }
    const text = await response.text()
    if (this.last?.text === text) return this.last.value
    this.last = { text, value: JSON.parse(text) as T }
    void this.keep(text)
    return this.last.value
  }

  private async keep(text: string | null): Promise<void> {
    try {
      const cache = await lastAnswers()
      if (text === null) await cache?.delete(this.url)
      else await cache?.put(this.url, new Response(text, { headers: { 'Content-Type': 'application/json' } }))
    } catch (error) {
      // Storage full or switched off: the next page load waits for the server.
      console.error(`bridge-ui: the answer of ${this.url} could not be remembered`, error)
    }
  }
}

/** The server answered, and refused. */
export class RefusedRead extends Error {
  readonly status: number

  constructor(status: number, message: string) {
    super(message)
    this.status = status
  }
}

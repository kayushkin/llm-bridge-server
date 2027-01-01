import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { SharedPoll, type LoadResult } from '../src/sharedPoll'

// What a poll shows while the service has not answered, when the browser kept its last
// answer from an earlier page load.

function settledByHand<T>() {
  let resolve!: (value: T) => void
  const promise = new Promise<T>((onResolve) => { resolve = onResolve })
  return { promise, resolve }
}
const settle = () => vi.advanceTimersByTimeAsync(0)

function pollWith(kept: string[] | null) {
  const service = settledByHand<LoadResult<string[]>>()
  const recall = settledByHand<string[] | null>()
  const poll = new SharedPoll<string[]>(() => service.promise, [], 30_000, undefined, () => recall.promise)
  const shown: unknown[] = []
  const stop = poll.subscribe(() => shown.push(poll.getSnapshot()))
  return { poll, shown, stop, answer: service.resolve, recallNow: () => recall.resolve(kept) }
}

beforeEach(() => { vi.useFakeTimers() })
afterEach(() => { vi.useRealTimers() })

describe('a poll of an answer the browser remembers', () => {
  it('shows the kept answer, marked as such, until the service gives its own', async () => {
    const { poll, stop, answer, recallNow } = pollWith(['kept'])
    recallNow()
    await settle()
    expect(poll.getSnapshot()).toEqual({ data: ['kept'], loading: true, error: null, recalled: true })
    answer({ ok: true, value: ['now'] })
    await settle()
    expect(poll.getSnapshot()).toEqual({ data: ['now'], loading: false, error: null, recalled: false })
    stop()
  })

  it('keeps the same value when the service answers the same, so nothing is drawn again', async () => {
    const { poll, stop, answer, recallNow } = pollWith(['same'])
    recallNow()
    await settle()
    const kept = poll.getSnapshot().data
    answer({ ok: true, value: ['same'] })
    await settle()
    expect(poll.getSnapshot().data).toBe(kept)
    expect(poll.getSnapshot().recalled).toBe(false)
    stop()
  })

  it('drops a kept answer that is read after the service has answered', async () => {
    const { poll, shown, stop, answer, recallNow } = pollWith(['kept'])
    answer({ ok: true, value: ['now'] })
    await settle()
    recallNow()
    await settle()
    expect(poll.getSnapshot().data).toEqual(['now'])
    expect(shown).toHaveLength(1)
    stop()
  })

  it('takes the kept answer back when the service refuses: it may be an earlier caller’s', async () => {
    const { poll, stop, answer, recallNow } = pollWith(['kept'])
    recallNow()
    await settle()
    answer({ ok: false, error: 'not allowed', failure: 'refused' })
    await settle()
    expect(poll.getSnapshot()).toEqual({ data: [], loading: false, error: 'not allowed', recalled: false })
    stop()
  })

  it('keeps showing it while the service cannot be reached, still marked', async () => {
    const { poll, stop, answer, recallNow } = pollWith(['kept'])
    recallNow()
    await settle()
    answer({ ok: false, error: 'Failed to fetch', failure: 'unreachable' })
    await settle()
    expect(poll.getSnapshot()).toEqual({ data: ['kept'], loading: false, error: null, recalled: true })
    stop()
  })

  it('waits as before when nothing was kept', async () => {
    const { poll, shown, stop, recallNow } = pollWith(null)
    recallNow()
    await settle()
    expect(shown).toHaveLength(0)
    expect(poll.getSnapshot().loading).toBe(true)
    stop()
  })
})

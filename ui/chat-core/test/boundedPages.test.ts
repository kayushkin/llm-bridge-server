// A page ends after so many entries, not only after so many prompts. These pin what the
// client asks for, how a page joins the turns already held, and the walk back to older ones.
import { afterEach, describe, expect, it, vi } from 'vitest';
import { ApiClient } from '../src/net/ApiClient.js';
import { Prefetcher } from '../src/boot/Prefetcher.js';
import type { SessionCache } from '../src/cache/SessionCache.js';
import type { Entry, SessionSummary, TurnModel } from '../src/net/types.js';
import { createChatStore } from '../src/store/ChatStore.js';

const SESSION = 'br_1';

/** A page of one-prompt turns, one entry each, numbered by event id. */
function page(eventIds: number[], over: Partial<TurnModel> = {}): TurnModel {
  const entries = eventIds.map((eventId): Entry => ({
    id: `e_${eventId}`, turnId: `turn_${eventId}`, role: 'user', kind: 'text', source: 'harness', origin: 'page',
    eventId, ts: '2026-12-28T12:00:00Z', duplicate: false, primary: true, text: `prompt ${eventId}`,
  }));
  return {
    sessionId: SESSION,
    turns: entries.map((entry) => ({ id: entry.turnId, role: 'user', ts: entry.ts, entryIds: [entry.id], firstEventId: entry.eventId }) as TurnModel['turns'][number]),
    entries: Object.fromEntries(entries.map((entry) => [entry.id, entry])),
    validator: { maxEventId: eventIds.at(-1) ?? 0, eventCount: eventIds.length, updatedAt: '' },
    more: false,
    ...over,
  };
}

function heldEventIds(model: TurnModel | undefined): number[] {
  return Object.values(model?.entries ?? {}).map((entry) => entry.eventId).sort((a, b) => a - b);
}

describe('a page landing over turns already held', () => {
  function heldThenRead(held: TurnModel, read: TurnModel): TurnModel | undefined {
    const store = createChatStore();
    store.getState().actions.setTurns(SESSION, held);
    store.getState().actions.setTurns(SESSION, read);
    return store.getState().turnsBySession.get(SESSION);
  }

  it('keeps older turns that reach the page, and what they knew about anything older', () => {
    const model = heldThenRead(page([1, 2, 3], { more: false }), page([3, 4], { more: true, precedingEntryEventId: 2 }));
    expect(heldEventIds(model)).toEqual([1, 2, 3, 4]);
    expect(model?.more).toBe(false);
  });

  it('drops older turns when the chat has moved on by more than the page', () => {
    const model = heldThenRead(page([1, 2, 3], { more: false }), page([8, 9], { more: true, precedingEntryEventId: 7 }));
    expect(heldEventIds(model)).toEqual([8, 9]);
    expect(model?.more).toBe(true);
  });

  it('keeps them for a server that does not say what came before', () => {
    const model = heldThenRead(page([1, 2, 3]), page([8, 9], { more: true }));
    expect(heldEventIds(model)).toEqual([1, 2, 3, 8, 9]);
    expect(model?.more).toBe(true);
  });

  it('fills in what an entry held without its stored event lacks', () => {
    const withRaw = page([3]);
    withRaw.entries.e_3 = { ...withRaw.entries.e_3!, raw: { type: 'user' } };
    expect(heldThenRead(page([3]), withRaw)?.entries.e_3?.raw).toEqual({ type: 'user' });
    expect(heldThenRead(withRaw, page([3]))?.entries.e_3?.raw).toEqual({ type: 'user' });
  });
});

describe('what the client asks for', () => {
  it('bounds a page and the start-up bundle by entries as well as prompts', async () => {
    const urls: string[] = [];
    const api = new ApiClient({
      basePath: '/api/bridge',
      fetch: (async (url: string) => {
        urls.push(url);
        return new Response('{}', { status: 200 });
      }) as unknown as typeof fetch,
    });
    await api.getMessages(SESSION, { limit: 30 });
    await api.getRecentBundle({ n: 20, turns: 30 });
    const [messages, bundle] = urls.map((url) => new URL(url, 'http://dash.test').searchParams);
    expect(messages!.get('entries')).toBe(String(ApiClient.PAGE_ENTRIES));
    expect(bundle!.get('entries')).toBe(String(ApiClient.WARMED_CHAT_ENTRIES));
  });
});

describe('the prefetcher', () => {
  const cache = {
    isEnabled: false, putSummary: vi.fn(async () => {}), putTurns: vi.fn(async () => {}),
    putList: vi.fn(async () => {}), scheduleTurnsWrite: vi.fn(),
  };
  afterEach(() => vi.restoreAllMocks());

  function prefetcherOn(api: Partial<ApiClient>) {
    const store = createChatStore();
    const prefetcher = new Prefetcher({ store, api: api as ApiClient, cache: cache as unknown as SessionCache });
    return { store, prefetcher };
  }

  it('lists a chat too long to warm, and leaves its page to be read when it is opened', async () => {
    const summary = (sessionId: string) => ({ sessionId, state: 'idle', updatedAt: '2026-12-28T12:00:00Z' }) as SessionSummary;
    const { store, prefetcher } = prefetcherOn({
      getSummary: async () => ({ sessions: [] }),
      listFolders: async () => [],
      getRecentBundle: async () => ({
        [SESSION]: { summary: summary(SESSION), model: page([1]) },
        br_long: { summary: summary('br_long'), model: null },
      }),
    } as unknown as Partial<ApiClient>);
    await prefetcher.prime();
    expect(store.getState().turnsBySession.has(SESSION)).toBe(true);
    expect(store.getState().turnsBySession.has('br_long')).toBe(false);
    expect(store.getState().sessions.has('br_long')).toBe(true);
  });

  it('reads one older page at a time however often it is asked, then the next', async () => {
    let answer: (model: TurnModel) => void = () => {};
    const getMessages = vi.fn(() => new Promise((resolve) => { answer = (model) => resolve({ model }); }));
    const { store, prefetcher } = prefetcherOn({ getMessages } as unknown as Partial<ApiClient>);
    store.getState().actions.setTurns(SESSION, page([8, 9], { more: true }));

    const first = prefetcher.loadOlderTurns(SESSION);
    void prefetcher.loadOlderTurns(SESSION);
    expect(getMessages).toHaveBeenCalledTimes(1);
    answer(page([6, 7], { more: true }));
    await first;
    expect(heldEventIds(store.getState().turnsBySession.get(SESSION))).toEqual([6, 7, 8, 9]);

    const second = prefetcher.loadOlderTurns(SESSION);
    expect(getMessages).toHaveBeenCalledTimes(2);
    answer(page([5], { more: false }));
    await second;
    await prefetcher.loadOlderTurns(SESSION);
    expect(getMessages).toHaveBeenCalledTimes(2);
  });

  it('reports an older page that failed, and asks again next time', async () => {
    const reported = vi.spyOn(console, 'error').mockImplementation(() => {});
    const getMessages = vi.fn(async () => { throw new Error('HTTP 502'); });
    const { store, prefetcher } = prefetcherOn({ getMessages } as unknown as Partial<ApiClient>);
    store.getState().actions.setTurns(SESSION, page([8, 9], { more: true }));
    await prefetcher.loadOlderTurns(SESSION);
    await prefetcher.loadOlderTurns(SESSION);
    expect(getMessages).toHaveBeenCalledTimes(2);
    expect(reported).toHaveBeenCalledTimes(2);
  });
});

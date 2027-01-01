import { describe, expect, it } from 'vitest';
import { Prefetcher } from '../src/boot/Prefetcher.js';
import type { SessionCache } from '../src/cache/SessionCache.js';
import type { ApiClient } from '../src/net/ApiClient.js';
import type { SessionSummary, TurnModel } from '../src/net/types.js';
import { createChatStore } from '../src/store/ChatStore.js';

// A page load reads the browser's cache and asks the server for the list at the same
// time. Measured 2027-01-01: the list used to be asked for only after every cached
// transcript had been read, behind some sixty other requests, and the sidebar was drawn
// 300-400 ms after the chat. Started together, either can come first, and these are the
// two rules that keep the screen right: the server's answer stands, and a server that
// fails still leaves the cached list.

/** A promise settled by hand, so a test decides which of two answers is the later. */
function settledByHand<T>() {
  let resolve!: (value: T) => void;
  let reject!: (error: Error) => void;
  const promise = new Promise<T>((onResolve, onReject) => {
    resolve = onResolve;
    reject = onReject;
  });
  return { promise, resolve, reject };
}

const summary = (sessionId: string, displayName = sessionId) =>
  ({ sessionId, displayName, state: 'idle', updatedAt: '2027-01-01 12:00:00' }) as SessionSummary;

const transcript = (sessionId: string, turnCount: number): TurnModel => ({
  sessionId,
  turns: [],
  entries: {},
  validator: { turnCount, lastEntryId: '' },
  more: false,
}) as unknown as TurnModel;

/** Lets everything already settled run its `.then`s. */
const settle = () => new Promise((resolve) => setTimeout(resolve, 0));

function pageLoad() {
  const cachedList = settledByHand<SessionSummary[]>();
  const cachedTurns = settledByHand<Map<string, TurnModel>>();
  const serverList = settledByHand<{ sessions: SessionSummary[] }>();
  const asked: string[] = [];
  const cache = {
    isEnabled: true,
    getList: () => cachedList.promise,
    getAllTurns: () => cachedTurns.promise,
    putList: async () => undefined,
    putSummary: async () => undefined,
    putTurns: async () => undefined,
    turnKeys: async () => [],
    listKeysOldestFirst: async () => [],
  } as unknown as SessionCache;
  const api = {
    getSummary: () => { asked.push('list'); return serverList.promise; },
    getRecentBundle: async () => { asked.push('recent chats'); return {}; },
    listFolders: async () => { asked.push('folders'); return []; },
  } as unknown as ApiClient;
  const store = createChatStore();
  const boot = new Prefetcher({ store, api, cache }).boot();
  return { store, boot, asked, cachedList, cachedTurns, serverList };
}

describe('the order of a page load', () => {
  it('asks for the list at once, and for the recent chats after the cached transcripts', async () => {
    const page = pageLoad();
    expect(page.asked).toEqual(['list', 'folders']);
    page.cachedList.resolve([]);
    await settle();
    expect(page.asked).toEqual(['list', 'folders']);
    page.cachedTurns.resolve(new Map());
    await settle();
    expect(page.asked).toEqual(['list', 'folders', 'recent chats']);
    page.serverList.resolve({ sessions: [] });
    await page.boot;
  });

  it('draws the cached list without waiting for the transcripts', async () => {
    const page = pageLoad();
    page.cachedList.resolve([summary('br_cached')]);
    await settle();
    expect([...page.store.getState().sessions.keys()]).toEqual(['br_cached']);
    expect(page.store.getState().firstListPageSettled).toBe(true);
    page.cachedTurns.resolve(new Map());
    page.serverList.resolve({ sessions: [summary('br_server')] });
    await page.boot;
    expect([...page.store.getState().sessions.keys()]).toEqual(['br_server']);
  });

  it('drops a cached list that comes after the server has answered', async () => {
    const page = pageLoad();
    page.serverList.resolve({ sessions: [summary('br_server')] });
    await settle();
    page.cachedList.resolve([summary('br_cached')]);
    page.cachedTurns.resolve(new Map());
    await page.boot;
    expect([...page.store.getState().sessions.keys()]).toEqual(['br_server']);
  });

  it('still draws the cached list when the server failed before it came', async () => {
    const page = pageLoad();
    page.serverList.reject(new Error('network down'));
    await settle();
    page.cachedList.resolve([summary('br_cached')]);
    page.cachedTurns.resolve(new Map());
    await page.boot;
    expect([...page.store.getState().sessions.keys()]).toEqual(['br_cached']);
  });

  it('keeps the transcript the server sent over the older one in the cache', async () => {
    const page = pageLoad();
    page.store.getState().actions.setTurns('br_open', transcript('br_open', 9));
    page.cachedList.resolve([]);
    page.cachedTurns.resolve(new Map([
      ['br_open', transcript('br_open', 4)],
      ['br_other', transcript('br_other', 2)],
    ]));
    page.serverList.resolve({ sessions: [] });
    await page.boot;
    const { turnsBySession } = page.store.getState();
    expect(turnsBySession.get('br_open')?.validator.turnCount).toBe(9);
    expect(turnsBySession.get('br_other')?.validator.turnCount).toBe(2);
  });
});

import { describe, expect, it } from 'vitest';
import { ApiClient } from '../src/net/ApiClient.js';
import { createChatStore, type ChatStoreApi } from '../src/store/ChatStore.js';
import { moveSessionToFolder } from '../src/store/folders.js';
import { ARCHIVE_FOLDER, setSessionDone } from '../src/store/markDone.js';
import { renameSession } from '../src/store/renameSession.js';
import { sessionSummaryFor } from '../src/store/selectors.js';
import type { ManagedSessionDetail, SessionSummary } from '../src/net/types.js';

/**
 * A session opened by id — a `?session=` link, a reference chip — that is older than
 * the loaded page of the sidebar has no row in `sessions`. Its header is drawn from
 * `sessionDetail`, with the same archive button and the same editable name. Archive,
 * unarchive, rename and the folder move looked only in `sessions`, found no row and
 * returned: the click sent no request, changed nothing and reported nothing.
 */

interface Recorded {
  url: string;
  method?: string;
  body?: unknown;
}

function fakeApi(status: number, seen: Recorded[] = []): ApiClient {
  const fetchFn = (async (url: string, init?: RequestInit) => {
    seen.push({ url: String(url), method: init?.method, body: JSON.parse(String(init?.body ?? 'null')) });
    return {
      ok: status < 300,
      status,
      statusText: '',
      json: async () => ({}),
      text: async () => '',
    } as unknown as Response;
  }) as unknown as typeof fetch;
  return new ApiClient({ fetch: fetchFn, basePath: '/api/bridge' });
}

const ARCHIVED: SessionSummary = {
  sessionId: 'br_old',
  state: 'completed',
  status: { state: 'completed', reason: 'idle_reaped', as_of: 700 },
  harness: 'codex',
  instanceId: 'inst1',
  type: 'interactive',
  purpose: 'chat',
  mode: 'events',
  folderName: ARCHIVE_FOLDER,
  displayName: 'an old session',
  agentId: '',
  updatedAt: '2026-08-02T10:00:00-07:00',
  createdAt: '2026-08-02T10:00:00-07:00',
};

/** The store as it is after opening an old session by id: a detail and no row. */
function storeWithSessionOpenedById(): ChatStoreApi {
  const store = createChatStore();
  store.getState().actions.setSessionDetail('br_old', {
    sessionId: 'br_old',
    summary: ARCHIVED,
    info: null,
    harnessConfig: null,
  } as ManagedSessionDetail);
  expect(store.getState().sessions.has('br_old')).toBe(false);
  return store;
}

const shown = (store: ChatStoreApi) => sessionSummaryFor(store.getState(), 'br_old');

describe('changing a session the loaded list does not hold', () => {
  it('unarchive sends the request and the header reads it as unarchived at once', async () => {
    const seen: Recorded[] = [];
    const store = storeWithSessionOpenedById();
    const done = setSessionDone({ store, api: fakeApi(204, seen) }, 'br_old', false);
    expect(shown(store)).toMatchObject({ folderName: '', state: 'idle' });
    await done;
    expect(seen).toEqual([
      { url: '/api/bridge/sessions/br_old/mark-done', method: 'POST', body: { done: false } },
    ]);
    expect(shown(store)).toMatchObject({ folderName: '', state: 'idle' });
  });

  it('a refused unarchive puts the summary back and rethrows', async () => {
    const store = storeWithSessionOpenedById();
    await expect(setSessionDone({ store, api: fakeApi(500) }, 'br_old', false)).rejects.toThrow(/500/);
    expect(shown(store)).toMatchObject({ folderName: ARCHIVE_FOLDER, state: 'completed' });
  });

  it('rename sends the request, shows the name, and puts it back when refused', async () => {
    const seen: Recorded[] = [];
    const store = storeWithSessionOpenedById();
    await renameSession({ store, api: fakeApi(204, seen) }, 'br_old', 'a better name');
    expect(seen).toEqual([
      { url: '/api/bridge/sessions/br_old/rename', method: 'POST', body: { display_name: 'a better name' } },
    ]);
    expect(shown(store)?.displayName).toBe('a better name');

    await expect(renameSession({ store, api: fakeApi(500) }, 'br_old', 'refused')).rejects.toThrow(/500/);
    expect(shown(store)?.displayName).toBe('a better name');
  });

  it('a folder move sends the request, shows the folder, and puts it back when refused', async () => {
    const seen: Recorded[] = [];
    const store = storeWithSessionOpenedById();
    await moveSessionToFolder({ store, api: fakeApi(204, seen) }, 'br_old', 'Work');
    expect(seen).toHaveLength(1);
    expect(seen[0].url).toBe('/api/bridge/sessions/br_old/folder');
    expect(shown(store)?.folderName).toBe('Work');

    await expect(moveSessionToFolder({ store, api: fakeApi(500) }, 'br_old', '')).rejects.toThrow(/500/);
    expect(shown(store)?.folderName).toBe('Work');
  });

  it('does not add a list row: the page the list holds is the server’s to grow', async () => {
    const store = storeWithSessionOpenedById();
    await setSessionDone({ store, api: fakeApi(204) }, 'br_old', false);
    expect(store.getState().sessions.has('br_old')).toBe(false);
  });

  it('changes both copies when the list holds the session too, so losing the row shows no old fact', async () => {
    const store = storeWithSessionOpenedById();
    store.getState().actions.upsertSession(ARCHIVED);
    await setSessionDone({ store, api: fakeApi(204) }, 'br_old', false);
    expect(store.getState().sessions.get('br_old')?.folderName).toBe('');
    store.getState().actions.setSessions([]); // a refresh whose page does not reach it
    expect(shown(store)).toMatchObject({ folderName: '', state: 'idle' });
  });

  it('a session held nowhere is still sent, so the server’s refusal is what the user hears', async () => {
    const seen: Recorded[] = [];
    const deps = { store: createChatStore(), api: fakeApi(404, seen) };
    await expect(setSessionDone(deps, 'br_gone', false)).rejects.toThrow(/404/);
    await expect(renameSession(deps, 'br_gone', 'x')).rejects.toThrow(/404/);
    await expect(moveSessionToFolder(deps, 'br_gone', 'Work')).rejects.toThrow(/404/);
    expect(seen).toHaveLength(3);
    expect(deps.store.getState().folders).not.toContain('Work');
  });
});

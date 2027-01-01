import { beforeEach, describe, expect, it } from 'vitest';
import { ApiClient } from '../src/net/ApiClient.js';
import {
  clearSessionsByIdCache,
  keepSessionRowsRead,
  SESSION_ROW_FRESH_MS,
  sessionIdsToRead,
  sessionRowRead,
} from '../src/react/sessionsById.js';
import type { SessionSummary } from '../src/net/types.js';

// A surface that draws rows a list of its own names (a team's members) needs the rows
// of sessions the loaded page does not hold. What is asked for, and when again, is the
// part with rules; the hook around it only calls these.

const noneLoaded = () => false;
const row = (sessionId: string) => ({ sessionId, state: 'idle' }) as SessionSummary;

beforeEach(clearSessionsByIdCache);

describe('reading session rows by id', () => {
  it('asks for the ids the store does not hold, and never for a blank one', () => {
    expect(sessionIdsToRead(['br_a', '', 'br_b'], (id) => id === 'br_a', 0)).toEqual(['br_b']);
  });

  it('asks again for a row only when it has gone stale', () => {
    keepSessionRowsRead(['br_a'], [row('br_a')], 1_000);
    expect(sessionRowRead('br_a')?.sessionId).toBe('br_a');
    expect(sessionIdsToRead(['br_a'], noneLoaded, 1_000 + SESSION_ROW_FRESH_MS - 1)).toEqual([]);
    expect(sessionIdsToRead(['br_a'], noneLoaded, 1_000 + SESSION_ROW_FRESH_MS)).toEqual(['br_a']);
  });

  it('remembers an id the server has no row for, or each render would ask for it', () => {
    keepSessionRowsRead(['br_gone'], [], 1_000);
    expect(sessionRowRead('br_gone')).toBeUndefined();
    expect(sessionIdsToRead(['br_gone'], noneLoaded, 2_000)).toEqual([]);
  });
});

describe('ending a session', () => {
  it('posts to its stop route, with the id escaped', async () => {
    const requests: { url: string; method?: string }[] = [];
    const fetchFn = async (url: string, init?: RequestInit): Promise<Response> => {
      requests.push({ url, method: init?.method });
      return new Response('{}', { status: 200 });
    };
    const api = new ApiClient({ fetch: fetchFn as unknown as typeof fetch, basePath: '/api/bridge' });
    await api.stop('br_a/b');
    expect(requests).toEqual([{ url: '/api/bridge/sessions/br_a%2Fb/stop', method: 'POST' }]);
  });
});

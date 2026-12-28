import { describe, expect, it } from 'vitest';
import { createChatStore } from '../src/store/ChatStore.js';
import { visibleSessions } from '../src/store/selectors.js';
import type { SearchHit, SessionSummary } from '../src/net/types.js';

// The server ranks what it finds, and the list shows it in that order: a client that
// re-sorts by the match count, or by recency, puts a chat with many incidental
// mentions over the one the search was about.

function summary(
  over: Partial<SessionSummary> & Pick<SessionSummary, 'sessionId'>,
): SessionSummary {
  return {
    state: 'idle',
    harness: 'claudecode',
    instanceId: 'i',
    type: 'interactive',
    purpose: 'chat',
    mode: 'events',
    folderName: '',
    displayName: over.sessionId,
    agentId: '',
    updatedAt: '2026-07-27T10:00:00-07:00',
    createdAt: '2026-07-27T10:00:00-07:00',
    ...over,
  };
}

function hit(sessionId: string, matchCount: number): SearchHit {
  return { sessionId, matchCount };
}

/** Rendered order, flattened across folder groups — what the sidebar paints. */
function order(store: ReturnType<typeof createChatStore>): string[] {
  return visibleSessions(store.getState()).flatMap((g) => g.sessions.map((s) => s.sessionId));
}

describe('search ranking — the order of the server must survive the store', () => {
  it('keeps the order of the server, not recency and not the match count', () => {
    const store = createChatStore();
    store.getState().actions.setSessions([
      // The freshest session, and the one that barely mentions the query.
      summary({
        sessionId: 'incidental',
        displayName: 'Incidental',
        updatedAt: '2026-07-27T18:00:00-07:00',
      }),
      // Older, and the one the query is actually about.
      summary({
        sessionId: 'about-it',
        displayName: 'About it',
        updatedAt: '2026-07-27T09:00:00-07:00',
      }),
    ]);
    store.getState().actions.setFilter({ search: 'kubernetes' });
    store.getState().actions.setSearchHits('q=kubernetes', [hit('about-it', 1), hit('incidental', 84)]);
    expect(order(store)).toEqual(['about-it', 'incidental']);
  });

  it('puts an exact session-id paste at the very top, above every transcript that mentions it', () => {
    const store = createChatStore();
    store.getState().actions.setSessions([
      summary({
        sessionId: 'br_target',
        displayName: 'The session itself',
        updatedAt: '2026-07-01T00:00:00-07:00',
      }),
      summary({
        sessionId: 'br_chatter',
        displayName: 'Talks about it a lot',
        updatedAt: '2026-07-27T18:00:00-07:00',
      }),
    ]);
    store.getState().actions.setFilter({ search: 'br_target' });
    // The chatter session matches on content 200 times; the target matches on id.
    store
      .getState()
      .actions.setSearchHits('q=br_target', [hit('br_chatter', 200), hit('br_target', 3)]);
    expect(order(store)).toEqual(['br_target', 'br_chatter']);
  });

  it('ranks a name match above a content-only match however small the name hit is', () => {
    const store = createChatStore();
    store.getState().actions.setSessions([
      summary({
        sessionId: 'named',
        displayName: 'kubernetes upgrade',
        updatedAt: '2026-07-01T00:00:00-07:00',
      }),
      summary({
        sessionId: 'content',
        displayName: 'Something else',
        updatedAt: '2026-07-27T18:00:00-07:00',
      }),
    ]);
    store.getState().actions.setFilter({ search: 'kubernetes' });
    store.getState().actions.setSearchHits('q=kubernetes', [hit('content', 99), hit('named', 1)]);
    expect(order(store)).toEqual(['named', 'content']);
  });

  it('puts the sessions only the local name match found after the hits, newest first', () => {
    const store = createChatStore();
    store.getState().actions.setSessions([
      summary({ sessionId: 'older', displayName: 'kubernetes 1', updatedAt: '2026-07-01T00:00:00-07:00' }),
      summary({ sessionId: 'newer', displayName: 'kubernetes 2', updatedAt: '2026-07-27T18:00:00-07:00' }),
      summary({ sessionId: 'found', displayName: 'kubernetes 3', updatedAt: '2026-06-01T00:00:00-07:00' }),
    ]);
    store.getState().actions.setFilter({ search: 'kubernetes' });
    store.getState().actions.setSearchHits('q=kubernetes', [hit('found', 1)]);
    expect(order(store)).toEqual(['found', 'newer', 'older']);
  });

  it('ranks a title that holds every word, not only one that holds the text as typed', () => {
    const store = createChatStore();
    store.getState().actions.setSessions([
      summary({ sessionId: 'message', displayName: 'Something else' }),
      summary({ sessionId: 'title', displayName: 'Upgrade of kubernetes' }),
    ]);
    store.getState().actions.setFilter({ search: 'kubernetes upgrade' });
    store.getState().actions.setSearchHits('q=kubernetes+upgrade', [hit('message', 9), { ...hit('title', 1), titleMatched: true }]);
    expect(order(store)).toEqual(['title', 'message']);
  });

  // No query, no ranking: the sidebar's normal order is recency and must not pick
  // up whatever hit set happens to still be in the store.
  it('leaves the unsearched list newest-first', () => {
    const store = createChatStore();
    store.getState().actions.setSessions([
      summary({ sessionId: 'older', updatedAt: '2026-07-01T00:00:00-07:00' }),
      summary({ sessionId: 'newer', updatedAt: '2026-07-27T18:00:00-07:00' }),
    ]);
    expect(order(store)).toEqual(['newer', 'older']);
  });

  it('shows one list with no folders, so the best match is the first row', () => {
    const store = createChatStore();
    store.getState().actions.setFolders(['zeta', 'alpha']);
    store.getState().actions.setSessions([
      summary({ sessionId: 'z', folderName: 'zeta' }),
      summary({ sessionId: 'best', folderName: 'alpha' }),
    ]);
    store.getState().actions.setFilter({ search: 'kubernetes' });
    store.getState().actions.setSearchHits('q=kubernetes', [hit('best', 1), hit('z', 50)]);
    expect(visibleSessions(store.getState()).map((g) => g.folder)).toEqual(['']);
    expect(order(store)).toEqual(['best', 'z']);
    store.getState().actions.setFilter({ search: '' });
    expect(visibleSessions(store.getState()).map((g) => g.folder)).toEqual(['zeta', 'alpha']);
  });
});

describe('a pasted session id must match a NAMED session', () => {
  // The filter read `s.displayName || s.sessionId`, so the id was only searchable
  // on a session that had no display name — i.e. never, for the sessions anyone
  // pastes an id for. bridge-ui matches the raw id unconditionally.
  it('matches on session id even when the session has a display name', () => {
    const store = createChatStore();
    store
      .getState()
      .actions.setSessions([summary({ sessionId: 'br_9f2c', displayName: 'nightly worker' })]);
    store.getState().actions.setFilter({ search: 'br_9f2c' });
    expect(order(store)).toEqual(['br_9f2c']);
  });

  it('still matches on display name', () => {
    const store = createChatStore();
    store
      .getState()
      .actions.setSessions([summary({ sessionId: 'br_9f2c', displayName: 'nightly worker' })]);
    store.getState().actions.setFilter({ search: 'nightly' });
    expect(order(store)).toEqual(['br_9f2c']);
  });
});

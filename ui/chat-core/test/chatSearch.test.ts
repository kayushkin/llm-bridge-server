import { describe, expect, it } from 'vitest';
import { createChatStore, EMPTY_FILTER } from '../src/store/ChatStore.js';
import { chatSearchQuery } from '../src/store/chatSearch.js';
import { visibleSessions } from '../src/store/selectors.js';
import type { SessionSummary } from '../src/net/types.js';

describe('chatSearchQuery', () => {
  it('asks for nothing while only the chips the client can check are set', () => {
    expect(chatSearchQuery(EMPTY_FILTER)).toBe('');
    expect(chatSearchQuery({ ...EMPTY_FILTER, search: '   ', harness: ['codex'], machine: ['i_1'], type: ['autonomous'] })).toBe('');
  });

  it('sends the words, each filter, and the chips the server narrows by too', () => {
    const query = new URLSearchParams(
      chatSearchQuery({
        ...EMPTY_FILTER, search: ' fire the kiln ', project: 'project_000004', repository: 'kiln-firmware',
        since: '2026-06-01', until: '2026-06-02', harness: ['codex', 'claude_code'], machine: ['i_1'], status: ['idle'],
      }),
    );
    expect(Object.fromEntries(query)).toMatchObject({ q: 'fire the kiln', project: 'project_000004', repo: 'kiln-firmware', machine: 'i_1' });
    expect(query.getAll('harness')).toEqual(['codex', 'claude_code']);
    expect(query.has('every_session')).toBe(false);
    // The last day counts whole: the search ends where the day after it begins, here.
    expect(new Date(query.get('since')!)).toEqual(new Date('2026-06-01T00:00:00'));
    expect(new Date(query.get('until')!)).toEqual(new Date('2026-06-03T00:00:00'));
  });

  it('searches the sessions no person talks in once a type or purpose is picked', () => {
    expect(chatSearchQuery({ ...EMPTY_FILTER, search: 'kiln', type: ['autonomous'] })).toContain('every_session=true');
    expect(chatSearchQuery({ ...EMPTY_FILTER, search: 'kiln', purpose: ['subagent'] })).toContain('every_session=true');
    expect(chatSearchQuery({ ...EMPTY_FILTER, search: 'kiln', type: ['interactive'] })).toBe('q=kiln');
  });
});

describe('a filter only the server can answer', () => {
  it('shows the chats the server named and no other, words or not', () => {
    const summary = (sessionId: string, displayName: string): SessionSummary => ({
      sessionId, displayName, state: 'idle', harness: 'codex', instanceId: 'i', type: 'interactive', purpose: 'chat', mode: 'events',
      folderName: '', agentId: '', updatedAt: '2026-06-01T00:00:00Z', createdAt: '2026-06-01T00:00:00Z', principalId: '',
    } as SessionSummary);
    const store = createChatStore();
    const { actions } = store.getState();
    const shown = () => visibleSessions(store.getState()).flatMap((g) => g.sessions.map((s) => s.sessionId));
    actions.setSessions([summary('filed', 'Kiln one'), summary('elsewhere', 'Kiln two')]);
    actions.setFilter({ project: 'project_000004' });
    expect(shown()).toEqual([]); // the server has not answered yet
    actions.setSearchHits('project=project_000004', [{ sessionId: 'filed', matchCount: 0 }]);
    expect(shown()).toEqual(['filed']);
    // A name that matches is not enough: only the server knows where a chat is filed.
    actions.setFilter({ search: 'kiln' });
    expect(shown()).toEqual([]);
    actions.setSearchHits('q=kiln&project=project_000004', [{ sessionId: 'filed', matchCount: 1 }]);
    expect(shown()).toEqual(['filed']);
  });
});

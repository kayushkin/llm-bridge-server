import { useEffect, useMemo, useState } from 'react';
import { useStore } from 'zustand';
import { useChatContext } from './context.js';
import type { SessionSummary } from '../net/types.js';

// The summary rows of sessions named by id, for a surface that draws rows a list of
// its own names (a team's members) and not the page of sessions the store loaded.
//
// The store's copy always wins: the list stream keeps it current. Only an id the store
// does not hold is asked for, and its row is kept here rather than put into the store,
// so `state.sessions` still means "what the session list knows about".

/** How long a fetched row stays fresh. Short, because its state is what it is read for. */
export const SESSION_ROW_FRESH_MS = 30_000;

const rowsRead = new Map<string, { at: number; row: SessionSummary | undefined }>();
const inFlight = new Set<string>();

/** Drop every fetched row. Tests call this between cases. */
export function clearSessionsByIdCache(): void {
  rowsRead.clear();
  inFlight.clear();
}

/** The ids to ask the server about now: not loaded, not on their way, and not answered
 *  within the last half minute. */
export function sessionIdsToRead(
  wanted: readonly string[],
  isLoaded: (sessionId: string) => boolean,
  now: number,
): string[] {
  return wanted.filter((id) => {
    if (id === '' || isLoaded(id) || inFlight.has(id)) return false;
    const held = rowsRead.get(id);
    return !held || now - held.at >= SESSION_ROW_FRESH_MS;
  });
}

/** Keeps the answer to a read of `asked`. An id the server had no row for is kept too,
 *  or it would be asked for on every render. */
export function keepSessionRowsRead(asked: readonly string[], rows: readonly SessionSummary[], now: number): void {
  const byId = new Map(rows.map((row) => [row.sessionId, row]));
  for (const id of asked) rowsRead.set(id, { at: now, row: byId.get(id) });
}

export function sessionRowRead(sessionId: string): SessionSummary | undefined {
  return rowsRead.get(sessionId)?.row;
}

/** Looks a session up by id. Undefined means its row has not come yet, or the server
 *  has no such session for this reader. */
export function useSessionsById(sessionIds: readonly string[]): (sessionId: string) => SessionSummary | undefined {
  const { api, store } = useChatContext();
  const loaded = useStore(store, (s) => s.sessions);
  const [readAt, setReadAt] = useState(0);
  // One string, so the effect follows the set of ids and not the array's identity.
  const wantedKey = useMemo(() => [...new Set(sessionIds)].sort().join(','), [sessionIds]);

  // `loaded` changes with every row the list stream sends, which is also what has a
  // stale row read again while anything at all is happening.
  useEffect(() => {
    const wanted = wantedKey === '' ? [] : wantedKey.split(',');
    const missing = sessionIdsToRead(wanted, (id) => loaded.has(id), Date.now());
    if (missing.length === 0) return;
    for (const id of missing) inFlight.add(id);
    void api
      .getSummary({ sessionIds: missing, limit: missing.length })
      .then((answer) => {
        keepSessionRowsRead(missing, answer.sessions ?? [], Date.now());
        setReadAt(Date.now());
      })
      .catch((error: unknown) => {
        console.warn('[chat-core] could not read sessions by id', error);
      })
      .finally(() => {
        for (const id of missing) inFlight.delete(id);
      });
  }, [api, wantedKey, loaded]);

  return useMemo(() => {
    // Read for its dependency: a change to the module's map redraws nothing by itself.
    void readAt;
    return (sessionId: string) => loaded.get(sessionId) ?? sessionRowRead(sessionId);
  }, [loaded, readAt]);
}

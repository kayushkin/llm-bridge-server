import type { ApiClient } from '../net/ApiClient.js';
import type { ChatStoreApi } from './ChatStore.js';
import { sessionSummaryFor } from './selectors.js';

/**
 * Optimistically rename a session and reconcile with the server: show the new name at
 * once, POST `/sessions/{id}/rename`, and — on a non-2xx — put the old one back and
 * rethrow. The same arrangement as `setSessionDone`.
 */
export async function renameSession(
  deps: { store: ChatStoreApi; api: ApiClient },
  sessionId: string,
  displayName: string,
): Promise<void> {
  const { store, api } = deps;
  const { actions } = store.getState();
  const prior = sessionSummaryFor(store.getState(), sessionId);
  if (prior) actions.replaceHeldSummary({ ...prior, displayName });
  try {
    await api.rename(sessionId, displayName);
  } catch (e) {
    if (prior) actions.replaceHeldSummary(prior);
    throw e;
  }
}

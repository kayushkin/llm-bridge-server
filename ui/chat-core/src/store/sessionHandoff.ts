import type { ApiClient } from '../net/ApiClient.js';
import {
  SESSION_HANDED_OFF_SUBTYPE,
  SESSION_MODEL_CHANGED_SUBTYPE,
  type SessionHandoffRequest,
} from '../net/types.js';
import type { WireEvent } from '../net/wireEvents.js';
import type { ChatStoreApi } from './ChatStore.js';

/**
 * Hand a session off to another instance, or to another model where it is, and put the
 * record the server answers with in the store, so the header shows what the session runs
 * on now. The session keeps its id: the chat on screen stays the same chat.
 *
 * `resendError` says why the unanswered message was not sent again, when that was asked
 * for: the session did move, so this is not a failure of the handoff. A refused handoff
 * throws and changes nothing here.
 *
 * Kept out of the hook so tests exercise it directly, as `changeSessionConfig` is.
 */
export async function handOffSession(
  deps: { store: ChatStoreApi; api: ApiClient },
  sessionId: string,
  request: SessionHandoffRequest,
): Promise<{ resendError: string | null }> {
  const { session, resendError } = await deps.api.handOffSession(sessionId, request);
  const { actions } = deps.store.getState();
  actions.replaceHeldSummary(session.summary);
  actions.setSessionDetail(sessionId, session);
  return { resendError };
}

/** Whether these live events say that the session runs on something else now, so that its
 *  cached record is out of date. A fork leaves the session as it is. */
export function changesWhatTheSessionRunsOn(events: WireEvent[]): boolean {
  return events.some(({ type, data }) => {
    if (type !== 'system') return false;
    const subtype = data.system?.subtype;
    return subtype === SESSION_HANDED_OFF_SUBTYPE || subtype === SESSION_MODEL_CHANGED_SUBTYPE;
  });
}

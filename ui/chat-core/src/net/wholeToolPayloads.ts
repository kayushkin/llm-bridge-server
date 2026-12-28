import type { ApiClient } from './ApiClient.js';
import type { Entry } from './types.js';

/** What a shortened entry lacks, to lay over it: its tool input and output in full.
 *
 *  A page's entry is one stored event. A live call and its result are one entry made of
 *  two events, so each shortened half is read from the event that holds it, and only that
 *  half comes back: the call may be opened before its result has arrived. */
export async function wholeToolPayloads(
  api: Pick<ApiClient, 'getEntry'>,
  sessionId: string,
  entry: Entry,
): Promise<Partial<Entry>> {
  const { toolInputEventId, toolResultEventId } = entry;
  if (toolInputEventId === undefined && toolResultEventId === undefined) {
    const whole = await api.getEntry(sessionId, entry.eventId);
    return { ...whole, toolInputTruncated: false, toolResultTruncated: false };
  }
  const [call, result] = await Promise.all([
    toolInputEventId === undefined ? undefined : api.getEntry(sessionId, toolInputEventId),
    toolResultEventId === undefined ? undefined : api.getEntry(sessionId, toolResultEventId),
  ]);
  return {
    ...(call ? { toolInput: call.toolInput, toolInputTruncated: false } : {}),
    ...(result ? { toolResult: result.toolResult, toolResultTruncated: false } : {}),
  };
}

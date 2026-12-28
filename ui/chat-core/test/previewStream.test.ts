// The chat stream carries previews: no `raw`, tool payloads shortened as a page's are,
// images by reference. These pin what the client asks for, what it makes of a shortened
// event, and how it reads the rest when someone opens it.
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { ApiClient } from '../src/net/ApiClient.js';
import type { SessionCache } from '../src/cache/SessionCache.js';
import type { Entry, TurnModel } from '../src/net/types.js';
import type { WireEvent } from '../src/net/wireEvents.js';
import { wholeToolPayloads } from '../src/net/wholeToolPayloads.js';
import { applyEvents, initTailState } from '../src/reduce/TurnReducer.js';
import { createChatStore } from '../src/store/ChatStore.js';
import { SyncEngine } from '../src/sync/SyncEngine.js';

const SESSION = 'br_1';

function toolCall(id: number, over: Record<string, unknown> = {}): WireEvent {
  return event(id, 'tool_call', { tool_call: { tool_id: 'toolu_1', name: 'Write', input: { content: 'short…' }, ...over } });
}

function toolResult(id: number, over: Record<string, unknown> = {}): WireEvent {
  return event(id, 'tool_result', { tool_result: { tool_id: 'toolu_1', output: 'short…', ...over } });
}

function event(id: number, type: string, data: Record<string, unknown>): WireEvent {
  return { id: String(id), type, data: { type, event_id: id, turn_id: 't1', timestamp: '2026-12-28T12:00:00Z', ...data } };
}

function toolEntry(events: WireEvent[]): Entry {
  const { model } = applyEvents(initTailState(SESSION), events);
  const entry = Object.values(model.entries).find((held) => held.toolId === 'toolu_1');
  if (!entry) throw new Error('the events made no tool entry');
  return entry;
}

describe('a shortened tool call off the stream', () => {
  it('says which event holds each half in full', () => {
    const entry = toolEntry([
      toolCall(11, { input_truncated: true, input_bytes: 9000 }),
      toolResult(12, { output_truncated: true, output_bytes: 70000 }),
    ]);
    expect(entry).toMatchObject({
      toolInputTruncated: true, toolInputBytes: 9000, toolInputEventId: 11,
      toolResultTruncated: true, toolResultBytes: 70000, toolResultEventId: 12,
    });
  });

  it('names no event for a half that came whole', () => {
    const entry = toolEntry([toolCall(11), toolResult(12, { output_truncated: true, output_bytes: 70000 })]);
    expect(entry.toolInputTruncated).toBeUndefined();
    expect(entry.toolInputEventId).toBeUndefined();
    expect(entry.toolResultEventId).toBe(12);
  });

  it('draws an image it was sent without its bytes by the event that holds them', () => {
    const entry = toolEntry([
      toolCall(11),
      toolResult(12, { content: [{ type: 'image', image_block: { source: { kind: 'base64', media_type: 'image/png', data: '' } } }] }),
    ]);
    expect(entry.toolResultImages).toEqual([{ index: 0, mediaType: 'image/png', eventId: 12 }]);
  });
});

describe('reading a shortened entry in full', () => {
  const stored = {
    11: { id: 'e_11', toolInput: { content: 'the whole input' } },
    12: { id: 'e_12', toolResult: 'the whole output' },
  } as unknown as Record<number, Entry>;
  const getEntry = vi.fn(async (_session: string, eventId: number) => stored[eventId]!);
  afterEach(() => getEntry.mockClear());

  it('reads the call and its result from their own events', async () => {
    const entry = toolEntry([toolCall(11, { input_truncated: true }), toolResult(12, { output_truncated: true })]);
    expect({ ...entry, ...(await wholeToolPayloads({ getEntry }, SESSION, entry)) }).toMatchObject({
      id: entry.id, toolInput: { content: 'the whole input' }, toolInputTruncated: false,
      toolResult: 'the whole output', toolResultTruncated: false,
    });
  });

  it('brings back nothing for a result that has not arrived, so the result still shows when it does', async () => {
    const entry = toolEntry([toolCall(11, { input_truncated: true })]);
    const payloads = await wholeToolPayloads({ getEntry }, SESSION, entry);
    expect(getEntry).toHaveBeenCalledTimes(1);
    expect(payloads).toEqual({ toolInput: { content: 'the whole input' }, toolInputTruncated: false });
  });

  it("reads a page's entry from its one event", async () => {
    const entry = { id: 'e_12', eventId: 12, kind: 'tool_result', toolResult: 'short…', toolResultTruncated: true } as Entry;
    const payloads = await wholeToolPayloads({ getEntry }, SESSION, entry);
    expect(payloads).toMatchObject({ toolResult: 'the whole output', toolResultTruncated: false });
  });
});

describe('what the chat stream asks for', () => {
  const emptyPage: TurnModel = {
    sessionId: SESSION, turns: [], entries: {}, more: false,
    validator: { maxEventId: 0, eventCount: 0, updatedAt: '' },
  };
  let engine: SyncEngine | null = null;
  afterEach(() => { engine?.stop(); engine = null; });

  /** An engine on a server whose chat stream sends `frames` and then stays open. */
  function openChat(frames: string) {
    const opened: { url: string; resumedAfter: string | null; ended: boolean }[] = [];
    const fetchFn = vi.fn(async (url: string, init: RequestInit) => {
      const signal = init.signal as AbortSignal;
      const connection = { url, resumedAfter: new Headers(init.headers).get('Last-Event-ID'), ended: false };
      if (url.includes(`/sessions/${SESSION}/events`)) opened.push(connection);
      const body = new ReadableStream<Uint8Array>({
        start(controller) {
          if (url.includes(`/sessions/${SESSION}/events`)) controller.enqueue(new TextEncoder().encode(frames));
          signal.addEventListener('abort', () => { connection.ended = true; controller.error(signal.reason); });
        },
      });
      return new Response(body, { status: 200 });
    });
    const store = createChatStore();
    store.getState().actions.setTurns(SESSION, emptyPage);
    store.getState().actions.setActive(SESSION);
    const api = {
      fetchFor: () => fetchFn as unknown as typeof fetch,
      basePath: '/api/bridge',
      getValidators: vi.fn(async () => ({})),
      getMessages: vi.fn(async () => ({ model: emptyPage })),
      getSummary: vi.fn(async () => ({ sessions: [] })),
      listFolders: vi.fn(async () => []),
    } as unknown as ApiClient;
    const cache = {
      isEnabled: false, putTurns: vi.fn(async () => {}), scheduleTurnsWrite: vi.fn(), flushTurnsWrites: vi.fn(async () => {}),
    } as unknown as SessionCache;
    engine = new SyncEngine({ store, api, cache });
    engine.start();
    return { store, opened };
  }

  it('asks for previews, and for whole events once the Raw view has read the chat', async () => {
    const { store, opened } = openChat('id: 41\nevent: system\ndata: {"type":"system","event_id":41}\n\n');
    await vi.waitFor(() => expect(opened).toHaveLength(1));
    expect(opened[0]).toMatchObject({ url: `/api/bridge/sessions/${SESSION}/events?payload=preview`, resumedAfter: null });
    await new Promise((resolve) => setTimeout(resolve, 20)); // the frame, and the task that applies it

    store.getState().actions.setTurns(SESSION, emptyPage, { raw: true });
    await vi.waitFor(() => expect(opened).toHaveLength(2));
    expect(opened[1]).toMatchObject({ url: `/api/bridge/sessions/${SESSION}/events?payload=full`, resumedAfter: '41' });
    expect(opened[0]!.ended).toBe(true);
    expect(opened[1]!.ended).toBe(false);

    // Nothing else the store does opens it again.
    store.getState().actions.setTurns(SESSION, emptyPage);
    await new Promise((resolve) => setTimeout(resolve, 20));
    expect(opened).toHaveLength(2);
  });
});

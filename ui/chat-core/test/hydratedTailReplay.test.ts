// A reload replays the current turn onto entries the cache handed back — and one of
// those can be a LIVE-KEYED entry (`${messageId}_text`), because the page drops the
// answer's streamed block as superseded by its `result` and so never reports the
// live copy's unit; the merge keeps it, the cache writes it, the next boot hydrates
// it with an EMPTY folded-frame set. The server then replays the turn (no
// Last-Event-ID on a fresh tab — the cursor is memory-only) and the block frame lands
// on that entry as a fold, and `applyPayload` appends: one more copy of the answer per
// reload, joined with no separator. Measured 2026-09-10 on br_1788973449319671731
// (real page + real replay through this reducer: 1 copy live, 2 after one reload, 3
// after two). The fix treats a frame whose content a HYDRATED same-key entry already
// holds as the cross-space replay it is.
import { describe, expect, it } from 'vitest';
import { createChatStore } from '../src/store/ChatStore.js';
import type { WireEvent } from '../src/net/wireEvents.js';
import type { Entry, TurnModel } from '../src/net/types.js';

const SID = 'br_hydrated_replay';
const TS = '2026-09-10T18:05:00+00:00';
const MSG = 'msg_answer';
const ANSWER = 'Phase 3 is complete. Say the word.';

function frame(streamId: number, type: string, data: Record<string, unknown>): WireEvent {
  return { id: String(streamId), type, data: { type, turn_id: 't1', timestamp: TS, ...data } };
}
const block = (streamId: number, text: string) =>
  frame(streamId, 'block', {
    message_id: MSG,
    block: { index: 0, message_id: MSG, block: { type: 'text', text_block: { text } } },
  });
const result = (streamId: number, text: string) =>
  frame(streamId, 'result', { message_id: MSG, result: { text } });
const delta = (streamId: number, text: string) =>
  frame(streamId, 'stream', { message_id: MSG, stream: { delta: { type: 'text_delta', text } } });

// What log-store materializes for this turn: the prompt and the result. The streamed
// answer block is server-marked `duplicate` and is NOT on the collapsed page.
function pageWithoutTheBlock(): TurnModel {
  const entries: Record<string, Entry> = {
    e_1: {
      id: 'e_1', turnId: 't1', role: 'user', kind: 'text', source: 'harness', eventId: 1, ts: TS,
      messageId: 'msg_prompt', text: 'Go ahead', duplicate: false, primary: true,
    } as Entry,
    e_3: {
      id: 'e_3', turnId: 't1', role: 'assistant', kind: 'result', source: 'harness', eventId: 3, ts: TS,
      messageId: MSG, text: ANSWER, duplicate: false, primary: true,
    } as Entry,
  };
  return {
    sessionId: SID,
    turns: [{ id: 't1', role: 'user', ts: TS, entryIds: ['e_1', 'e_3'] }],
    entries,
    validator: { maxEventId: 3, eventCount: 3, updatedAt: TS },
    more: false,
  };
}

const copies = (s: string | undefined) => (s ?? '').split(ANSWER).length - 1;
const modelOf = (store: ReturnType<typeof createChatStore>) => store.getState().turnsBySession.get(SID)!;

describe('a live Codex message phase', () => {
  const notification = (id: number, subtype: string, phase: string) =>
    frame(id, 'system', { harness: 'codex', system: { subtype },
      raw: { item: { type: 'agentMessage', id: 'native_a', phase } } });
  const text = (id: number, nativeId: string) => frame(id, 'stream', {
    harness: 'codex', message_id: MSG, harness_message_id: nativeId,
    stream: { delta: { type: 'text_delta', text: 'Done.' } },
  });

  it('uses the native item id to find the phase as text arrives', () => {
    const store = createChatStore();
    const actions = store.getState().actions;
    actions.applyTailEvent(SID, notification(1, 'item_started', 'commentary'));
    actions.applyTailEvent(SID, text(2, 'native_a'));
    expect(modelOf(store).entries[`${MSG}_text`]?.messagePhase).toBe('commentary');
    const restored = createChatStore();
    restored.getState().actions.setTurns(SID, modelOf(store));
    expect(modelOf(restored).entries[`${MSG}_text`]?.messagePhase).toBe('commentary');
  });

  it('picks up the phase from completion when the replay missed the start', () => {
    const store = createChatStore();
    const actions = store.getState().actions;
    actions.applyTailEvent(SID, text(1, 'native_a'));
    actions.applyTailEvent(SID, notification(2, 'agent_message_complete', 'final_answer'));
    expect(modelOf(store).entries[`${MSG}_text`]?.messagePhase).toBe('final_answer');
  });

  it('does not assign another item’s phase to matching words', () => {
    const store = createChatStore();
    store.getState().actions.applyTailEvents(SID, [notification(1, 'item_started', 'commentary'), text(2, 'native_b')]);
    expect(modelOf(store).entries[`${MSG}_text`]?.messagePhase).toBeUndefined();
  });
});

describe('a reconnect that starts partway through a completed message', () => {
  function completedPage(kind: 'text' | 'result') {
    const page = pageWithoutTheBlock();
    page.entries.e_3 = { ...page.entries.e_3!, kind, eventType: kind === 'text' ? 'stream' : 'result' };
    return page;
  }

  function visibleText(model: TurnModel) {
    return Object.values(model.entries)
      .filter(entry => entry.messageId === MSG && !entry.duplicate)
      .map(entry => entry.text);
  }

  it.each(['text', 'result'] as const)('shows the whole %s once before the next page arrives', kind => {
    const store = createChatStore();
    const actions = store.getState().actions;
    actions.setTurns(SID, completedPage(kind));
    actions.applyTailEvents(SID, [delta(98, 'complete. '), delta(99, 'Say the word.')]);
    expect(visibleText(modelOf(store))).toEqual([ANSWER]);
    const refreshed = createChatStore();
    refreshed.getState().actions.setTurns(SID, modelOf(store));
    expect(visibleText(modelOf(refreshed))).toEqual([ANSWER]);
  });

  it('handles a page landing after the live tail and a cache containing both copies', () => {
    const store = createChatStore();
    const actions = store.getState().actions;
    actions.applyTailEvents(SID, [delta(98, 'Say the word.')]);
    const live = modelOf(store).entries[`${MSG}_text`]!;
    actions.setTurns(SID, completedPage('result'));
    expect(visibleText(modelOf(store))).toEqual([ANSWER]);
    const cached = completedPage('text');
    cached.entries[live.id] = live;
    cached.turns[0]!.entryIds.push(live.id);
    const refreshed = createChatStore();
    refreshed.getState().actions.setTurns(SID, cached);
    expect(visibleText(modelOf(refreshed))).toEqual([ANSWER]);
  });

  it('keeps repeated words in an open stream when the page has only a hidden fragment', () => {
    const page = completedPage('text');
    page.entries.e_3 = { ...page.entries.e_3!, text: 'Go', duplicate: true, primary: false };
    const store = createChatStore();
    const actions = store.getState().actions;
    actions.setTurns(SID, page);
    actions.applyTailEvents(SID, [delta(98, 'Go'), delta(99, ' Go')]);
    expect(visibleText(modelOf(store))).toEqual(['Go Go']);
  });
});

/** The live tab: the turn streams in, then the page lands over it. */
function liveTab() {
  const store = createChatStore();
  const a = store.getState().actions;
  a.applyTailEvents(SID, [block(100, ANSWER), result(101, ANSWER)]);
  a.setTurns(SID, pageWithoutTheBlock());
  return modelOf(store);
}

/** A reload: the cached model hydrates as a page into an empty store, the SSE replays
 *  the current turn (no cursor), and the page is refetched. */
function reload(cached: TurnModel) {
  const store = createChatStore();
  const a = store.getState().actions;
  a.setTurns(SID, cached);
  a.applyTailEvents(SID, [block(100, ANSWER), result(101, ANSWER)]);
  a.setTurns(SID, pageWithoutTheBlock());
  return modelOf(store);
}

describe('a replayed frame onto a hydrated live-keyed entry', () => {
  it('precondition: the live answer entry survives the page merge and so reaches the cache', () => {
    const model = liveTab();
    const live = model.entries[`${MSG}_text`];
    expect(live, 'live text entry kept — the page never reports its unit').toBeDefined();
    expect(copies(live!.text)).toBe(1);
  });

  it('holds the answer ONCE after one reload, and after two', () => {
    const afterOne = reload(liveTab());
    expect(copies(afterOne.entries[`${MSG}_text`]?.text)).toBe(1);
    const afterTwo = reload(afterOne);
    expect(copies(afterTwo.entries[`${MSG}_text`]?.text)).toBe(1);
    // And nothing else on the collapsed view carries a second copy either.
    const visible = Object.values(afterTwo.entries).filter((e) => !e.duplicate && e.role === 'assistant');
    expect(visible.reduce((n, e) => n + copies(e.text), 0)).toBe(2); // the live text + the page's result
  });

  it('still appends a block that is genuinely NEW text for a hydrated message', () => {
    const store = createChatStore();
    const a = store.getState().actions;
    a.setTurns(SID, liveTab());
    a.applyTailEvents(SID, [block(102, ' More.')]);
    expect(modelOf(store).entries[`${MSG}_text`]?.text).toBe(ANSWER + ' More.');
  });

  it('a live entry this tail built itself still takes a second block of the same text', () => {
    // Not hydrated: the entry has folded frame ids, so a repeated block is real
    // content (the model said the same thing twice), not a replay.
    const store = createChatStore();
    const a = store.getState().actions;
    a.applyTailEvents(SID, [block(100, 'Done.'), block(103, 'Done.')]);
    expect(modelOf(store).entries[`${MSG}_text`]?.text).toBe('Done.Done.');
  });
});

// The same reload when the answer was STREAMED before its whole block came: a
// replayed delta is not caught by the held-copy check (deltas always fold), and
// once it has folded the entry no longer counts as handed back, so the block then
// folded too. Measured 2026-11-26 on a test instance's mock chat: one more copy
// of the reply per reload. A frame no newer than the handed-back entry holds is
// a replay.
describe('a replayed delta and block onto a hydrated live-keyed entry', () => {
  const turnFrames = () => [delta(99, ANSWER), block(100, ANSWER), result(101, ANSWER)];

  function liveStreamedTab() {
    const store = createChatStore();
    const a = store.getState().actions;
    a.applyTailEvents(SID, turnFrames());
    a.setTurns(SID, pageWithoutTheBlock());
    return modelOf(store);
  }
  function reloadStreamed(cached: TurnModel) {
    const store = createChatStore();
    const a = store.getState().actions;
    a.setTurns(SID, cached);
    a.applyTailEvents(SID, turnFrames());
    a.setTurns(SID, pageWithoutTheBlock());
    return modelOf(store);
  }

  it('holds the answer once live, after one reload and after two', () => {
    const live = liveStreamedTab();
    expect(copies(live.entries[`${MSG}_text`]?.text)).toBe(1);
    const afterOne = reloadStreamed(live);
    expect(copies(afterOne.entries[`${MSG}_text`]?.text)).toBe(1);
    const afterTwo = reloadStreamed(afterOne);
    expect(copies(afterTwo.entries[`${MSG}_text`]?.text)).toBe(1);
  });

  it('still folds a delta newer than what the handed-back entry holds', () => {
    const store = createChatStore();
    const a = store.getState().actions;
    a.setTurns(SID, liveStreamedTab());
    a.applyTailEvents(SID, [delta(102, ' More.')]);
    expect(modelOf(store).entries[`${MSG}_text`]?.text).toBe(ANSWER + ' More.');
  });
});

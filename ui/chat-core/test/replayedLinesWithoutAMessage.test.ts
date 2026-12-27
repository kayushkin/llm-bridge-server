// A cold open fetches the page, then the stream replays the running turn. What the
// page and the stream share about a message is its message id; a compaction, a run
// change, an error or a button carries none, so the replayed copy was added beside the
// page's. Measured 2026-12-27: one compaction, event 7918907, drawn twice at 11:18:52.
import { describe, expect, it } from 'vitest';
import { createChatStore } from '../src/store/ChatStore.js';
import type { WireEvent } from '../src/net/wireEvents.js';
import type { Entry, TurnModel } from '../src/net/types.js';

const SID = 'br_replayed_lines';
const TS = '2026-12-27T19:18:52+00:00';

function frame(eventId: number, type: string, data: Record<string, unknown>): WireEvent {
  return { id: String(eventId), type, data: { type, turn_id: 't1', timestamp: TS, ...data } };
}
const compaction = (eventId: number) => frame(eventId, 'system', { system: { subtype: 'compact_boundary' } });

function pageWith(line: Partial<Entry> & Pick<Entry, 'eventId' | 'kind'>): TurnModel {
  const id = `e_${line.eventId}`;
  const prompt = {
    id: 'e_1', turnId: 't1', role: 'user', kind: 'text', source: 'harness', eventId: 1, ts: TS,
    messageId: 'msg_prompt', text: 'Go ahead', duplicate: false, primary: true,
  } as Entry;
  const held = { id, turnId: 't1', role: 'system', source: 'harness', ts: TS, duplicate: false, primary: true, ...line } as Entry;
  return {
    sessionId: SID,
    turns: [{ id: 't1', role: 'user', ts: TS, entryIds: ['e_1', id] }],
    entries: { e_1: prompt, [id]: held },
    validator: { maxEventId: line.eventId, eventCount: 2, updatedAt: TS },
    more: false,
  };
}

function entriesAfterReplay(page: TurnModel, frames: WireEvent[]): Entry[] {
  const store = createChatStore();
  const { setTurns, applyTailEvents } = store.getState().actions;
  setTurns(SID, page);
  applyTailEvents(SID, frames);
  return Object.values(store.getState().turnsBySession.get(SID)!.entries).filter((entry) => entry.id !== 'e_1');
}

describe('a replayed line that carries no message id', () => {
  const compactionOnPage = () => pageWith({ eventId: 7, kind: 'system', subtype: 'compact_boundary' });

  it('is not added beside the page’s copy of the same event', () => {
    expect(entriesAfterReplay(compactionOnPage(), [compaction(7)]).map((entry) => entry.id)).toEqual(['e_7']);
  });

  it('is added when it is a second event of the same kind, even in the same second', () => {
    expect(entriesAfterReplay(compactionOnPage(), [compaction(7), compaction(8)])).toHaveLength(2);
  });

  it('covers an error, whose twin on the page also has no message', () => {
    const page = pageWith({ eventId: 9, kind: 'error', text: 'Overloaded' });
    expect(entriesAfterReplay(page, [frame(9, 'error', { error: { message: 'Overloaded' } })])).toHaveLength(1);
  });

  it('is added when the page’s event with that number is of another kind', () => {
    // A server older than the single session log numbered the stream and the page apart.
    expect(entriesAfterReplay(pageWith({ eventId: 7, kind: 'error', text: 'Overloaded' }), [compaction(7)])).toHaveLength(2);
  });
});

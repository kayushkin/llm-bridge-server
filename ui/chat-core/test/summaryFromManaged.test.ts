import { describe, expect, it } from 'vitest';
import { isHarnessSubagent } from '../src/store/sessionStates.js';
import { summaryFromManaged } from '../src/sync/sse.js';
import type { ManagedSessionWire } from '../src/net/wireEvents.js';

// The list stream's upsert is one of the four ways a summary row arrives. The
// summary page carries `spendUsd`; an upsert that dropped `spend_usd` would
// replace a row's spend with nothing every time the session moved.
describe('summaryFromManaged — spend', () => {
  it('keeps the session spend an upsert carries', () => {
    const summary = summaryFromManaged({ session_id: 'br_1234567890123456', spend_usd: 1.25 } as ManagedSessionWire);
    expect(summary.spendUsd).toBe(1.25);
  });

  it('leaves spend absent when the upsert has none, rather than writing zero', () => {
    const summary = summaryFromManaged({ session_id: 'br_1234567890123456' } as ManagedSessionWire);
    expect('spendUsd' in summary).toBe(false);
  });
});

describe('summaryFromManaged — who runs the session', () => {
  it('knows a subagent that runs inside its parent from the upsert alone', () => {
    const wire = { session_id: 'br_1234567890123456', controlled_by: 'harness' } as ManagedSessionWire;
    expect(isHarnessSubagent(summaryFromManaged(wire))).toBe(true);
  });

  it('takes no other session for one, nor a row that does not say', () => {
    for (const wire of [{ session_id: 'br_1' }, { session_id: 'br_1', controlled_by: 'bridge' }]) {
      expect(isHarnessSubagent(summaryFromManaged(wire as ManagedSessionWire))).toBe(false);
    }
    expect(isHarnessSubagent(undefined)).toBe(false);
  });
});

describe('summaryFromManaged — the character it speaks as', () => {
  it('carries the name, and leaves it absent when the server sent none', () => {
    const named = summaryFromManaged({ session_id: 'br_1', persona_name: 'Pebble' } as ManagedSessionWire);
    expect(named.personaName).toBe('Pebble');
    expect('personaName' in summaryFromManaged({ session_id: 'br_1' } as ManagedSessionWire)).toBe(false);
  });
});

import { describe, expect, it } from 'vitest';
import { ApiClient } from '../src/net/ApiClient.js';
import type { SessionRunChange } from '../src/net/types.js';
import type { WireEvent } from '../src/net/wireEvents.js';
import { applyEvent, initTailState } from '../src/reduce/TurnReducer.js';
import { createChatStore } from '../src/store/ChatStore.js';
import { changesWhatTheSessionRunsOn, handOffSession } from '../src/store/sessionHandoff.js';

const runChange: SessionRunChange = {
  from: { harness: 'codex', instance_id: 'inst_codex', machine_name: 'server', model: 'gpt-6-astra' },
  to: { harness: 'claude_code', instance_id: 'inst_claude', machine_name: 'laptop', model: 'claude-opus-4-6' },
  handoff_id: 'session_handoff_000001',
  cause: 'requested',
};

function systemEvent(id: number, subtype: string, change?: SessionRunChange): WireEvent {
  return {
    id: String(id),
    type: 'system',
    data: {
      event_id: id,
      timestamp: '2026-12-26T14:00:00-08:00',
      type: 'system',
      system: { subtype, message: 'Handed off.', ...(change ? { run_change: change } : {}) },
    },
  };
}

function sessionRecord(instance: string, harness: string, model: string): Record<string, unknown> {
  return {
    session_id: 'br_1',
    harness,
    instance_id: instance,
    state: 'idle',
    harness_config: { model },
  };
}

function apiAnswering(status: number, body: unknown, sent: unknown[] = []): ApiClient {
  const fetchFn = (async (url: string, init?: RequestInit) => {
    sent.push({ url, method: init?.method ?? 'GET', body: init?.body ? JSON.parse(String(init.body)) : undefined });
    return {
      ok: status < 300,
      status,
      statusText: '',
      json: async () => body,
      text: async () => JSON.stringify(body),
    } as Response;
  }) as unknown as typeof fetch;
  return new ApiClient({ fetch: fetchFn, basePath: '/api/bridge' });
}

describe('what a session runs on', () => {
  it('carries the change onto the system entry', () => {
    const state = applyEvent(initTailState('br_1'), systemEvent(1, 'session_handed_off', runChange));
    const entry = Object.values(state.model.entries)[0]!;
    expect(entry.subtype).toBe('session_handed_off');
    expect(entry.runChange).toEqual(runChange);
  });

  it('is out of date after a handoff or a model change, and not after a fork', () => {
    expect(changesWhatTheSessionRunsOn([systemEvent(1, 'session_handed_off', runChange)])).toBe(true);
    expect(changesWhatTheSessionRunsOn([systemEvent(1, 'session_model_changed', runChange)])).toBe(true);
    expect(changesWhatTheSessionRunsOn([systemEvent(1, 'session_forked', runChange)])).toBe(false);
    expect(changesWhatTheSessionRunsOn([systemEvent(1, 'compact_boundary')])).toBe(false);
  });
});

describe('handOffSession', () => {
  it('sends only what was asked for and puts the answered record in the store', async () => {
    const store = createChatStore();
    const sent: unknown[] = [];
    const api = apiAnswering(
      200,
      { session: sessionRecord('inst_claude', 'claude_code', 'claude-opus-4-6'), resend_error: 'over budget' },
      sent,
    );
    const answer = await handOffSession({ store, api }, 'br_1', { instanceId: 'inst_claude', resendUnansweredMessage: true });
    expect(sent).toEqual([
      {
        url: '/api/bridge/sessions/br_1/handoff',
        method: 'POST',
        body: { instance_id: 'inst_claude', resend_unanswered_message: true },
      },
    ]);
    expect(answer.resendError).toBe('over budget');
    const detail = store.getState().sessionDetail.get('br_1')!;
    expect(detail.summary.instanceId).toBe('inst_claude');
    expect(detail.summary.harness).toBe('claude_code');
    expect(detail.harnessConfig?.model).toBe('claude-opus-4-6');
  });

  it('throws the server\'s reason and changes nothing when it is refused', async () => {
    const store = createChatStore();
    const api = apiAnswering(409, { error: 'session_busy', message: 'the session is working' });
    await expect(handOffSession({ store, api }, 'br_1', { instanceId: 'inst_claude' })).rejects.toThrow(/session is working/);
    expect(store.getState().sessionDetail.has('br_1')).toBe(false);
  });
});

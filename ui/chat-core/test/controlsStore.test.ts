import { describe, expect, it } from 'vitest';
import { createChatStore } from '../src/store/ChatStore.js';
import { pendingSessionConfig } from '../src/store/pendingConfig.js';
import type { HarnessMeta, ModelOption } from '../src/net/types.js';
import { REGISTRY_FRESH_FOR_MS, registryIsStale } from '../src/store/selectors.js';

describe('openPending — carries the pre-start model/effort', () => {
  it('stores model + effort on the pending pane (0 network until first send)', () => {
    const store = createChatStore();
    store.getState().actions.openPending({ instanceId: 'inst1', harness: 'codex', model: 'gpt-5', effort: 'high' });
    const pending = store.getState().pending;
    expect(pending?.instanceId).toBe('inst1');
    expect(pending?.harness).toBe('codex');
    expect(pending?.model).toBe('gpt-5');
    expect(pending?.effort).toBe('high');
  });

  it('stores persistent mode, and the config call after the create carries it', () => {
    const { actions } = createChatStore().getState();
    const pending = actions.openPending({ harness: 'codex', model: 'gpt-6.3-astra', persistent: true });
    expect(pendingSessionConfig(pending)).toEqual({ model: 'gpt-6.3-astra', persistent: true });
    const off = actions.patchPending({ persistent: false });
    expect(off && 'persistent' in off).toBe(false);
    expect(pendingSessionConfig(actions.patchPending({ persistent: true }))).toEqual({ model: 'gpt-6.3-astra', persistent: true });
    // Another setting leaves it alone.
    expect(actions.patchPending({ effort: 'high' })?.persistent).toBe(true);
  });

  it('stores a speed, and an empty one is standard and says nothing', () => {
    const { actions } = createChatStore().getState();
    const pending = actions.openPending({ harness: 'codex', serviceTier: 'priority' });
    expect(pendingSessionConfig(pending)).toEqual({ serviceTier: 'priority' });
    expect(pendingSessionConfig(actions.patchPending({ serviceTier: '' }))).toBeNull();
    expect(pendingSessionConfig(actions.patchPending({ serviceTier: 'priority' }))).toEqual({ serviceTier: 'priority' });
  });

  it('omits model/effort when not chosen', () => {
    const store = createChatStore();
    store.getState().actions.openPending({ harness: 'claudecode' });
    const pending = store.getState().pending;
    expect(pending?.harness).toBe('claudecode');
    expect(pending?.model).toBeUndefined();
    expect(pending?.effort).toBeUndefined();
  });
});

describe('harness / model registry actions', () => {
  it('start as null (not fetched) and cache on set', () => {
    const store = createChatStore();
    expect(store.getState().harnesses).toBeNull();
    expect(store.getState().models).toBeNull();

    const harnesses: HarnessMeta[] = [
      { name: 'codex', label: 'Codex', emoji: '🧠', available: true, capabilities: ['model'], pty: true },
    ];
    const models: ModelOption[] = [
      { value: 'gpt-5', label: 'GPT-5', provider: 'openai', shortName: 'gpt-5' },
    ];

    store.getState().actions.setHarnessesLoading(true);
    expect(store.getState().harnessesLoading).toBe(true);
    store.getState().actions.setHarnesses(harnesses);
    expect(store.getState().harnesses).toEqual(harnesses);
    expect(registryIsStale(store.getState().harnessesReadAt, Date.now())).toBe(false);
    expect(store.getState().harnessesLoading).toBe(false);

    store.getState().actions.setModelsLoading(true);
    expect(store.getState().modelsLoading).toBe(true);
    store.getState().actions.setModels(models);
    expect(store.getState().models).toEqual(models);
    expect(store.getState().modelsLoading).toBe(false);
    expect(registryIsStale(store.getState().modelsReadAt, Date.now())).toBe(false);
  });

  it('are due to be read when never read and an hour after they were', () => {
    expect(registryIsStale(null, 0)).toBe(true);
    expect(registryIsStale(1_000, 1_000 + REGISTRY_FRESH_FOR_MS - 1)).toBe(false);
    expect(registryIsStale(1_000, 1_000 + REGISTRY_FRESH_FOR_MS)).toBe(true);
  });
});

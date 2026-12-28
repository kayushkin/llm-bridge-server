import { createElement } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it } from 'vitest';
import { ApiClient } from '../src/net/ApiClient.js';
import { ChatContext } from '../src/react/context.js';
import { useComposer } from '../src/react/hooks.js';
import { createChatStore } from '../src/store/ChatStore.js';

/** `useComposer` for one session, over a server that answers a send with `status`. */
function composerFor(status: number, draft: string) {
  const store = createChatStore({ draftStorage: null, filterStorage: null });
  store.getState().actions.setDraft('br_1', draft);
  const fetchFn = (async () => ({
    ok: status < 300,
    status,
    statusText: '',
    json: async () => ({ status: 'sent', message_id: 'msg_1' }),
    text: async () => 'the session is gone',
  })) as unknown as typeof fetch;
  const api = new ApiClient({ fetch: fetchFn, basePath: '/api/bridge' });
  let composer: ReturnType<typeof useComposer> | undefined;
  function Caller() {
    composer = useComposer('br_1');
    return null;
  }
  renderToStaticMarkup(createElement(ChatContext.Provider, { value: { store, api } as never }, createElement(Caller)));
  return { composer: composer!, draftNow: () => store.getState().drafts.get('br_1') ?? '' };
}

describe('what a send does to the message box', () => {
  it('empties it, unless the text came from elsewhere', async () => {
    const typed = composerFor(200, 'half a thought');
    expect(await typed.composer.send('half a thought')).toBeNull();
    expect(typed.draftNow()).toBe('');

    const spoken = composerFor(200, 'half a thought');
    expect(await spoken.composer.send('said aloud', { keepDraft: true })).toBeNull();
    expect(spoken.draftNow()).toBe('half a thought');
  });

  it('answers with the refusal, and puts the text in an empty box only', async () => {
    const empty = composerFor(404, '');
    expect(await empty.composer.send('said aloud', { keepDraft: true })).toContain('the session is gone');
    expect(empty.draftNow()).toBe('said aloud');

    const inUse = composerFor(404, 'half a thought');
    await inUse.composer.send('said aloud', { keepDraft: true });
    expect(inUse.draftNow()).toBe('half a thought');
  });
});

import { useCallback, useEffect, useState } from 'react';
import { useChatContext } from './context.js';
import type { LooseEnd } from '../net/sessionBriefs.js';
import { announceSessionBriefsChanged, subscribeToSessionBriefChanges } from '../store/sessionBriefChanges.js';

/** What a surface listing every chat's open loose ends knows at any moment. */
export interface OpenLooseEndsState {
  /** Every chat's open loose ends, oldest first. Empty while loading and on a
   *  server with no loose ends route. */
  looseEnds: LooseEnd[];
  /** False once the server answered 404: it has no loose ends route. */
  available: boolean;
  loading: boolean;
  error: string | null;
  reload: () => void;
  /** Answer a loose end: sent to its session as a message quoting it. */
  answerLooseEnd: (looseEnd: LooseEnd, text: string) => Promise<void>;
  /** Close a loose end without an answer. */
  dismissLooseEnd: (looseEnd: LooseEnd) => Promise<void>;
}

/**
 * Every chat's open loose ends, without the briefs they hang on. Re-reads when
 * `useSessionBriefs` does: on the `session_brief` frame, on every local answer
 * or dismissal, and when the page comes back into view. No timer.
 *
 * For a surface that is always on screen, like the sidebar's count. A surface
 * that draws the briefs too has the loose ends on them already.
 */
export function useOpenLooseEnds(): OpenLooseEndsState {
  const { api } = useChatContext();
  const [looseEnds, setLooseEnds] = useState<LooseEnd[]>([]);
  const [available, setAvailable] = useState(true);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [reloadToken, setReloadToken] = useState(0);

  const reload = useCallback(() => setReloadToken((token) => token + 1), []);

  useEffect(() => subscribeToSessionBriefChanges(reload), [reload]);

  useEffect(() => {
    if (typeof document === 'undefined') return undefined;
    const onReturn = () => {
      if (document.visibilityState !== 'hidden') reload();
    };
    document.addEventListener('visibilitychange', onReturn);
    return () => document.removeEventListener('visibilitychange', onReturn);
  }, [reload]);

  useEffect(() => {
    let live = true;
    setLoading(true);
    api
      .getOpenLooseEnds()
      .then((answer) => {
        if (!live) return;
        setAvailable(answer !== null);
        setLooseEnds(answer ?? []);
        setError(null);
      })
      .catch((e: unknown) => {
        if (live) setError(e instanceof Error ? e.message : String(e));
      })
      .finally(() => {
        if (live) setLoading(false);
      });
    return () => {
      live = false;
    };
  }, [api, reloadToken]);

  const answerLooseEnd = useCallback(
    async (looseEnd: LooseEnd, text: string) => {
      await api.answerLooseEnd(looseEnd.sessionId, looseEnd.id, text);
      announceSessionBriefsChanged();
    },
    [api],
  );
  const dismissLooseEnd = useCallback(
    async (looseEnd: LooseEnd) => {
      await api.dismissLooseEnd(looseEnd.sessionId, looseEnd.id);
      announceSessionBriefsChanged();
    },
    [api],
  );

  return { looseEnds, available, loading, error, reload, answerLooseEnd, dismissLooseEnd };
}

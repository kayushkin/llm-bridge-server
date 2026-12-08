import { useEffect, useState, type JSX } from 'react';
import { useNavigate } from 'react-router-dom';
import { useBridgeConfig } from '../../context';
import type { FetchFn } from '../../types';
import { parseEmailLocator } from '../../kanbanAxes';
import type { MailMessage } from '../../types-mailstack';
import { RefRow, idTail, timeAgo } from './RefChip';
import { ReferenceChip } from './ReferenceChip';

/**
 * A reference chip for one email, named by its mailstack locator
 * (`<account_id>:<provider message id>`, the ref an `email` card link and a
 * ticket's source carry). The chip shows the message's subject; the panel
 * shows sender, date and snippet, and Open goes to the message on the host's
 * mail page.
 *
 * Unlike {@link RefChip} this reads the bridge config, not the chat context,
 * because mailstack is reached through the host's `mailBasePath`. A host that
 * carries no mail gets the locator as a chip with nothing to load.
 *
 * mailstack fetches each message from its provider live, so a chip loads its
 * message once per page load and every chip for the same locator shares that
 * one request.
 */
export function EmailRefChip({ locator, className }: { locator: string; className?: string }): JSX.Element {
  const { fetch: fetchFn, mailBasePath, mailPagePath } = useBridgeConfig();
  const navigate = useNavigate();
  const parsed = parseEmailLocator(locator);
  const [message, setMessage] = useState<MailMessage | null>(null);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    if (!parsed || !mailBasePath) return;
    let canceled = false;
    loadMessage(fetchFn, mailBasePath, locator).then(
      (loaded) => { if (!canceled) setMessage(loaded); },
      (failure: unknown) => { if (!canceled) setError(String(failure)); },
    );
    return () => { canceled = true; };
    // parsed is derived from locator, so locator is the dependency.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [fetchFn, mailBasePath, locator]);

  const subject = message?.meta?.subject;
  const label = subject || (parsed ? idTail(parsed.messageID) : locator);
  const sender = message?.meta?.from?.name || message?.meta?.from?.email;
  const sent = message?.meta?.date ? timeAgo(message.meta.date) : '';
  const mailPage = parsed && mailPagePath
    ? `${mailPagePath}?account=${encodeURIComponent(parsed.accountID)}&message=${encodeURIComponent(parsed.messageID)}`
    : '';

  return (
    <ReferenceChip
      refId={locator}
      kind="email"
      typeName="Email"
      glyph={error ? '⚠' : '✉'}
      label={label}
      // A message that would not load says so on the chip itself, so a table
      // of chips shows which failed without opening each one.
      note={error ? 'couldn’t load' : undefined}
      appearance={error ? 'failed' : 'record'}
      open={mailPage ? { onOpen: () => navigate(mailPage), href: mailPage, label: 'Open in Mail' } : null}
      className={`ref-chip-email${className ? ` ${className}` : ''}`}
      panelLabel="email details"
      peek={{
        status: [sender, sent].filter(Boolean).join(' · ') || undefined,
        content: message?.meta?.snippet || undefined,
      }}
    >
      {!parsed && <div className="ref-chip-panel-error">Not a mailstack locator: {locator}</div>}
      {parsed && !mailBasePath && <div className="ref-chip-panel-error">This host carries no mail service.</div>}
      {parsed && mailBasePath && !message && !error && <div className="ref-chip-panel-loading bc-delayed-loading-message">Loading email…</div>}
      {/* Reported rather than hidden: a message can be gone upstream, or its
          account can have lost its credentials, and a chip that quietly
          shows an id would read as "this email has no subject". */}
      {error && <div className="ref-chip-panel-error">Couldn’t load email: {error}</div>}
      {message && <div className="ref-chip-panel-title">{subject || '(no subject)'}</div>}
      {sender && <RefRow label="From" value={sender} />}
      {sent && <RefRow label="Sent" value={sent} />}
      {parsed && <RefRow label="Account" value={parsed.accountID} />}
      {message?.meta?.snippet && <div className="ref-chip-item-body">{message.meta.snippet}</div>}
    </ReferenceChip>
  );
}

/** One request per locator per page load, shared by every chip that names it.
 *  A failure is dropped from the cache so the next mount asks again. */
const messagesByLocator = new Map<string, Promise<MailMessage>>();

function loadMessage(fetchFn: FetchFn, mailBasePath: string, locator: string): Promise<MailMessage> {
  const key = `${mailBasePath}|${locator}`;
  const cached = messagesByLocator.get(key);
  if (cached) return cached;
  const parsed = parseEmailLocator(locator);
  if (!parsed) return Promise.reject(new Error(`not a mailstack locator: ${locator}`));
  const request = (async () => {
    const res = await fetchFn(
      `${mailBasePath}/messages/${encodeURIComponent(parsed.messageID)}?account=${encodeURIComponent(parsed.accountID)}`,
    );
    const body = await res.json().catch(() => null);
    if (!res.ok) throw new Error(body?.error ? `HTTP ${res.status}: ${body.error}` : `HTTP ${res.status}`);
    return body as MailMessage;
  })();
  messagesByLocator.set(key, request);
  request.catch(() => messagesByLocator.delete(key));
  return request;
}

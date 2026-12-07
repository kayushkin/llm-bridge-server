import { useContext, useEffect, useState, type JSX, type ReactNode } from 'react';
import type { RefKind } from '@kayushkin/chat-core';
import type { ManagedSessionDetail, SignalRequest, TurnModel } from '@kayushkin/chat-core';
import type { NoteOrIssue } from '@kayushkin/chat-core';
import type { ResolvedRefMatch } from '@kayushkin/chat-core';
import type { Project } from '@kayushkin/project-store-types';
import type { Repo as RepoStoreRepo } from '@kayushkin/repo-store-types';
import type { LoggedMessage } from '@kayushkin/multichat-types';
import { messageChipLabel, messageConversationHref, messageOfAnswer } from '../../messageRefs';
import { GenericReferenceChip, RefusedReferenceChip } from './GenericReferenceChip';
import { PredictionReferenceChip } from './PredictionReferenceChip';
import { PrincipalReferenceChip } from './PrincipalReferenceChip';
import { SchedulerJobReferenceChip } from './SchedulerJobReferenceChip';
import { BridgeContext, useBridgeConfig } from '../../context';
import { githubCommitUrl, shortSha, workGraphChatHref, type WorkGraphCommitAnswer } from '../../workGraph';
import {
  isSessionAwaitingOperator,
  loadSessionRefDetail,
  useResolvedRef,
  useSessionRefDetail,
  useSessionRefTranscript,
  REF_TRANSCRIPT_TURNS,
} from '@kayushkin/chat-core';
import { SignalRequestList } from './SessionSignals';
import { SessionChipOpenQuestions } from './SessionChipOpenQuestions';
import { useOpenSignalRequestsOfSession } from './sessionsWithOpenQuestion';
import { SessionActionInText } from './SessionActions';
import { FileRefChip } from './FileRefChip';
import { SessionFileChip, useSessionFileShown } from './SessionFileChip';
import {
  RefChipServerContext,
  refChipRoute,
  sessionLookupWasNotFound,
  useOpenConnectedServerSession,
  useRefChipServer,
} from './refChipServer';
import { OnConnectedServer, useOptionalConnectedServers } from './ConnectedServers';
import { connectionOfServerId } from '../../serverListings';
import { ReferenceChip, type ReferenceChipOpenTarget } from './ReferenceChip';
import { ReferenceChipIcon } from './ReferenceChipIcons';
import { referencePeekExcerpt, referenceTypeName, shownReferenceId } from '../../referenceChips';
import { commitChipState, commitDeployText, noteOrTodoChipState, sessionChipState } from '../../referenceChipStates';
import { useLatestDeployOfRepo } from '../../useLatestDeployments';

// The panel a chip opens lives in anchoredPanel.tsx; these names are kept here
// because hosts and this library's other chips import them from this file.
export { AnchoredPanel, useAnchoredPanel } from './anchoredPanel';

/** Props for the {@link RefChip} renderer. When used as a ReactMarkdown custom
 *  component the mdast hProperties (`kind` / `refId`) arrive as props; rehype may
 *  lowercase the attribute, so `refid` is accepted too. Extra props are ignored. */
export interface RefChipProps {
  kind?: RefKind | string;
  refId?: string;
  /** Lowercased alias react-markdown/rehype may pass instead of `refId`. */
  refid?: string;
  className?: string;
  children?: ReactNode;
  /**
   * Navigate to the referenced thing — for a session, open its chat.
   *
   * The chip BODY never calls this: for every kind it opens the detail panel,
   * which is the common "what is this?" glance. Navigation is the deliberate
   * act, so it lives on the ↗ button beside a session chip and on the panel's
   * "Open session" button — both rendered only when this handler exists, so an
   * affordance never points nowhere. Noteboard kinds never invoke it at all
   * (nothing on this fleet deep-links to one item); the previous arrangement
   * called it for every kind and dash answered only `session`, which left todo
   * chips announcing themselves as buttons and doing nothing.
   */
  onActivate?: (kind: string, refId: string) => void;
  /** The `server_…` id of the server the record is on, when the text wrote
   *  `<id>@<server_id>`; rehype may lowercase it to `serverid`. */
  serverId?: string;
  serverid?: string;
  [key: string]: unknown;
}

/**
 * A reference chip: a bare session id or a cue-prefixed noteboard uuid, found in
 * message text by `remarkRefChips` and rendered here as a labeled chip with a
 * detail panel.
 *
 * Wire it into ReactMarkdown as the `ref-chip` component alongside
 * `remarkRefChips`:
 *
 *   <ReactMarkdown
 *     remarkPlugins={[remarkRefChips]}
 *     components={{ 'ref-chip': RefChip }}
 *   >{text}</ReactMarkdown>
 *
 * ⚠️ This component reads from `ChatProvider`'s context (it resolves the id
 * against llm-bridge or reference-store), so it must be mounted inside one. It
 * used to be a pure `<span>` that could stand alone; it is not anymore.
 *
 * Every record chip is drawn through `ReferenceChip` (ReferenceChip.tsx): the
 * pill, the state word, the hover peek and the panel's top strip are its, and
 * each chip here supplies only what its kind of record knows. Every element
 * carries a stable, unhashed class name (`ref-chip-*`) and `data-*`
 * attributes; the rules are in styles.css and, for the zine skin, zine.css.
 */
export function RefChip(props: RefChipProps): JSX.Element {
  const kind = String(props.kind ?? 'session');
  const refId = String(props.refId ?? props.refid ?? '');
  const server = useRefChipServer();

  // A malformed node with no id resolves to nothing; render the raw text rather
  // than an empty chip so the message loses no content.
  if (!refId) return <>{String(props.children ?? '')}</>;

  // `<id>@<server_id>`: drawn against the server that holds it.
  const serverId = String(props.serverId ?? props.serverid ?? '');
  if (serverId) {
    return <ServerQualifiedRefChip refId={refId} kind={kind} serverId={serverId} className={props.className} onActivate={props.onActivate} />;
  }

  // Inside a connected server's thread the id is that server's: never look it
  // up here (refChipServer.ts says why).
  const route = refChipRoute(kind, server);
  if (server && route === 'remote-lookup') {
    return <RemoteLookupRefChip refId={refId} kind={kind} serverName={server.serverName} className={props.className} />;
  }
  if (server && route === 'remote-neutral') {
    return <RemoteRefChip refId={refId} kind={kind} serverName={server.serverName} />;
  }
  if (server && route === 'remote-session') {
    const openSession = server.openSession;
    return (
      <SessionRefChip
        refId={refId}
        className={props.className}
        serverName={server.serverName}
        onActivate={openSession ? (_kind, sessionId) => openSession(sessionId) : props.onActivate}
      />
    );
  }

  if (kind === 'session') {
    return (
      <SessionRefChip refId={refId} className={props.className} onActivate={props.onActivate} />
    );
  }
  if (kind === 'file') {
    // A code span naming a file; plain code unless the session's tools named it.
    return <FileRefChip mentionText={refId} className={props.className} />;
  }
  if (kind === 'action') {
    // A button this session's agent offered and placed here by writing its id.
    return <SessionActionInText actionId={refId} />;
  }
  if (kind === 'registered') {
    // The session's own shared-file ids are registered patterns too (TurnList adds
    // them); one of those draws as the file's chip, anything else goes to the resolver.
    return <RegisteredRefChip refId={refId} className={props.className} onActivate={props.onActivate} />;
  }
  if (kind === 'uuid') {
    // A bare uuid, or an id of a type the resolver registered (`project_000001`):
    // either way the resolver says what it names.
    return (
      <UnclassifiedRefChip refId={refId} className={props.className} onActivate={props.onActivate} />
    );
  }
  // A cue word before the id (`todo <uuid>`, `[note:<uuid>]`) says what the
  // writer took it for. reference-store still does the looking up, since it is
  // what knows which store holds an id; the word only names a miss.
  return (
    <UnclassifiedRefChip refId={refId} claimedKind={kind} className={props.className} onActivate={props.onActivate} />
  );
}

function RegisteredRefChip({
  refId,
  className,
  onActivate,
}: {
  refId: string;
  className?: string;
  onActivate?: (kind: string, refId: string) => void;
}): JSX.Element {
  // A file shared into the session on screen: its own chip, with the file's name
  // beside the id that was written.
  const shown = useSessionFileShown(refId);
  if (shown) {
    return <SessionFileChip file={shown.file} personName={shown.personName} label={shown.file.filename} className={className} />;
  }
  return <UnclassifiedRefChip refId={refId} className={className} onActivate={onActivate} />;
}

/** `s` cut to `n` characters. No chip cuts a record's name with this any
 *  more: a name is shown whole and wraps. It stays for a host's own short
 *  labels, such as a long address in a panel row. */
export function truncate(s: string, n = 28): string {
  return s.length > n ? `${s.slice(0, n - 1)}…` : s;
}

/** Last `n` characters of an id, for a chip whose target has no name yet. */
export function idTail(id: string, n = 12): string {
  return id.length > n ? `…${id.slice(-n)}` : id;
}

/** Relative time, for rows where "how long ago" is the question. Falls back to
 *  the raw string when the timestamp does not parse — never to "now", which
 *  would be a fabricated answer. */
export function timeAgo(iso: string): string {
  const then = Date.parse(iso);
  if (Number.isNaN(then)) return iso;
  const seconds = Math.round((Date.now() - then) / 1000);
  const future = seconds < 0;
  const abs = Math.abs(seconds);
  const [value, unit] =
    abs < 60
      ? [abs, 'second']
      : abs < 3600
        ? [Math.round(abs / 60), 'minute']
        : abs < 86400
          ? [Math.round(abs / 3600), 'hour']
          : [Math.round(abs / 86400), 'day'];
  const plural = value === 1 ? '' : 's';
  return future ? `in ${value} ${unit}${plural}` : `${value} ${unit}${plural} ago`;
}

function formatUsd(usd: number): string {
  return usd < 0.01 && usd > 0 ? `<$0.01` : `$${usd.toFixed(2)}`;
}

/**
 * The chip's emoji, categorizing a session the way the filter bar does: by
 * stored `type`, refined with `purpose` and the id prefix — herald and
 * autoworker are purposes of an autonomous session, not distinct types.
 * `external` means the session ran outside the bridge and was imported by
 * scanning harness history, so nobody declared a purpose and it must not read
 * as a human chat.
 */
function sessionEmoji(type: string, purpose: string, sessionId: string): string {
  if (type === 'herald' || purpose === 'herald' || sessionId.startsWith('herald-')) return '📣';
  if (purpose === 'autoworker' || sessionId.startsWith('autoworker-')) return '🤖';
  if (type === 'interactive') return '💬';
  if (type === 'system') return '⚙️';
  if (type === 'autonomous') return '🛠️';
  if (type === 'external') return '📥';
  return '🔗';
}

/** The "needs a human" states, badged so a waiting question stands out — only on a
 *  session the operator is to answer (`isSessionAwaitingOperator`). A background
 *  session in the same state shows the state with no badge. */
const STATE_BADGES: ReadonlyMap<string, string> = new Map([
  ['awaiting_user', 'question'],
  ['awaiting_permission', 'approval'],
]);

// ---------------------------------------------------------------------------
// Session chip
// ---------------------------------------------------------------------------

function SessionRefChip({
  refId,
  className,
  onActivate,
  pageHref,
  serverName,
}: {
  refId: string;
  className?: string;
  onActivate?: (kind: string, refId: string) => void;
  /** The session's page as reference-store gave it, for a chip drawn where
   *  nothing wired `onActivate` (a note's page, a panel row). */
  pageHref?: string;
  /** Set when the session lives on a connected server: the chip says so. */
  serverName?: string;
}): JSX.Element {
  const { data, error, loading } = useSessionRefDetail(refId);
  // A session id this server does not have may be one of a connected server's,
  // written into this server's thread (an agent here reporting on the laptop,
  // say). Session ids are minted from the clock, not counted, so looking the
  // same id up on the connected servers cannot land on a different session.
  if (!serverName && sessionLookupWasNotFound(error)) {
    return <SessionOnConnectedServer refId={refId} className={className} />;
  }
  return (
    <SessionRefChipBody
      refId={refId}
      className={className}
      onActivate={onActivate}
      pageHref={pageHref}
      serverName={serverName}
      detail={{ data, error, loading }}
    />
  );
}

/** A session id this server answered 404 for: ask each connected server that
 *  can be read now, in the order the sidebar lists them, and draw the chip
 *  against the first that has it. With none, the chip stays as this server
 *  drew it — a session it could not find. */
function SessionOnConnectedServer({ refId, className }: { refId: string; className?: string }): JSX.Element {
  const servers = useOptionalConnectedServers();
  const openConnectedServerSession = useOpenConnectedServerSession();
  const [found, setFound] = useState<{ connectionId: string; serverName: string } | null>(null);
  const [searched, setSearched] = useState(false);
  const candidates = servers
    ? servers.servers.filter((folder) => folder.blockedReason === null && servers.storeOf(folder.connectionId))
    : [];
  const candidateKey = candidates.map((folder) => folder.connectionId).join(' ');

  useEffect(() => {
    if (!servers) { setSearched(true); return; }
    let live = true;
    setFound(null);
    setSearched(false);
    void (async () => {
      for (const folder of candidates) {
        const store = servers.storeOf(folder.connectionId);
        if (!store) continue;
        try {
          await loadSessionRefDetail(store.api, refId);
          if (live) setFound({ connectionId: folder.connectionId, serverName: folder.label });
          return;
        } catch {
          // Not on that server, or it could not answer: try the next one.
        }
      }
      if (live) setSearched(true);
    })();
    return () => { live = false; };
    // The candidates are named by `candidateKey`; their store objects are read
    // through `servers` when the search runs.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [refId, candidateKey]);

  if (found) {
    const openSession = openConnectedServerSession
      ? (sessionId: string) => openConnectedServerSession({ connectionId: found.connectionId, sessionId })
      : undefined;
    return (
      <OnConnectedServer connectionId={found.connectionId}>
        <RefChipServerContext.Provider value={{ connectionId: found.connectionId, serverName: found.serverName, openSession }}>
          <SessionRefChip
            refId={refId}
            className={className}
            serverName={found.serverName}
            onActivate={openSession ? (_kind, sessionId) => openSession(sessionId) : undefined}
          />
        </RefChipServerContext.Provider>
      </OnConnectedServer>
    );
  }
  return (
    <SessionRefChipBody
      refId={refId}
      className={className}
      detail={{
        data: null,
        error: searched ? 'this server has no such session, and no connected server has it either' : null,
        loading: !searched,
      }}
    />
  );
}

/** A record id in a connected server's transcript, looked up by that
 *  server's reference-store: this chip is mounted under that server's store,
 *  so the lookup goes through its gateway. A server that cannot answer — one
 *  with no reference-store yet, or a person it does not let read it — leaves
 *  the neutral chip, which says where the id is from. */
function RemoteLookupRefChip({ refId, kind, serverName, className }: { refId: string; kind: string; serverName: string; className?: string }): JSX.Element {
  const { data: matches, error, loading } = useResolvedRef(refId);
  if (loading || error || !matches || matches.length === 0) {
    return <RemoteRefChip refId={refId} kind={kind} serverName={serverName} />;
  }
  return <UnclassifiedRefChip refId={refId} className={className} />;
}

/** `<id>@<server_id>`: a record on the server whose own id the text names.
 *  This server's own id draws the plain chip; a connected server's draws under
 *  that server's store, as in its own thread; a server this one is not
 *  connected to, or cannot read now, draws the neutral chip with its id. */
function ServerQualifiedRefChip({
  refId,
  kind,
  serverId,
  className,
  onActivate,
}: {
  refId: string;
  kind: string;
  serverId: string;
  className?: string;
  onActivate?: (kind: string, refId: string) => void;
}): JSX.Element {
  const servers = useOptionalConnectedServers();
  const openConnectedServerSession = useOpenConnectedServerSession();
  if (servers?.thisServerId === serverId) {
    return <RefChip kind={kind} refId={refId} className={className} onActivate={onActivate} />;
  }
  const connection = servers ? connectionOfServerId(servers.servers, serverId) : null;
  if (!servers || !connection || connection.blockedReason !== null || !servers.storeOf(connection.connectionId)) {
    const why = connection?.blockedReason ?? `this server is not connected to ${serverId}`;
    return <RecordOnAnotherServerChip refId={refId} kind={kind} serverName={connection?.label ?? serverId} why={why} />;
  }
  const openSession = openConnectedServerSession
    ? (sessionId: string) => openConnectedServerSession({ connectionId: connection.connectionId, sessionId })
    : undefined;
  return (
    <OnConnectedServer connectionId={connection.connectionId}>
      <RefChipServerContext.Provider value={{ connectionId: connection.connectionId, serverName: connection.label, openSession }}>
        <RefChip kind={kind} refId={refId} className={className} />
      </RefChipServerContext.Provider>
    </OnConnectedServer>
  );
}

/** An id from a connected server's transcript that this server has no way to
 *  look up: it says what it is and where it is from, and opens nothing. Drawn
 *  muted and dashed so it never passes for one of this server's records. */
function RemoteRefChip({ refId, kind, serverName }: { refId: string; kind: string; serverName: string }): JSX.Element {
  return <RecordOnAnotherServerChip refId={refId} kind={kind} serverName={serverName} why="this server cannot look it up" />;
}

/** The neutral chip of an id that belongs to another server and cannot be
 *  drawn from here: the id, that server's name, and in the panel why. */
function RecordOnAnotherServerChip({
  refId,
  kind,
  serverName,
  why,
}: {
  refId: string;
  kind: string;
  serverName: string;
  why: string;
}): JSX.Element {
  return (
    <ReferenceChip
      refId={refId}
      kind={kind}
      typeName="On another server"
      glyph={<ReferenceChipIcon name="server" />}
      label={shownReferenceId(refId)}
      serverName={serverName}
      appearance="unreachable"
      className="ref-chip-remote"
      panelLabel="A record on another server"
      peek={{ status: `On ${serverName}: ${why}.` }}
    >
      <div className="ref-chip-panel-note">
        This id is from {serverName}: {why}.
      </div>
    </ReferenceChip>
  );
}

function SessionRefChipBody({
  refId,
  className,
  onActivate,
  pageHref,
  serverName,
  detail,
}: {
  refId: string;
  className?: string;
  onActivate?: (kind: string, refId: string) => void;
  pageHref?: string;
  serverName?: string;
  detail: { data: ManagedSessionDetail | null; error: string | null; loading: boolean };
}): JSX.Element {
  const { data, error, loading } = detail;
  // The one cross-session /signals read every chip and the sidebar share, not a
  // read per chip: see `useOpenSignalRequestsOfSession`.
  const openSignals = useOpenSignalRequestsOfSession(refId);
  const [answerFormOpen, setAnswerFormOpen] = useState(false);
  const hasOpenQuestion = openSignals.questionRequests.length > 0;

  const summary = data?.summary;
  const emoji = summary ? sessionEmoji(summary.type, summary.purpose, refId) : '💬';
  // Working, idle and done are told by the panel, not the chip: only a session
  // that failed or waits on the reader gets a word.
  const state = sessionChipState({
    state: summary?.state ?? '',
    hasOpenQuestion,
    awaitingOperator: summary ? isSessionAwaitingOperator(summary) : false,
  });

  // Clicking the chip pins its panel; opening the chat is the deliberate act,
  // on the panel's Open chat and the O key, which use the handler a chat wires
  // when there is one. The session's page, for a middle click or a chip with no handler: the
  // one reference-store named, else the chat's `?session=` address. Never for
  // a connected server's session, since `?session=` names one of this
  // server's.
  const chatRoute = useContext(BridgeContext)?.routes.chat ?? '';
  const sessionPage = serverName
    ? ''
    : pageHref || (chatRoute ? `${chatRoute}?session=${encodeURIComponent(refId)}` : '');
  const openTarget: ReferenceChipOpenTarget | null = onActivate
    ? { onOpen: () => onActivate('session', refId), href: sessionPage || undefined, label: 'Open chat' }
    : sessionPage
      ? { href: sessionPage, label: 'Open chat' }
      : null;

  // A session with an open question says "waiting on you" on the chip and puts
  // its question in the text right after it (`SessionChipOpenQuestions`),
  // answerable there. The chip and that text are siblings, not one element, so
  // the panel still anchors to the chip alone.
  return (
    <>
      <ReferenceChip
        refId={refId}
        kind="session"
        typeName="Session"
        glyph={emoji}
        label={summary?.displayName || refId}
        note={error ? 'couldn’t load' : undefined}
        appearance={error ? 'failed' : 'record'}
        state={state}
        serverName={serverName}
        open={openTarget}
        className={`ref-chip-session${hasOpenQuestion ? ' ref-chip-has-question' : ''}${className ? ` ${className}` : ''}`}
        peek={summary ? { status: sessionPeekStatus(summary) } : undefined}
        panelLabel="Session details"
      >
        {loading && <div className="ref-chip-panel-loading">Loading session…</div>}
        {error && <div className="ref-chip-panel-error">Couldn’t load session: {error}</div>}
        {data && (
          <SessionRefPanel
            detail={data}
            refId={refId}
            hasOpenQuestion={hasOpenQuestion}
            panelRequests={openSignals.panelRequests}
            onSignalsResolved={openSignals.reload}
          />
        )}
      </ReferenceChip>
      {/* Said, not swallowed: without the read nothing here can say whether the
          session is waiting on you, and drawing a plain chip would say it is not. */}
      {openSignals.error !== null && (
        <span
          className="ref-chip-open-questions-error"
          title={`Couldn’t check this session for open questions: ${openSignals.error}`}
        >
          (couldn’t check for questions)
        </span>
      )}
      <SessionChipOpenQuestions
        sessionId={refId}
        questionRequests={openSignals.questionRequests}
        answerFormOpen={answerFormOpen}
        onToggleAnswerForm={() => setAnswerFormOpen((wasOpen) => !wasOpen)}
        onResolved={openSignals.reload}
      />
    </>
  );
}

/** The peek's one line of what changes about a session: its state in words,
 *  what runs it, and when it last moved. */
function sessionPeekStatus(summary: ManagedSessionDetail['summary']): string {
  const parts = [summary.state.replace(/_/g, ' ')];
  if (summary.harness !== '') parts.push(summary.harness.replace(/_/g, ' '));
  parts.push(`updated ${timeAgo(summary.updatedAt)}`);
  return parts.join(' · ');
}

function SessionRefPanel({
  detail,
  refId,
  hasOpenQuestion,
  panelRequests,
  onSignalsResolved,
}: {
  detail: ManagedSessionDetail;
  refId: string;
  hasOpenQuestion: boolean;
  /** The session's open notifications, and every open group of a background
   *  session. The operator's questions are drawn beside the chip, not here — see
   *  `SessionChipOpenQuestions` and `sessionChipSignalShares`. */
  panelRequests: readonly SignalRequest[];
  onSignalsResolved: () => void;
}): JSX.Element {
  const [showHistory, setShowHistory] = useState(false);
  const { summary, info } = detail;

  return (
    <>
      <div className="ref-chip-panel-title">{summary.displayName || '(untitled session)'}</div>

      <RefRow
        label="State"
        value={summary.state}
        badge={isSessionAwaitingOperator(summary) ? STATE_BADGES.get(summary.state) : undefined}
      />
      <RefRow
        label="Type"
        value={summary.purpose ? `${summary.type} · ${summary.purpose}` : summary.type}
      />
      {summary.harness !== '' && <RefRow label="Harness" value={summary.harness} />}
      {info?.model && <RefRow label="Model" value={info.model} />}
      {info?.permissionMode && <RefRow label="Permissions" value={info.permissionMode} />}
      {summary.mode !== '' && <RefRow label="Mode" value={summary.mode} />}
      {summary.folderName !== '' && <RefRow label="Folder" value={summary.folderName} />}
      {summary.instanceId !== '' && <RefRow label="Instance" value={summary.instanceId} />}
      {/* Working dir is reported in two places and they can disagree: the
          harness's own view (`info.workingDir`) and the managed session's
          (`detail.workingDir`). Prefer the harness's, which is where the agent
          is actually running. */}
      {(info?.workingDir ?? detail.workingDir) && (
        <RefRow label="Working dir" value={(info?.workingDir ?? detail.workingDir) as string} />
      )}
      {detail.origin && <RefRow label="Origin" value={detail.origin} />}
      {detail.pid !== undefined && <RefRow label="PID" value={String(detail.pid)} />}
      {/* Spend is reported, never derived. An absent figure means the server
          sent none, which is not the same as zero, so no row is drawn. */}
      {detail.spendUsd !== undefined && (
        <RefRow
          label="Spend"
          value={
            detail.maxBudgetUsd !== undefined
              ? `${formatUsd(detail.spendUsd)} of ${formatUsd(detail.maxBudgetUsd)}`
              : formatUsd(detail.spendUsd)
          }
        />
      )}
      {detail.forkedFromSessionId && (
        <RefRow label="Forked from" value={idTail(detail.forkedFromSessionId, 14)} />
      )}
      {detail.managerSessionId && (
        <RefRow label="Manager" value={idTail(detail.managerSessionId, 14)} />
      )}
      {info?.tools && info.tools.length > 0 && (
        <RefRow label="Tools" value={String(info.tools.length)} />
      )}
      {info?.mcpServers && info.mcpServers.length > 0 && (
        <RefRow label="MCP" value={info.mcpServers.map((s) => s.name).join(', ')} />
      )}
      {info?.skills && info.skills.length > 0 && (
        <RefRow label="Skills" value={info.skills.join(', ')} />
      )}
      <RefRow label="Created" value={timeAgo(summary.createdAt)} />
      <RefRow label="Updated" value={timeAgo(summary.updatedAt)} />

      <div className="ref-chip-panel-actions">
        <button
          type="button"
          className="ref-chip-panel-btn"
          onClick={() => setShowHistory((v) => !v)}
          aria-expanded={showHistory}
        >
          {showHistory ? 'Hide history' : `Load last ${REF_TRANSCRIPT_TURNS} turns`}
        </button>
      </div>

      {/* A question is answered beside the chip, where it shows without a click;
          drawing its form here too would put two live forms for one question on
          the page. The panel keeps the session's notifications, and a background
          session's questions, which nothing beside the chip draws. Both come from the shared cross-session read, so
          opening a panel puts no request of its own on the wire. */}
      {hasOpenQuestion && (
        <div className="ref-chip-panel-note">
          This session is waiting on your answer — it is shown beside the chip.
        </div>
      )}
      <SignalRequestList requests={panelRequests} compact onResolved={onSignalsResolved} />

      {/* Mounted only while expanded, which is also what gates the fetch. */}
      {showHistory && <SessionRefTranscript refId={refId} />}
    </>
  );
}

function SessionRefTranscript({ refId }: { refId: string }): JSX.Element {
  const { data, error, loading } = useSessionRefTranscript(refId, true);

  if (loading) return <div className="ref-chip-panel-loading">Loading history…</div>;
  if (error) return <div className="ref-chip-panel-error">Couldn’t load history: {error}</div>;
  if (!data) return <div className="ref-chip-panel-loading">No history.</div>;
  return <TranscriptBody model={data} />;
}

/**
 * The referenced session's recent turns, as plain text.
 *
 * Deliberately NOT markdown: chat-core carries no markdown renderer (dash owns
 * that pipeline, with its own plugins), and reaching for one here would both add
 * a dependency this package refuses and risk recursion — a transcript rendered
 * through `remarkRefChips` would linkify the ids inside it into more chips, each
 * able to load another transcript.
 */
function TranscriptBody({ model }: { model: TurnModel }): JSX.Element {
  const rows = model.turns.map((turn) => {
    // The collapsed view's rule: primary, non-duplicate entries only, so an
    // OTel copy of a message does not print twice.
    const text = turn.entryIds
      .map((id) => model.entries[id])
      .filter((e): e is NonNullable<typeof e> => e !== undefined)
      .filter((e) => !e.duplicate && e.primary && e.kind === 'text' && e.text)
      .map((e) => e.text as string)
      .join('\n');
    return { id: turn.id, role: turn.role, ts: turn.ts, text };
  });
  const withText = rows.filter((r) => r.text !== '');

  return (
    <div className="ref-chip-transcript">
      {/* `more` is the server's own word for "older turns exist beyond this
          page". Said plainly, so a reader never mistakes this window for the
          whole session. */}
      {model.more && (
        <div className="ref-chip-transcript-note">
          Showing the last {REF_TRANSCRIPT_TURNS} turns — older ones exist. Open the session for
          the rest.
        </div>
      )}
      {withText.length === 0 && (
        <div className="ref-chip-panel-loading">No prose turns in this window.</div>
      )}
      {withText.map((r) => (
        <div key={r.id} className="ref-chip-transcript-turn" data-role={r.role}>
          <div className="ref-chip-transcript-role">
            {r.role} · {timeAgo(r.ts)}
          </div>
          <div className="ref-chip-transcript-text">{r.text}</div>
        </div>
      ))}
    </div>
  );
}

// ---------------------------------------------------------------------------
// Note and todo chip (note / todo / rank / workspace)
// ---------------------------------------------------------------------------

/** The picture of a note or todo. A todo shows whether it is held or done,
 *  since a parked or finished one is not work to pick up; deleted is said by
 *  the chip's state word. */
function noteOrTodoGlyph(item: NoteOrIssue): ReactNode {
  if (item.type === 'workspace') return '🧠';
  if (item.type === 'rank') return '🔢';
  if (item.type === 'note') return <ReferenceChipIcon name="note" />;
  if (item.held_at) return <ReferenceChipIcon name="todo-held" />;
  if (item.status === 'done') return <ReferenceChipIcon name="todo-done" />;
  return <ReferenceChipIcon name="todo" />;
}

/** The peek's one line of what changes about a note or todo. */
function noteOrTodoPeekStatus(item: NoteOrIssue): string {
  const parts = [item.held_at ? `${item.status}, held` : item.status];
  if (item.priority !== 0) parts.push(`P${item.priority}`);
  if (item.due_at) parts.push(`due ${timeAgo(item.due_at)}`);
  parts.push(`updated ${timeAgo(item.updated_at)}`);
  return parts.join(' · ');
}

/**
 * A note or todo, drawn from the record reference-store already handed back:
 * the chip makes no request of its own. Its Open goes to the item's page,
 * which reference-store names (`page_url`), except in a connected server's
 * thread, where that page is the other server's.
 */
function NoteOrTodoRefChip({
  refId,
  match,
  className,
}: {
  refId: string;
  match: ResolvedRefMatch;
  className?: string;
}): JSX.Element {
  const server = useRefChipServer();
  const item = match.data as NoteOrIssue;
  const pageHref = server ? '' : (match.page_url ?? '');
  const finished = item.status === 'done' || Boolean(item.deleted_at);
  return (
    <ReferenceChip
      refId={refId}
      kind={item.type}
      typeName={referenceTypeName(item.type)}
      glyph={noteOrTodoGlyph(item)}
      label={item.title || shownReferenceId(refId)}
      state={noteOrTodoChipState(item, Date.now())}
      appearance={finished ? 'finished' : 'record'}
      open={pageHref ? { href: pageHref } : null}
      className={className}
      peek={{ status: noteOrTodoPeekStatus(item), content: item.body ? referencePeekExcerpt(item.body) : undefined }}
    >
      <NoteOrTodoRefPanel item={item} />
    </ReferenceChip>
  );
}

function NoteOrTodoRefPanel({ item }: { item: NoteOrIssue }): JSX.Element {
  const [showBody, setShowBody] = useState(false);

  // Deleted and held are not statuses (noteboard keeps them as separate stamps
  // precisely so a restore can tell them apart), so they are badged onto the
  // status row rather than replacing its value.
  const statusBadge = item.deleted_at ? 'deleted' : item.held_at ? 'held' : undefined;

  return (
    <>
      <div className="ref-chip-panel-title">{item.title || '(untitled)'}</div>

      <RefRow label="Type" value={item.type} />
      <RefRow label="Status" value={item.status} badge={statusBadge} />
      {item.priority !== 0 && <RefRow label="Priority" value={String(item.priority)} />}
      {item.tags.length > 0 && <RefRow label="Tags" value={item.tags.join(', ')} />}
      {item.list_id !== '' && <RefRow label="List" value={item.list_id} />}
      {item.parent_id && <RefRow label="Parent" value={idTail(item.parent_id, 12)} />}
      {item.due_at && <RefRow label="Due" value={timeAgo(item.due_at)} />}
      {/* The rule, not a second due date — `due_at` above stays the answer to
          "when next". Shown because a recurring item behaves quite differently
          from a one-off and nothing else on the chip would say so. */}
      {item.schedule?.rrule && (
        <RefRow
          label="Repeats"
          value={
            item.schedule.tzid
              ? `${item.schedule.rrule} (${item.schedule.tzid})`
              : item.schedule.rrule
          }
        />
      )}
      {item.schedule?.remind?.nag && <RefRow label="Nags" value={item.schedule.remind.nag} />}
      {item.hold_reason && <RefRow label="Held because" value={item.hold_reason} />}
      {item.auto_hold_at_usd !== undefined && (
        <RefRow label="Spend ceiling" value={formatUsd(item.auto_hold_at_usd)} />
      )}
      {item.links.length > 0 && <RefRow label="Links" value={String(item.links.length)} />}
      {item.created_by !== '' && <RefRow label="Created by" value={item.created_by} />}
      <RefRow label="Created" value={timeAgo(item.created_at)} />
      <RefRow label="Updated" value={timeAgo(item.updated_at)} />

      {/* The body arrived with the item — one GET returns the whole row — so
          this expands what is already in hand and costs no request. */}
      {item.body !== '' && (
        <>
          <div className="ref-chip-panel-actions">
            <button
              type="button"
              className="ref-chip-panel-btn"
              onClick={() => setShowBody((v) => !v)}
              aria-expanded={showBody}
            >
              {showBody ? 'Hide body' : 'Show full body'}
            </button>
          </div>
          {showBody && <div className="ref-chip-item-body">{item.body}</div>}
        </>
      )}
    </>
  );
}

// ---------------------------------------------------------------------------
// Unclassified chip (an id reference-store is asked about)
// ---------------------------------------------------------------------------

/**
 * An id the text gave with nothing sure about what it names: a bare uuid, a
 * registered id, or a uuid after a cue word. reference-store is asked, and the
 * chip re-renders as whichever kind the id turns out to be:
 *
 *  - one match → that type's chip: the host's own first, then this library's,
 *    then the generic chip drawn from the type's row in reference-store's list;
 *  - several matches → a chip whose panel lists every match, because picking
 *    one silently would be a guess presented as a fact;
 *  - a lookup that failed → a dashed chip in the error color that says so,
 *    with the store's reason and Retry in its panel. It used to be the bare id
 *    with a tooltip, which read as "this id names nothing";
 *  - no match → the id as plain text, exactly as the message wrote it, unless
 *    a cue word claimed a kind, and then a dashed "not found" chip;
 *  - a host with no reference-store → the id as plain text.
 */
function UnclassifiedRefChip({
  refId,
  claimedKind,
  className,
  onActivate,
}: {
  refId: string;
  /** The cue word before the id (`todo <uuid>`), when the text had one. */
  claimedKind?: string;
  className?: string;
  onActivate?: (kind: string, refId: string) => void;
}): JSX.Element {
  // A failed lookup is not cached, so mounting the lookup again asks again:
  // Retry changes the key.
  const [attempt, setAttempt] = useState(0);
  return (
    <LookedUpRefChip
      key={attempt}
      refId={refId}
      claimedKind={claimedKind}
      className={className}
      onActivate={onActivate}
      onRetry={() => setAttempt((n) => n + 1)}
    />
  );
}

function LookedUpRefChip({
  refId,
  claimedKind,
  className,
  onActivate,
  onRetry,
}: {
  refId: string;
  claimedKind?: string;
  className?: string;
  onActivate?: (kind: string, refId: string) => void;
  onRetry: () => void;
}): JSX.Element {
  const { data: matches, error, loading } = useResolvedRef(refId);
  // Optional: a chip drawn with no BridgeProvider above it has no host chips.
  const config = useContext(BridgeContext);
  const renderReferenceChip = config?.renderReferenceChip ?? null;
  const asWritten = (
    <span data-ref-kind={claimedKind ?? 'uuid'} data-ref-id={refId}>
      {refId}
    </span>
  );

  // A host that carries no reference-store has nothing to ask, which is not a
  // lookup failing.
  if (config && config.referencesBasePath === '') return asWritten;
  if (error !== null) {
    return <FailedLookupChip refId={refId} claimedKind={claimedKind} error={error} className={className} onRetry={onRetry} />;
  }
  if (loading || matches === null) return asWritten;
  if (matches.length === 0) {
    return claimedKind ? <RecordNotFoundChip refId={refId} claimedKind={claimedKind} className={className} /> : asWritten;
  }
  if (matches.length === 1) {
    const match = matches[0] as ResolvedRefMatch;
    if (match.refused) {
      return <RefusedReferenceChip refId={refId} match={match} />;
    }
    // A record too large for reference-store to carry comes with its name and
    // page and no data, so no chip that reads the record can draw it.
    if (match.data_too_large_bytes !== undefined) {
      return <GenericReferenceChip refId={refId} match={match} className={className} />;
    }
    // The host's own chip first, for a record of one of its stores.
    const hostChip = renderReferenceChip?.({ refId, match, className });
    if (hostChip) return <>{hostChip}</>;
    if (match.type === 'session') {
      return <SessionRefChip refId={refId} className={className} onActivate={onActivate} pageHref={match.page_url} />;
    }
    if (match.type === 'note') {
      // One id space holds notes, todos, ranked entries and workspaces; the
      // record's own `type` says which.
      return <NoteOrTodoRefChip refId={refId} match={match} className={className} />;
    }
    if (match.type === 'project') {
      return <ProjectRefChip refId={refId} project={match.data as Project} className={className} />;
    }
    if (match.type === 'message') {
      const message = messageOfAnswer(match.data);
      if (message) return <MessageRefChip refId={refId} message={message} className={className} />;
    }
    if (match.type === 'repo') {
      return <RepoRefChip refId={refId} repo={match.data as RepoStoreRepo} className={className} />;
    }
    if (match.type === 'commit') {
      return (
        <CommitRefChip
          refId={refId}
          answer={match.data as WorkGraphCommitAnswer}
          className={className}
          onActivate={onActivate}
        />
      );
    }
    if (match.type === 'prediction') {
      return <PredictionReferenceChip refId={refId} match={match} className={className} />;
    }
    if (match.type === 'scheduler_job') {
      return <SchedulerJobReferenceChip refId={refId} match={match} className={className} />;
    }
    if (match.type === 'principal') {
      return <PrincipalReferenceChip refId={refId} match={match} className={className} />;
    }
    // Any other type, or one whose chip did not recognize the answer: drawn
    // from its row in reference-store's list.
    return <GenericReferenceChip refId={refId} match={match} className={className} />;
  }
  return <MultiMatchRefChip refId={refId} matches={matches} className={className} />;
}

/** An id reference-store could not answer for: the store was down, timed out
 *  or refused the read. Drawn as a chip so the failure shows where the id is,
 *  with the reason and Retry in the panel. */
function FailedLookupChip({
  refId,
  claimedKind,
  error,
  className,
  onRetry,
}: {
  refId: string;
  claimedKind?: string;
  error: string;
  className?: string;
  onRetry: () => void;
}): JSX.Element {
  const shownId = shownReferenceId(refId);
  return (
    <ReferenceChip
      refId={refId}
      kind={claimedKind ?? 'unresolved'}
      typeName="Lookup failed"
      glyph="⚠"
      label={claimedKind ? `${claimedKind} ${shownId}` : shownId}
      note="couldn’t load"
      appearance="failed"
      className={className}
      panelLabel="Lookup failed"
    >
      <div className="ref-chip-panel-error">Couldn’t look this id up: {error}</div>
      <div className="ref-chip-panel-actions">
        <button type="button" className="ref-chip-panel-btn" onClick={onRetry}>
          Retry
        </button>
      </div>
    </ReferenceChip>
  );
}

/** An id the text called a todo or a note, which nothing this server can read
 *  holds. */
function RecordNotFoundChip({
  refId,
  claimedKind,
  className,
}: {
  refId: string;
  claimedKind: string;
  className?: string;
}): JSX.Element {
  return (
    <ReferenceChip
      refId={refId}
      kind={claimedKind}
      typeName={referenceTypeName(claimedKind)}
      glyph={<ReferenceChipIcon name={claimedKind === 'note' ? 'note' : 'todo'} />}
      label={`${claimedKind} ${shownReferenceId(refId)}`}
      note="not found"
      appearance="unreachable"
      className={className}
      panelLabel="Record not found"
    >
      <div className="ref-chip-panel-note">
        Nothing this server can read has this id. It may be deleted for good, mistyped, or on another server.
      </div>
    </ReferenceChip>
  );
}

/** The honest rendering for an id that resolved ambiguously (several stores
 *  recognize it): a chip whose panel lists every match, so the reader does the
 *  picking. */
export function MultiMatchRefChip({
  refId,
  matches,
  className,
}: {
  refId: string;
  matches: ResolvedRefMatch[];
  className?: string;
}): JSX.Element {
  const shownId = shownReferenceId(refId);
  // A uuid says nothing of what it names, so a lone match's type goes before
  // it; a registered id (`prediction_000267`) names its own type.
  const label = matches.length === 1 && shownId !== refId ? `${matches[0]?.type} ${shownId}` : shownId;
  return (
    <ReferenceChip
      refId={refId}
      kind="resolved"
      typeName="Reference"
      glyph="🔗"
      label={label}
      className={className}
      panelLabel="Reference details"
    >
      {matches.length > 1 && (
        <div className="ref-chip-panel-loading">This id resolves in {matches.length} stores:</div>
      )}
      {matches.map((m) => (
        <RefRow key={`${m.service}/${m.type}`} label={m.type} value={m.service} />
      ))}
    </ReferenceChip>
  );
}

/** A project id, resolved by project-store: the project's name on the chip, and
 *  its stage and goal in the panel. Open goes to the project's page in the
 *  chat's projects view, which reads `?view=projects&project=` when the chat
 *  loads. */
function ProjectRefChip({
  refId,
  project,
  className,
}: {
  refId: string;
  project: Project;
  className?: string;
}): JSX.Element {
  const { routes } = useBridgeConfig();
  const href = routes.chat
    ? `${routes.chat}?view=projects&project=${encodeURIComponent(refId)}`
    : '';
  const stage = project.stage.replace(/_/g, ' ');
  return (
    <ReferenceChip
      refId={refId}
      kind="project"
      typeName="Project"
      glyph={<ReferenceChipIcon name="project" />}
      label={project.name || refId}
      open={href ? { href } : null}
      className={className}
      peek={{ status: `${project.kind} · ${stage}`, content: project.goal ? referencePeekExcerpt(project.goal) : undefined }}
    >
      <div className="ref-chip-panel-title">{project.name}</div>
      <RefRow label="Kind" value={project.kind} />
      <RefRow label="Stage" value={stage} />
      {project.goal && <RefRow label="Goal" value={project.goal} />}
    </ReferenceChip>
  );
}

/** A message id (`message_000123`), resolved by multichat's message log: who
 *  sent it and the day on the chip, and in the panel the conversation, the
 *  time and the text. Open goes to the conversation on the Messages page. */
function MessageRefChip({
  refId,
  message,
  className,
}: {
  refId: string;
  message: LoggedMessage;
  className?: string;
}): JSX.Element {
  const { routes, multichatBasePath } = useBridgeConfig();
  const href = multichatBasePath ? messageConversationHref(routes.messageConversations, message.room_id) : '';
  const label = messageChipLabel(message);
  const deleted = message.redacted_at !== null;
  const sent = new Date(message.sent_at).toLocaleString();
  return (
    <ReferenceChip
      refId={refId}
      kind="message"
      typeName="Message"
      glyph="💬"
      label={label}
      state={deleted ? { word: 'deleted', tone: 'error' } : null}
      appearance={deleted ? 'finished' : 'record'}
      open={href ? { href, label: 'Open conversation' } : null}
      className={className}
      peek={{
        status: [message.room_name, message.platform, sent].filter(Boolean).join(' · '),
        content: message.body ? referencePeekExcerpt(message.body) : undefined,
      }}
    >
      <div className="ref-chip-panel-title">{label}</div>
      {message.room_name && <RefRow label="Chat" value={message.room_name} />}
      <RefRow label="App" value={message.platform} />
      <RefRow label="Sent" value={sent} badge={deleted ? 'deleted' : undefined} />
      {message.body && <div className="ref-chip-panel-body">{message.body}</div>}
    </ReferenceChip>
  );
}

/** A `repo:<name>` mention, resolved by repo-store: the repo's name on the
 *  chip, and in the panel its path and remote, with a link to its GitHub
 *  page. Open goes to the chat's work graph for it. */
function RepoRefChip({
  refId,
  repo,
  className,
}: {
  refId: string;
  repo: RepoStoreRepo;
  className?: string;
}): JSX.Element {
  const { routes } = useBridgeConfig();
  const workGraphHref = routes.chat ? workGraphChatHref(routes.chat, repo.id) : '';
  return (
    <ReferenceChip
      refId={refId}
      kind="repo"
      typeName="Repo"
      glyph={<ReferenceChipIcon name="repo" />}
      label={repo.name}
      open={workGraphHref ? { href: workGraphHref, label: 'Work graph' } : null}
      className={className}
      peek={{ status: repo.path || undefined, content: repo.description || undefined }}
    >
      <div className="ref-chip-panel-title">{repo.name}</div>
      {repo.description && <RefRow label="About" value={repo.description} />}
      {repo.path && <RefRow label="Path" value={repo.path} />}
      {repo.git_remote && <RefRow label="Remote" value={repo.git_remote} />}
      {repo.github_url && (
        <div className="ref-chip-panel-actions">
          <a className="ref-chip-panel-btn" href={repo.github_url} target="_blank" rel="noreferrer">
            GitHub ↗
          </a>
        </div>
      )}
    </ReferenceChip>
  );
}

/** A `<repo>@<sha>` mention, resolved by work-graph-store: `repo@sha` on the
 *  chip, with "unpushed" or "not live" when that is so (`commitChipState`, the
 *  second read from repo-store's deploy ledger). The panel has the commit's
 *  subject, author, deploy state and maker, and a link to the commit on GitHub
 *  only when origin has it, since GitHub would 404 otherwise. Open goes to the
 *  commit in the chat's work graph. */
function CommitRefChip({
  refId,
  answer,
  className,
  onActivate,
}: {
  refId: string;
  answer: WorkGraphCommitAnswer;
  className?: string;
  onActivate?: (kind: string, refId: string) => void;
}): JSX.Element {
  const { routes } = useBridgeConfig();
  const { repo, commit } = answer;
  const latestDeploy = useLatestDeployOfRepo(repo.id);
  const githubHref = githubCommitUrl(repo, commit);
  const workGraphHref = routes.chat ? workGraphChatHref(routes.chat, repo.id, commit.sha) : '';
  const madeBy = commit.made_by;
  const committed = timeAgo(new Date(commit.committed_at * 1000).toISOString());
  const deployText = commitDeployText(commit, latestDeploy.deploy);
  return (
    <ReferenceChip
      refId={refId}
      kind="commit"
      typeName="Commit"
      glyph={<ReferenceChipIcon name="commit" />}
      label={`${repo.name}@${shortSha(commit.sha)}`}
      state={commitChipState(commit, latestDeploy.deploy, Math.floor(Date.now() / 1000))}
      open={workGraphHref ? { href: workGraphHref, label: 'Work graph' } : null}
      className={className}
      peek={{ title: commit.subject, status: `${commit.author_name} · ${committed}` }}
    >
      <div className="ref-chip-panel-title">{commit.subject}</div>
      <RefRow label="Repo" value={repo.name} />
      <RefRow label="Sha" value={commit.sha} badge={commit.on_origin_branch ? undefined : 'unpushed'} />
      <RefRow label="Author" value={commit.author_name} />
      <RefRow label="Committed" value={committed} />
      {deployText && <RefRow label="Deploy" value={deployText} />}
      {latestDeploy.error && (
        <div className="ref-chip-panel-error">Couldn’t read the deploy ledger: {latestDeploy.error}</div>
      )}
      {madeBy && <RefRow label="Made by" value={`${madeBy.session_id} (git ${madeBy.git_subcommand})`} />}
      {(githubHref || (madeBy && onActivate)) && (
        <div className="ref-chip-panel-actions">
          {githubHref && (
            <a className="ref-chip-panel-btn" href={githubHref} target="_blank" rel="noreferrer">
              GitHub ↗
            </a>
          )}
          {madeBy && onActivate && (
            <button type="button" className="ref-chip-panel-btn" onClick={() => onActivate('session', madeBy.session_id)}>
              Open maker's session
            </button>
          )}
        </div>
      )}
    </ReferenceChip>
  );
}

// ---------------------------------------------------------------------------

export function RefRow({
  label,
  value,
  badge,
}: {
  label: string;
  value: string;
  badge?: string;
}): JSX.Element {
  return (
    <div className="ref-chip-panel-row">
      <span className="ref-chip-panel-label">{label}</span>
      <span className="ref-chip-panel-value">
        {value}
        {badge && <span className={`ref-chip-badge ref-chip-badge-${badge}`}>{badge}</span>}
      </span>
    </div>
  );
}

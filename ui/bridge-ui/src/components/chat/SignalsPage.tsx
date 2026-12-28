import { memo, useCallback, useEffect, useMemo, useState, type ReactNode } from 'react'
import { Link } from 'react-router-dom'
import { openLooseEnds, useOpenSignalsByAttention, useSessionBriefs, useSessionNames, type Signal, type SignalRequest } from '@kayushkin/chat-core'
import { SignalStack, type SignalEntry } from './SignalStack'
import { chatBriefSections, type ChatBriefCard } from '../../chatBriefSections'
import {
  closeAllOffered,
  closeProgressWords,
  closeStepsSummary,
  stepsAcknowledgingNotifications,
  type CloseStep,
} from '../../closeOpenItems'
import type { ChatNeedingYou } from '../../chatsNeedingYou'
import { ChatBriefCardView, RemarkRow, useOrchestratorRemarks } from './ChatBriefCards'
import { SignalRequestCard } from './SignalCard'
import { AddressedButton } from '../AddressedButton'
import { useSessionAddress } from './useSessionAddress'
import { RefChip } from './RefChip'
import { backgroundSessionTypeLabel, sessionTypeOfRequest, signalSection } from '../../signalAttentionSections'
import { useBridgeConfig } from '../../context'
import { tooltip } from '../../tooltip'
import { timeAgo } from '../../utils'
import { useCloseInOrder, type CloseInOrderState } from './useCloseInOrder'
import styles from './Chat.module.css'
import { PeerMessagesNeedingYou, useWaitingPeerMessages } from '../PeerMessageCards'
import { withoutPeerMessageSignals, withoutSignalsOfWaitingPeerMessages } from '../../peerMessages'
import { ConnectedServersPeerMessages, useConnectedServerWaitingCounts } from './ConnectedServersPeerMessages'

/** How many cards To acknowledge and the open background section each draw at a
 *  time. There were 319 background cards on 2026-10-20, nearly all notifications
 *  with a markdown body, and drawing them all at once froze the page for over a
 *  second. */
const CARDS_DRAWN_AT_A_TIME = 50

const groups = ['Needs you', 'To acknowledge', 'Background'] as const
type SignalGroup = typeof groups[number]

/** Keep each group mounted across switches. SignalStack defers rendering
 * markdown and reply forms until a card is first opened. */
export default function SignalsPage({
  onSelectSession,
  onSelectConnectedServerSession,
  backControl,
}: {
  /** Open the session a card belongs to. Must keep one identity across renders:
   *  every card is memoized on it. */
  onSelectSession: (sessionId: string) => void
  /** Open a session on a connected server: one a request waiting there started. */
  onSelectConnectedServerSession: (connectionId: string, sessionId: string) => void
  /** The header's way off the page, drawn by the host. */
  backControl: ReactNode
}) {
  const { routes } = useBridgeConfig()
  const sessionAddress = useSessionAddress()
  const { operator, background, sessionTypeOf, available, loading, error, reload } = useOpenSignalsByAttention()
  // A message from a connected server is drawn by its own card, not as the
  // question the server raises for it.
  const operatorQuestions = useMemo(() => withoutPeerMessageSignals(operator), [operator])
  // Each chat's brief, the orchestrator's remarks on it and its open signals
  // are drawn as one card; the lists below hold only what no card drew.
  const sessionBriefs = useSessionBriefs()
  const orchestratorRemarks = useOrchestratorRemarks({ closedFrom: 'on the signals page' })
  const chats = useMemo(
    () => chatBriefSections(sessionBriefs.briefs, operatorQuestions.requests, orchestratorRemarks.remarks),
    [sessionBriefs.briefs, operatorQuestions.requests, orchestratorRemarks.remarks],
  )
  const [quietChatsOpen, setQuietChatsOpen] = useState(false)
  const chatsWithoutBrief = chats.waitingWithoutBrief
  const toAcknowledge = chats.notificationsToAcknowledge
  const toAcknowledgeSteps = useMemo(() => stepsAcknowledgingNotifications(toAcknowledge), [toAcknowledge])
  const acknowledgeAll = useCloseInOrder('on the signals page')
  const [toAcknowledgeShown, setToAcknowledgeShown] = useState(CARDS_DRAWN_AT_A_TIME)
  const peerMessages = useWaitingPeerMessages()
  // What waits on each connected server this one administers, by connection id.
  const { total: connectedServerWaitingCount, report: reportConnectedServerWaiting } = useConnectedServerWaitingCounts()
  const backgroundSection = useMemo(
    () => signalSection(withoutSignalsOfWaitingPeerMessages(background, peerMessages.waiting)),
    [background, peerMessages.waiting],
  )
  const backgroundAcknowledgeSteps = useMemo(
    () => stepsAcknowledgingNotifications(backgroundSection.requests),
    [backgroundSection],
  )
  const acknowledgeAllBackground = useCloseInOrder('on the signals page')
  const sessionIds = useMemo(
    () => [
      ...chatsWithoutBrief.map(chat => chat.sessionId),
      ...toAcknowledge.map(request => request.sessionId),
      ...backgroundSection.requests.map(request => request.sessionId),
      ...sessionBriefs.briefs.map(brief => brief.sessionId),
    ],
    [chatsWithoutBrief, toAcknowledge, backgroundSection, sessionBriefs.briefs],
  )
  const sessionName = useSessionNames(sessionIds)

  const [group, setGroup] = useState<SignalGroup>('Needs you')
  const [confirmation, setConfirmation] = useState<{ text: string } | null>(null)
  useEffect(() => {
    if (!confirmation) return
    const timer = setTimeout(() => setConfirmation(null), 4500)
    return () => clearTimeout(timer)
  }, [confirmation])
  const resolved = useCallback((name: string) => {
    setConfirmation({ text: `Updated signals for ${name}` })
    reload()
  }, [reload])
  const [backgroundShown, setBackgroundShown] = useState(CARDS_DRAWN_AT_A_TIME)

  const requestKey = (request: SignalRequest) =>
    JSON.stringify([request.sessionId, request.requestId, request.requestId ? null : request.signals[0].id])

  const renderRequest = (request: SignalRequest, inBrief = true) => (
    <SignalsPageRequest
      inBrief={inBrief}
      // A derived group has no request id, so it is keyed by its one signal's id.
      key={requestKey(request)}
      request={request}
      sessionName={sessionName(request.sessionId)}
      sessionType={sessionTypeOfRequest(request, sessionTypeOf)}
      onSelectSession={onSelectSession}
      onResolved={resolved}
    />
  )

  const backgroundQuestions = backgroundSection.questionRequests.slice(0, backgroundShown)
  const backgroundNotifications = backgroundSection.notificationRequests.slice(
    0,
    Math.max(0, backgroundShown - backgroundSection.questionRequests.length),
  )
  const backgroundHidden = backgroundSection.requests.length - backgroundShown

  const requestEntry = (request: SignalRequest): SignalEntry => {
    const first = request.signals[0]
    return {
      id: requestKey(request),
      title: sessionName(request.sessionId),
      address: sessionAddress(request.sessionId),
      preview: first.title,
      count: request.signals.length,
      updatedAt: first.createdAt,
      content: renderRequest(request, false),
    }
  }

  const chatEntry = (card: ChatBriefCard): SignalEntry => {
    const { brief } = card
    const name = sessionName(brief.sessionId)
    return {
      id: brief.sessionId,
      title: name,
      address: sessionAddress(brief.sessionId),
      preview: card.questionRequests[0]?.signals[0]?.title ?? openLooseEnds(brief)[0]?.text ??
        card.remarks[0]?.text ?? brief.overallGoal,
      updatedAt: brief.updatedAt,
      count: card.waitingCount,
      content: (
        <ChatBriefCardView
          card={card}
          onSelectSession={onSelectSession}
          renderRequest={renderRequest}
          answerLooseEnd={async (end, text) => {
            await sessionBriefs.answerLooseEnd(end, text)
            setConfirmation({ text: `Reply sent to ${name}` })
          }}
          dismissLooseEnd={sessionBriefs.dismissLooseEnd}
          closeRemark={orchestratorRemarks.close}
        />
      ),
    }
  }

  const chatWithoutBriefEntry = (chat: ChatNeedingYou): SignalEntry => ({
    id: chat.sessionId,
    title: sessionName(chat.sessionId),
    address: sessionAddress(chat.sessionId),
    preview: chat.questionRequests[0]?.signals[0]?.title ?? chat.remarks[0]?.text ?? '',
    count: chat.itemCount,
    updatedAt: chat.newestItemAt,
    content: (
      <>
        {chat.remarks.map(remark => (
          <RemarkRow key={remark.id} remark={remark} closeRemark={orchestratorRemarks.close} />
        ))}
        {chat.questionRequests.map(request => renderRequest(request, false))}
      </>
    ),
  })

  const counts = {
    // Chats, not the items in them, as in the sidebar. A message from a connected
    // server belongs to no chat, so each counts as one.
    'Needs you': chats.waiting.length + chatsWithoutBrief.length + peerMessages.waiting.length + connectedServerWaitingCount,
    'To acknowledge': toAcknowledgeSteps.length,
    Background: backgroundSection.signalCount,
  }

  return (
    <div className={styles.signalsPage} role="region" aria-label="Signals" data-signals-page="">
      <div className={styles.signalsPageHeader}>
        <span className={styles.signalCourier} data-signal-courier="" aria-hidden><span /></span>
        <h2 className={styles.signalsPageTitle}>Signals</h2>
        <span className={styles.signalsPageSpacer} />
        <button type="button" className="bc-ctrl-btn" disabled={loading} onClick={() => {
          reload()
          sessionBriefs.reload()
          orchestratorRemarks.reload()
        }}>
          {loading ? 'Loading…' : 'Refresh'}
        </button>
        {routes.sessionReview && <Link className="bc-ctrl-btn" to={routes.sessionReview}>Session review</Link>}
        {backControl}
      </div>
      <div className={styles.signalGroups} data-signal-groups="" role="group" aria-label="Signal groups">
        {groups.map(label => (
          <button type="button" key={label} aria-pressed={label === group} onClick={() => setGroup(label)}>
            {label} <span>{counts[label]}</span>
          </button>
        ))}
      </div>
      {confirmation && <div className={styles.signalConfirmation} role="status">{confirmation.text}</div>}
      {error !== null && <p className={styles.inboxError}>{error}</p>}
      {!available && <p className={styles.signalsPageEmpty}>This bridge server has no signals route.</p>}
      <div className={styles.signalsPageBody} hidden={group !== 'Needs you'}>
        {available && !error && !loading && !sessionBriefs.loading && counts['Needs you'] === 0 && (
          <p className={styles.signalsPageEmpty}>Nothing is waiting on you.</p>
        )}
        {(peerMessages.waiting.length > 0 || peerMessages.error !== null) && (
          <section className={styles.signalsPageSection}>
            <h3 className={styles.signalsPageSectionTitle}>From connected servers · {peerMessages.waiting.length}</h3>
            <PeerMessagesNeedingYou
              waiting={peerMessages.waiting}
              error={peerMessages.error}
              reload={peerMessages.reload}
              sessionAddress={sessionAddress}
              onSelectSession={onSelectSession}
            />
          </section>
        )}

        <ConnectedServersPeerMessages
          drawn
          countInHeading
          onWaitingCount={reportConnectedServerWaiting}
          onSelectSession={onSelectConnectedServerSession}
        />

        {sessionBriefs.error !== null && <p className={styles.inboxError}>Couldn’t load the chat briefs: {sessionBriefs.error}</p>}
        {orchestratorRemarks.error !== null && (
          <p className={styles.inboxError}>Couldn’t load the orchestrator’s remarks: {orchestratorRemarks.error}</p>
        )}
        {chats.waiting.length > 0 && (
          <SignalStack label="Chats" initialOpen entries={chats.waiting.map(chatEntry)} />
        )}
        {chatsWithoutBrief.length > 0 && (
          <SignalStack label="Questions" initialOpen={!chats.waiting.length} entries={chatsWithoutBrief.map(chatWithoutBriefEntry)} />
        )}
        {chats.quiet.length > 0 && (
          <details className={styles.signalsPageBackground} open={quietChatsOpen}
            onToggle={event => setQuietChatsOpen(event.currentTarget.open)}>
            <summary className={styles.signalsPageBackgroundSummary}>Quiet chats · {chats.quiet.length}</summary>
            {quietChatsOpen && <SignalStack label="Quiet chats" entries={chats.quiet.map(chatEntry)} />}
          </details>
        )}
      </div>
      <div className={styles.signalsPageBody} hidden={group !== 'To acknowledge'}>
        {acknowledgeAll.report && <p className={styles.bulkCloseReport} role="alert">{acknowledgeAll.report}</p>}
        {toAcknowledge.length > 0 ? (
          <SignalStack label="Notifications" entries={toAcknowledge.slice(0, toAcknowledgeShown).map(requestEntry)}
            controls={closeAllOffered(toAcknowledgeSteps) && (
              <AcknowledgeAllButton steps={toAcknowledgeSteps} closer={acknowledgeAll} />
            )} />
        ) : available && !error && !loading && <p className={styles.signalsPageEmpty}>No notices to acknowledge.</p>}
        {toAcknowledge.length > toAcknowledgeShown && (
          <button type="button" className="bc-ctrl-btn" onClick={() => setToAcknowledgeShown(shown => shown + CARDS_DRAWN_AT_A_TIME)}>
            Show {Math.min(CARDS_DRAWN_AT_A_TIME, toAcknowledge.length - toAcknowledgeShown)} more of {toAcknowledge.length - toAcknowledgeShown}
          </button>
        )}
      </div>
      <div className={styles.signalsPageBody} hidden={group !== 'Background'}>
        {acknowledgeAllBackground.report && <p className={styles.bulkCloseReport} role="alert">{acknowledgeAllBackground.report}</p>}
        {available && !error && !loading && !counts.Background && <p className={styles.signalsPageEmpty}>No background signals.</p>}
        {closeAllOffered(backgroundAcknowledgeSteps) && (
          <div className={styles.signalsPageSectionHead}>
            <span>{backgroundAcknowledgeSteps.length} background notices</span>
            <AcknowledgeAllButton steps={backgroundAcknowledgeSteps} closer={acknowledgeAllBackground} />
          </div>
        )}
        {backgroundQuestions.length > 0 && (
          <SignalStack label="Questions" entries={backgroundQuestions.map(requestEntry)} />
        )}
        {backgroundNotifications.length > 0 && (
          <SignalStack label="Notifications" entries={backgroundNotifications.map(requestEntry)} />
        )}
        {backgroundHidden > 0 && (
          <button type="button" className="bc-ctrl-btn" onClick={() => setBackgroundShown(shown => shown + CARDS_DRAWN_AT_A_TIME)}>
            Show {Math.min(CARDS_DRAWN_AT_A_TIME, backgroundHidden)} more of {backgroundHidden}
          </button>
        )}
      </div>
    </div>
  )
}

/** Acknowledge all: acknowledges every notice in `steps`, one at a time, and stops at
 *  the first refusal, which the section then shows under its title. */
function AcknowledgeAllButton({ steps, closer }: { steps: readonly CloseStep[]; closer: CloseInOrderState }) {
  return (
    <button
      type="button"
      className={`bc-ctrl-btn ${styles.bulkCloseButton}`}
      disabled={closer.progress !== null}
      {...tooltip(`Acknowledges ${closeStepsSummary(steps)}. Stops at the first that fails.`)}
      onClick={() => void closer.run(steps)}
    >
      {closer.progress !== null ? closeProgressWords('Acknowledging', closer.progress) : 'Acknowledge all'}
    </button>
  )
}

/**
 * One card and the line above it. Memoized, and given only values that keep their
 * identity while nothing about this card changes: the page re-renders on every
 * signals read and every resolved name, and re-drawing hundreds of markdown cards
 * each time is what made the page lag.
 */
const SignalsPageRequest = memo(function SignalsPageRequest({
  sessionName,
  request,
  inBrief,
  sessionType,
  onSelectSession,
  onResolved,
}: {
  request: SignalRequest
  inBrief: boolean
  sessionType: string
  onSelectSession: (sessionId: string) => void
  sessionName: string
  onResolved: (name: string) => void
}) {
  const openSession = useCallback(() => onSelectSession(request.sessionId), [onSelectSession, request.sessionId])
  return (
    <SignalRequestCard
      request={request}
      onResolved={() => onResolved(sessionName)}
      // As in the sidebar inbox: the session that asked has usually stopped, and
      // without this the only way to clear the row is to answer a question that no
      // longer matters.
      allowDismissWithoutAnswer
      header={
        <SignalRequestDetails
          request={request}
          inBrief={inBrief}
          sessionType={sessionType}
          onOpenSession={openSession}
        />
      }
    />
  )
})

/**
 * The line above a card: which session, when, raised by what, for whom, and the todo
 * it belongs to — plus triage's drafted customer reply when there is one.
 *
 * Read off the request's first signal. The signals in one request come from one tool
 * call in one session, so they share all of these.
 */
function SignalRequestDetails({
  request,
  inBrief,
  sessionType,
  onOpenSession,
}: {
  request: SignalRequest
  inBrief: boolean
  /** The raising session's type as chat-core's split saw it, or '' when unknown. */
  sessionType: string
  onOpenSession: () => void
}) {
  const address = useSessionAddress()(request.sessionId)
  const first: Signal | undefined = request.signals[0]
  if (!first) return null
  const draft = request.signals.find(signal => signal.customerReplyDraft !== null)?.customerReplyDraft

  return (
    <div className={styles.signalsPageDetails}>
      <div className={styles.signalsPageMeta}>
        {!inBrief && <AddressedButton href={address} className={styles.inboxSessionButton} onPress={onOpenSession}>
          Open chat ↗
        </AddressedButton>}
        <span title={first.createdAt}>{timeAgo(first.createdAt)}</span>
        {first.source !== '' && <span>from {first.source}</span>}
        {/* Always said, and an unknown type is said to be unknown: on this page the
            kind of session is what separates the operator's from a background agent's. */}
        <span>{backgroundSessionTypeLabel(sessionType)} session</span>
        {first.audience !== '' && <span>for the {first.audience}</span>}
        {first.linkedTodoId !== '' && <RefChip kind="todo" refId={first.linkedTodoId} />}
      </div>
      {draft && (
        <details className={styles.signalsPageDraft}>
          <summary>Drafted reply to the customer{draft.to !== '' ? ` (${draft.to})` : ''}</summary>
          <p className={styles.signalsPageDraftSubject}>{draft.subject}</p>
          <p className={styles.signalsPageDraftBody}>{draft.body}</p>
        </details>
      )}
    </div>
  )
}

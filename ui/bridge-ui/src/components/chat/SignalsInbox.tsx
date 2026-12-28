import { useCallback, useMemo, useState } from 'react'
import { useOpenSignalsByAttention, useSessionNames, type Signal, type SignalRequest } from '@kayushkin/chat-core'
import { SignalRequestCard } from './SignalCard'
import { loadBackgroundInboxOpen, loadInboxOpen, saveBackgroundInboxOpen, saveInboxOpen } from './sidebarPersistence'
import { backgroundSessionTypeLabel, sessionTypeOfRequest, signalSection } from '../../signalAttentionSections'
import { useBridgeConfig } from '../../context'
import { AddressedButton } from '../AddressedButton'
import { useSessionAddress } from './useSessionAddress'
import styles from './Chat.module.css'
import { withoutSignalsOfWaitingPeerMessages } from '../../peerMessages'
import { NeedsYouList } from './NeedsYouList'
import { useNeedsYou, type NeedsYou } from './useNeedsYou'
import { ConnectedServersPeerMessages, useConnectedServerWaitingCounts } from './ConnectedServersPeerMessages'

/**
 * Everything waiting on the operator, across every session — the sidebar's "Needs you" —
 * and, under it, a quieter "Background agents" group for everything else.
 *
 * ## Two groups, by session type
 *
 * "Needs you" holds one block per chat that waits on the operator, by the signals page's
 * own rule (`chatsNeedingYou.ts`): interactive and herald sessions with an open question,
 * loose end or remark. Its count is of chats, and only it is the operator's to clear.
 * Their notices are counted on a line under the blocks and acknowledged on the page. Autoworkers, delegates, scheduled tasks, system and
 * external sessions — and any session whose type is unknown — raise far more signals
 * than the operator does (319 of 408 open on 2026-10-19), so they are listed apart:
 * collapsed by default, neutral in color, with their own count. Which group a signal
 * is in is chat-core's rule (`useOpenSignalsByAttention`), not this component's.
 *
 * ## Why a list, when the sidebar already marks the rows
 *
 * `QuestionMarkers` puts a `?` on the row that owns a question, and the reasoning
 * there is right as far as it goes: a count tells you a number, a marker tells you
 * WHICH ROW. What it assumes is that there IS a row.
 *
 * There usually is not. The sidebar loads a newest-first page; a session that asked
 * something and then went quiet sinks out of that page while its question stays open,
 * because a signal outlives the session state that produced it. Measured on this host
 * while building this: 21 open chat signals across 17 sessions, and 11 of those 17
 * sessions had no row in the sidebar's first page at all. Their questions were
 * unreachable in chat by any route — no row, so no marker, so nothing.
 *
 * So this is not a count replacing the markers. It is the surface for the signals
 * that have no row to sit on, and every block NAMES its session and opens it, which is
 * the same "which one" the marker gives you, carried on the block instead of the row.
 *
 * ## What it costs
 *
 * One small read of the open loose ends (`useOpenLooseEnds`) and one of the
 * orchestrator's remarks, each again when a brief changes. The signals are free:
 * `useOpenSignalsByAttention()` splits the same cross-session read the sidebar already
 * makes for `useSessionsWithOpenOperatorQuestion`, through one 30s cache entry. Names for sessions the sidebar has not loaded
 * come from one batched lookup — see `useSessionNames`.
 */
export default function SignalsInbox({
  onSelectSession,
  onOpenSignalsPage,
}: {
  /** Open the session a block or card belongs to. */
  onSelectSession: (sessionId: string) => void
  /** Show every signal on the thread pane's full width (`SignalsPage`). */
  onOpenSignalsPage: () => void
}) {
  const { routes } = useBridgeConfig()
  const sessionAddress = useSessionAddress()
  const { background, sessionTypeOf, reload } = useOpenSignalsByAttention()
  const needsYou = useNeedsYou()
  const [open, setOpen] = useState(loadInboxOpen)
  const [backgroundOpen, setBackgroundOpen] = useState(loadBackgroundInboxOpen)

  const waitingPeerMessages = needsYou.peerMessages.waiting
  const backgroundSection = useMemo(
    () => signalSection(withoutSignalsOfWaitingPeerMessages(background, waitingPeerMessages)),
    [background, waitingPeerMessages],
  )
  // Names only for cards that are drawn. Asking for them behind a shut panel is a
  // request for something nobody can see.
  const sessionName = useSessionNames(useMemo(
    () => (backgroundOpen ? backgroundSection.requests.map(request => request.sessionId) : []),
    [backgroundOpen, backgroundSection],
  ))

  const toggle = useCallback(() => {
    setOpen(previous => {
      saveInboxOpen(!previous)
      return !previous
    })
  }, [])
  const toggleBackground = useCallback(() => {
    setBackgroundOpen(previous => {
      saveBackgroundInboxOpen(!previous)
      return !previous
    })
  }, [])

  const needsYouCount = needsYou.chats.length + waitingPeerMessages.length
  // Absent rather than empty. A bridge-server with no signals route answers 404
  // (`signalsAvailable === false`), which is not "nothing is waiting".
  if (!needsYou.signalsAvailable && needsYouCount === 0) return null
  const showNeedsYou = needsYouCount > 0 || needsYou.noticeCount > 0 || needsYou.errors.length > 0
  const showBackground = backgroundSection.signalCount > 0
  if (!showNeedsYou && !showBackground) return null

  return (
    <>
      {showNeedsYou && (
        <div className={styles.inbox} role="region" aria-label="Signals needing you">
          <div className={styles.inboxHeaderRow}>
            <button type="button" className={styles.inboxHeader} aria-expanded={open} onClick={toggle}>
              <span className={styles.inboxCaret} aria-hidden>
                {open ? '▾' : '▸'}
              </span>
              <span className={styles.inboxTitle}>Needs you</span>
              {needsYouCount > 0 && <span className={styles.inboxCount}>{needsYouCount}</span>}
            </button>
          </div>

          {/* Reported even while collapsed: a failed read is why the panel might be
              short, and saying so only when expanded would hide the reason. */}
          {needsYou.errors.map(error => <p key={error} className={styles.inboxError}>{error}</p>)}

          {open && (
            <div className={styles.inboxBody}>
              <AddressedButton
                href={routes.signals || null}
                className={styles.inboxOpenPage}
                title="Show every signal in full, in place of the chat"
                onPress={onOpenSignalsPage}
              >
                Open all on the signals page
              </AddressedButton>
              <NeedsYouList needsYou={needsYou} onSelectSession={onSelectSession} />
            </div>
          )}
        </div>
      )}

      {showBackground && (
        <div className={styles.backgroundInbox} role="region" aria-label="Background agents’ signals">
          <div className={styles.inboxHeaderRow}>
            <button
              type="button"
              className={styles.backgroundInboxHeader}
              aria-expanded={backgroundOpen}
              onClick={toggleBackground}
              title="Questions and notifications from autoworkers and other background sessions. Not counted as needing you."
            >
              <span className={styles.inboxCaret} aria-hidden>
                {backgroundOpen ? '▾' : '▸'}
              </span>
              <span className={styles.inboxTitle}>Background agents</span>
              <span className={styles.backgroundInboxCount}>{backgroundSection.signalCount}</span>
            </button>
          </div>
          {backgroundOpen && (
            <div className={styles.inboxBody}>
              {backgroundSection.requests.map(request => (
                <SignalRequestCard
                  // A derived group has no request id, so it is keyed by its one signal's
                  // id — never by the empty string, which every derived group shares.
                  key={request.requestId || request.signals[0]?.id}
                  request={request}
                  compact
                  onResolved={reload}
                  // A signal here belongs to a session you are not looking at, and the
                  // agent that asked has usually stopped. Without this the only way to
                  // clear the row is to answer a question that no longer matters.
                  allowDismissWithoutAnswer
                  header={
                    <AddressedButton
                      href={sessionAddress(request.sessionId)}
                      className={styles.inboxSessionButton}
                      title="Open this session"
                      onPress={() => onSelectSession(request.sessionId)}
                    >
                      {backgroundCardLabel(request, sessionName, sessionTypeOf)}
                    </AddressedButton>
                  }
                />
              ))}
            </div>
          )}
        </div>
      )}
    </>
  )
}

/** A background card's session line: its name and what kind of session it is, since
 *  in this group the kind is the first thing that says whether to read it. */
function backgroundCardLabel(
  request: SignalRequest,
  sessionName: (sessionId: string) => string,
  sessionTypeOf: (signal: Signal) => string,
): string {
  return `${sessionName(request.sessionId)} · ${backgroundSessionTypeLabel(sessionTypeOfRequest(request, sessionTypeOf))}`
}

/**
 * Needs you as a dropdown under the orchestrator row: what the row counts, drawn as the
 * inbox above draws it, then what waits on each connected server this one administers,
 * and a button to see it all on the signals page. The row hands over what it read, so
 * opening this asks for nothing new except the names of the chats it draws.
 */
export function NeedsYouDropdown({
  needsYou,
  onSelectSession,
  onSelectConnectedServerSession,
  onOpenSignalsPage,
}: {
  /** What the row counted. */
  needsYou: NeedsYou
  /** Open the chat a block belongs to. */
  onSelectSession: (sessionId: string) => void
  /** Open a session on a connected server: one a message waiting there started. */
  onSelectConnectedServerSession: (connectionId: string, sessionId: string) => void
  /** Show every signal on the thread pane's full width (`SignalsPage`). */
  onOpenSignalsPage: () => void
}) {
  const { routes } = useBridgeConfig()
  const connectedServerWaiting = useConnectedServerWaitingCounts()
  const nothingWaiting = needsYou.chats.length + needsYou.peerMessages.waiting.length + connectedServerWaiting.total === 0

  return (
    <div className={`${styles.inboxBody} bc-needs-you-dropdown`} role="region" aria-label="Signals needing you, from the orchestrator row">
      <AddressedButton
        href={routes.signals || null}
        className={styles.inboxOpenPage}
        title="Show every signal in full, in place of the chat"
        onPress={onOpenSignalsPage}
      >
        Open all on the signals page
      </AddressedButton>
      {nothingWaiting && needsYou.errors.length === 0 && <p className="bc-needs-you-empty">Nothing is waiting on you.</p>}
      <NeedsYouList needsYou={needsYou} onSelectSession={onSelectSession} />
      {/* Last: its heading would otherwise seem to hold the chats below it, which
          carry no heading here. */}
      <ConnectedServersPeerMessages
        drawn
        countInHeading={false}
        onWaitingCount={connectedServerWaiting.report}
        onSelectSession={onSelectConnectedServerSession}
      />
    </div>
  )
}

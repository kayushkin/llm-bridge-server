import { memo, useCallback, useEffect, useState, type ReactNode } from 'react'
import {
  openLooseEnds,
  sessionBriefChanges,
  subscribeToSessionBriefChanges,
  type LooseEnd,
  type SessionBriefRevision,
  type SignalRequest,
} from '@kayushkin/chat-core'
import { useBridgeConfig } from '../../context'
import type { ChatBriefCard, OrchestratorRemark } from '../../chatBriefSections'
import {
  closeAllHoverLabel,
  closeAllOffered,
  closeProgressWords,
  stepsClosingChat,
} from '../../closeOpenItems'
import { closeOrchestratorRemark, remarksPath } from '../../orchestratorRemarks'
import { tooltip } from '../../tooltip'
import { timeAgo } from '../../utils'
import { useCloseInOrder } from './useCloseInOrder'
import { AddressedButton } from '../AddressedButton'
import { useSessionAddress } from './useSessionAddress'
import styles from './Chat.module.css'

// One card per chat on the signals page: what the chat is for, what it is doing,
// what it changed, the loose ends it left (things it said that wanted an answer
// and never got one), the orchestrator's remarks on it, and its open questions.
// Its notifications are listed under the page's To acknowledge, and counted here.
// The chat's answer tray draws the same loose ends and remarks with the rows below.

/** What each loose end kind is called on the card. */
const looseEndKindLabel: Record<LooseEnd['kind'], string> = {
  question: 'Unanswered question',
  offer: 'Offer not taken up',
  dropped_problem: 'Problem left behind',
}

export interface OrchestratorRemarksState {
  remarks: OrchestratorRemark[]
  /** True until the first answer, or the first failure. */
  loading: boolean
  /** Set when the orchestrator could not be read; the cards then show no remarks
   *  and the page says why. Null when there is no orchestrator configured. */
  error: string | null
  reload: () => void
  close: (remark: OrchestratorRemark) => Promise<void>
}

/**
 * The orchestrator's open remarks, from the orchestrator's GET /remarks through the
 * host's orchestrator path: every chat's, or only the chat `sessionId` names. A
 * host with no orchestrator configured shows none. Re-read whenever a brief
 * changes, since the orchestrator remarks on what the briefs show, and on the
 * page's own Refresh.
 *
 * `closedFrom` says where the person is, for the reason a close records: "on the
 * signals page".
 */
export function useOrchestratorRemarks({
  sessionId,
  closedFrom,
}: {
  sessionId?: string
  closedFrom: string
}): OrchestratorRemarksState {
  const { fetch: apiFetch, orchestratorBasePath } = useBridgeConfig()
  const [remarks, setRemarks] = useState<OrchestratorRemark[]>([])
  const [loading, setLoading] = useState(orchestratorBasePath !== '')
  const [error, setError] = useState<string | null>(null)
  const [reloadToken, setReloadToken] = useState(0)
  const reload = useCallback(() => setReloadToken(token => token + 1), [])
  useEffect(() => subscribeToSessionBriefChanges(reload), [reload])

  useEffect(() => {
    if (!orchestratorBasePath) return undefined
    let live = true
    apiFetch(remarksPath(orchestratorBasePath, sessionId))
      .then(async response => {
        if (!response.ok) throw new Error(`GET /remarks answered ${response.status}`)
        const answer: unknown = await response.json()
        if (!Array.isArray(answer)) throw new Error('GET /remarks did not answer a list')
        if (live) {
          setRemarks(answer as OrchestratorRemark[])
          setError(null)
        }
      })
      .catch((e: unknown) => {
        if (live) setError(e instanceof Error ? e.message : String(e))
      })
      .finally(() => {
        if (live) setLoading(false)
      })
    return () => {
      live = false
    }
  }, [apiFetch, orchestratorBasePath, sessionId, reloadToken])

  const close = useCallback(
    async (remark: OrchestratorRemark) => {
      await closeOrchestratorRemark(apiFetch, orchestratorBasePath, remark, `closed by the person ${closedFrom}`)
      reload()
    },
    [apiFetch, orchestratorBasePath, closedFrom, reload],
  )

  return { remarks, loading, error, reload, close }
}

export const ChatBriefCardView = memo(function ChatBriefCardView({
  card,
  onSelectSession,
  renderRequest,
  answerLooseEnd,
  dismissLooseEnd,
  closeRemark,
}: {
  card: ChatBriefCard
  onSelectSession: (sessionId: string) => void
  renderRequest: (request: SignalRequest) => ReactNode
  answerLooseEnd: (looseEnd: LooseEnd, text: string) => Promise<void>
  dismissLooseEnd: (looseEnd: LooseEnd) => Promise<void>
  closeRemark: (remark: OrchestratorRemark) => Promise<void>
}) {
  const { brief } = card
  const changes = sessionBriefChanges(brief)
  const looseEnds = openLooseEnds(brief)
  const address = useSessionAddress()(brief.sessionId)
  const openSession = useCallback(() => onSelectSession(brief.sessionId), [onSelectSession, brief.sessionId])
  const noticeCount = card.notificationRequests.reduce((sum, request) => sum + request.signals.length, 0)
  const closeAllSteps = stepsClosingChat({
    signals: [...card.questionRequests, ...card.notificationRequests].flatMap(request => request.signals),
    looseEnds,
    remarks: card.remarks,
  })
  const closer = useCloseInOrder('on the signals page')

  return (
    <div className={styles.chatBriefCard}>
      <div className={styles.signalsPageMeta}>
        <AddressedButton href={address} className={styles.inboxSessionButton} onPress={openSession}>
          Open chat ↗
        </AddressedButton>
        <span>{brief.revisionCount} {brief.revisionCount === 1 ? 'turn' : 'turns'}</span>
        {noticeCount > 0 && (
          <span>
            {noticeCount} {noticeCount === 1 ? 'notice' : 'notices'} under To acknowledge
          </span>
        )}
        {closeAllOffered(closeAllSteps) && (
          <button
            type="button"
            className={`bc-ctrl-btn ${styles.bulkCloseButton}`}
            disabled={closer.progress !== null}
            {...tooltip(closeAllHoverLabel(closeAllSteps))}
            onClick={() => void closer.run(closeAllSteps)}
          >
            {closer.progress !== null ? closeProgressWords('Closing', closer.progress) : 'Close all'}
          </button>
        )}
      </div>
      {closer.report !== null && (
        <p className={styles.bulkCloseReport} role="alert">
          {closer.report}
        </p>
      )}
      <dl className={styles.chatBriefFields}>
        <dt>Goal</dt>
        <dd>{brief.overallGoal}</dd>
        {brief.currentStep !== '' && (
          <>
            <dt>Now</dt>
            <dd>{brief.currentStep}</dd>
          </>
        )}
      </dl>

      {changes.length > 0 && (
        <div className={styles.chatBriefHistory}>
          {changes.slice(0, 3).map(change => <BriefChange key={change.id} change={change} />)}
          {changes.length > 3 && (
            <details>
              <summary>{changes.length - 3} earlier changes</summary>
              {changes.slice(3).map(change => <BriefChange key={change.id} change={change} />)}
            </details>
          )}
        </div>
      )}

      {card.remarks.map(remark => (
        <RemarkRow key={remark.id} remark={remark} closeRemark={closeRemark} />
      ))}

      {looseEnds.map(looseEnd => (
        <LooseEndRow key={looseEnd.id} looseEnd={looseEnd} answerLooseEnd={answerLooseEnd} dismissLooseEnd={dismissLooseEnd} />
      ))}

      {card.questionRequests.length > 0 && (
        <div className={styles.chatBriefRequests}>{card.questionRequests.map(request => renderRequest(request))}</div>
      )}
    </div>
  )
})

function BriefChange({ change }: { change: SessionBriefRevision }) {
  return (
    <details className={styles.briefChange} data-brief-change="">
      <summary>
        <span>{change.goalChanged ? 'Goal changed' : change.turnChange}</span>
        <time dateTime={change.createdAt}>{timeAgo(change.createdAt)}</time>
      </summary>
      <div>
        {change.goalChanged && <p><b>Goal</b> {change.overallGoal}</p>}
        {change.turnChange && <p>{change.turnChange}</p>}
        {change.currentStep && <p><b>At this turn</b> {change.currentStep}</p>}
        <time>{new Date(change.createdAt).toLocaleString()}</time>
      </div>
    </details>
  )
}

/** One loose end with an answer box, Answer and Dismiss. The signals page's cards
 *  and the chat's answer tray both draw loose ends with it. */
export function LooseEndRow({
  looseEnd,
  answerLooseEnd,
  dismissLooseEnd,
}: {
  looseEnd: LooseEnd
  answerLooseEnd: (looseEnd: LooseEnd, text: string) => Promise<void>
  dismissLooseEnd: (looseEnd: LooseEnd) => Promise<void>
}) {
  const [answer, setAnswer] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const run = (work: () => Promise<void>) => {
    setBusy(true)
    setError(null)
    work()
      .catch((e: unknown) => setError(e instanceof Error ? e.message : String(e)))
      .finally(() => setBusy(false))
  }
  return (
    <div className={styles.chatBriefLooseEnd} data-loose-end-id={looseEnd.id}>
      <div className={styles.chatBriefLooseEndHead}>
        <span className={styles.chatBriefLooseEndKind}>{looseEndKindLabel[looseEnd.kind]}</span>
        <span title={looseEnd.createdAt}>{timeAgo(looseEnd.createdAt)}</span>
      </div>
      <p className={styles.chatBriefLooseEndText}>{looseEnd.text}</p>
      {looseEnd.context !== '' && <p className={styles.chatBriefLooseEndContext}>{looseEnd.context}</p>}
      <div className={styles.chatBriefLooseEndActions}>
        <input
          type="text"
          className={styles.chatBriefLooseEndInput}
          placeholder="Answer — sent to the chat as a message"
          aria-label={`Answer to: ${looseEnd.text}`}
          value={answer}
          disabled={busy}
          onChange={event => setAnswer(event.target.value)}
          onKeyDown={event => {
            if (event.key === 'Enter' && answer.trim() !== '') run(() => answerLooseEnd(looseEnd, answer.trim()))
          }}
        />
        <button
          type="button"
          className="bc-ctrl-btn"
          disabled={busy || answer.trim() === ''}
          onClick={() => run(() => answerLooseEnd(looseEnd, answer.trim()))}
        >
          Answer
        </button>
        <button type="button" className="bc-ctrl-btn" disabled={busy} onClick={() => run(() => dismissLooseEnd(looseEnd))}>
          Dismiss
        </button>
      </div>
      {error !== null && <p className={styles.inboxError}>{error}</p>}
    </div>
  )
}

/** One orchestrator remark with Close. The signals page's cards and the chat's
 *  answer tray both draw remarks with it. */
export function RemarkRow({ remark, closeRemark }: { remark: OrchestratorRemark; closeRemark: (remark: OrchestratorRemark) => Promise<void> }) {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  return (
    <div className={styles.chatBriefRemark} data-remark-id={remark.id}>
      <span className={styles.chatBriefLooseEndKind}>Orchestrator</span>
      <span className={styles.chatBriefRemarkText}>{remark.text}</span>
      <button
        type="button"
        className="bc-ctrl-btn"
        disabled={busy}
        onClick={() => {
          setBusy(true)
          setError(null)
          closeRemark(remark)
            .catch((e: unknown) => setError(e instanceof Error ? e.message : String(e)))
            .finally(() => setBusy(false))
        }}
      >
        Close
      </button>
      {error !== null && <p className={styles.inboxError}>{error}</p>}
    </div>
  )
}

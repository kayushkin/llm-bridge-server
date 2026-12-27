import { useMemo } from 'react'
import { useOpenLooseEnds, useOpenSignalsByAttention, type LooseEnd } from '@kayushkin/chat-core'
import type { OrchestratorRemark } from '../../chatBriefSections'
import { chatsNeedingYou, type ChatNeedingYou } from '../../chatsNeedingYou'
import { withoutPeerMessageSignals } from '../../peerMessages'
import { notificationPartOf } from '../../signalAttentionSections'
import { useWaitingPeerMessages } from '../PeerMessageCards'
import { useOrchestratorRemarks } from './ChatBriefCards'

/** What needs the person, as the sidebar shows it. */
export interface NeedsYou {
  /** The chats waiting on the person, by the signals page's own rule. */
  chats: ChatNeedingYou[]
  /** Messages from connected servers waiting on a person here. They belong to no
   *  chat, so each counts as one. */
  peerMessages: ReturnType<typeof useWaitingPeerMessages>
  /** Notices of the operator's chats, which the signals page lists under To
   *  acknowledge. Not part of what needs the person. */
  noticeCount: number
  /** False when this bridge server has no signals route. */
  signalsAvailable: boolean
  /** Why the count might be short: each read that failed, in words. */
  errors: string[]
  reloadSignals: () => void
  answerLooseEnd: (looseEnd: LooseEnd, text: string) => Promise<void>
  dismissLooseEnd: (looseEnd: LooseEnd) => Promise<void>
  closeRemark: (remark: OrchestratorRemark) => Promise<void>
}

/**
 * The sidebar's Needs you: what the signals page counts, from reads light enough
 * for a surface that is always on screen. The page reads every chat's brief, which
 * holds its whole history; this reads only the open loose ends.
 */
export function useNeedsYou(): NeedsYou {
  const { operator, available, error: signalsError, reload: reloadSignals } = useOpenSignalsByAttention()
  const looseEnds = useOpenLooseEnds()
  const orchestratorRemarks = useOrchestratorRemarks({ closedFrom: 'in the sidebar' })
  const peerMessages = useWaitingPeerMessages()

  // A message from a connected server is drawn by its own card, not as the
  // question the server raises for it.
  const operatorRequests = useMemo(() => withoutPeerMessageSignals(operator).requests, [operator])
  const chats = useMemo(
    () => chatsNeedingYou({ looseEnds: looseEnds.looseEnds, operatorRequests, remarks: orchestratorRemarks.remarks }),
    [looseEnds.looseEnds, operatorRequests, orchestratorRemarks.remarks],
  )
  const noticeCount = useMemo(
    () => operatorRequests.reduce((sum, request) => sum + (notificationPartOf(request)?.signals.length ?? 0), 0),
    [operatorRequests],
  )
  const errors = [
    signalsError !== null && `Could not read the signals: ${signalsError}`,
    looseEnds.error !== null && `Could not read the loose ends: ${looseEnds.error}`,
    orchestratorRemarks.error !== null && `Could not read the orchestrator’s remarks: ${orchestratorRemarks.error}`,
    peerMessages.error !== null && `Could not read the messages from connected servers: ${peerMessages.error}`,
  ].filter((error): error is string => error !== false)

  return {
    chats,
    peerMessages,
    noticeCount,
    signalsAvailable: available,
    errors,
    reloadSignals,
    answerLooseEnd: looseEnds.answerLooseEnd,
    dismissLooseEnd: looseEnds.dismissLooseEnd,
    closeRemark: orchestratorRemarks.close,
  }
}

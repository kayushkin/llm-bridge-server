import { openLooseEnds, type SessionBrief, type SignalRequest } from '@kayushkin/chat-core'
import { notificationPartOf, questionPartOf, requestsNewestFirst } from './signalAttentionSections'

// How the signals page joins each chat's brief (llm-bridge-server), the
// orchestrator's remarks on it (orchestratord) and its open signals into one
// card per chat. The join is on the session id, the one id all three share.
// Notifications are kept off the cards: the page lists every one of them under
// To acknowledge, newest first, so a card holds only what asks for an answer.

/** One remark the orchestrator left on a session, as orchestratord answers
 *  GET /remarks. */
export interface OrchestratorRemark {
  id: string
  session_id: string
  text: string
  created_at: string
}

/** One chat's card: its brief, and what of it waits on the person. */
export interface ChatBriefCard {
  brief: SessionBrief
  /** The chat's open questions, a group per request, in the order given. A
   *  group's notifications are left out: they are under To acknowledge. */
  questionRequests: SignalRequest[]
  /** The chat's open notifications, a group per request, in the order given.
   *  Drawn under To acknowledge, not on the card; the card counts them in its
   *  meta line and its Close all acknowledges them. */
  notificationRequests: SignalRequest[]
  remarks: OrchestratorRemark[]
  /** What the card asks an answer to: open loose ends, remarks and questions.
   *  Notifications are counted under To acknowledge instead. */
  waitingCount: number
}

export interface ChatBriefSections {
  /** Chats with a loose end, a remark or a question open, the most recently
   *  updated first. */
  waiting: ChatBriefCard[]
  /** Chats with none of those open, most recently updated first. A quiet chat
   *  can still have notifications, under To acknowledge. */
  quiet: ChatBriefCard[]
  /** The operator's question groups no card drew: raised by a session with no
   *  brief. Same order as given. */
  questionRequestsOutsideCards: SignalRequest[]
  /** Every notification of the operator's chats, a group per request, newest
   *  first, whether or not its chat has a card. */
  notificationsToAcknowledge: SignalRequest[]
}

function bySession<T>(items: readonly T[], sessionIdOf: (item: T) => string): Map<string, T[]> {
  const grouped = new Map<string, T[]>()
  for (const item of items) {
    const list = grouped.get(sessionIdOf(item)) ?? []
    list.push(item)
    grouped.set(sessionIdOf(item), list)
  }
  return grouped
}

/**
 * Splits the briefs into chats waiting on the person and quiet ones, takes each
 * chat's questions into its card, and lists every notification once, newest
 * first. A group that holds both is split: its questions go to the card (or the
 * page's Questions when the chat has no brief), its notifications to To
 * acknowledge. Briefs come most recently updated first and keep that order.
 */
export function chatBriefSections(
  briefs: readonly SessionBrief[],
  operatorRequests: readonly SignalRequest[],
  remarks: readonly OrchestratorRemark[],
): ChatBriefSections {
  const questionParts = operatorRequests.flatMap(request => questionPartOf(request) ?? [])
  const notificationParts = operatorRequests.flatMap(request => notificationPartOf(request) ?? [])
  const questionsBySession = bySession(questionParts, request => request.sessionId)
  const notificationsBySession = bySession(notificationParts, request => request.sessionId)
  const remarksBySession = bySession(remarks, remark => remark.session_id)

  const waiting: ChatBriefCard[] = []
  const quiet: ChatBriefCard[] = []
  const drawnInCards = new Set<string>()
  for (const brief of briefs) {
    const questionRequests = questionsBySession.get(brief.sessionId) ?? []
    const cardRemarks = remarksBySession.get(brief.sessionId) ?? []
    const questionCount = questionRequests.reduce((sum, request) => sum + request.signals.length, 0)
    const waitingCount = openLooseEnds(brief).length + cardRemarks.length + questionCount
    const card: ChatBriefCard = {
      brief,
      questionRequests,
      notificationRequests: notificationsBySession.get(brief.sessionId) ?? [],
      remarks: cardRemarks,
      waitingCount,
    }
    drawnInCards.add(brief.sessionId)
    if (waitingCount > 0) waiting.push(card)
    else quiet.push(card)
  }
  return {
    waiting,
    quiet,
    questionRequestsOutsideCards: questionParts.filter(request => !drawnInCards.has(request.sessionId)),
    notificationsToAcknowledge: requestsNewestFirst(notificationParts),
  }
}

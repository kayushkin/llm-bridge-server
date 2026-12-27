import type { LooseEnd, SignalRequest } from '@kayushkin/chat-core'
import type { OrchestratorRemark } from './chatBriefSections'
import { questionPartOf } from './signalAttentionSections'

// Which chats need you, and how many: the one rule behind every Needs you count.
// The signals page and the sidebar each count what this answers, so the two
// numbers cannot disagree. They count chats, not the items in them: one chat with
// three questions and a loose end is one thing to open.
//
// A notification is not counted. It asks for nothing but an acknowledgement, and
// has its own list and count under To acknowledge.

/** One chat waiting on the person, and what in it waits. */
export interface ChatNeedingYou {
  sessionId: string
  /** The chat's open questions, a group per request, in the order given, without
   *  the notifications raised beside them. */
  questionRequests: SignalRequest[]
  looseEnds: LooseEnd[]
  remarks: OrchestratorRemark[]
  /** Questions, loose ends and remarks together. */
  itemCount: number
  /** When the newest of them was raised, as the server wrote it; '' when none
   *  carries a time. */
  newestItemAt: string
}

export interface ItemsOfEveryChat {
  /** Open loose ends only. */
  looseEnds: readonly LooseEnd[]
  /** The operator's open signal groups, without those raised for peer messages. */
  operatorRequests: readonly SignalRequest[]
  /** Open remarks only. */
  remarks: readonly OrchestratorRemark[]
}

function newestTime(times: readonly string[]): string {
  let newest = ''
  for (const time of times) {
    if (!Number.isFinite(Date.parse(time))) continue
    if (newest === '' || Date.parse(time) > Date.parse(newest)) newest = time
  }
  return newest
}

/** Every chat with an open question, loose end or remark. Chats with a question
 *  come first, since a question holds somebody up, and then the most recent. */
export function chatsNeedingYou({ looseEnds, operatorRequests, remarks }: ItemsOfEveryChat): ChatNeedingYou[] {
  const itemsBySession = new Map<string, Pick<ChatNeedingYou, 'questionRequests' | 'looseEnds' | 'remarks'>>()
  const itemsOf = (sessionId: string) => {
    let items = itemsBySession.get(sessionId)
    if (!items) {
      items = { questionRequests: [], looseEnds: [], remarks: [] }
      itemsBySession.set(sessionId, items)
    }
    return items
  }
  for (const request of operatorRequests) {
    const questions = questionPartOf(request)
    if (questions) itemsOf(request.sessionId).questionRequests.push(questions)
  }
  for (const looseEnd of looseEnds) itemsOf(looseEnd.sessionId).looseEnds.push(looseEnd)
  for (const remark of remarks) itemsOf(remark.session_id).remarks.push(remark)

  const raisedAt = (chat: ChatNeedingYou) => (chat.newestItemAt === '' ? 0 : Date.parse(chat.newestItemAt))
  return [...itemsBySession]
    .map(([sessionId, items]): ChatNeedingYou => {
      const questions = items.questionRequests.flatMap(request => request.signals)
      return {
        sessionId,
        ...items,
        itemCount: questions.length + items.looseEnds.length + items.remarks.length,
        newestItemAt: newestTime([
          ...questions.map(question => question.createdAt),
          ...items.looseEnds.map(looseEnd => looseEnd.createdAt),
          ...items.remarks.map(remark => remark.created_at),
        ]),
      }
    })
    .sort((a, b) =>
      Number(b.questionRequests.length > 0) - Number(a.questionRequests.length > 0) || raisedAt(b) - raisedAt(a))
}

/** The count in words, for a hover label and a screen reader: a message from a
 *  connected server belongs to no chat, so it is named apart. */
export function needsYouInWords(chatCount: number, serverMessageCount: number): string {
  const chats = `${chatCount} ${chatCount === 1 ? 'chat' : 'chats'}`
  const messages = `${serverMessageCount} ${serverMessageCount === 1 ? 'message' : 'messages'} from connected servers`
  if (chatCount + serverMessageCount === 0) return 'Nothing needs you'
  const waiting = [chatCount > 0 && chats, serverMessageCount > 0 && messages].filter(Boolean).join(' and ')
  return `${waiting} ${chatCount + serverMessageCount === 1 ? 'needs' : 'need'} you`
}
